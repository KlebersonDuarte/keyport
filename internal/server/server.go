package server

import (
	"bufio"
	"io"
	"net"
	"strings"
	"time"
)

const (
	maxLineBytes = 4096
	maxKeys      = 4096
	maxClients   = 128
)

func Serve(listener net.Listener) error {
	return serve(listener, maxClients, 2*time.Minute)
}

func serve(listener net.Listener, limit int, timeout time.Duration) error {
	s := newStore(maxKeys)
	slots := make(chan struct{}, limit)
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				defer conn.Close()
				handle(conn, s, timeout)
			}()
		default:
			conn.Close()
		}
	}
}

func handle(conn net.Conn, s *store, timeout time.Duration) {
	reader := bufio.NewReaderSize(conn, maxLineBytes+1)
	for {
		if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			return
		}
		line, ok := readLine(reader)
		if !ok {
			return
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
