package proto

import "time"

const (
	JobsPath   = "/v1/jobs"
	ClaimPath  = "/v1/claim"
	ClaimsPath = "/v1/claims"
	// LeaseTimeout is how long a worker may stay silent before its chunk is
	// given to another GPU.
	LeaseTimeout = 30 * time.Second
	PingInterval = 3 * time.Second
)

const (
	KindBlender = "blender"
	KindCommand = "command"
	// KindModel lends GPUs to a language model running on the sender. It has
	// one chunk per GPU, and a chunk is ready once its unit is done. The job
	// lasts while the sender keeps asking for its state.
	KindModel = "model"
)

// Job and chunk states.
const (
	Uploading = "uploading"
	Pending   = "pending"
	Running   = "running"
	Done      = "done"
	Failed    = "failed"
)

// JobSpec is what the sender asks for. The sender has already split the work.
type JobSpec struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Sender string `json:"sender"`
	// File is the .blend file inside the input archive.
	File string `json:"file,omitempty"`
	// Argv is the command; {start} {end} {step} {out} {gpu} are filled in.
	Argv []string `json:"argv,omitempty"`
	// Host is the node that runs the model and uses its own GPUs directly.
	Host   string   `json:"host,omitempty"`
	Step   int      `json:"step"`
	Nodes  []string `json:"nodes"` // IDs of the nodes that may take part
	Chunks []Chunk  `json:"chunks"`
}

// Chunk is an inclusive range of frames (or other units).
type Chunk struct {
	Start int `json:"start"`
	End   int `json:"end"`
	Units int `json:"units"`
	// Node reserves the chunk for one node while that node works.
	Node string `json:"node,omitempty"`
}

type ChunkStatus struct {
	Chunk
	State     string `json:"state"`
	RunsOn    string `json:"runs_on,omitempty"` // hostname
	UnitsDone int    `json:"units_done"`
}

type Job struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Kind     string           `json:"kind"`
	Sender   string           `json:"sender"`
	State    string           `json:"state"`
	Error    string           `json:"error,omitempty"`
	Warnings []string         `json:"warnings,omitempty"`
	Chunks   []ChunkStatus    `json:"chunks"`
	Outputs  map[string]int64 `json:"outputs,omitempty"` // name to size
	Created  time.Time        `json:"created"`
}

type ClaimRequest struct {
	NodeID string `json:"node_id"`
	GPU    string `json:"gpu"` // UUID; one worker runs per GPU
}

// Claim is one chunk handed to one worker.
type Claim struct {
	ID    string   `json:"id"`
	JobID string   `json:"job_id"`
	Name  string   `json:"name"`
	Kind  string   `json:"kind"`
	File  string   `json:"file"`
	Argv  []string `json:"argv"`
	Host  string   `json:"host,omitempty"`
	Step  int      `json:"step"`
	Chunk Chunk    `json:"chunk"`
}

// Ping keeps a claim alive. UnitsDone counts frames whose files the
// coordinator already has; those are final and never rendered again.
type Ping struct {
	UnitsDone int `json:"units_done"`
}

// WholeChunk marks a result file that counts only once its chunk is finished.
const WholeChunk = -1

type Result struct {
	Error string `json:"error,omitempty"`
}
