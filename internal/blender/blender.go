// Package blender finds and runs Blender, either the program or the bpy Python
// module.
package blender

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed pack.py
var packScript string

//go:embed render.py
var renderScript string

// Runtime is one usable Blender.
type Runtime struct {
	Cmd     []string // the program, or the Python that has bpy
	Module  bool
	Version string // e.g. "4.5.18"
}

// Find looks for the blender program, then for a Python with bpy. The
// variables GPUDDLE_BLENDER and GPUDDLE_PYTHON name one directly.
func Find(ctx context.Context) (*Runtime, error) {
	if p := os.Getenv("GPUDDLE_BLENDER"); p != "" {
		return program(ctx, p)
	}
	if p := os.Getenv("GPUDDLE_PYTHON"); p != "" {
		return module(ctx, p)
	}
	if _, err := exec.LookPath("blender"); err == nil {
		if r, err := program(ctx, "blender"); err == nil {
			return r, nil
		}
	}
	// py is the Windows launcher; bpy 4.x needs Python 3.11.
	for _, c := range [][]string{{"python"}, {"python3"}, {"python3.11"}, {"py", "-3.11"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		if r, err := module(ctx, c...); err == nil {
			return r, nil
		}
	}
	return nil, errors.New("no Blender found: put blender in PATH, or set GPUDDLE_PYTHON to a Python that has the bpy module")
}

func program(ctx context.Context, path string) (*Runtime, error) {
	return probe(ctx, &Runtime{Cmd: []string{path}}, "Blender ", "--version")
}

func module(ctx context.Context, cmd ...string) (*Runtime, error) {
	return probe(ctx, &Runtime{Cmd: cmd, Module: true}, "GPUDDLE_BPY ",
		"-c", "import os, bpy; print('GPUDDLE_BPY', bpy.app.version_string, flush=True); os._exit(0)")
}

func probe(ctx context.Context, r *Runtime, prefix string, args ...string) (*Runtime, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := r.Command(ctx, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	for line := range strings.Lines(string(out)) {
		if v, ok := strings.CutPrefix(line, prefix); ok && err == nil {
			if f := strings.Fields(v); len(f) > 0 {
				r.Version = f[0]
				return r, nil
			}
		}
	}
	return nil, fmt.Errorf("%s is not a usable Blender: %v\n%s", strings.Join(r.Cmd, " "), err, Tail(string(out), 500))
}

func (r *Runtime) Command(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, r.Cmd[0], append(r.Cmd[1:len(r.Cmd):len(r.Cmd)], args...)...)
}

// RenderArgs returns the command line that renders a frame range to
// out/frame_####. It may write a helper script to dir.
func (r *Runtime) RenderArgs(dir, file, out string, start, end, step int, device string) ([]string, error) {
	prefix, s, e, j := filepath.Join(out, "frame_####"), strconv.Itoa(start), strconv.Itoa(end), strconv.Itoa(step)
	if r.Module {
		script := filepath.Join(dir, "render.py")
		if err := os.WriteFile(script, []byte(renderScript), 0o600); err != nil {
			return nil, err
		}
		return append(r.Cmd[:len(r.Cmd):len(r.Cmd)], script, file, prefix, s, e, j, device), nil
	}
	return append(r.Cmd[:len(r.Cmd):len(r.Cmd)], "-b", file, "-o", prefix, "-s", s, "-e", e, "-j", j, "-a",
		// Overrides both the scene and the user preferences of this machine.
		"--", "--cycles-device", device), nil
}

// SceneInfo describes the scene that will be rendered.
type SceneInfo struct {
	Start    int      `json:"start"`
	End      int      `json:"end"`
	Step     int      `json:"step"`
	FPS      float64  `json:"fps"`
	Engine   string   `json:"engine"`
	External []string `json:"external"` // files that could not be packed
	Warnings []string `json:"warnings"`
}

// Pack writes a copy of the .blend file with its textures inside to
// dir/scene.blend, so it opens the same way on every machine.
func (r *Runtime) Pack(ctx context.Context, blend, dir string) (string, SceneInfo, error) {
	var info SceneInfo
	script, packed, infoFile := filepath.Join(dir, "pack.py"), filepath.Join(dir, "scene.blend"), filepath.Join(dir, "info.json")
	if err := os.WriteFile(script, []byte(packScript), 0o600); err != nil {
		return "", info, err
	}
	args := []string{script}
	if !r.Module {
		args = []string{"-b", "--python-exit-code", "1", "-P", script}
	}
	cmd := r.Command(ctx, args...)
	cmd.Env = append(os.Environ(), "GPUDDLE_BLEND="+blend, "GPUDDLE_PACKED="+packed, "GPUDDLE_INFO="+infoFile)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", info, fmt.Errorf("blender could not prepare %s: %w\n%s", blend, err, Tail(string(out), 1500))
	}
	b, err := os.ReadFile(infoFile)
	if err != nil {
		return "", info, fmt.Errorf("blender could not prepare %s:\n%s", blend, Tail(string(out), 1500))
	}
	return packed, info, json.Unmarshal(b, &info)
}

// Tail returns the last n bytes of s, where programs print their errors.
func Tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = "..." + strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}
