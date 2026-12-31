package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise a compiled server on loopback. Opt in with -keyport-bin.
func TestEncryptedCrashLoad(t *testing.T) {
	if *keyportBin == "" {
		t.Skip("provide -keyport-bin to run the crash test")
	}
	dir := t.TempDir()
	key := make([]byte, 32)
	rand.Read(key)
	keyPath := filepath.Join(dir, "test.key")
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "data.aof")
	for cycle := range 5 {
		t.Run(fmt.Sprintf("cycle=%d", cycle), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, *keyportBin, "-port=0", "-aof", path, "-key-file", keyPath)
			var diagnostics bytes.Buffer
			cmd.Stderr = &diagnostics
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cancel()
					_ = cmd.Wait()
				}
			}()
			var address string
			if _, err := fmt.Fscan(io.LimitReader(out, 64), &address); err != nil {
				t.Fatal(err)
			}
			addr, err := netip.ParseAddrPort(address)
			if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
				t.Fatal("invalid server address")
			}
			var clients [maxClients]client
			for i := range clients {
				c := connect(t, address)
				if err := c.SetDeadline(time.Now().Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
				if err := roundTrip(c, "PING\n", "PONG\n"); err != nil {
					t.Fatal(err)
				}
				clients[i] = c
			}
			var confirmed [maxClients]int
			var total atomic.Int32
			var stopping atomic.Bool
			var workers sync.WaitGroup
			start := make(chan struct{})
			value := fmt.Sprintf("cycle-%d", cycle)
			for i, c := range clients {
				workers.Go(func() {
					<-start
					for j := range 32 {
						command := fmt.Sprintf("SET k%d-%d %s\n", i, j, value)
						if err := roundTrip(c, command, "OK\n"); err != nil {
							if !stopping.Load() {
								t.Errorf("unexpected write failure: %v", err)
							}
							return
						}
						confirmed[i]++
						if total.Add(1) == 2048 {
							stopping.Store(true)
							if err := cmd.Process.Kill(); err != nil {
								t.Error(err)
							}
						}
					}
				})
			}
			close(start)
			workers.Wait()
			if !stopping.Load() {
				t.Fatal("load did not reach the crash threshold")
			}
			if err := cmd.Wait(); err == nil || ctx.Err() != nil {
				t.Fatal("expected a forced exit under load")
			}
			if diagnostics.Len() != 0 {
				t.Fatal("server reported diagnostics during load")
			}
			next := filepath.Join(dir, fmt.Sprintf("cycle-%d.aof", cycle))
			if err := CompactWithKeys(path, next, key, key); err != nil {
				t.Fatal(err)
			}
			s, err := OpenWithKey(next, key)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for i, count := range confirmed {
				for j := range count {
					if v, ok := s.get(fmt.Sprintf("k%d-%d", i, j)); !ok || v != value {
						t.Fatalf("lost acknowledged write at client %d, operation %d", i, j)
					}
				}
			}
			t.Logf("verified %d confirmed writes after forced exit and compaction", total.Load())
			path = next
		})
	}
}
