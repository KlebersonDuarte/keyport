FROM golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS tools
RUN go install honnef.co/go/tools/cmd/staticcheck@v0.8.2

FROM rust:1-slim-bookworm@sha256:caa025454039d15b7ee1b7b546feda744fd691614fb9a9299c92b33459e0d7de AS verifier
COPY checks/protocol.rs /src/protocol.rs
RUN --network=none rustc --edition 2024 -D warnings /src/protocol.rs -o /verify

FROM tools AS check
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN --network=none test -z "$(gofmt -l .)" && go vet ./... && staticcheck ./... && \
    go test -race -count=1 -v -bench '^Benchmark(TCP|DeadlineRead|ReclaimCapacity)$' -benchtime=500x ./... && \
    CGO_ENABLED=0 go build -trimpath -o /keyport ./cmd/keyport && \
    go test -v -count=1 -run '^TestEncryptedCrashLoad$' ./internal/server -args -keyport-bin=/keyport && \
    go test -run '^$' -bench '^Benchmark(TCPProcess|DeadlineTCP|AOF)$' -benchtime=500x ./internal/server -args -keyport-bin=/keyport && \
    go test -run '^$' -bench '^BenchmarkAOFReplay$' -benchtime=1x ./internal/server
COPY --from=verifier /verify /verify
ENTRYPOINT ["timeout", "20s", "/verify", "/keyport"]
