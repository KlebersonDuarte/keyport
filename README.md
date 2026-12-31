# KeyPort

A local key-value server with shared in-memory state and optional append-only persistence.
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

## Recover data after a restart

The default server keeps all data in memory. To persist changes, start it with
a trusted local path ending in `.aof`. Use a private directory with enough
free space. On Windows, Linux or macOS with Go 1.27, run the following command.

```sh
go run ./cmd/keyport -aof data.aof
```

Connect a TCP client as described below. Send `SET color green`, wait for
`OK`, stop the server and start it again from the same directory with the
same command. Reconnect and send `GET color`. Expect `green`.

For Docker, use a named volume to keep the log across containers. Start the
server in one terminal and leave it running.

```sh
docker run --rm --name keyport-local --network none -v keyport-data:/data --entrypoint /keyport keyport-check -aof /data/data.aof
```

In another terminal, run the first command, then stop and restart the server
with the same volume before running the second command.

```sh
docker exec keyport-local bash -ec 'exec 3<>/dev/tcp/127.0.0.1/6380; echo SET color green >&3; head -n 1 <&3'
docker exec keyport-local bash -ec 'exec 3<>/dev/tcp/127.0.0.1/6380; echo GET color >&3; head -n 1 <&3'
```

### Compact a log

Stop the server and run this command in a private directory. Use a fresh
destination on a local filesystem that supports hard links.

```sh
go run ./cmd/keyport -aof data.aof -compact-to live.aof
go run ./cmd/keyport -aof live.aof
```

The first command replays the source under its exclusive lock, writes one
record per live key with its original deadline, syncs a temporary file and
links it to the new name. It exits without starting a listener. Existing
destinations are refused. An interruption can leave a private temporary
file named `.keyport-*.aof`. Check the recovered values before retiring the
original. It still contains the previous history and occupies disk space.

### Encrypt the AOF

Encryption at rest is optional. Keep a backup of the key separately from the
log. Losing the key makes the data unrecoverable. Use a private directory for
keys and protect it with OS permissions. From the repository root, create a
new key once and start a new log. These examples use PowerShell.

```powershell
go run ./cmd/keyport -generate-key "$HOME/keyport.key"
go run ./cmd/keyport -aof private.aof -key-file "$HOME/keyport.key"
```

Use the second command again to restart. Key generation refuses to replace an
existing file. Key files contain 32 random binary bytes. Do not use a password
or pass key contents on the command line. Keep keys out of source control,
images and logs. Windows files inherit directory permissions.

To migrate an existing **plaintext** log, stop its server and choose a fresh
destination. Use the same key on subsequent starts.

```powershell
go run ./cmd/keyport -aof data.aof -compact-to migrated.aof -compact-key-file "$HOME/keyport.key"
go run ./cmd/keyport -aof migrated.aof -key-file "$HOME/keyport.key"
```

To rotate a key, stop that server and run the following commands. For regular
compaction, omit `-compact-key-file` to retain the source key.

```powershell
go run ./cmd/keyport -generate-key "$HOME/keyport-next.key"
go run ./cmd/keyport -aof migrated.aof -key-file "$HOME/keyport.key" -compact-to rotated.aof -compact-key-file "$HOME/keyport-next.key"
go run ./cmd/keyport -aof rotated.aof -key-file "$HOME/keyport-next.key"
```

The old files are unchanged. A plaintext source stays readable. A key change
does not revoke access to old copies. The encrypted format derives a per-file
key using HKDF-SHA256 with a fresh random salt. AES-256-GCM authenticates
the header and each record, including its position. Each file allows up to
2³² − 1 records plus the header. Compact before reaching that limit.
Sizes and record counts remain visible. Removing an intact suffix or restoring
an earlier valid copy cannot be detected without external state. Local TCP
traffic stays unencrypted and unauthenticated.

### Storage contract

- A single process owns the file. Startup validates and replays records before
  printing the listening address. A second writer, invalid checksum, malformed
  record or incomplete final line stops startup. Preserve a copy of a damaged
  file before attempting recovery. Startup never truncates the file.
