package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/config"
	"github.com/JamshidS/GPUddle/internal/coordinator"
	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/llama"
	"github.com/JamshidS/GPUddle/internal/proto"
)

// The test binary stands in for ggml-rpc-server and echoes what it gets, so
// this test needs no GPU and runs on every system.
func TestMain(m *testing.M) {
	if os.Getenv("GPUDDLE_TEST_ECHO") == "" {
		os.Exit(m.Run())
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(os.Args[2], os.Args[4]))
	if err != nil {
		log.Fatal(err)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() { io.Copy(c, c); c.Close() }()
	}
}

func TestModelTunnel(t *testing.T) {
	t.Setenv("GPUDDLE_TEST_ECHO", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	id, err := config.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := id.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(coordinator.New(id.Token, t.TempDir()).Handler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	cfg, err := id.ClientFor(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cl := client.New(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var workers sync.WaitGroup
	wctx, stop := context.WithCancel(ctx)
	defer workers.Wait()
	defer stop()
	for _, node := range []string{"host", "other"} {
		if err := cl.Heartbeat(ctx, proto.Heartbeat{NodeID: node, Hostname: node}); err != nil {
			t.Fatal(err)
		}
		p := &pool{cl: client.New(cfg), node: node, cache: t.TempDir()}
		p.llama.Store(&llama.Runtime{RPC: self})
		workers.Go(func() { p.work(wctx, gpu.GPU{UUID: node}) })
	}
	j, err := cl.CreateJob(ctx, proto.JobSpec{Name: "m.gguf", Kind: proto.KindModel, Host: "host", Step: 1,
		Nodes:  []string{"host", "other"},
		Chunks: []proto.Chunk{{Units: 1, Node: "host"}, {Start: 1, End: 1, Units: 1, Node: "other"}}})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if j, err = cl.Job(ctx, j.ID); err != nil {
			t.Fatal(err)
		}
		if j.State == proto.Failed {
			t.Fatal(j.Error)
		}
		if j.Chunks[0].UnitsDone+j.Chunks[1].UnitsDone == 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	var streams sync.WaitGroup
	for range 3 {
		streams.Go(func() {
			c, err := cl.DialWorker(ctx, j.ID, 1)
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			want := make([]byte, 3<<20)
			rand.Read(want)
			go c.Write(want)
			got := make([]byte, len(want))
			if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
				t.Errorf("the stream came back changed: %v", err)
			}
		})
	}
	streams.Wait()

	// Deleting the job ends an open stream and frees the GPU.
	c, err := cl.DialWorker(ctx, j.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := cl.DeleteJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("the stream outlived its job")
	}
	if _, err := cl.DialWorker(ctx, j.ID, 1); !client.IsStatus(err, 404) {
		t.Errorf("want 404 after the job ended, got %v", err)
	}
}
