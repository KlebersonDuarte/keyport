package main

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func generateKey(path string) error {
	if filepath.Ext(path) != ".key" {
		return errors.New("expected a new .key file")
	}
	key := make([]byte, 32)
	rand.Read(key)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(key); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

func readKey(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if filepath.Ext(path) != ".key" || !info.Mode().IsRegular() || info.Size() != 32 {
		return nil, errors.New("expected a regular 32-byte .key file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	key, err := io.ReadAll(io.LimitReader(file, 33))
	if err != nil || len(key) != 32 {
		return nil, errors.New("cannot read a 32-byte key")
	}
	return key, nil
}
