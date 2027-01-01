# Architecture

## Principles

- **The unit is the GPU, not the machine.** One PC with five cards is scheduled the same way as five PCs.
- **Work is split; VRAM is not merged.** No CUDA calls cross the network.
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

## Drivers

| Driver | Split by | State |
|---|---|---|
| Blender | Frame | Working. All machines need the same Blender version |
| Command | A range you choose | Working. Light baking, texture processing, batch jobs |
| Remotion | Frame range | Driver written, not connected to the queue yet. Chunks must have equal length for `h264-ts` and `combineChunks()`; encoding runs on the CPU |
| FFmpeg | Time range | Planned, with NVENC |
| AI | Request or model layer | Planned. A model that fits on one card is not split; otherwise llama.cpp RPC |

Real-time game frames are out of scope: the time budget per frame is too small for a network.

## Roadmap

- [x] Join, GPU discovery, `status`
- [x] Job queue, file transfer, Blender and generic commands
- [ ] Remotion in the queue; scheduling by measured speed; a slow last chunk is also started on an idle faster card
- [ ] AI: model placement and splitting

## Known limits

- Jobs and the node list live in memory. If the coordinator restarts, running jobs are lost; nodes come back with their next heartbeat.
- Video textures and simulation caches cannot be packed into a `.blend` file.
- NVIDIA cards only.
- If the coordinator's IP address changes, the other machines must `join` again.
