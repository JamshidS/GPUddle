package main

import (
	"testing"

	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/job"
	"github.com/JamshidS/GPUddle/internal/proto"
)

func TestModelSplit(t *testing.T) {
	node := func(id string, gpus int) proto.Node {
		return proto.Node{Heartbeat: proto.Heartbeat{NodeID: id, GPUs: make([]gpu.GPU, gpus)}}
	}
	spec, w := modelJob("m.gguf", "pc", "a", []job.Share{{Node: node("a", 1), Weight: 60}, {Node: node("b", 2), Weight: 40}})
	if len(spec.Chunks) != 3 || spec.Chunks[2].Node != "b" || w[0] != 60 || w[1] != 20 || w[2] != 20 {
		t.Fatalf("chunks %+v weights %v", spec.Chunks, w)
	}
	names, parts, err := tensorSplit([]string{"CUDA0", "RPC0", "RPC1"}, w[1:], w[:1])
	if err != nil || names != "RPC0,RPC1,CUDA0" || parts != "20,20,60" {
		t.Errorf("got %q %q %v", names, parts, err)
	}
	if _, _, err := tensorSplit([]string{"CUDA0"}, w[1:], w[:1]); err == nil {
		t.Error("a missing GPU must be an error")
	}
	// This machine only runs the program; its own GPU has no share.
	if names, _, err := tensorSplit([]string{"RPC0", "CUDA0"}, []float64{1}, nil); err != nil || names != "RPC0" {
		t.Errorf("got %q %v", names, err)
	}
}
