package server

import (
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func openLog(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAOFReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.aof")
	s := openLog(t, path)
	for _, step := range []struct{ command, reply string }{
		{"SET color blue", "OK"}, {"SET color green", "OK"},
		{"SET old v", "OK"}, {"DEL old", "1"},
		{"SET transient v", "OK"}, {"EXPIRE transient 0", "1"},
		{"SET café été", "OK"}, {"EXPIRE café 60", "1"},
		{"SET new v", "OK"}, {"EXPIRE new 1", "1"}, {"SET new fresh", "OK"},
	} {
		if got := execute(s, step.command); got != step.reply {
			t.Fatalf("%q returned %q", step.command, got)
		}
	}
	if other, err := Open(path); err == nil {
		other.Close()
		t.Fatal("second writer acquired the same file")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("new log is accessible to other users")
	}

	s = openLog(t, path)
	if execute(s, "GET color") != "green" || execute(s, "GET old") != missing ||
		execute(s, "GET transient") != missing || execute(s, "GET café") != "été" ||
		s.ttl("café") <= 0 || s.ttl("new") != -1 || execute(s, "GET new") != "fresh" {
		t.Fatal("incorrect state after replay")
	}
	for _, line := range []string{"PING", "DEL old", "SET bad", "EXPIRE absent 3", "TTL color"} {
		execute(s, line)
	}
	if current, err := s.log.file.Stat(); err != nil || current.Size() != info.Size() {
		t.Fatal("replay, reads or rejected mutations changed the log")
	}
	if execute(s, "DEL color") != "1" {
		t.Fatal("cannot append after replay")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openLog(t, path)
	defer s.Close()
	if execute(s, "GET color") != missing || execute(s, "GET café") != "été" {
		t.Fatal("second restart lost append order")
	}
}

func TestAOFAbsoluteDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		value := entry{value: "blue", expiresAt: now.Add(time.Second)}
		records := encodeRecord("k", value) + encodeRecord("old", value)
		value.expiresAt = now.Add(10 * time.Second)
		records += encodeRecord("k", value)
		time.Sleep(4 * time.Second)
		s := newStore(1)
		if err := s.replay(strings.NewReader(records)); err != nil {
			t.Fatal(err)
		}
		if s.ttl("k") != 6 || s.ttl("old") != -2 || execute(s, "GET k") != "blue" {
			t.Fatal("downtime or renewal ignored")
		}
		time.Sleep(6 * time.Second)
		if execute(s, "GET k") != missing {
			t.Fatal("restart extended the deadline")
		}
	})
}

func TestAOFRejectsInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{dir, filepath.Join(dir, "notes.txt"), filepath.Join(dir, "missing", "data.aof")} {
		if s, err := Open(path); err == nil {
			s.Close()
			t.Fatal("accepted invalid log path")
		}
	}
	valid := encodeRecord("kept", entry{value: "blue"})
	bad := []string{strings.TrimSuffix(valid, "\n"), strings.Replace(valid, "blue", "red", 1),
		strings.Repeat("X", maxLineBytes+100) + "\n", "\n"}
	for _, cmd := range []string{"GET k", "SET key NOT_FOUND", "SET key a b", "SETAT -1 key v", "DEL", "SET key \x00"} {
		bad = append(bad, fmt.Sprintf("%08x %s\n", crc32.ChecksumIEEE([]byte(cmd)), cmd))
	}
	path := filepath.Join(dir, "invalid.aof")
	for _, tail := range bad {
		if err := os.WriteFile(path, []byte(valid+tail), 0600); err != nil {
			t.Fatal(err)
		}
		if s, err := Open(path); err == nil {
			s.Close()
			t.Fatal("accepted invalid record")
		} else if !strings.Contains(err.Error(), "record 2") || strings.Contains(err.Error(), "blue") {
			t.Fatalf("unexpected diagnostic: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != valid+tail {
			t.Fatal("startup modified damaged log")
		}
	}
}

func TestAOFWriteFailure(t *testing.T) {
	for _, cmd := range []string{"SET k other", "DEL k", "EXPIRE k 10", "EXPIRE k 0"} {
		s := openLog(t, filepath.Join(t.TempDir(), "data.aof"))
		if err := s.set("k", "original"); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if execute(s, cmd) != "ERR" || execute(s, "GET k") != "original" || s.ttl("k") != -1 {
			t.Fatalf("failed write changed state for %q", cmd)
		}
		if execute(s, "SET new value") != "ERR" {
			t.Fatal("log accepted writes after failure")
		}
	}
}

func TestDiscardPartialAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.aof")
	s := openLog(t, path)
	if err := s.set("anchor", "kept"); err != nil {
		t.Fatal(err)
	}
	n, err := s.log.file.WriteString("incomplete")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.log.discardPartial(n); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	recovered := openLog(t, path)
	defer recovered.Close()
	if execute(recovered, "GET anchor") != "kept" {
		t.Fatal("rollback removed a committed record")
	}
}

func TestAOFConcurrentReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.aof")
	s := openLog(t, path)
	var group sync.WaitGroup
	for i := range 32 {
		group.Go(func() {
			if err := s.set("shared", fmt.Sprint(i)); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	want, ok := s.get("shared")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openLog(t, path)
	defer s.Close()
	if value, exists := s.get("shared"); !ok || !exists || value != want {
		t.Fatal("replay order differs from live commit order")
	}
}

func TestAOFMaximumLineAndCapacity(t *testing.T) {
	value := strings.Repeat("v", maxLineBytes-len("SET k "))
	line := encodeRecord("k", entry{value: value, expiresAt: time.Now().Add(time.Hour)})
	s := newStore(1)
	if err := s.replay(strings.NewReader(line)); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.get("k"); !ok || got != value {
		t.Fatal("maximum length value did not survive replay")
	}
	if err := s.replay(strings.NewReader(encodeRecord("other", entry{value: "x"}))); err == nil {
		t.Fatal("replay exceeded capacity")
	}
}
