<div align="center">

# GPUddle

### A small pool of GPUs, from the computers you already own

Your gaming PC, your laptop and the old workstation in the corner,<br>
rendering one film together, or running one AI model too big for any of them.

[![CI](https://github.com/JamshidS/GPUddle/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/JamshidS/GPUddle/actions/workflows/ci.yml)
[![Apache 2.0](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)
![Linux and Windows](https://img.shields.io/badge/platform-Linux%20%C2%B7%20Windows-6b7280)
![Go](https://img.shields.io/badge/one%20binary-Go-00ADD8)

**[Quick start](#quick-start)** · **[How it works](#how-it-works)** · **[Status](#status)** · **[Security](#security)** · **[Contributing](CONTRIBUTING.md)**

</div>

Many of us have more than one GPU, just not in the same case. GPUddle (say "G-puddle")
joins those machines over your own network and makes them work on one thing.

```sh
gpuddle render scene.blend     # split the frames of a Blender scene
gpuddle model  big-model.gguf  # split the layers of a language model
```

- **One small binary.** No cloud, no account, no database, no Docker.
- **Linux and Windows together.** Mix machines and NVIDIA cards freely.
- **Your textures come along.** The scene is packed before it is sent, so you need no shared folder.
- **A crash costs little.** Each frame is delivered as soon as it is done. If a machine drops out, only its missing frames move to the others.
- **Models larger than one card.** An 8 GB and a 6 GB card can hold a model that fits on neither.
- **Anything else, too.** `gpuddle run` splits any command that works on a range of numbers.
- **Encrypted from the first connection.** TLS 1.3 with a pinned certificate, set up by one join code.

## Quick start

You need [Go](https://go.dev/dl/) to build it, an NVIDIA driver on every machine, and the same version of Blender (for renders) or [llama.cpp](https://github.com/ggml-org/llama.cpp/releases) (for models) on each of them.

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

### Run a model across machines

```sh
gpuddle model big-model.gguf                  # split by free GPU memory
gpuddle model -split 60:40 big-model.gguf     # this machine 60%, the other one 40%
gpuddle model big-model.gguf -- -c 16384      # options after -- go to llama-server
```

Then chat at http://127.0.0.1:8080, or point any OpenAI-compatible program at `http://127.0.0.1:8080/v1`. Only this machine needs the model file; the others receive their layers and keep them on disk for the next start. While the model runs, its GPUs take no other jobs.

**What to expect:** splitting makes a model *fit*, not run faster. Every token crosses the network once per machine, so use a cable rather than Wi-Fi, and keep a model that fits on one card on that card.

### Run anything else

```sh
gpuddle run -s 1 -e 8 -i folder -- program {start} {end} {out}
```

The folder is sent to each machine, the command runs inside it, and whatever it writes to `{out}` comes back.

<details>
<summary>Blender or llama.cpp is not found?</summary>

GPUddle looks for `blender` in `PATH`, then for a Python with the `bpy` module. Point to one that is elsewhere with `GPUDDLE_BLENDER` or `GPUDDLE_PYTHON`.

Install llama.cpp with CUDA and RPC support, and put its folder in `PATH` or name it in `GPUDDLE_LLAMA`. It needs `llama-server` and `ggml-rpc-server` from the same build.

Known issue: on Windows, the `bpy` module can be reported as missing although it works. The Blender program is not affected.

</details>

## How it works

```
 you ── gpuddle render ──▶ coordinator ◀── agent: RTX 4060 (Windows)
                            queue, files ◀── agent: RTX 4050 (Linux)
```

GPUddle does not merge the cards into one big GPU. For renders it splits the work into parts, hands them to free GPUs and collects the frames. For models it gives each card some of the layers and lets llama.cpp pass the results along, through an encrypted tunnel. Agents connect out to the coordinator, so only the main machine needs an open port (TCP 7337). More in [docs/architecture.md](docs/architecture.md).

## Status

Early, and already useful for real renders.

| | |
|---|---|
| ✅ Works | Joining, live status, web panel, Blender renders, any command over a range |
| 🧪 New | Language models split over several machines |
| 🚧 Next | Remotion videos, scheduling by measured speed |
| 💡 Planned | Choosing the best split for a model automatically, FFmpeg with NVENC |

NVIDIA cards only for now.

## Security

The join code contains the cluster secret; treat it like a password. **Anyone who has it can run programs on every machine in the cluster.** Use GPUddle on a network you trust and do not expose its port to the internet. Found a problem? See [SECURITY.md](SECURITY.md).

## Contributing

Bug reports from other GPU combinations help the most right now. Start with [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[Apache 2.0](LICENSE)
