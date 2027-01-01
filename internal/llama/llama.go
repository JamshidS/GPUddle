// Package llama finds llama.cpp and reads its device list.
package llama

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Runtime is one llama.cpp installation.
type Runtime struct {
	Server  string // llama-server
	RPC     string // ggml-rpc-server, which lends a GPU to another machine
	Version string
}

// Find looks in the folder GPUDDLE_LLAMA, then in PATH. Both programs must
// come from the same build.
func Find(ctx context.Context) (*Runtime, error) {
	dir := os.Getenv("GPUDDLE_LLAMA")
	if dir == "" {
		p, err := exec.LookPath("llama-server")
		if err != nil {
			return nil, errors.New("no llama.cpp found: put llama-server in PATH, or set GPUDDLE_LLAMA to its folder")
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		dir = filepath.Dir(p)
	}
	r := &Runtime{Server: program(dir, "llama-server"), RPC: program(dir, "ggml-rpc-server", "rpc-server")}
	if r.Server == "" || r.RPC == "" {
		return nil, errors.New("llama-server and ggml-rpc-server must both be in " + dir)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, r.Server, "--version").CombinedOutput()
	if err != nil {
		return nil, errors.New("llama-server --version failed: " + strings.TrimSpace(string(out)))
	}
	r.Version = parseVersion(string(out))
	return r, nil
}

func program(dir string, names ...string) string {
	for _, n := range names {
		if runtime.GOOS == "windows" {
			n += ".exe"
		}
		p := filepath.Join(dir, n)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

var (
	versionLine = regexp.MustCompile(`(?m)^version: (.+?)\s*$`)
	deviceLine  = regexp.MustCompile(`(?m)^\s+([A-Za-z]+\d+|RPC\[[^\]]+\]): .*MiB`)
)

func parseVersion(s string) string {
	if m := versionLine.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return "unknown"
}

// Devices lists what llama-server sees, in its own order, with these RPC
// servers attached.
func (r *Runtime) Devices(ctx context.Context, rpc []string) ([]string, error) {
	args := []string{"--list-devices"}
	if len(rpc) > 0 {
		args = []string{"--rpc", strings.Join(rpc, ","), "--list-devices"}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, r.Server, args...).CombinedOutput()
	if err != nil {
		return nil, errors.New("llama-server cannot list the GPUs: " + strings.TrimSpace(string(out)))
	}
	return parseDevices(string(out)), nil
}

func parseDevices(s string) []string {
	var names []string
	for _, m := range deviceLine.FindAllStringSubmatch(s, -1) {
		names = append(names, m[1])
	}
	return names
}
