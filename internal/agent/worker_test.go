//go:build !windows

package agent

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JamshidS/GPUddle/internal/blender"
	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/config"
	"github.com/JamshidS/GPUddle/internal/coordinator"
	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/job"
	"github.com/JamshidS/GPUddle/internal/proto"
)

// fakeBlender prints what Blender prints. The GPU "weak" misbehaves as $FAULT
// says; every finished frame is logged, so repeats are visible.
const fakeBlender = `#!/bin/bash
if [ "$1" = --version ]; then echo "Blender 4.5.18 LTS"; exit; fi
if [ "$1" = -c ]; then echo "GPUDDLE_BPY 4.5.18 LTS"; exit; fi
case $1 in *render.py) bpy=1; o=$3; s=$4; e=$5; shift $#;; esac
while [ $# -gt 0 ]; do case $1 in -o) o=$2;; -s) s=$2;; -e) e=$2;; --) break;; esac; shift; done
n=0
for ((f=s; f<=e; f++)); do
  p=$(printf '%s%04d.png' "${o%####}" $f)
  if [ $CUDA_VISIBLE_DEVICES = weak ]; then
    case $FAULT in
    oom) echo "cycles | ERROR System is out of GPU memory"; exit 1;;
    oom-late) [ $n = 2 ] && { echo "cycles | ERROR Out of memory in CUDA queue enqueue"; exit 1; };;
    oom-broken) [ $n = 1 ] && { echo "cycles | ERROR System is out of GPU memory"; echo broken > $p
      echo "render | Saved: '$p'"; echo "render | Time: 00:01 (Saving: 00:00)"; [ $bpy ] && echo "GPUDDLE_FRAME $f"; sleep 30; exit 0; };;
    killed) [ $n = 1 ] && kill -9 $$;;
    silent) exit 0;;
    oom-hang) echo "System is out of GPU memory"; sleep 30;;
    esac
  fi
  sleep 0.02
  echo good > $p
  echo $f >> $FRAMELOG
  echo "render | Saved: '$p'"
  echo "render | Time: 00:01.00 (Saving: 00:00.10)"
  [ $bpy ] && echo "GPUDDLE_FRAME $f"
  n=$((n+1))
done
`

func TestOneMachineFailingDoesNotStopTheOther(t *testing.T) {
	pollInterval = 20 * time.Millisecond
	for _, program := range []string{"blender", "python"} {
		testFaults(t, program)
	}
}

func testFaults(t *testing.T, program string) {
	for _, fault := range []string{"none", "oom", "oom-late", "oom-broken", "killed", "silent", "oom-hang"} {
		t.Run(program+"/"+fault, func(t *testing.T) {
			dir := t.TempDir()
			framelog := filepath.Join(dir, "frames.log")
			if err := os.WriteFile(filepath.Join(dir, program), []byte(fakeBlender), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			t.Setenv("FAULT", fault)
			t.Setenv("FRAMELOG", framelog)

			find := map[string]string{"blender": "GPUDDLE_BLENDER", "python": "GPUDDLE_PYTHON"}
			t.Setenv(find[program], filepath.Join(dir, program))
			rt, err := blender.Find(context.Background())
			if err != nil || rt.Version != "4.5.18" || rt.Module != (program == "python") {
				t.Fatalf("%+v %v", rt, err)
			}

			id, err := config.NewServer()
			if err != nil {
				t.Fatal(err)
			}
			cert, _ := id.Certificate()
			srv := httptest.NewUnstartedServer(coordinator.New(id.Token, filepath.Join(dir, "jobs")).Handler())
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			srv.StartTLS()
			defer srv.Close()
			cfg, _ := id.ClientFor(srv.Listener.Addr().String())
			cl := client.New(cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			spec := proto.JobSpec{Name: "t", Kind: proto.KindBlender, File: "scene.blend", Step: 1, Nodes: []string{"weak", "strong"}}
			for i, n := range spec.Nodes {
				if err := cl.Heartbeat(ctx, proto.Heartbeat{NodeID: n, Hostname: n}); err != nil {
					t.Fatal(err)
				}
				// 50:50, in chunks of 5 frames.
				for s := i*20 + 1; s < i*20+20; s += 5 {
					spec.Chunks = append(spec.Chunks, proto.Chunk{Start: s, End: s + 4, Units: 5, Node: n})
				}
			}
			scene, archive := filepath.Join(dir, "scene.blend"), filepath.Join(dir, "in.zip")
			os.WriteFile(scene, []byte("x"), 0o600)
			if err := job.Zip(scene, archive); err != nil {
				t.Fatal(err)
			}
			j, err := cl.CreateJob(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := cl.UploadInput(ctx, j.ID, archive); err != nil {
				t.Fatal(err)
			}
			wctx, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			for _, n := range spec.Nodes {
				p := &pool{cl: cl, node: n, cache: filepath.Join(dir, n)}
				p.blender.Store(rt)
				go func() { p.work(wctx, gpu.GPU{UUID: n, Name: "RTX"}); done <- struct{}{} }()
			}
			for j.State != proto.Done && j.State != proto.Failed && ctx.Err() == nil {
				time.Sleep(20 * time.Millisecond)
				if j, err = cl.Job(ctx, j.ID); err != nil {
					t.Fatal(err)
				}
			}
			stop()
			<-done
			<-done
			if j.State != proto.Done || len(j.Outputs) != 40 {
				t.Fatalf("%s with %d files: %s %v", j.State, len(j.Outputs), j.Error, j.Warnings)
			}
			for f := 1; f <= 40; f++ {
				got := filepath.Join(dir, "got")
				if err := cl.DownloadOutput(context.Background(), j.ID, fmt.Sprintf("frame_%04d.png", f), got); err != nil {
					t.Fatal(err)
				}
				if b, _ := os.ReadFile(got); string(b) != "good\n" {
					t.Fatalf("frame %d is broken", f)
				}
			}
			b, _ := os.ReadFile(framelog)
			times := map[string]int{}
			for _, f := range strings.Fields(string(b)) {
				if times[f]++; times[f] > 1 {
					t.Errorf("frame %s was rendered twice", f)
				}
			}
			if len(times) != 40 {
				t.Errorf("%d frames rendered", len(times))
			}
			if fault != "none" && len(j.Warnings) == 0 {
				t.Error("the sender was not told about the failure")
			}
		})
	}
}
