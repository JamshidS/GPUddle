# Contributing to GPUddle

Bug reports, ideas, docs fixes and code are all welcome. Reports from GPU and system combinations we don't have are especially useful.

- **Report a bug** or **suggest a feature** with the [issue templates](https://github.com/JamshidS/GPUddle/issues/new/choose).
- **Ask a question** in [Discussions](https://github.com/JamshidS/GPUddle/discussions).
- For anything larger than a small fix, open an issue first so we can agree on the approach.
- Security problems go through [SECURITY.md](SECURITY.md), not public issues.

## Development

You need the Go version in `go.mod`. There are no other dependencies, and most tests need neither a GPU nor Blender.

```sh
go test ./...
go vet ./...
gofmt -l .          # should print nothing
go build -o bin/ ./cmd/gpuddle
```

To try a cluster on one machine, give the second instance its own `GPUDDLE_HOME`.

| Path | What lives there |
|---|---|
| `cmd/gpuddle/` | command line |
| `internal/coordinator/` | nodes, job queue, job files |
| `internal/agent/` | one worker per GPU, runs the programs |
| `internal/blender/`, `internal/remotion/` | drivers |
| `internal/job/` | splitting and packing |
| `internal/config/` | identity, join code, certificates |
| `internal/ui/` | local web panel |

## Guidelines

- **No new dependencies** without an issue first. The standard library has been enough so far.
- **Keep Linux and Windows working.** CI tests both.
- **Never weaken** TLS, certificate pinning or the token check.
- **Be honest about measurements.** Speed claims need the machines, the scene and the command.

## Pull requests

1. Branch from `master`, for example `fix/windows-bpy-exit`.
2. Keep one change per pull request and fill in the template.
3. All checks must pass. The maintainer reviews and merges.

By contributing, you agree that your contributions are licensed under the [Apache License 2.0](LICENSE). Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).
