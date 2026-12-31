package server

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os/exec"
	"sync"
	"testing"
	"time"
)

var keyportBin = flag.String("keyport-bin", "", "path to a trusted KeyPort executable for process benchmarks")

func BenchmarkTCP(b *testing.B) {
	benchmarkTCP(b, []int{1, 4, 16}, "mixed", func(b *testing.B) string {
		return startServer(b, maxClients, time.Minute)
	})
}

func BenchmarkTCPProcess(b *testing.B) {
	if *keyportBin == "" {
		b.Skip("provide -keyport-bin to measure a separate server process")
	}
	for _, mode := range []string{"inherited", "single", "adaptive"} {
		b.Run(mode, func(b *testing.B) {
			benchmarkTCP(b, []int{1, 4, 16, 64, 100}, "mixed", func(b *testing.B) string {
				return startProcess(b, mode)
			})
		})
	}
}

func startProcess(b *testing.B, mode string) string {
	b.Helper()
	return launchProcess(b, mode, "")
}

func launchProcess(b *testing.B, mode, path string) string {
	b.Helper()
	ctx, cancel := context.WithTimeout(b.Context(), time.Minute)
	cmd := exec.CommandContext(ctx, *keyportBin, "-port=0", fmt.Sprintf("-adaptive=%t", mode == "adaptive"))
	if path != "" {
		cmd.Args = append(cmd.Args, "-aof", path)
	}
	if mode == "single" {
		cmd.Env = append(cmd.Environ(), "GOMAXPROCS=1")
	} else if mode == "adaptive" {
		cmd.Env = append(cmd.Environ(), "GOMAXPROCS=")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		b.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		b.Fatal(err)
	}
	b.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})

	var address string
	if _, err := fmt.Fscan(io.LimitReader(out, 64), &address); err != nil {
		b.Fatalf("reading KeyPort startup address: %v", err)
	}
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !addr.Addr().IsLoopback() || !addr.Addr().Is4() || addr.Port() == 0 {
		b.Fatal("expected a local IPv4 address and port from KeyPort")
	}
	return addr.String()
}

func benchmarkTCP(b *testing.B, counts []int, workload string, launch func(*testing.B) string) {
	mixed := workload == "mixed"
	write := workload == "write"
	for _, count := range counts {
		b.Run(fmt.Sprintf("clients=%d", count), func(b *testing.B) {
			address := launch(b)
			clients := make([]client, count)
			for i := range clients {
				c := connect(b, address)
				if err := c.SetDeadline(time.Now().Add(time.Minute)); err != nil {
					b.Fatal(err)
				}
				if err := roundTrip(c, "SET color blue\n", "OK\n"); err != nil {
					b.Fatal(err)
				}
				clients[i] = c
			}
			if workload == "expiring" {
				if err := roundTrip(clients[0], "EXPIRE color 3600\n", "1\n"); err != nil {
					b.Fatal(err)
				}
			}

			var group sync.WaitGroup
			start := make(chan struct{})
			elapsed := make([]time.Duration, count)
			for i, c := range clients {
				group.Go(func() {
					var duration time.Duration
					<-start
					for n := i; n < b.N; n += count {
						request, reply := "GET color\n", "blue\n"
						if write || (mixed && n%5 == 4) {
							request, reply = "SET color blue\n", "OK\n"
						}
						sent := time.Now()
						if err := roundTrip(c, request, reply); err != nil {
							b.Errorf("client %d: %v", i, err)
							return
						}
						duration += time.Since(sent)
					}
					elapsed[i] = duration
				})
			}

			b.ResetTimer()
			close(start)
			group.Wait()
			b.StopTimer()

			var total time.Duration
			for _, duration := range elapsed {
				total += duration
			}
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "cmd/s")
			b.ReportMetric(float64(total)/float64(b.N)/1e3, "us/roundtrip")
		})
	}
}

func roundTrip(c client, request, want string) error {
	if _, err := io.WriteString(c, request); err != nil {
		return err
	}
	got, err := c.reader.ReadString('\n')
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("unexpected reply %q, want %q", got, want)
	}
	return nil
}
