package server

import (
	"fmt"
	"io"
	"sync"
	"testing"
	"time"
)

func BenchmarkTCP(b *testing.B) {
	for _, count := range []int{1, 4, 16} {
		b.Run(fmt.Sprintf("clients=%d", count), func(b *testing.B) {
			address := startServer(b, maxClients, time.Minute)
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

			var group sync.WaitGroup
			start := make(chan struct{})
			elapsed := make([]time.Duration, count)
			for i, c := range clients {
				group.Go(func() {
					var duration time.Duration
					<-start
					for n := i; n < b.N; n += count {
						request, reply := "GET color\n", "blue\n"
						if n%5 == 4 {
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
