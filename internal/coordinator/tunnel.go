package coordinator

import (
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/JamshidS/GPUddle/internal/proto"
	"github.com/JamshidS/GPUddle/internal/tunnel"
)

const (
	dialWait = 10 * time.Second
	parkWait = 20 * time.Second // a parked worker asks again after this
)

// dialWorker connects the machine that runs a model to one of its GPUs. The
// worker has a request parked in acceptTunnel, so it needs no open port.
func (c *Coordinator) dialWorker(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("chunk"))
	c.mu.Lock()
	var cl *claim
	for _, o := range c.claims {
		if err == nil && o.job.status.ID == r.PathValue("id") && o.job.spec.Kind == proto.KindModel && o.chunk == n {
			cl = o
		}
	}
	c.mu.Unlock()
	if cl == nil {
		http.Error(w, "no GPU serves this part", http.StatusNotFound)
		return
	}
	peer := make(chan net.Conn, 1)
	select {
	case cl.dials <- peer:
	case <-r.Context().Done():
		return
	case <-time.After(dialWait):
		http.Error(w, "the GPU's machine does not answer", http.StatusGatewayTimeout)
		return
	}
	worker := <-peer
	if worker == nil {
		http.Error(w, "the GPU's machine hung up", http.StatusBadGateway)
		return
	}
	conn, err := upgrade(w)
	if err != nil {
		worker.Close()
		return
	}
	tunnel.Pipe(conn, worker)
}

func (c *Coordinator) acceptTunnel(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	cl := c.claimed(w, r)
	c.mu.Unlock()
	if cl == nil {
		return
	}
	select {
	case peer := <-cl.dials:
		conn, err := upgrade(w)
		if err != nil {
			close(peer)
			return
		}
		peer <- conn
	case <-r.Context().Done():
	case <-time.After(parkWait):
		w.WriteHeader(http.StatusNoContent)
	}
}

// upgrade takes the connection over from the HTTP server.
func upgrade(w http.ResponseWriter) (net.Conn, error) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+tunnel.Protocol+"\r\n\r\n"); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
