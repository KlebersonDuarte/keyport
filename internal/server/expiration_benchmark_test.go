package server

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

func BenchmarkDeadlineTCP(b *testing.B) {
	if *keyportBin == "" {
		b.Skip("provide -keyport-bin to measure a separate server process")
	}
	for _, mode := range []string{"permanent", "expiring"} {
		b.Run(mode, func(b *testing.B) {
			benchmarkTCP(b, []int{4, 100}, mode, func(b *testing.B) string {
				return startProcess(b, "adaptive")
			})
		})
	}
}

func BenchmarkDeadlineRead(b *testing.B) {
	for _, mode := range []string{"permanent", "expiring"} {
		b.Run(mode, func(b *testing.B) {
			s := newStore(maxKeys)
			s.set("color", "blue")
			if mode == "expiring" {
				s.expire("color", 3600)
			}
			for b.Loop() {
				if value, ok := s.get("color"); !ok || value != "blue" {
					b.Fatal("live entry disappeared")
				}
			}
		})
	}
}

func BenchmarkReclaimCapacity(b *testing.B) {
	keys := make([]string, maxKeys)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	for _, due := range []int{1, maxKeys} {
		b.Run(fmt.Sprintf("expired=%d", due), func(b *testing.B) {
			b.StopTimer()
			s := newStore(maxKeys)
			for _, key := range keys[due:] {
				s.set(key, "live")
			}
			past := time.Now().Add(-time.Second)
			for range b.N {
				// Stage simultaneous deadlines without waiting for real time to pass.
				for _, key := range keys[:due] {
					s.items[key] = entry{value: "old", expiresAt: past}
				}
				s.nextSweep = past
				b.StartTimer()
				err := s.set("incoming", "new")
				b.StopTimer()
				if err != nil || len(s.items) != maxKeys-due+1 {
					b.Fatal("incorrect capacity after expiration")
				}
				s.del("incoming")
			}
		})
	}
}
