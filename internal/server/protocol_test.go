package server

import "testing"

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
	} {
		if got := execute(s, line); got != "ERR" {
			t.Errorf("%q returned %q, want ERR", line, got)
		}
		if execute(s, "GET k") != "original" || execute(s, "PING") != "PONG" {
			t.Fatalf("state or protocol corrupted after %q", line)
		}
	}
}
