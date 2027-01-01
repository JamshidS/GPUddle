# Architecture

## Principles

- **The unit is the GPU, not the machine.** One PC with five cards is scheduled the same way as five PCs.
- **Work is split; VRAM is not merged.** A render is split by frame, a model by layer.
- **Go only orchestrates.** Blender, Remotion, FFmpeg and llama.cpp do the GPU work.
- **Agents connect to the coordinator.** Other machines need no open port.
- **GPU data comes from `nvidia-smi`.** That avoids cgo; go-nvml supports only Linux.
- **Security from the start.** Agents run commands, so TLS, certificate pinning and a token are mandatory.

## How a job runs

- The sender packs the `.blend` file with its textures, splits the frames and uploads both to the coordinator. Each GPU has one worker.
- `auto`: a free GPU takes the next chunk. With a ratio such as `60:40`, chunks are reserved for machines.
- **A frame is identified by job ID and frame number.** It is delivered as soon as it is done, is then final, and is never rendered again.
- If a machine crashes or runs out of memory, only its undelivered frames move to another GPU. A machine that fails twice in a row rests for 5 minutes.
- A worker that is silent for 30 seconds loses its chunk, and its late results are rejected.

## How a model is split

- `gpuddle model` runs `llama-server` on the sender, which uses its own GPUs directly.
- The model is a job with one chunk per GPU. An agent that takes a chunk starts `ggml-rpc-server` on `127.0.0.1` and holds the GPU until the job ends, so renders and models never share a card.
- **llama.cpp's RPC has no encryption or password.** Its port is therefore never opened to the network. Each connection runs sender → coordinator → agent inside GPUddle's TLS connections, and agents still need no open port.
- If a GPU is lost, the model stops with the reason; a model cannot go on without some of its layers. If the sender disappears, its GPUs are free again after 30 seconds.
- With three or more machines, traffic between two of them passes through the coordinator. Run the model on the coordinator's machine to avoid the extra hop.

## Drivers

| Driver | Split by | State |
|---|---|---|
| Blender | Frame | Working. All machines need the same Blender version |
| Command | A range you choose | Working. Light baking, texture processing, batch jobs |
| Remotion | Frame range | Driver written, not connected to the queue yet. Chunks must have equal length for `h264-ts` and `combineChunks()`; encoding runs on the CPU |
| Model | Layer | New. llama.cpp RPC through an encrypted tunnel |
| FFmpeg | Time range | Planned, with NVENC |

Real-time game frames are out of scope: the time budget per frame is too small for a network.

## Roadmap

- [x] Join, GPU discovery, `status`
- [x] Job queue, file transfer, Blender and generic commands
- [ ] Remotion in the queue; scheduling by measured speed; a slow last chunk is also started on an idle faster card
- [x] Language models split over machines
- [ ] Model placement: pick the fewest cards that fit; several copies for many requests

## Known limits

- Jobs and the node list live in memory. If the coordinator restarts, running jobs are lost; nodes come back with their next heartbeat.
- Video textures and simulation caches cannot be packed into a `.blend` file.
- NVIDIA cards only.
- If the coordinator's IP address changes, the other machines must `join` again.
