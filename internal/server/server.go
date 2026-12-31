package server

import (
	"bufio"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxLineBytes = 4096
	maxKeys      = 4096
	maxClients   = 128
)

type Activity struct {
	recent [maxClients]atomic.Bool
}

// Sample counts connection slots that submitted a complete line since the last sample.
func (a *Activity) Sample() int {
	count := 0
	for i := range a.recent {
		if a.recent[i].Swap(false) {
			count++
		}
	}
	return count
}

func Serve(listener net.Listener, activity *Activity) error {
	return serve(listener, maxClients, 2*time.Minute, activity)
}

func serve(listener net.Listener, limit int, timeout time.Duration, activity *Activity) error {
	s := newStore(maxKeys)
	stop := make(chan struct{})
	defer close(stop)
	go s.cleanExpired(stop)
	slots := make(chan *atomic.Bool, limit)
	for i := range limit {
		var mark *atomic.Bool
		if activity != nil {
			mark = &activity.recent[i]
		}
		slots <- mark
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		select {
		case mark := <-slots:
			go func() {
				defer func() { slots <- mark }()
				defer conn.Close()
				handle(conn, s, timeout, mark)
			}()
		default:
			conn.Close()
		}
	}
}

func handle(conn net.Conn, s *store, timeout time.Duration, mark *atomic.Bool) {
	reader := bufio.NewReaderSize(conn, maxLineBytes+1)
	for {
		if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			return
		}
		line, ok := readLine(reader)
		if !ok {
			return
		}
		if mark != nil && !mark.Load() {
			mark.Store(true)
		}
		if _, err := io.WriteString(conn, execute(s, line)+"\n"); err != nil {
			return
		}
	}
}

func readLine(reader *bufio.Reader) (string, bool) {
	line, err := reader.ReadSlice('\n')
	if err == bufio.ErrBufferFull && line[maxLineBytes] == '\r' {
		// A maximum-length payload leaves room for CR but not the final LF.
		payload := string(line[:maxLineBytes])
		end, err := reader.ReadByte()
		return payload, err == nil && end == '\n'
	}
	if err != nil {
		return "", false
	}
	return strings.TrimSuffix(string(line[:len(line)-1]), "\r"), true
}
