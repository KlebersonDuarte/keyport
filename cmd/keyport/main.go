package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"runtime"
	"strconv"
	"time"

	"keyport/internal/server"
)

func main() {
	port := flag.Int("port", 6380, "local TCP port (0 selects a free port)")
	aof := flag.String("aof", "", "path to a local .aof file (default: memory only)")
	compact := flag.String("compact-to", "", "write live keys to a new .aof file and exit")
	adaptive := flag.Bool("adaptive", true, "adjust Go parallelism to recent client activity unless GOMAXPROCS is set")
	flag.Parse()
	if *port < 0 || *port > 65535 || flag.NArg() != 0 {
		log.Fatal("expected -port between 0 and 65535")
	}

	if *compact != "" {
		if err := server.Compact(*aof, *compact); err != nil {
			log.Fatal("compact AOF: ", err)
		}
		return
	}

	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(run(listener, *adaptive, *aof))
}

func run(listener net.Listener, adaptive bool, path string) error {
	store, err := server.Open(path)
	if err != nil {
		return fmt.Errorf("open AOF: %w", err)
	}
	defer store.Close()
	fmt.Println(listener.Addr())
	if !adaptive || os.Getenv("GOMAXPROCS") != "" {
		return store.Serve(listener, nil)
	}

	var activity server.Activity
	var policy parallelism
	runtime.GOMAXPROCS(1)
	defer runtime.SetDefaultGOMAXPROCS()

	ticker := time.NewTicker(sampleInterval)
	defer ticker.Stop()
	done := make(chan error, 1)
	go func() { done <- store.Serve(listener, &activity) }()
	for {
		select {
		case err := <-done:
			return err
		case <-ticker.C:
			policy.update(activity.Sample())
		}
	}
}
