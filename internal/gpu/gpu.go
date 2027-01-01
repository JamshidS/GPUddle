// Package gpu discovers NVIDIA GPUs through nvidia-smi. It needs neither cgo
// nor NVML headers, so the same code builds for Linux and Windows.
package gpu

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// GPU is one physical card, the basic scheduling unit of the cluster.
type GPU struct {
	Index       int     `json:"index"`
	UUID        string  `json:"uuid"`
	Name        string  `json:"name"`
	MemTotalMiB int     `json:"mem_total_mib"`
	MemFreeMiB  int     `json:"mem_free_mib"`
	UtilPercent int     `json:"util_percent"`
	TempC       int     `json:"temp_c"`
	PowerW      float64 `json:"power_w"`
	Driver      string  `json:"driver"`
}

const query = "index,uuid,name,memory.total,memory.free,utilization.gpu,temperature.gpu,power.draw,driver_version"

// Discover lists local GPUs. A machine without nvidia-smi has no GPUs; that is
// not an error.
func Discover(ctx context.Context) ([]GPU, error) {
	out, err := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu="+query, "--format=csv,noheader,nounits").Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("nvidia-smi: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return parse(string(out))
}

func parse(s string) ([]GPU, error) {
	r := csv.NewReader(strings.NewReader(s))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = 9
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse nvidia-smi output: %w", err)
	}
	var gpus []GPU
	for _, f := range rows {
		idx, err := strconv.Atoi(f[0])
		if err != nil {
			return nil, fmt.Errorf("parse GPU index %q: %w", f[0], err)
		}
		total, err := strconv.Atoi(f[3])
		if err != nil {
			return nil, fmt.Errorf("parse memory of GPU %d %q: %w", idx, f[3], err)
		}
		gpus = append(gpus, GPU{
			Index: idx, UUID: f[1], Name: f[2], MemTotalMiB: total,
			MemFreeMiB: optInt(f[4]), UtilPercent: optInt(f[5]), TempC: optInt(f[6]),
			PowerW: optFloat(f[7]), Driver: f[8],
		})
	}
	return gpus, nil
}

// Some cards report "[N/A]" for sensors they lack; -1 marks those as unknown.
func optInt(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return -1
}

func optFloat(s string) float64 {
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		return n
	}
	return -1
}
