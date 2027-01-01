package llama

import (
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	if v := parseVersion("noise\nversion: 1.1.0-dev (build 12931, commit cdaf1d9e8)\r\nbuilt with Clang\n"); v != "1.1.0-dev (build 12931, commit cdaf1d9e8)" {
		t.Errorf("version %q", v)
	}
	got := parseDevices("Available devices:\n  RPC0: 127.0.0.1:50052 (5770 MiB, 5600 MiB free)\n  CUDA0: NVIDIA GeForce RTX 4060 Laptop GPU (8187 MiB, 7000 MiB free)\n")
	if !slices.Equal(got, []string{"RPC0", "CUDA0"}) {
		t.Errorf("devices %q", got)
	}
}
