package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkAOF(b *testing.B) {
	if *keyportBin == "" {
		b.Skip("provide -keyport-bin to measure a separate server process")
	}
	for _, mode := range []string{"memory", "sync"} {
		b.Run(mode, func(b *testing.B) {
			launch := func(b *testing.B) string {
				var path string
				if mode == "sync" {
					path = filepath.Join(b.TempDir(), "data.aof")
				}
				return launchProcess(b, "adaptive", path)
			}
			b.Run("mixed", func(b *testing.B) {
				benchmarkTCP(b, []int{1, 4, 16, 100}, "mixed", launch)
			})
			b.Run("write", func(b *testing.B) {
				benchmarkTCP(b, []int{1, 4, 16, 100}, "write", launch)
			})
			b.Run("read", func(b *testing.B) {
				benchmarkTCP(b, []int{4, 100}, "permanent", launch)
			})
		})
	}
}

func BenchmarkAOFReplay(b *testing.B) {
	for _, count := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprintf("records=%d", count), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "data.aof")
			// Vary log length while keeping the live key count constant.
			data := strings.Repeat(encodeRecord("color", entry{value: "blue"}), count)
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				s, err := Open(path)
				if err != nil {
					b.Fatal(err)
				}
				value, ok := s.get("color")
				if err := s.Close(); err != nil {
					b.Fatal(err)
				}
				if !ok || value != "blue" {
					b.Fatal("incorrect value after replay")
				}
			}
		})
	}
}
