// Package proto holds the messages exchanged by agents, the CLI and the
// coordinator.
package proto

import (
	"time"

	"github.com/JamshidS/GPUddle/internal/gpu"
)

const (
	HeartbeatPath     = "/v1/heartbeat"
	NodesPath         = "/v1/nodes"
	HeartbeatInterval = 5 * time.Second
	// OfflineAfter tolerates two lost heartbeats, common on Wi-Fi.
	OfflineAfter = 3 * HeartbeatInterval
)

// Heartbeat carries the full node state, so a restarted coordinator rebuilds
// its view of the cluster without a separate registration step.
type Heartbeat struct {
	NodeID   string    `json:"node_id"`
	Hostname string    `json:"hostname"`
	OS       string    `json:"os"`
	GPUs     []gpu.GPU `json:"gpus"`
	Tools    []string  `json:"tools"`
	Blender  string    `json:"blender,omitempty"` // version, e.g. "5.2.6"
	Llama    string    `json:"llama,omitempty"`   // llama.cpp version
	// RTTMs is the previous heartbeat's round trip; 0 until one is measured.
	RTTMs float64 `json:"rtt_ms"`
	Error string  `json:"error,omitempty"`
}

type Node struct {
	Heartbeat
	LastSeen time.Time `json:"last_seen"`
	Online   bool      `json:"online"`
}
