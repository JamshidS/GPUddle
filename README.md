# GPUddle

A small pool of GPUs, from the computers you already own. Say "G-puddle".

Pool the GPUs of several machines on a private network for rendering, video
and AI work. One small Go binary, no runtime dependencies beyond the NVIDIA driver.

**Status: early.** Working today: cluster join, live status, web panel, Blender
renders and generic commands split over all GPUs. Roadmap: [docs/architecture.md](docs/architecture.md).

## Build

    go test ./...
    CGO_ENABLED=0 go build -o bin/gpuddle ./cmd/gpuddle
    CGO_ENABLED=0 GOOS=windows go build -o bin/gpuddle.exe ./cmd/gpuddle

## Use

    gpuddle up              # main machine: prints a join code, opens the panel

    gpuddle join <code>     # every other machine, once
    gpuddle up

    gpuddle status          # any machine: table in the terminal

    gpuddle render scene.blend                  # from any machine; frames come back here
    gpuddle render scene.blend -split 60:40     # this machine 60%, the other 40%
    gpuddle render scene.blend -s 1 -e 250 -video
    gpuddle run -s 1 -e 8 -i folder -- program {start} {end} {out}

Each frame is delivered as soon as it is done and is then final. If a machine
fails, only its missing frames go to the others. Every machine needs the
same Blender version: either `blender` in PATH or a Python with the `bpy`
module. `GPUDDLE_BLENDER` and `GPUDDLE_PYTHON` point to one that is elsewhere.

The panel is at http://127.0.0.1:7338 on each machine running `gpuddle up`.
`gpuddle server`, `agent` and `ui` run the parts separately.

The coordinator's TCP port 7337 must be reachable from the other machines.

## Security

The join code contains the cluster secret; treat it like a password. Traffic
uses TLS 1.3 with a certificate pinned by the code. Anyone
with the code can run programs on every machine of the cluster. Use it only on a network
you trust and do not expose the port to the internet.

## License

[Apache 2.0](LICENSE)
