package server

import (
	"bufio"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type appendLog struct {
	file *os.File
	err  error
}

func Open(path string) (*Store, error) {
	s := newStore(maxKeys)
	if path == "" {
		return s, nil
	}
	if filepath.Ext(path) != ".aof" {
		return nil, errors.New("expected a .aof file")
	}
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular AOF file")
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	file, err := openExclusive(path)
	if err != nil {
		return nil, err
	}
	if err := s.replay(file); err != nil {
		file.Close()
		return nil, err
	}
	s.log = &appendLog{file: file}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.log == nil {
		return nil
	}
	return s.log.file.Close()
}

// Each change contains the resulting state, so replay can skip expired versions
// even if a later record extended the original deadline.
func encodeRecord(key string, e entry) string {
	var command string
	switch {
	case e.value == "":
		command = "DEL " + key
	case e.expiresAt.IsZero():
		command = "SET " + key + " " + e.value
	default:
		command = "SETAT " + strconv.FormatInt(e.expiresAt.UnixNano(), 10) + " " + key + " " + e.value
	}
	return fmt.Sprintf("%08x %s\n", crc32.ChecksumIEEE([]byte(command)), command)
}

// The store write lock orders append, sync and publication to readers.
func (l *appendLog) append(key string, e entry) error {
	if l == nil {
		return nil
	}
	if l.err != nil {
		return l.err
	}
	if _, err := l.file.WriteString(encodeRecord(key, e)); err != nil {
		l.err = err
	} else {
		l.err = l.file.Sync()
	}
	if l.err != nil {
		log.Print("AOF write or sync failed. Further writes are disabled until restart.")
	}
	return l.err
}

func (s *Store) replay(r io.Reader) error {
	reader := bufio.NewReaderSize(r, maxLineBytes+64)
	for line := 1; ; line++ {
		record, err := reader.ReadSlice('\n')
		if err == io.EOF && len(record) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("incomplete or unreadable AOF record %d: %w", line, err)
		}
		if !s.restore(string(record[:len(record)-1])) {
			return fmt.Errorf("invalid AOF record %d", line)
		}
	}
}

func (s *Store) restore(record string) bool {
	checksum, command, ok := strings.Cut(record, " ")
	if !ok || len(checksum) != 8 {
		return false
	}
	want, err := strconv.ParseUint(checksum, 16, 32)
	if err != nil || uint32(want) != crc32.ChecksumIEEE([]byte(command)) {
		return false
	}
	args := parseFields(command)
	if len(args) < 2 || strings.Join(args, " ") != command {
		return false
	}
	var key string
	var e entry
	switch {
	case args[0] == "DEL" && len(args) == 2:
		if len(command) > maxLineBytes {
			return false
		}
		delete(s.items, args[1])
		return true
	case args[0] == "SET" && len(args) == 3:
		key, e.value = args[1], args[2]
	case args[0] == "SETAT" && len(args) == 4:
		ns, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || ns <= 0 {
			return false
		}
		key, e.value = args[2], args[3]
		e.expiresAt = time.Unix(0, ns)
	default:
		return false
	}
	if e.value == missing || len(key)+len(e.value)+len("SET  ") > maxLineBytes {
		return false
	}
	if e.expired() {
		delete(s.items, key)
		return true
	}
	return s.putLocked(key, e) == nil
}
