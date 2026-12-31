package main

import (
	"errors"
	"io"
	"net"
	"runtime"
	"testing"
	"time"
)

func TestParallelismHysteresis(t *testing.T) {
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	var policy parallelism
	for range 5 {
		policy.update(31)
		if policy.expanded {
			t.Fatal("expanded below threshold")
		}
		policy.update(32)
		if !policy.expanded {
			t.Fatal("did not expand at threshold")
		}
		for range 9 {
			policy.update(16)
		}
		policy.update(17)
		for range 9 {
			policy.update(0)
		}
		if !policy.expanded {
			t.Fatal("short quiet periods accumulated across new activity")
		}
		policy.update(16)
		if policy.expanded || runtime.GOMAXPROCS(0) != 1 {
			t.Fatal("expected one execution slot after sustained low activity")
		}
	}
}

func launch(t *testing.T, adaptive bool) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- run(listener, adaptive, "", nil) }()
	t.Cleanup(func() {
		listener.Close()
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Errorf("unexpected server error: %v", err)
		}
	})
	return listener.Addr().String()
}

func openClient(t *testing.T, address string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp4", address, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return c
}

func check(t *testing.T, c net.Conn, command, want string) {
	t.Helper()
	if _, err := io.WriteString(c, command+"\n"); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len(want)+1)
	if _, err := io.ReadFull(c, reply); err != nil || string(reply) != want+"\n" {
		t.Fatalf("%s returned %q, %v", command, reply, err)
	}
}

func TestAdaptiveServer(t *testing.T) {
	t.Setenv("GOMAXPROCS", "")
	previous := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
	runtime.SetDefaultGOMAXPROCS()
	normal := runtime.GOMAXPROCS(0)
	if normal == 1 {
		t.Skip("requires at least two Go execution slots")
	}
	address := launch(t, true)
	clients := make([]net.Conn, 48)
	for i := range clients {
		clients[i] = openClient(t, address)
	}
	check(t, clients[0], "SET color blue", "OK")
	if runtime.GOMAXPROCS(0) != 1 {
		t.Fatal("expected single slot at startup")
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.GOMAXPROCS(0) != normal {
		if time.Now().After(deadline) {
			t.Fatal("active clients did not restore runtime parallelism")
		}
		for _, c := range clients {
			check(t, c, "PING", "PONG")
		}
	}

	deadline = time.Now().Add(2 * time.Second)
	for runtime.GOMAXPROCS(0) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("idle sockets kept the server in expanded mode")
		}
		check(t, clients[0], "GET color", "blue")
		time.Sleep(10 * time.Millisecond)
	}
	check(t, clients[1], "GET color", "blue")
}

func TestExplicitParallelismWins(t *testing.T) {
	for _, tc := range []struct {
		name     string
		adaptive bool
		env      string
	}{
		{"environment", true, "2"},
		{"opt-out", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOMAXPROCS", tc.env)
			previous := runtime.GOMAXPROCS(2)
			t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
			address := launch(t, tc.adaptive)
			check(t, openClient(t, address), "PING", "PONG")
			if runtime.GOMAXPROCS(0) != 2 {
				t.Fatal("unexpected change to fixed parallelism")
			}
		})
	}
}
