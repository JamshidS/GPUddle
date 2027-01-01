// Package ui serves the local web panel. It runs on the user's own machine and
// forwards to the coordinator, so the browser never sees the cluster token.
package ui

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"github.com/JamshidS/GPUddle/internal/client"
)

//go:embed index.html
var page []byte

// Handler answers only requests addressed to host, which stops other websites
// from reading the panel through DNS rebinding.
func Handler(cl *client.Client, host string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /api/nodes", func(w http.ResponseWriter, r *http.Request) {
		nodes, err := cl.Nodes(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(nodes)
	})
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		jobs, err := cl.Jobs(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jobs)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "unexpected host", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
