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
	"sync"
	"time"
)

type appendLog struct {
	queueMu sync.Mutex
	pending *commitGroup
	writer  sync.Mutex
	file    *os.File
	cipher  *recordCipher
	sync    func() error
	err     error
}

func Open(path string) (*Store, error) {
	return OpenWithKey(path, nil)
}

func OpenWithKey(path string, key []byte) (*Store, error) {
	if key != nil && (len(key) != 32 || path == "") {
		return nil, errors.New("encrypted storage requires a path and a 32-byte key")
	}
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
	c, err := s.load(file, key, info == nil)
	if err != nil {
		file.Close()
		return nil, err
	}
	s.log = &appendLog{file: file, sync: file.Sync, cipher: c}
	return s, nil
}

func (s *Store) load(file *os.File, key []byte, created bool) (*recordCipher, error) {
	if key == nil {
		return nil, s.replay(file)
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if created && info.Size() == 0 {
		c, err := writeHeader(file, key)
		if err != nil {
			return nil, err
		}
		return c, file.Sync()
	}
	reader := bufio.NewReaderSize(file, 2*maxLineBytes)
	c, err := readHeader(reader, key)
	if err != nil {
		return nil, err
	}
	return c, s.replayRecords(reader, c)
}

func (s *Store) Close() error {
	if s.log == nil {
		return nil
	}
	s.log.writer.Lock()
	defer s.log.writer.Unlock()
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

func (l *appendLog) append(records string) error {
	if n, err := l.file.WriteString(records); err != nil {
		l.err = err
		if n > 0 && n < len(records) {
			if rollbackErr := l.discardPartial(n); rollbackErr != nil {
				log.Print("AOF partial write could not be rolled back. Preserve the file for recovery.")
			}
		}
	} else {
		l.err = l.sync()
	}
	if l.err != nil {
		log.Print("AOF write or sync failed. Further writes are disabled until restart.")
	}
	return l.err
}

// The writer still owns the file. Only remove bytes returned by this
// failed append, never a pre-existing tail discovered during replay.
func (l *appendLog) discardPartial(n int) error {
	end, err := l.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	info, err := l.file.Stat()
	if err != nil {
		return err
	}
	if int64(n) > end || info.Size() != end {
		return errors.New("unexpected AOF size during rollback")
	}
	if err := l.file.Truncate(end - int64(n)); err != nil {
		return err
	}
	return l.file.Sync()
}

func (s *Store) replay(r io.Reader) error {
	return s.replayRecords(bufio.NewReaderSize(r, maxLineBytes+64), nil)
}

func (s *Store) replayRecords(reader *bufio.Reader, c *recordCipher) error {
	for line := 1; ; line++ {
		record, err := reader.ReadSlice('\n')
		if err == io.EOF && len(record) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("incomplete or unreadable AOF record %d: %w", line, err)
		}
		plain, err := c.open(record[:len(record)-1])
		if err != nil || !s.restore(plain) {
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
