package server

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestProtocol(t *testing.T) {
	s := newStore(1)
	for _, step := range []struct{ line, want string }{
		{"ping", "PONG"}, {"SET Color blue", "OK"}, {"GET color", "NOT_FOUND"},
		{"GET Color", "blue"}, {"SET full fail", "ERR"}, {"GET full", "NOT_FOUND"},
		{"  sEt\tColor café ", "OK"}, {"GET Color", "café"},
		{"DEL Color", "1"}, {"DEL Color", "0"}, {"GET Color", "NOT_FOUND"},
	} {
		if got := execute(s, step.line); got != step.want {
			t.Errorf("%q returned %q, want %q", step.line, got, step.want)
		}
	}
}

func TestMalformedCommandsPreserveState(t *testing.T) {
	s := newStore(1)
	s.set("k", "original")
	for _, line := range []string{
		"", "  ", "unknown", "PING extra", "GET", "GET k extra", "DEL", "DEL k extra",
		"SET", "SET k", "SET k a b", "SET k NOT_FOUND", "SET k \xff", "SET k a\rb",
		"SET k a\x00", "ſET k x", "SET k \x1b[31m",
		"TTL", "TTL k extra", "EXPIRE", "EXPIRE k", "EXPIRE k 1 extra",
		"EXPIRE k 0.5", "EXPIRE k ten", "EXPIRE k 2147483648", "EXPIRE k -2147483649",
	} {
		if got := execute(s, line); got != "ERR" {
			t.Errorf("%q returned %q, want ERR", line, got)
		}
		if execute(s, "GET k") != "original" || execute(s, "TTL k") != "-1" || execute(s, "PING") != "PONG" {
			t.Fatalf("state or protocol corrupted after %q", line)
		}
	}
}

func TestExpirationProtocol(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStore(1)
		check := func(line, want string) {
			t.Helper()
			if got := execute(s, line); got != want {
				t.Fatalf("%q returned %q, want %q", line, got, want)
			}
		}
		check("TTL k", "-2")
		check("EXPIRE k 60", "0")
		check("SET k original", "OK")
		check("TTL k", "-1")
		check("expire k 2147483647", "1")
		check("ttl k", "2147483647")
		check("EXPIRE k 2", "1")
		check("EXPIRE k invalid", "ERR")
		time.Sleep(1500 * time.Millisecond)
		check("TTL k", "1")
		check("EXPIRE k 5", "1")
		time.Sleep(time.Second)
		check("TTL k", "4")
		check("SET k replaced", "OK")
		check("TTL k", "-1")
		check("EXPIRE k 0", "1")
		check("GET k", "NOT_FOUND")
		check("EXPIRE k 0", "0")
		check("SET k new", "OK")
		check("EXPIRE k -1", "1")
		check("TTL k", "-2")
	})
}
