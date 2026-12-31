package server

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
)

// Compact takes exclusive ownership of the source for the entire export.
// It never replaces the original or an existing destination.
func Compact(source, destination string) error {
	return CompactWithKeys(source, destination, nil, nil)
}

func CompactWithKeys(source, destination string, key, nextKey []byte) error {
	if nextKey == nil {
		nextKey = key
	}
	if source == "" || filepath.Ext(destination) != ".aof" {
		return errors.New("expected a source and a new .aof destination")
	}
	if _, err := os.Lstat(source); err != nil {
		return err
	}
	s, err := OpenWithKey(source, key)
	if err != nil {
		return err
	}
	defer s.Close()
	return publishSnapshot(destination, func(file *os.File) error {
		buf := bufio.NewWriter(file)
		c, err := writeHeader(buf, nextKey)
		if err != nil {
			return err
		}
		for key, e := range s.items {
			if e.expired() {
				continue
			}
			record, err := c.seal(encodeRecord(key, e))
			if err != nil {
				return err
			}
			if _, err := buf.WriteString(record); err != nil {
				return err
			}
		}
		return buf.Flush()
	})
}

// Link the finished file without an overwrite race. An interrupted export
// can leave a private temporary file, never a partial destination.
func publishSnapshot(destination string, write func(*os.File) error) error {
	file, err := os.CreateTemp(filepath.Dir(destination), ".keyport-*.aof")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Link(file.Name(), destination)
}
