package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JamshidS/GPUddle/internal/blender"
	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/llama"
	"github.com/JamshidS/GPUddle/internal/proto"
	"github.com/JamshidS/GPUddle/internal/tunnel"
)

// watchLlama looks for llama.cpp until it finds one.
func (p *pool) watchLlama(ctx context.Context) {
	for {
		if r, err := llama.Find(ctx); err == nil {
			p.llama.Store(r)
			log.Printf("llama.cpp %s (%s)", r.Version, r.RPC)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// lend gives the GPU to a model that runs on another machine, until the claim
// ends. On the machine that runs the model it only keeps other jobs away.
func (p *pool) lend(ctx context.Context, g gpu.GPU, c proto.Claim, units *atomic.Int64) error {
	ready := func() error {
		if err := retry(ctx, func() error { return p.cl.Ping(ctx, c.ID, proto.Ping{UnitsDone: 1}) }); err != nil {
			return err
		}
		units.Store(1)
		return nil
	}
	if c.Host == p.node {
		if err := ready(); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}
	rt := p.llama.Load()
	if rt == nil {
		return errors.New("this machine has no llama.cpp")
	}
	addr, err := freeAddr()
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(addr)
	cache := filepath.Join(p.cache, "models")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// -c keeps the weights on disk, so the next start does not send them again.
	cmd := exec.CommandContext(ctx, rt.RPC, "-H", "127.0.0.1", "-p", port, "-c")
	killTree(cmd)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "CUDA_DEVICE_ORDER=PCI_BUS_ID", "CUDA_VISIBLE_DEVICES="+g.UUID, "LLAMA_CACHE="+cache)
	out := &tail{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		stop()
		exited <- fmt.Errorf("%s ended: %v\n%s", filepath.Base(rt.RPC), err, out)
	}()
	if err := waitFor(ctx, addr); err != nil {
		stop()
		return errors.Join(err, <-exited)
	}
	if err := ready(); err != nil {
		stop()
		<-exited
		return err
	}
	var open sync.WaitGroup
	for ctx.Err() == nil {
		conn, err := p.cl.AcceptTunnel(ctx, c.ID)
		if err != nil {
			select { // keepAlive decides when to give up
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		if conn == nil {
			continue
		}
		open.Go(func() {
			local, err := net.Dial("tcp", addr)
			if err != nil {
				conn.Close()
				return
			}
			defer context.AfterFunc(ctx, func() { conn.Close(); local.Close() })()
			tunnel.Pipe(conn, local)
		})
	}
	open.Wait()
	return <-exited
}

func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

// waitFor returns once something listens on addr.
func waitFor(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			return c.Close()
		}
		select {
		case <-ctx.Done():
			return errors.New("the GPU server did not start")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// tail keeps the end of a program's output for error reports.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.b = append(t.b, p...); len(t.b) > 16<<10 {
		t.b = append([]byte(nil), t.b[len(t.b)-4<<10:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return blender.Tail(string(t.b), 600)
}