- Group commit is automatic with `-aof`. An idle writer starts immediately.
  Requests arriving during a write can share the next append and `File.Sync`.
  Each accepted mutation keeps its own checksummed record in queue order.
  The writer publishes changes and confirms success only after sync succeeds.
  Reads and rejected commands add no records. No timer delays a lone writer.
- During a batch of SET commands, readers can see the last committed state.
  Batches containing DEL or EXPIRE hold the store lock during sync to preserve
  conditional updates and expiration semantics. They can delay readers.
- Records contain `SET`, `DEL` or an internal `SETAT` with the value and an
  absolute Unix deadline in nanoseconds. Downtime counts toward expiration.
  Keep the system clock accurate. A restart never resets the original duration.
- On a write or sync failure, the server returns `ERR`, retains its previous
  in-memory state and refuses further mutations. After a partial write it
  attempts to remove only the bytes written by that failed append. This
  cannot repair an interrupted process or a pre-existing damaged file.
  Check disk space and permissions
  before restarting. A group shares a sync and is not a transaction. Some or
  all unacknowledged records may survive a crash. An incomplete line still
  stops startup. Crash tests cover process failure, not power loss.
- The log grows with writes and retains old values after replacement, deletion
  and expiration. By default they are plaintext. Use synthetic data. Compaction is manual.
  CRC32 detects accidental damage and provides no authentication.
  New Unix files use mode 0600. Windows files inherit directory permissions.

### Crash test under load

Run the following command after building the Docker image. Each of five
cycles uses 128 local clients. After at least 2,048 confirmed SETs, the test
kills the server, compacts the encrypted log, reopens it and checks every
acknowledged value. Acknowledgments received during shutdown are included.
Only pass a trusted executable.

```sh
docker run --rm --network none --entrypoint go keyport-check test -race -v -run '^TestEncryptedCrashLoad$' -count=3 -timeout=6m ./internal/server -args -keyport-bin=/keyport
```

## Adaptive parallelism

The standalone server starts with `GOMAXPROCS=1` for light traffic. Every 50 ms
it counts connection slots that sent at least one complete command line.
Idle connections and partial lines do not count. Repeated commands on one
connection count once per sample, including malformed commands.

- At 32 or more active slots in a sample, KeyPort restores Go's runtime default.
- At 16 or fewer for ten consecutive samples (about 500 ms), it returns to one.
- Between those thresholds it keeps the current setting.

The delay prevents rapid switching after a brief drop in traffic. The first
part of a sudden burst may still run with one slot. The thresholds reflect
local loopback measurements and may behave differently on other hosts.
An explicit `GOMAXPROCS` environment value takes precedence. To use Go's
normal scheduling throughout, run `go run ./cmd/keyport -adaptive=false`
with that variable unset. The adjustment applies only to the server process.

## Measure TCP performance

### Separate server process

Build the image above, then compare the compiled server under three settings.

```sh
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkTCPProcess$' -benchtime=1s -count=5 ./internal/server -args -keyport-bin=/keyport
```

This checks 1, 4, 16, 64 and 100 clients. To focus on four clients, replace
`^BenchmarkTCPProcess$` with `^BenchmarkTCPProcess$/.*/^clients=4$`.
Each sample starts a fresh server on a free loopback port. Only pass a trusted
executable to `-keyport-bin`. The `inherited` case disables adaptation and
preserves the environment. The `single` case fixes the server at one execution
slot. The `adaptive` case clears the server's `GOMAXPROCS` override and enables
automatic switching. The client process keeps the same settings. The suffix
after the last dash is the Go parallelism of the **client process**.

### Persistence overhead

Compare the adaptive server with and without synchronous AOF. The mixed test
uses four GETs per SET with 1, 4, 16 and 100 clients. The write test uses SET
only at the same client counts. The read-only control uses 4 and 100 clients.
Each sample uses a fresh process. Startup, opening
connections and seeding the key are outside the timer.

```sh
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkAOF$' -benchtime=1s -count=3 ./internal/server -args -keyport-bin=/keyport
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkAOFReplay$' -benchmem -benchtime=5x -count=3 ./internal/server
```

