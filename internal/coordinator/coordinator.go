// Package coordinator tracks the nodes of the cluster and queues their jobs.
package coordinator

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/JamshidS/GPUddle/internal/proto"
)

type Coordinator struct {
	token string
	now   func() time.Time

	mu    sync.Mutex
	nodes map[string]proto.Node

	dir    string // job files
	jobs   []*job // oldest first
	claims map[string]*claim
}

// New returns a coordinator that keeps job files in dir.
func New(token, dir string) *Coordinator {
	return &Coordinator{token: token, now: time.Now, nodes: map[string]proto.Node{}, dir: dir, claims: map[string]*claim{}}
}

func (c *Coordinator) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+proto.HeartbeatPath, c.heartbeat)
	mux.HandleFunc("GET "+proto.NodesPath, c.listNodes)
	c.jobRoutes(mux)
	return c.auth(mux)
}

func (c *Coordinator) auth(next http.Handler) http.Handler {
	want := []byte("Bearer " + c.token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (c *Coordinator) heartbeat(w http.ResponseWriter, r *http.Request) {
	var hb proto.Heartbeat
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&hb); err != nil {
		http.Error(w, "bad heartbeat: "+err.Error(), http.StatusBadRequest)
		return
	}
	if hb.NodeID == "" {
		http.Error(w, "bad heartbeat: missing node_id", http.StatusBadRequest)
		return
	}
	now := c.now()
	c.mu.Lock()
	prev, known := c.nodes[hb.NodeID]
	c.nodes[hb.NodeID] = proto.Node{Heartbeat: hb, LastSeen: now}
	c.mu.Unlock()
	if !known || now.Sub(prev.LastSeen) > proto.OfflineAfter {
		log.Printf("node online: %s (%d GPU)", hb.Hostname, len(hb.GPUs))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *Coordinator) listNodes(w http.ResponseWriter, _ *http.Request) {
	now := c.now()
	c.mu.Lock()
	nodes := make([]proto.Node, 0, len(c.nodes))
	for _, n := range c.nodes {
		n.Online = now.Sub(n.LastSeen) <= proto.OfflineAfter
		nodes = append(nodes, n)
	}
	c.mu.Unlock()
	slices.SortFunc(nodes, func(a, b proto.Node) int {
		return cmp.Or(cmp.Compare(a.Hostname, b.Hostname), cmp.Compare(a.NodeID, b.NodeID))
	})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(nodes)
}
