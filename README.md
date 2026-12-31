# KeyPort

A local, in-memory key-value server for learning how concurrent TCP clients share state.
The Go server and the independent Rust protocol check use their standard libraries.

The first milestone covers `PING`, `SET`, `GET` and `DEL`. Data lives only for the
lifetime of the process. Use synthetic data on a trusted machine.
