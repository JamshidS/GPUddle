// Package agent reports this machine's GPUs to the coordinator and runs the
// work it hands out.
package agent

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/JamshidS/GPUddle/internal/blender"
	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/config"
	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/proto"
)

// Programs the planned drivers rely on.
var knownTools = []string{"ffmpeg", "blender", "node"}

func Tools() []string {
	var found []string
	for _, t := range knownTools {
		if _, err := exec.LookPath(t); err == nil {
			found = append(found, t)
		}
	}
	return found
}

// watchBlender searches in the background, because importing bpy can take
// longer than a heartbeat. It stops at the first Blender it finds.
func (p *pool) watchBlender(ctx context.Context) {
	for {
		if r, err := blender.Find(ctx); err == nil {
			p.blender.Store(r)
			kind := "program"
			if r.Module {
				kind = "bpy module"
			}
			log.Printf("Blender %s (%s: %s)", r.Version, kind, strings.Join(r.Cmd, " "))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// Run sends heartbeats until ctx is cancelled, riding out coordinator outages.
func Run(ctx context.Context, cl *client.Client, nodeID string) error {
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	cache, err := config.CacheDir()
	if err != nil {
		return err
	}
	p := &pool{cl: cl, node: nodeID, cache: filepath.Join(cache, "agent")}
	p.clean()
	var workers sync.WaitGroup
	defer workers.Wait() // lets running programs be stopped first
	working := map[string]bool{}
	go p.watchBlender(ctx)
	go p.watchLlama(ctx)
	tick := time.NewTicker(proto.HeartbeatInterval)
	defer tick.Stop()
	var rtt float64
	connected, failed := false, false
	for {
		hb := proto.Heartbeat{NodeID: nodeID, Hostname: host, OS: runtime.GOOS, Tools: Tools(), RTTMs: rtt}
		if b := p.blender.Load(); b != nil {
			hb.Blender = b.Version
			if b.Module {
				hb.Tools = append(hb.Tools, "bpy")
			}
		}
		if l := p.llama.Load(); l != nil {
			hb.Llama = l.Version
			hb.Tools = append(hb.Tools, "llama.cpp")
		}
		qctx, cancel := context.WithTimeout(ctx, proto.HeartbeatInterval)
		gpus, err := gpu.Discover(qctx)
		cancel()
		if err != nil {
			hb.Error = err.Error()
		}
		hb.GPUs = gpus

		start := time.Now()
		err = cl.Heartbeat(ctx, hb)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			if !failed {
				log.Printf("coordinator unreachable, retrying: %v", err)
			}
			connected, failed, rtt = false, true, 0
		case !connected:
			// The first request includes the TLS handshake; not a fair RTT.
			log.Printf("connected, sharing %d GPU", len(gpus))
			connected, failed = true, false
		default:
			rtt = float64(time.Since(start).Microseconds()) / 1000
		}
		for _, g := range gpus {
			if !working[g.UUID] {
				working[g.UUID] = true
				workers.Go(func() { p.work(ctx, g) })
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