Use `^BenchmarkAOF$/^sync$/^write$` to isolate concurrent AOF writes and
`^BenchmarkAOF$/^sync$/^mixed$` to reproduce the earlier workload. At 100
clients the mixed workload assigns all writes to 20 clients. Its average
round trip includes the 80 readers and does not measure write latency alone.

The second command times opening, replaying, reading and closing logs of
1,000, 10,000 and 100,000 updates to one key. File creation is excluded.
These local files can be cached by the OS. Both tests use the container's
temporary directory. Expect different timings on other storage. CI runs
short correctness checks without enforcing a throughput target.

### Shared process

Use the original benchmark with 1, 4 and 16 clients to see how sharing a Go
scheduler affects the result.
The following command compares two parallelism settings for **both** ends.

```sh
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkTCP$' '-cpu=12,2' -benchtime=1s -count=3 ./internal/server
```

### Expiration overhead

Compare read-only TCP traffic on a permanent key and a key with a one-hour
deadline. Both runs use the adaptive server and validate every response.
There are no writes during measurement, so the deadline stays in place.

```sh
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkDeadlineTCP$' -benchtime=1s -count=5 ./internal/server -args -keyport-bin=/keyport
```

Measure the store separately to isolate the time check from network overhead.
The second command times one insertion into a full store with either one or
all 4,096 entries expired. The benchmark stages deadlines before starting
the timer and checks the remaining entry count afterwards.

```sh
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkDeadlineRead$' -benchmem -benchtime=600ms -count=5 ./internal/server
docker run --rm --network none --entrypoint go keyport-check test -run '^$' -bench '^BenchmarkReclaimCapacity$' -benchmem -benchtime=200x -count=5 ./internal/server
```

### Reading the results

TCP benchmarks open persistent connections on loopback. Each client waits for a
reply before sending its next command. The mixed workload in `BenchmarkTCP` and
`BenchmarkTCPProcess` repeats four reads and one write across all clients on the
same key. Connection setup and warm-up writes are excluded. A timeout, wrong
reply or lost connection fails the run.

| Metric | Meaning |
| --- | --- |
| `cmd/s` | Total commands completed per second across clients |
| `us/roundtrip` | Mean client wait in microseconds, including reply validation |
| `ns/op` | Wall time divided by total commands across all clients |

Compare medians across repeated runs with the same topology and host. More
clients can increase throughput while each client waits longer. Separate
processes still share the host CPU. The build checks 500 commands per scenario,
with race detection for the shared process. This short run can finish before
the first sample. Separate tests verify live transitions. Use the commands
above for timing.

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

Press Ctrl+C in the server terminal to stop it. Memory-only data is lost on
restart. The Docker check verifies both modes without publishing a port.

## Expiring keys

Try these commands in two connected terminals. The timer starts when the
server applies `EXPIRE`. Wait at least two seconds after step 3 before step 4.

| Step | Client | Send | Expect |
| --- | --- | --- | --- |
| 1 | A | `SET draft blue` | `OK` |
| 2 | B | `TTL draft` | `-1` |
| 3 | A | `EXPIRE draft 2` | `1` |
| 4 | B | `GET draft` | `NOT_FOUND` |
| 5 | A | `TTL draft` | `-2` |

- `EXPIRE key seconds` sets or renews the deadline of a live key. It returns
  `1` on success and `0` for a missing or expired key. Zero or negative seconds
  delete a live key immediately. Seconds must be a signed 32-bit decimal integer.
  Invalid input returns `ERR` and preserves the current deadline.
- `TTL key` returns remaining seconds rounded up, `-1` for a key without a
  deadline, or `-2` for a missing or expired key. Reading never extends a deadline.
- `SET` replaces the value and clears any previous deadline. Expired keys are
  invisible at the deadline. A background task reclaims expired entries once
  per second when due. At capacity, a new insertion reclaims expired slots
  immediately before deciding whether to reject the write.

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
  encryption or remote access controls. This is a custom text protocol.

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
