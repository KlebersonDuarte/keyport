# KeyPort

A local, in-memory key-value server for learning how concurrent TCP clients share state.
The Go server and the independent Rust protocol check use their standard libraries.

## Verify with Docker

Run these commands at the repository root with Docker set to Linux containers.
The build checks formatting, runs Go vet, Staticcheck and the race-enabled test
suite, and compiles both binaries. The second command starts isolated servers,
checks the public protocol from Rust and prints a final `PASS` line.

```sh
docker build --progress=plain -t keyport-check .
docker run --rm --network none keyport-check
```

The first build needs network access to fetch toolchains and Staticcheck.
To repeat the Go tests without using cached results, run
`docker run --rm --network none --entrypoint go keyport-check test -race -count=1 -v ./...`.

## Measure TCP performance

After building the image, run three samples at each concurrency level.

```sh
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkTCP$' -benchtime=1s -count=3 ./internal/server
```

The benchmark opens 1, 4 or 16 persistent clients on loopback. Each waits for a
reply before sending its next command. The workload repeats four reads and one
write across all clients on the same key. Connection setup and warm-up writes
are excluded. A timeout, wrong reply or lost connection fails the run.

| Metric | Meaning |
| --- | --- |
| `cmd/s` | Total commands completed per second across clients |
| `us/roundtrip` | Mean client wait in microseconds, including reply validation |
| `ns/op` | Wall time divided by total commands across all clients |

Compare the middle result of three samples on the same host. More clients can
increase throughput while each client waits longer. Both ends share CPU in the
same process. The build runs 500 commands per scenario with the race detector
to check correctness. Use the separate command above for timing comparisons.

## Try two clients

With Go 1.27 installed, run `go run ./cmd/keyport`. The server prints its local
address. Use `-port 0` for an available port if 6380 is busy. Open two terminals
and run `nc 127.0.0.1 6380` in each, using the printed port. Keep both sessions
open and send the following commands in order.

| Client | Send | Expect |
| --- | --- | --- |
| A | `PING` | `PONG` |
| A | `SET color blue` | `OK` |
| B | `GET color` | `blue` |
| B | `DEL color` | `1` |
| A | `GET color` | `NOT_FOUND` |
| A | `DEL color` | `0` |
| B | `GET` | `ERR` |
| B | `PING` | `PONG` |

Press Ctrl+C in the server terminal to stop it. All data is lost on restart.
The Docker check performs this exercise automatically without publishing a port.

## Protocol and limits

- Send one UTF-8 command per line using LF or CRLF. Responses end in LF.
  Separate tokens with spaces or tabs. Command names are case insensitive.
  Keys and values are case sensitive, printable single tokens. The value
  `NOT_FOUND` is reserved to distinguish a missing key.
- Each command is atomic. A read/write mutex protects the shared map.
  Clients can interleave operations. There are no multi-command transactions.
- Invalid commands return `ERR` and leave the connection usable. At 4,096 keys,
  adding another key returns `ERR`. Replacing or deleting a key still works.
- The server closes a connection if a command exceeds 4,096 bytes excluding
  the line ending, or a request and reply take longer than two minutes.
  A partial line at disconnect is discarded. Connections above 128 are closed.
- Use synthetic data on a trusted machine. Any local process can issue commands.
  The server binds to IPv4 loopback only and provides no authentication,
  encryption, persistence or expiration. This is a custom text protocol.

## Development

```sh
go vet ./...
go test -race -count=1 ./...
go build -o keyport ./cmd/keyport
rustc --edition 2024 -D warnings checks/protocol.rs -o /tmp/keyport-verify
timeout 20s /tmp/keyport-verify ./keyport
```

These commands target Linux with Go 1.27, a C compiler for the race detector,
and a Rust compiler supporting edition 2024. The Rust check launches its own
server on an ephemeral port. It depends only on the executable's startup line
and TCP protocol. The Go server runs independently of Rust.

## License

KeyPort is licensed under the [Apache License 2.0](LICENSE).
