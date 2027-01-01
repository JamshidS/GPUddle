package coordinator

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/JamshidS/GPUddle/internal/proto"
)

const (
	maxFailures = 3 // per chunk, over all nodes
	maxStrikes  = 2 // failures in a row before a node rests
	restTime    = 5 * time.Minute
	keepJobs    = 24 * time.Hour // for a sender that lost its connection
)

type job struct {
	spec     proto.JobSpec
	status   proto.Job
	dir      string
	failures []map[string]int // per chunk: node ID to count
	strikes  map[string]int   // per node: failures in a row
	resting  map[string]time.Time
	asked    time.Time // when the sender last asked; model jobs only
}

// upload is a result file that is not final yet.
type upload struct {
	size int64
	unit int
}

// claim is a chunk in the hands of one worker.
type claim struct {
	id      string
	job     *job
	chunk   int
	node    string
	gpu     string
	seen    time.Time
	outputs map[string]upload
	dials   chan chan net.Conn // streams waiting for this worker
}

func (c *Coordinator) jobRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+proto.JobsPath, c.createJob)
	mux.HandleFunc("GET "+proto.JobsPath, c.listJobs)
	mux.HandleFunc("GET "+proto.JobsPath+"/{id}", c.getJob)
	mux.HandleFunc("DELETE "+proto.JobsPath+"/{id}", c.deleteJob)
	mux.HandleFunc("PUT "+proto.JobsPath+"/{id}/input", c.putInput)
	mux.HandleFunc("GET "+proto.JobsPath+"/{id}/input", c.getInput)
	mux.HandleFunc("GET "+proto.JobsPath+"/{id}/output/{name...}", c.getOutput)
	mux.HandleFunc("GET "+proto.JobsPath+"/{id}/tunnel/{chunk}", c.dialWorker)
	mux.HandleFunc("GET "+proto.ClaimsPath+"/{id}/tunnel", c.acceptTunnel)
	mux.HandleFunc("POST "+proto.ClaimPath, c.claimChunk)
	mux.HandleFunc("POST "+proto.ClaimsPath+"/{id}/ping", c.ping)
	mux.HandleFunc("PUT "+proto.ClaimsPath+"/{id}/output/{name...}", c.putOutput)
	mux.HandleFunc("POST "+proto.ClaimsPath+"/{id}/finish", c.finish)
}

func newID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(v); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// snapshot copies the status so it can be encoded without the lock.
func (j *job) snapshot() proto.Job {
	s := j.status
	s.Chunks = slices.Clone(s.Chunks)
	s.Outputs = maps.Clone(s.Outputs)
	s.Warnings = slices.Clone(s.Warnings)
	return s
}

func (c *Coordinator) find(id string) *job {
	for _, j := range c.jobs {
		if j.status.ID == id {
			return j
		}
	}
	return nil
}

