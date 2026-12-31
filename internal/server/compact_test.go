package server

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInterruptedSnapshot(t *testing.T) {
	if os.Getenv("KEYPORT_SNAPSHOT_CHILD") == "1" {
		err := publishSnapshot("live.aof", func(f *os.File) error {
			if _, err := f.WriteString("unfinished"); err != nil {
				return err
			}
			os.Exit(17) // Stop before flush, publication and deferred cleanup.
			return nil
		})
		t.Fatal(err)
	}
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInterruptedSnapshot$")
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "KEYPORT_SNAPSHOT_CHILD=1")
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 17 {
		t.Fatalf("unexpected child exit: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !strings.HasPrefix(files[0].Name(), ".keyport-") {
		t.Fatal("expected only a temporary file after interruption")
	}
}

func TestCompact(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.aof")
	dest := filepath.Join(dir, "live.aof")
	deadline := time.Now().Add(time.Hour)
	history := strings.Repeat(encodeRecord("item", entry{value: "old"}), 1000) +
		encodeRecord("gone", entry{value: "removed"}) + encodeRecord("gone", entry{}) +
		encodeRecord("due", entry{value: "expired", expiresAt: time.Now().Add(-time.Second)}) +
		encodeRecord("item", entry{value: "current", expiresAt: deadline})
	if err := os.WriteFile(source, []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Compact(source, dest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(data, []byte(encodeRecord("item", entry{value: "current", expiresAt: deadline}))) {
		t.Fatal("expected one live record with its original deadline")
	}
	t.Logf("compacted %d bytes to %d", len(history), len(data))
	original, err := os.ReadFile(source)
	if err != nil || string(original) != history {
		t.Fatal("compaction changed the source")
	}
	s := openLog(t, dest)
	if s.ttl("item") <= 0 || s.set("after", "restart") != nil {
		t.Fatal("compacted log is unusable")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	recovered := openLog(t, dest)
	defer recovered.Close()
	if execute(recovered, "GET after") != "restart" {
		t.Fatal("append after compaction was lost")
	}
}

func TestCompactRefusesUnsafeExport(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.aof")
	dest := filepath.Join(dir, "live.aof")
	if Compact(source, dest) == nil || Compact("", dest) == nil {
		t.Fatal("accepted missing source")
	}
	s := openLog(t, source)
	if Compact(source, dest) == nil {
		t.Fatal("compacted a busy log")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if Compact(source, source) == nil || Compact(source, "wrong.txt") == nil {
		t.Fatal("accepted unsafe destination")
	}
	if err := os.WriteFile(source, []byte("torn"), 0600); err != nil {
		t.Fatal(err)
	}
	if Compact(source, dest) == nil {
		t.Fatal("accepted damaged log")
	}
	failure := errors.New("interrupted export")
	err := publishSnapshot(dest, func(f *os.File) error {
		if _, err := f.WriteString("partial"); err != nil {
			t.Fatal(err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "source.aof" {
		t.Fatal("published partial data or left temporary files")
	}
}
