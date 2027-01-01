<div align="center">

# GPUddle

### A small pool of GPUs, from the computers you already own

Your gaming PC, your laptop and the old workstation in the corner,<br>
working on the same Blender render.

[![CI](https://github.com/JamshidS/GPUddle/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/JamshidS/GPUddle/actions/workflows/ci.yml)
[![Apache 2.0](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)
![Linux and Windows](https://img.shields.io/badge/platform-Linux%20%C2%B7%20Windows-6b7280)
![Go](https://img.shields.io/badge/one%20binary-Go-00ADD8)

**[Quick start](#quick-start)** · **[How it works](#how-it-works)** · **[Status](#status)** · **[Security](#security)** · **[Contributing](CONTRIBUTING.md)**

</div>

Most people who render at home have more than one GPU, just not in the same case.
GPUddle (say "G-puddle") joins those machines over your own network, splits the work
between them and brings the results back to where you started it.

```sh
gpuddle render scene.blend
```

- **One small binary.** No cloud, no account, no database, no Docker.
- **Linux and Windows together.** Mix machines and NVIDIA cards freely.
- **Your textures come along.** The scene is packed before it is sent, so you need no shared folder.
- **A crash costs little.** Each frame is delivered as soon as it is done. If a machine drops out, only its missing frames move to the others.
- **Not only Blender.** `gpuddle run` splits any command that works on a range of numbers.
- **Encrypted from the first connection.** TLS 1.3 with a pinned certificate, set up by one join code.

## Quick start

You need [Go](https://go.dev/dl/) to build it, an NVIDIA driver on every machine, and the same Blender version on every machine that renders.

```sh
git clone https://github.com/JamshidS/GPUddle.git
cd GPUddle
go build -o bin/ ./cmd/gpuddle
```

**1. On the main machine**, start it. It prints a join code:

```sh
gpuddle up
```

**2. On every other machine**, join once and start it:

```sh
gpuddle join <code>
gpuddle up
```

**3. Render**, from any of them:

```sh
gpuddle render scene.blend                  # a free GPU takes the next part
gpuddle render scene.blend -split 60:40     # this machine 60%, the other one 40%
gpuddle render scene.blend -s 1 -e 250 -video
```

The frames appear next to your `.blend` file. Watch the machines with `gpuddle status`, or open the panel at http://127.0.0.1:7338.

### Run anything else

```sh
gpuddle run -s 1 -e 8 -i folder -- program {start} {end} {out}
```

The folder is sent to each machine, the command runs inside it, and whatever it writes to `{out}` comes back.

<details>
<summary>Blender is not found?</summary>

GPUddle looks for `blender` in `PATH`, then for a Python with the `bpy` module. Point to one that is elsewhere with `GPUDDLE_BLENDER` or `GPUDDLE_PYTHON`.

Known issue: on Windows, the `bpy` module can be reported as missing although it works. The Blender program is not affected.

</details>

## How it works

```
 you ── gpuddle render ──▶ coordinator ◀── agent: RTX 4060 (Windows)
                            queue, files ◀── agent: RTX 4050 (Linux)
```

GPUddle does not merge the cards into one big GPU. It splits the work into parts, hands them to free GPUs and collects the frames. Agents connect out to the coordinator, so only the main machine needs an open port (TCP 7337). More in [docs/architecture.md](docs/architecture.md).

## Status

Early, and already useful for real renders.

| | |
|---|---|
| ✅ Works | Joining, live status, web panel, Blender renders, any command over a range |
| 🚧 Next | Remotion videos, scheduling by measured speed |
| 💡 Planned | Language models too large for one card, split over several machines with llama.cpp |

NVIDIA cards only for now.

## Security

The join code contains the cluster secret; treat it like a password. **Anyone who has it can run programs on every machine in the cluster.** Use GPUddle on a network you trust and do not expose its port to the internet. Found a problem? See [SECURITY.md](SECURITY.md).

## Contributing

Bug reports from other GPU combinations help the most right now. Start with [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[Apache 2.0](LICENSE)
