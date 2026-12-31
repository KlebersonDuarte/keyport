package server

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const missing = "NOT_FOUND"

func execute(s *store, line string) string {
	if !utf8.ValidString(line) {
		return "ERR"
	}
	for _, r := range line {
		if r != '\t' && !unicode.IsPrint(r) {
			return "ERR"
		}
	}

	args := strings.Fields(line)
	if len(args) == 0 {
		return "ERR"
	}
	for _, r := range args[0] {
		if r > unicode.MaxASCII {
			return "ERR"
		}
	}

	switch strings.ToUpper(args[0]) {
	case "PING":
		if len(args) == 1 {
			return "PONG"
		}
	case "SET":
		if len(args) == 3 && args[2] != missing && s.set(args[1], args[2]) {
			return "OK"
		}
	case "GET":
		if len(args) == 2 {
			if value, ok := s.get(args[1]); ok {
				return value
			}
			return missing
		}
	case "DEL":
		if len(args) == 2 {
			if s.del(args[1]) {
				return "1"
			}
			return "0"
		}
	case "EXPIRE":
		if len(args) == 3 {
			seconds, err := strconv.ParseInt(args[2], 10, 32)
			if err != nil {
				return "ERR"
			}
			if s.expire(args[1], int32(seconds)) {
				return "1"
			}
			return "0"
		}
	case "TTL":
		if len(args) == 2 {
			return strconv.FormatInt(s.ttl(args[1]), 10)
		}
	}
	return "ERR"
}