func (c *Coordinator) createJob(w http.ResponseWriter, r *http.Request) {
	var spec proto.JobSpec
	if !decode(w, r, &spec) {
		return
	}
	valid := len(spec.Chunks) > 0 && len(spec.Nodes) > 0 && spec.Step > 0
	switch spec.Kind {
	case proto.KindBlender:
		valid = valid && filepath.IsLocal(spec.File)
	case proto.KindCommand:
		valid = valid && len(spec.Argv) > 0
	case proto.KindModel:
		valid = valid && !slices.ContainsFunc(spec.Chunks, func(ch proto.Chunk) bool { return ch.Node == "" || ch.Units != 1 })
	default:
		valid = false
	}
	if !valid {
		http.Error(w, "bad job", http.StatusBadRequest)
		return
	}
	j := &job{spec: spec, failures: make([]map[string]int, len(spec.Chunks)),
		strikes: map[string]int{}, resting: map[string]time.Time{}}
	j.status = proto.Job{ID: newID(4), Name: spec.Name, Kind: spec.Kind, Sender: spec.Sender,
		State: proto.Uploading, Outputs: map[string]int64{}, Created: c.now()}
	for i, ch := range spec.Chunks {
		j.status.Chunks = append(j.status.Chunks, proto.ChunkStatus{Chunk: ch, State: proto.Pending})
		j.failures[i] = map[string]int{}
	}
	if spec.Kind == proto.KindModel {
		j.status.State, j.asked = proto.Running, c.now() // the model file stays with the sender
	}
	j.dir = filepath.Join(c.dir, j.status.ID)
	if err := os.MkdirAll(filepath.Join(j.dir, "out"), 0o700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.mu.Lock()
	for _, old := range slices.Clone(c.jobs) {
		if c.now().Sub(old.status.Created) > keepJobs && old.status.State != proto.Running {
			c.drop(old)
		}
	}
	c.jobs = append(c.jobs, j)
	s := j.snapshot()
	c.mu.Unlock()
	reply(w, s)
}

// drop forgets a job. Its workers learn about it at their next ping.
func (c *Coordinator) drop(j *job) {
	c.releaseAll(j)
	c.jobs = slices.DeleteFunc(c.jobs, func(o *job) bool { return o == j })
	if err := os.RemoveAll(j.dir); err != nil {
		log.Printf("job %s: %v", j.status.ID, err)
	}
}

func (c *Coordinator) releaseAll(j *job) {
	maps.DeleteFunc(c.claims, func(_ string, cl *claim) bool { return cl.job == j })
}

func (c *Coordinator) listJobs(w http.ResponseWriter, _ *http.Request) {
	c.mu.Lock()
	c.expire()
	out := make([]proto.Job, 0, len(c.jobs))
	for _, j := range c.jobs {
		s := j.snapshot()
		s.Outputs = nil
		out = append(out, s)
	}
	c.mu.Unlock()
	reply(w, out)
}

func (c *Coordinator) getJob(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.expire()
	j := c.find(r.PathValue("id"))
	var s proto.Job
	if j != nil {
		j.asked = c.now()
		s = j.snapshot()
	}
	c.mu.Unlock()
	if j == nil {
		http.Error(w, "no such job", http.StatusNotFound)
		return
	}
	reply(w, s)
}

func (c *Coordinator) deleteJob(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j := c.find(r.PathValue("id"))
	if j == nil {
		http.Error(w, "no such job", http.StatusNotFound)
		return
	}
	c.drop(j)
	w.WriteHeader(http.StatusNoContent)
}

// receive stores a request body under a temporary name next to its target.
func receive(r *http.Request, dir string) (tmp string, size int64, err error) {
	f, err := os.CreateTemp(dir, "upload-*")
	if err != nil {
		return "", 0, err
	}
	size, err = io.Copy(f, r.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", 0, err
	}
	return f.Name(), size, nil
}

func (c *Coordinator) putInput(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	j := c.find(r.PathValue("id"))
	ok := j != nil && j.status.State == proto.Uploading
	c.mu.Unlock()
	if !ok {
		http.Error(w, "no job waits for this input", http.StatusNotFound)
		return
	}
	tmp, _, err := receive(r, j.dir)
	if err == nil {
		err = os.Rename(tmp, filepath.Join(j.dir, "input.zip"))
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.mu.Lock()
	j.status.State = proto.Running
	c.mu.Unlock()
	log.Printf("job %s from %s queued: %s, %d chunks", j.status.ID, j.spec.Sender, j.spec.Name, len(j.spec.Chunks))
	w.WriteHeader(http.StatusNoContent)
}

func (c *Coordinator) getInput(w http.ResponseWriter, r *http.Request) {
	c.serveJobFile(w, r, "input.zip")
}

func (c *Coordinator) getOutput(w http.ResponseWriter, r *http.Request) {
	name := filepath.FromSlash(r.PathValue("name"))
	if !filepath.IsLocal(name) {
		http.Error(w, "bad file name", http.StatusBadRequest)
		return
	}
	c.serveJobFile(w, r, filepath.Join("out", name))
}

func (c *Coordinator) serveJobFile(w http.ResponseWriter, r *http.Request, name string) {
	c.mu.Lock()
	j := c.find(r.PathValue("id"))
	c.mu.Unlock()
	if j == nil {
		http.Error(w, "no such job", http.StatusNotFound)
		return
	}
	f, err := os.Open(filepath.Join(j.dir, name))
	if err != nil {
		http.Error(w, "no such file", http.StatusNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.Error(w, "no such file", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprint(st.Size()))
	io.Copy(w, f)
}

func (c *Coordinator) online(node string) bool {
	n, ok := c.nodes[node]
	return ok && c.now().Sub(n.LastSeen) <= proto.OfflineAfter
}

// expire returns chunks of silent workers to the queue, and frees the GPUs of
// models whose sender is gone.
func (c *Coordinator) expire() {
	for _, j := range slices.Clone(c.jobs) {
		if j.spec.Kind == proto.KindModel && c.now().Sub(j.asked) > proto.LeaseTimeout {
			c.drop(j)
		}
	}
	for _, cl := range c.claims {
		if c.now().Sub(cl.seen) > proto.LeaseTimeout {
			c.requeue(cl, fmt.Sprintf("%s stopped responding; its chunk goes to another GPU", c.nodes[cl.node].Hostname))
		}
	}
}

// requeue returns the unfinished part of a chunk. Delivered frames stay with
// the node that made them, as a finished chunk of their own, so no frame is
// ever rendered again after delivery.
func (c *Coordinator) requeue(cl *claim, why string) {
	delete(c.claims, cl.id)
	j := cl.job
	if j.spec.Kind == proto.KindModel {
		// A model cannot lose a part and go on.
		j.status.State, j.status.Error = proto.Failed, why
		c.releaseAll(j)
		log.Printf("job %s failed: %s", j.status.ID, why)
		return
	}
	j.warn(why)
	ch := &j.status.Chunks[cl.chunk]
	if n := ch.UnitsDone; n > 0 {
		made := *ch
		made.End, made.Units, made.State = ch.Start+(n-1)*j.spec.Step, n, proto.Done
		ch.Start, ch.Units = ch.Start+n*j.spec.Step, ch.Units-n
		j.status.Chunks = append(j.status.Chunks, made)
		j.failures = append(j.failures, map[string]int{})
		ch = &j.status.Chunks[cl.chunk] // append may have moved it
	}
	ch.State, ch.RunsOn, ch.UnitsDone = proto.Pending, "", 0
	if ch.Units == 0 {
		// The worker was lost between its last frame and the final report.
		j.status.Chunks = slices.Delete(j.status.Chunks, cl.chunk, cl.chunk+1)
		j.failures = slices.Delete(j.failures, cl.chunk, cl.chunk+1)
		for _, o := range c.claims {
			if o.job == j && o.chunk > cl.chunk {
				o.chunk--
			}
		}
	}
	j.settle()
}

// deliver makes the files of the first n units final.
func (cl *claim) deliver(n int) {
	ch := &cl.job.status.Chunks[cl.chunk]
	ch.UnitsDone = min(max(n, ch.UnitsDone), ch.Units)
	for name, u := range cl.outputs {
		if u.unit != proto.WholeChunk && u.unit < ch.UnitsDone {
			cl.job.status.Outputs[name] = u.size
			delete(cl.outputs, name)
		}
	}
}

// settle ends the job when no chunk is left to run. A chunk that no machine
// can do does not stop the others, unless nothing has worked at all.
func (j *job) settle() {
	open, failed := false, false
	for _, ch := range j.status.Chunks {
		open = open || ch.State == proto.Pending || ch.State == proto.Running
		failed = failed || ch.State == proto.Failed
	}
	switch {
	case failed && (!open || len(j.status.Outputs) == 0):
		j.status.State = proto.Failed
	case !open:
		j.status.State = proto.Done
	default:
		return
	}
	log.Printf("job %s %s", j.status.ID, j.status.State)
}

func (j *job) warn(s string) {
	log.Printf("job %s: %s", j.status.ID, s)
	if len(j.status.Warnings) < 50 {
		j.status.Warnings = append(j.status.Warnings, s)
	}
}

// mayRun decides whether node should take the chunk. A chunk prefers the node
// it is reserved for. It avoids nodes where it failed, and nodes resting after
// repeated failures, as long as another node can take it.
func (c *Coordinator) mayRun(j *job, chunk int, node string) bool {
	if j.spec.Kind == proto.KindModel {
		return j.status.Chunks[chunk].Node == node
	}
	usable := func(n string) bool {
		return c.online(n) && j.failures[chunk][n] == 0 && !c.now().Before(j.resting[n])
	}
	if pin := j.status.Chunks[chunk].Node; pin != "" && pin != node && usable(pin) {
		return false
	}
	return usable(node) || !slices.ContainsFunc(j.spec.Nodes, usable)
}

func (c *Coordinator) claimChunk(w http.ResponseWriter, r *http.Request) {
	var req proto.ClaimRequest
	if !decode(w, r, &req) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	for _, cl := range c.claims {
		// A worker asks only when idle, so an earlier claim was lost.
		if cl.node == req.NodeID && cl.gpu == req.GPU {
			c.requeue(cl, c.nodes[cl.node].Hostname+" restarted; its chunk is queued again")
		}
	}
	for _, j := range c.jobs {
		if j.status.State != proto.Running || !slices.Contains(j.spec.Nodes, req.NodeID) {
			continue
		}
		for i := range j.status.Chunks {
			ch := &j.status.Chunks[i]
			if ch.State != proto.Pending || !c.mayRun(j, i, req.NodeID) {
				continue
			}
			cl := &claim{id: newID(16), job: j, chunk: i, node: req.NodeID, gpu: req.GPU, seen: c.now(),
				outputs: map[string]upload{}, dials: make(chan chan net.Conn)}
			c.claims[cl.id] = cl
			ch.State, ch.RunsOn = proto.Running, c.nodes[req.NodeID].Hostname
			reply(w, proto.Claim{ID: cl.id, JobID: j.status.ID, Name: j.spec.Name, Kind: j.spec.Kind,
				File: j.spec.File, Argv: j.spec.Argv, Host: j.spec.Host, Step: j.spec.Step, Chunk: ch.Chunk})
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// claimed finds a live claim; otherwise it tells the worker to stop.
func (c *Coordinator) claimed(w http.ResponseWriter, r *http.Request) *claim {
	cl := c.claims[r.PathValue("id")]
	if cl == nil {
		http.Error(w, "this chunk is no longer yours", http.StatusGone)
	}
	return cl
}

func (c *Coordinator) ping(w http.ResponseWriter, r *http.Request) {
	var p proto.Ping
	if !decode(w, r, &p) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl := c.claimed(w, r); cl != nil {
		cl.seen = c.now()
		cl.deliver(p.UnitsDone)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (c *Coordinator) putOutput(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		http.Error(w, "bad file name", http.StatusBadRequest)
		return
	}
	unit, err := strconv.Atoi(r.URL.Query().Get("unit"))
	if err != nil || unit < proto.WholeChunk {
		http.Error(w, "bad unit", http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	cl := c.claimed(w, r)
	c.mu.Unlock()
	if cl == nil {
		return
	}
	tmp, size, err := receive(r, cl.job.dir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.Remove(tmp) // fails once the file is renamed
	// The claim may have expired during the upload.
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl = c.claimed(w, r); cl == nil {
		return
	}
	if c.taken(cl, name) {
		http.Error(w, "another chunk already wrote "+name+"; put {start} in the file name", http.StatusConflict)
		return
	}
	dst := filepath.Join(cl.job.dir, "out", filepath.FromSlash(name))
	if err = os.MkdirAll(filepath.Dir(dst), 0o700); err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cl.outputs[name] = upload{size, unit}
	w.WriteHeader(http.StatusNoContent)
}

// taken reports whether a result name belongs to delivered work or to another
// running chunk. Every result is written by exactly one worker.
func (c *Coordinator) taken(cl *claim, name string) bool {
	if _, ok := cl.job.status.Outputs[name]; ok {
		return true
	}
	for _, o := range c.claims {
		if _, ok := o.outputs[name]; ok && o != cl && o.job == cl.job {
			return true
		}
	}
	return false
}

func (c *Coordinator) finish(w http.ResponseWriter, r *http.Request) {
	var res proto.Result
	if !decode(w, r, &res) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cl := c.claimed(w, r)
	if cl == nil {
		return
	}
	j, ch := cl.job, &cl.job.status.Chunks[cl.chunk]
	if j.spec.Kind == proto.KindModel {
		c.requeue(cl, c.nodes[cl.node].Hostname+": "+cmp.Or(res.Error, "stopped sharing its GPU"))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if res.Error != "" {
		host := c.nodes[cl.node].Hostname
		if ch.UnitsDone > 0 {
			// It got somewhere, so the remainder is not hopeless.
			j.failures[cl.chunk] = map[string]int{}
			j.strikes[cl.node] = 0
		}
		if ch.UnitsDone < ch.Units {
			j.failures[cl.chunk][cl.node]++
			total := 0
			for _, n := range j.failures[cl.chunk] {
				total += n
			}
			if total >= maxFailures {
				c.giveUp(cl, res.Error)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		c.requeue(cl, fmt.Sprintf("%s failed on %d-%d after finishing %d of %d: %s", host, ch.Start, ch.End, ch.UnitsDone, ch.Units, res.Error))
		if j.strikes[cl.node]++; j.strikes[cl.node] >= maxStrikes {
			j.resting[cl.node] = c.now().Add(restTime)
			j.warn(fmt.Sprintf("%s keeps failing; other machines take its work for %s", host, restTime))
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	delete(c.claims, cl.id)
	ch.State, ch.UnitsDone = proto.Done, ch.Units
	for name, u := range cl.outputs {
		j.status.Outputs[name] = u.size
	}
	delete(j.strikes, cl.node)
	delete(j.resting, cl.node)
	j.settle()
	w.WriteHeader(http.StatusNoContent)
}

// giveUp marks the rest of a chunk as impossible and keeps what it delivered.
func (c *Coordinator) giveUp(cl *claim, why string) {
	j := cl.job
	chunk, left := cl.chunk, j.status.Chunks[cl.chunk]
	n := left.UnitsDone
	j.status.Error = why
	// Marking it before settle runs keeps the job from looking finished.
	c.requeue(cl, fmt.Sprintf("giving up on %d-%d: it failed %d times", left.Start+n*j.spec.Step, left.End, maxFailures))
	j.status.Chunks[chunk].State = proto.Failed
	j.settle()
	if j.status.State == proto.Failed {
		c.releaseAll(j)
	}
}
