package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/job"
	"github.com/JamshidS/GPUddle/internal/llama"
	"github.com/JamshidS/GPUddle/internal/proto"
	"github.com/JamshidS/GPUddle/internal/tunnel"
)

// runModel starts llama-server here and lends it the GPUs of the other
// machines, so a model may be larger than any single card.
func runModel(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("model", flag.ExitOnError)
	port := fl.Int("port", 8080, "local port of the chat page and the OpenAI-compatible API")
	split := fl.String("split", "auto", "auto (by free memory), 60:40 (this machine first) or name=60,name=40")
	fl.Usage = func() {
		fmt.Fprintln(fl.Output(), "usage: gpuddle model [options] <file.gguf> [-- llama-server options]")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	if fl.NArg() < 1 {
		fl.Usage()
		return errors.New("name a .gguf file")
	}
	file, extra := fl.Arg(0), fl.Args()[1:]
	if len(extra) > 0 && extra[0] == "--" {
		extra = extra[1:]
	} else if len(extra) > 0 {
		return fmt.Errorf("put options before the file, and llama-server options after --: %q", extra[0])
	}
	if _, err := os.Stat(file); err != nil {
		return err
	}
	rt, err := llama.Find(ctx)
	if err != nil {
		return err
	}
	cl, self, err := connect()
	if err != nil {
		return err
	}
	nodes, err := readyNodes(ctx, cl, func(n proto.Node) bool { return n.Llama != "" || n.NodeID == self })
	if err != nil {
		return err
	}
	shares, fixed, err := job.ParseSplit(*split, self, nodes)
	if err != nil {
		return err
	}
	for _, s := range shares {
		if v := s.Node.Llama; s.Node.NodeID != self && v != rt.Version {
			fmt.Printf("warning: llama.cpp differs: %s here, %s on %s; use the same release on all machines\n", rt.Version, v, s.Node.Hostname)
		}
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	spec, weights := modelJob(filepath.Base(file), host, self, shares)
	j, err := cl.CreateJob(ctx, spec)
	if err != nil {
		return err
	}
	defer cancelJob(cl, j.ID)
	if err := waitGPUs(ctx, cl, j.ID); err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go watchModel(ctx, stop, cl, j.ID)

	var rpc []string
	var remote, local []float64
	for i, c := range spec.Chunks {
		if c.Node == self {
			local = append(local, weights[i])
			continue
		}
		addr, err := forward(ctx, func() (io.ReadWriteCloser, error) { return cl.DialWorker(ctx, j.ID, i) })
		if err != nil {
			return err
		}
		rpc, remote = append(rpc, addr), append(remote, weights[i])
	}
	argv := []string{"-m", file, "--host", "127.0.0.1", "--port", strconv.Itoa(*port)}
	if len(rpc) > 0 {
		argv = append(argv, "--rpc", strings.Join(rpc, ","))
	}
	if fixed {
		devices, err := rt.Devices(ctx, rpc)
		if err != nil {
			return modelError(ctx, err)
		}
		names, parts, err := tensorSplit(devices, remote, local)
		if err != nil {
			return err
		}
		argv = append(argv, "--device", names, "--tensor-split", parts)
	}
	fmt.Printf("Starting %s on %d GPUs. When it is loaded, open http://127.0.0.1:%d  (Ctrl+C to stop)\n\n", spec.Name, len(spec.Chunks), *port)
	cmd := exec.CommandContext(ctx, rt.Server, append(argv, extra...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.WaitDelay = 10 * time.Second
	// The same order as nvidia-smi, which the agents report.
	cmd.Env = append(os.Environ(), "CUDA_DEVICE_ORDER=PCI_BUS_ID")
	return modelError(ctx, cmd.Run())
}

// modelError prefers the reason the model was stopped over its exit code.
func modelError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, context.Canceled) {
		return nil // Ctrl+C
	} else if cause != nil {
		return cause
	}
	return err
}

// modelJob asks for every GPU of the shares. weights has one entry per chunk.
func modelJob(name, sender, self string, shares []job.Share) (proto.JobSpec, []float64) {
	spec := proto.JobSpec{Name: name, Kind: proto.KindModel, Sender: sender, Host: self, Step: 1}
	var weights []float64
	for _, s := range shares {
		spec.Nodes = append(spec.Nodes, s.Node.NodeID)
		for range s.Node.GPUs {
			n := len(spec.Chunks)
			spec.Chunks = append(spec.Chunks, proto.Chunk{Start: n, End: n, Units: 1, Node: s.Node.NodeID})
			weights = append(weights, float64(s.Weight)/float64(len(s.Node.GPUs)))
		}
	}
	return spec, weights
}

// tensorSplit names the devices and their parts of the model. Other machines'
// GPUs come first: the last layers then run here, next to the sampling.
func tensorSplit(devices []string, remote, local []float64) (names, parts string, err error) {
	var far, near []string
	for _, d := range devices {
		if strings.HasPrefix(d, "RPC") {
			far = append(far, d)
		} else if strings.HasPrefix(d, "CUDA") {
			near = append(near, d)
		}
	}
	if len(local) == 0 {
		near = nil // a share of 0 leaves this machine's GPUs out
	}
	if len(far) != len(remote) || len(near) != len(local) {
		return "", "", fmt.Errorf("llama-server sees %d GPUs here and %d elsewhere (%s), but the cluster has %d and %d; use -split auto",
			len(near), len(far), strings.Join(devices, ", "), len(local), len(remote))
	}
	var p []string
	for _, w := range slices.Concat(remote, local) {
		p = append(p, strconv.FormatFloat(math.Round(w*1000)/1000, 'f', -1, 64))
	}
	return strings.Join(slices.Concat(far, near), ","), strings.Join(p, ","), nil
}

// waitGPUs returns once every GPU is free and shared.
func waitGPUs(ctx context.Context, cl *client.Client, id string) error {
	last := ""
	for {
		j, err := cl.Job(ctx, id)
		if ctx.Err() != nil {
			return errors.New("stopped")
		}
		if err != nil {
			return err
		}
		if j.State == proto.Failed {
			return errors.New(j.Error)
		}
		ready := 0
		for _, c := range j.Chunks {
			ready += c.UnitsDone
		}
		if ready == len(j.Chunks) {
			return nil
		}
		if line := fmt.Sprintf("%d of %d GPUs are ready; waiting for the others to finish their work", ready, len(j.Chunks)); line != last {
			fmt.Println(line)
			last = line
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// watchModel keeps the GPUs reserved and stops the model when one is lost.
func watchModel(ctx context.Context, stop context.CancelCauseFunc, cl *client.Client, id string) {
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(proto.PingInterval):
		}
		j, err := cl.Job(ctx, id)
		var se *client.StatusError
		switch {
		case err == nil && j.State == proto.Failed:
			stop(errors.New("the model stopped: " + j.Error))
		case err == nil:
			last = time.Now()
		case errors.As(err, &se):
			stop(errors.New("the model stopped: its job was cancelled"))
		case time.Since(last) > proto.LeaseTimeout:
			stop(fmt.Errorf("the model stopped: lost the coordinator: %w", err))
		}
	}
}

// forward listens on a local port and sends each connection through dial.
func forward(ctx context.Context, dial func() (io.ReadWriteCloser, error)) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	go func() {
		for {
			near, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				far, err := dial()
				if err != nil {
					fmt.Fprintln(os.Stderr, "tunnel:", err)
					near.Close()
					return
				}
				defer context.AfterFunc(ctx, func() { near.Close(); far.Close() })()
				tunnel.Pipe(near, far)
			}()
		}
	}()
	return ln.Addr().String(), nil
}
