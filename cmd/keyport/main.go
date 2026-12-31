package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"strconv"

	"keyport/internal/server"
)

func main() {
	port := flag.Int("port", 6380, "local TCP port (0 selects a free port)")
	flag.Parse()
	if *port < 0 || *port > 65535 || flag.NArg() != 0 {
		log.Fatal("expected -port between 0 and 65535")
	}

	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(listener.Addr())
	if err := server.Serve(listener); err != nil {
		log.Fatal(err)
	}
}
