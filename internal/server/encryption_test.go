package server

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptedAOF(t *testing.T) {
	dir := t.TempDir()
	key, other := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(other)
	path := filepath.Join(dir, "sealed.aof")
	if _, err := OpenWithKey(path, key[:31]); err == nil {
		t.Fatal("accepted short key")
	}
	s, err := OpenWithKey(path, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"SET private-key private-value", "EXPIRE private-key 3600", "SET old value", "DEL old"} {
		if reply := execute(s, cmd); reply != "OK" && reply != "1" {
			t.Fatal("mutation failed")
		}
	}
	large := strings.Repeat("x", maxLineBytes-len("SET big "))
	if s.set("big", large) != nil || s.expire("big", 3600) != nil {
		t.Fatal("maximum value failed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("private-")) || bytes.Contains(data, key) {
		t.Fatal("invalid encrypted content")
	}
	for _, bad := range [][]byte{other, nil} {
		if _, err := OpenWithKey(path, bad); err == nil {
			t.Fatal("accepted missing or wrong key")
		}
	}
	lines := bytes.Split(data, []byte("\n"))
	lines[1], lines[2] = lines[2], lines[1]
	changed := bytes.Clone(data)
	changed[len(changed)-10] ^= 1
	badHeader := bytes.Clone(data)
	badHeader[len(encryptedHeader)+1] ^= 1
	for _, invalid := range [][]byte{changed, badHeader, bytes.Join(lines, []byte("\n")), data[:len(data)-1], {}} {
		bad := filepath.Join(dir, "bad.aof")
		if err := os.WriteFile(bad, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenWithKey(bad, key); err == nil {
			t.Fatal("accepted damaged file")
		}
		if got, err := os.ReadFile(bad); err != nil || !bytes.Equal(got, invalid) {
			t.Fatal("modified damaged file")
		}
	}
	rotated := filepath.Join(dir, "rotated.aof")
	if err := CompactWithKeys(path, rotated, key, other); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWithKey(rotated, key); err == nil {
		t.Fatal("old key still works")
	}
	s, err = OpenWithKey(rotated, other)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if execute(s, "GET private-key") != "private-value" || s.ttl("private-key") <= 0 ||
		s.ttl("old") != -2 || execute(s, "GET big") != large || s.ttl("big") <= 0 {
		t.Fatal("lost data or deadlines during rotation")
	}
}

func TestEncryptDuringCompaction(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.aof")
	dest := filepath.Join(dir, "encrypted.aof")
	s := openLog(t, plain)
	if s.set("color", "blue") != nil || s.Close() != nil {
		t.Fatal("cannot create fixture")
	}
	key := make([]byte, 32)
	rand.Read(key)
	if _, err := OpenWithKey(plain, key); err == nil {
		t.Fatal("accepted mixed formats")
	}
	if err := CompactWithKeys(plain, dest, nil, key); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(dir, "next.aof")
	if err := CompactWithKeys(dest, next, key, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(next); err == nil {
		t.Fatal("compaction silently disabled encryption")
	}
	recovered, err := OpenWithKey(next, key)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	if execute(recovered, "GET color") != "blue" {
		t.Fatal("migration lost live key")
	}
}
