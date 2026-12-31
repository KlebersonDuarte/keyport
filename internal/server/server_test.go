package server

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func startServer(t testing.TB, limit int, timeout time.Duration) string {
	return startMonitoredServer(t, limit, timeout, nil)
}

func startMonitoredServer(t testing.TB, limit int, timeout time.Duration, activity *Activity) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- newStore(maxKeys).serve(listener, limit, timeout, activity) }()
	t.Cleanup(func() {
		listener.Close()
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Errorf("unexpected server exit: %v", err)
		}
	})
	return listener.Addr().String()
}

type client struct {
	net.Conn
	reader *bufio.Reader
}

func connect(t testing.TB, address string) client {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", address, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return client{conn, bufio.NewReader(conn)}
}

func (c client) send(t *testing.T, data string) {
	t.Helper()
	if _, err := io.WriteString(c, data); err != nil {
		t.Fatal(err)
	}
}

func (c client) expect(t *testing.T, want string) {
	t.Helper()
	got, err := c.reader.ReadString('\n')
	if err != nil || got != want+"\n" {
		t.Fatalf("want %q, got %.80q (error %v)", want, got, err)
	}
}

func (c client) expectClosed(t *testing.T) {
	t.Helper()
	if _, err := c.reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestSharedStateAndRecovery(t *testing.T) {
	address := startServer(t, maxClients, time.Minute)
	a, b := connect(t, address), connect(t, address)
	a.send(t, "PING\r\nSET col")
	a.expect(t, "PONG")
	a.send(t, "or blue\n")
	a.expect(t, "OK")
	b.send(t, "GET color\nDEL color\nGET\nPING\n")
	for _, reply := range []string{"blue", "1", "ERR", "PONG"} {
		b.expect(t, reply)
	}
	a.send(t, "GET color\nDEL color\n")
	a.expect(t, "NOT_FOUND")
	a.expect(t, "0")
}

func TestSharedDeadlines(t *testing.T) {
	address := startServer(t, maxClients, time.Minute)
	a, b := connect(t, address), connect(t, address)
	a.send(t, "SET color blue\nEXPIRE color 60\n")
	a.expect(t, "OK")
	a.expect(t, "1")
	b.send(t, "EXPIRE color wrong\nGET color\nSET color green\n")
	b.expect(t, "ERR")
	b.expect(t, "blue")
	b.expect(t, "OK")
	a.send(t, "TTL color\nEXPIRE color 0\n")
	a.expect(t, "-1")
	a.expect(t, "1")
	b.send(t, "TTL color\nGET color\nDEL color\nPING\n")
	b.expect(t, "-2")
	b.expect(t, "NOT_FOUND")
	b.expect(t, "0")
	b.expect(t, "PONG")
}

func TestLineBoundaries(t *testing.T) {
	address := startServer(t, maxClients, time.Minute)
	healthy := connect(t, address)
	prefix := "SET k "
	value := strings.Repeat("x", maxLineBytes-len(prefix))
	for _, ending := range []string{"\n", "\r\n"} {
		healthy.send(t, prefix+value+ending+"GET k\n")
		healthy.expect(t, "OK")
		healthy.expect(t, value)
	}

	for _, suffix := range []string{"x", "\r!"} {
		other := connect(t, address)
		other.send(t, prefix+value+suffix)
		other.expectClosed(t)
		healthy.send(t, "PING\nGET k\n")
		healthy.expect(t, "PONG")
		healthy.expect(t, value)
	}
}

func TestIncompleteWriteIsDiscarded(t *testing.T) {
	address := startServer(t, maxClients, time.Minute)
	a := connect(t, address)
	a.send(t, "SET partial value")
	if err := a.Conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	a.expectClosed(t)
	b := connect(t, address)
	b.send(t, "GET partial\n")
	b.expect(t, "NOT_FOUND")
}

func TestDeadlineBeforeFirstCompleteLine(t *testing.T) {
	address := startServer(t, maxClients, 100*time.Millisecond)
	connect(t, address).expectClosed(t)
	c := connect(t, address)
	c.send(t, "SET k unfinished")
	c.expectClosed(t)
}

func TestConnectionLimitAndRecovery(t *testing.T) {
	address := startServer(t, 1, time.Minute)
	first := connect(t, address)
	first.send(t, "PING\n")
	first.expect(t, "PONG")
	connect(t, address).expectClosed(t)
	first.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c := connect(t, address)
		if _, err := io.WriteString(c, "PING\n"); err == nil {
			if line, err := c.reader.ReadString('\n'); err == nil && line == "PONG\n" {
				return
			}
		}
		c.Close()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("connection slot was not released")
}

func TestConcurrentClients(t *testing.T) {
	var activity Activity
	address := startMonitoredServer(t, maxClients, time.Minute, &activity)
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := range 100 {
		c := connect(t, address)
		group.Go(func() {
			<-start
			request := fmt.Sprintf("SET k%d v%d\nGET k%d\nDEL k%d\n", i, i, i, i)
			if _, err := io.WriteString(c, request); err != nil {
				t.Error(err)
				return
			}
			want := fmt.Sprintf("OK\nv%d\n1\n", i)
			got := make([]byte, len(want))
			if _, err := io.ReadFull(c.reader, got); err != nil || string(got) != want {
				t.Errorf("client %d expected %q, got %q (error %v)", i, want, got, err)
			}
		})
	}
	close(start)
	group.Wait()
	if got := activity.Sample(); got != 100 {
		t.Fatalf("got %d active slots, want 100", got)
	}
	if got := activity.Sample(); got != 0 {
		t.Fatalf("got %d active slots with idle clients", got)
	}
}

func TestActivityAcrossReconnects(t *testing.T) {
	var activity Activity
	address := startMonitoredServer(t, maxClients, time.Minute, &activity)
	for range 4 {
		for range 40 {
			c := connect(t, address)
			c.send(t, "PING\nPING\n")
			c.expect(t, "PONG")
			c.expect(t, "PONG")
			c.Close()
		}
		if got := activity.Sample(); got != 40 {
			t.Fatalf("got %d active slots during churn, want 40", got)
		}
	}
}
