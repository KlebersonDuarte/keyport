package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestKeyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local.key")
	if err := generateKey(path); err != nil {
		t.Fatal(err)
	}
	key, err := readKey(path)
	if err != nil || len(key) != 32 {
		t.Fatal("cannot load generated key")
	}
	info, err := os.Stat(path)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		t.Fatal("unsafe file permissions")
	}
	if generateKey(path) == nil || generateKey(filepath.Join(dir, "wrong.txt")) == nil {
		t.Fatal("accepted unsafe path")
	}
	if current, err := readKey(path); err != nil || !bytes.Equal(current, key) {
		t.Fatal("overwrote existing key")
	}
	for _, n := range []int{0, 31, 33} {
		if err := os.WriteFile(path, make([]byte, n), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readKey(path); err == nil {
			t.Fatal("accepted invalid key length")
		}
	}
}
