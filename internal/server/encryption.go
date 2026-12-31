package server

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"strings"
)

const encryptedHeader = "KEYPORT-AOF-1 "
const saltSize = 32

var errEncrypted = errors.New("invalid encrypted AOF or wrong key")

// Each file uses a fresh salt, including compacted copies. The record
// number is authenticated so lines cannot be swapped between positions.
type recordCipher struct {
	aead  cipher.AEAD
	index uint64
}

func deriveCipher(key, salt []byte) (*recordCipher, error) {
	if len(key) != 32 || len(salt) != saltSize {
		return nil, errEncrypted
	}
	derived, err := hkdf.Key(sha256.New, key, salt, encryptedHeader, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &recordCipher{aead: aead}, nil
}

func writeHeader(w io.Writer, key []byte) (*recordCipher, error) {
	if key == nil {
		return nil, nil
	}
	salt := make([]byte, saltSize)
	rand.Read(salt)
	c, err := deriveCipher(key, salt)
	if err != nil {
		return nil, err
	}
	// Authenticate the header even when the file has no data records.
	tag := c.aead.Seal(nil, nil, nil, []byte(encryptedHeader))
	_, err = io.WriteString(w, encryptedHeader+base64.StdEncoding.EncodeToString(append(salt, tag...))+"\n")
	return c, err
}

func readHeader(r *bufio.Reader, key []byte) (*recordCipher, error) {
	line, err := r.ReadSlice('\n')
	if err != nil || !bytes.HasPrefix(line, []byte(encryptedHeader)) || bytes.ContainsRune(line, '\r') {
		return nil, errEncrypted
	}
	data, err := base64.StdEncoding.Strict().DecodeString(string(line[len(encryptedHeader) : len(line)-1]))
	if err != nil || len(data) < saltSize {
		return nil, errEncrypted
	}
	c, err := deriveCipher(key, data[:saltSize])
	if err != nil || len(data) != saltSize+c.aead.Overhead() {
		return nil, errEncrypted
	}
	if _, err := c.aead.Open(nil, nil, data[saltSize:], []byte(encryptedHeader)); err != nil {
		return nil, errEncrypted
	}
	return c, nil
}

func (c *recordCipher) seal(record string) (string, error) {
	if c == nil {
		return record, nil
	}
	if c.index >= 1<<32-1 {
		return "", errors.New("encrypted AOF record limit reached, compact before continuing")
	}
	aad := binary.BigEndian.AppendUint64(nil, c.index)
	sealed := c.aead.Seal(nil, nil, []byte(strings.TrimSuffix(record, "\n")), aad)
	c.index++
	return base64.StdEncoding.EncodeToString(sealed) + "\n", nil
}

func (c *recordCipher) open(line []byte) (string, error) {
	if c == nil {
		return string(line), nil
	}
	if bytes.ContainsRune(line, '\r') {
		return "", errEncrypted
	}
	sealed, err := base64.StdEncoding.Strict().DecodeString(string(line))
	if err != nil || c.index >= 1<<32-1 {
		return "", errEncrypted
	}
	data, err := c.aead.Open(nil, nil, sealed, binary.BigEndian.AppendUint64(nil, c.index))
	if err != nil {
		return "", errEncrypted
	}
	c.index++
	return string(data), nil
}
