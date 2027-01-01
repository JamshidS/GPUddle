package coordinator

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/proto"
)

type rig struct {
	t   *testing.T
	c   *Coordinator
	cl  *client.Client
	now time.Time
	dir string
}

func newRig(t *testing.T) *rig {
	c, cfg := start(t)
	r := &rig{t: t, c: c, cl: client.New(cfg), now: time.Now(), dir: t.TempDir()}
	c.now = func() time.Time { return r.now }
	r.beat("a")
	r.beat("b")
	return r
}

func (r *rig) ok(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) beat(node string) {
	r.ok(r.cl.Heartbeat(context.Background(), proto.Heartbeat{NodeID: node, Hostname: "pc-" + node}))
}

func (r *rig) file(content string) string {
	p := filepath.Join(r.dir, "f")
	r.ok(os.WriteFile(p, []byte(content), 0o600))
	return p
}

func (r *rig) job(chunks ...proto.Chunk) string {
	j, err := r.cl.CreateJob(context.Background(), proto.JobSpec{Name: "t", Kind: proto.KindCommand, Argv: []string{"x"}, Step: 1, Nodes: []string{"a", "b"}, Chunks: chunks})
	r.ok(err)
	if _, ok := r.claim("a"); ok {
		r.t.Fatal("work handed out before the input arrived")
	}
	r.ok(r.cl.UploadInput(context.Background(), j.ID, r.file("zip")))
	return j.ID
}

func (r *rig) claim(node string) (proto.Claim, bool) {
	r.t.Helper()
	c, ok, err := r.cl.Claim(context.Background(), proto.ClaimRequest{NodeID: node, GPU: "0"})
	r.ok(err)
	return c, ok
}

func (r *rig) state(id string) proto.Job {
	r.t.Helper()
	j, err := r.cl.Job(context.Background(), id)
	r.ok(err)
	return j
}

func TestJobRunsAndReturnsFiles(t *testing.T) {
	r, ctx := newRig(t), context.Background()
	id := r.job(proto.Chunk{Start: 1, End: 1, Units: 1, Node: "b"}, proto.Chunk{Start: 2, End: 2, Units: 1, Node: "a"})
	a, _ := r.claim("a")
	b, _ := r.claim("b")
	if a.Chunk.Start != 2 || b.Chunk.Start != 1 {
		t.Fatalf("reservation ignored: %+v %+v", a.Chunk, b.Chunk)
	}
	r.ok(r.cl.UploadOutput(ctx, a.ID, "sub/two 2.txt", proto.WholeChunk, r.file("two")))
	r.ok(r.cl.UploadOutput(ctx, b.ID, "one.txt", proto.WholeChunk, r.file("")))
	if err := r.cl.UploadOutput(ctx, b.ID, "sub/two 2.txt", proto.WholeChunk, r.file("x")); !client.IsStatus(err, http.StatusConflict) {
		t.Fatalf("two chunks wrote the same file: %v", err)
	}
	if n := len(r.state(id).Outputs); n != 0 {
		t.Fatalf("%d outputs visible before their chunk is done", n)
	}
	r.ok(r.cl.Finish(ctx, a.ID, proto.Result{}))
	r.ok(r.cl.Finish(ctx, b.ID, proto.Result{}))
	if j := r.state(id); j.State != proto.Done || len(j.Outputs) != 2 {
		t.Fatalf("%+v", j)
	}
	got := filepath.Join(r.dir, "got")
	r.ok(r.cl.DownloadOutput(ctx, id, "sub/two 2.txt", got))
	if s, _ := os.ReadFile(got); string(s) != "two" {
		t.Fatalf("got %q", s)
	}
	r.ok(r.cl.DeleteJob(ctx, id))
	if left, _ := os.ReadDir(r.c.dir); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

func TestSilentWorkerLosesItsChunk(t *testing.T) {
	r, ctx := newRig(t), context.Background()
	id := r.job(proto.Chunk{Start: 1, End: 5, Units: 5, Node: "a"})
	a, _ := r.claim("a")
	if _, ok := r.claim("b"); ok {
		t.Fatal("chunk handed out twice")
	}
	r.now = r.now.Add(proto.LeaseTimeout + time.Second)
	r.beat("b")
	b, ok := r.claim("b")
	if !ok || b.Chunk.Start != 1 {
		t.Fatal("chunk of a lost node was not reassigned")
	}
	if err := r.cl.Finish(ctx, a.ID, proto.Result{}); !client.IsStatus(err, http.StatusGone) {
		t.Fatalf("late result accepted: %v", err)
	}
	r.ok(r.cl.Ping(ctx, b.ID, proto.Ping{UnitsDone: 3}))
	if j := r.state(id); j.Chunks[0].UnitsDone != 3 || j.Chunks[0].RunsOn != "pc-b" {
		t.Fatalf("%+v", j.Chunks)
	}
}

func TestFailureMovesToOtherNodeThenFails(t *testing.T) {
	r, ctx := newRig(t), context.Background()
	id := r.job(proto.Chunk{Start: 1, End: 1, Units: 1, Node: "a"})
	fail := func(node string) {
		t.Helper()
		c, ok := r.claim(node)
		if !ok {
			t.Fatalf("%s got no work", node)
		}
		r.ok(r.cl.Finish(ctx, c.ID, proto.Result{Error: "boom"}))
	}
	fail("a")
	if _, ok := r.claim("a"); ok {
		t.Fatal("failed chunk went back to the same node")
	}
	fail("b")
	fail("a")
	if j := r.state(id); j.State != proto.Failed || j.Error != "boom" {
		t.Fatalf("%+v", j)
	}
}

func TestDeletedJobStopsWorker(t *testing.T) {
	r, ctx := newRig(t), context.Background()
	id := r.job(proto.Chunk{Start: 1, End: 1, Units: 1})
	a, _ := r.claim("a")
	r.ok(r.cl.DeleteJob(ctx, id))
	if err := r.cl.Ping(ctx, a.ID, proto.Ping{}); !client.IsStatus(err, http.StatusGone) {
		t.Fatalf("got %v", err)
	}
}

func TestOnlyMissingFramesAreRequeued(t *testing.T) {
	r, ctx := newRig(t), context.Background()
	id := r.job(proto.Chunk{Start: 1, End: 10, Units: 10, Node: "a"})
	a, _ := r.claim("a")
	for u := range 4 {
		r.ok(r.cl.UploadOutput(ctx, a.ID, fmt.Sprintf("frame_%04d.png", u+1), u, r.file("a")))
	}
	r.ok(r.cl.Ping(ctx, a.ID, proto.Ping{UnitsDone: 3})) // frame 4 arrived but was not confirmed
	r.ok(r.cl.Finish(ctx, a.ID, proto.Result{Error: "out of memory"}))
	if j := r.state(id); len(j.Outputs) != 3 || j.State != proto.Running {
		t.Fatalf("%+v", j)
	}
	b, ok := r.claim("b")
	if !ok || b.Chunk.Start != 4 || b.Chunk.End != 10 || b.Chunk.Units != 7 {
		t.Fatalf("b got %+v", b.Chunk)
	}
	if err := r.cl.UploadOutput(ctx, b.ID, "frame_0003.png", 0, r.file("b")); !client.IsStatus(err, http.StatusConflict) {
		t.Fatalf("delivered frame was overwritten: %v", err)
	}
	r.ok(r.cl.Finish(ctx, b.ID, proto.Result{}))
	if j := r.state(id); j.State != proto.Done {
		t.Fatalf("%+v", j)
	}
}

func TestFailingNodeRestsAndReleasesItsShare(t *testing.T) {
	r, ctx := newRig(t), context.Background()
	var chunks []proto.Chunk
	for i := range 6 {
		chunks = append(chunks, proto.Chunk{Start: i, End: i, Units: 1, Node: "a"})
	}
	id := r.job(chunks...)
	for range maxStrikes {
		a, _ := r.claim("a")
		r.ok(r.cl.Finish(ctx, a.ID, proto.Result{Error: "out of memory"}))
	}
	if _, ok := r.claim("a"); ok {
		t.Fatal("a resting node got work")
	}
	for range chunks {
		b, ok := r.claim("b")
		if !ok {
			t.Fatal("b did not get the work of the failing node")
		}
		r.ok(r.cl.Finish(ctx, b.ID, proto.Result{}))
	}
	if j := r.state(id); j.State != proto.Done {
		t.Fatalf("%+v", j)
	}
}

// Random crashes, lost machines and late reports must never lose a frame or
// deliver one twice.
func TestEveryFrameIsDeliveredExactlyOnce(t *testing.T) {
	for seed := range uint64(25) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		r, ctx := newRig(t), context.Background()
		const frames = 40
		id := r.job(proto.Chunk{Start: 1, End: 15, Units: 15, Node: "a"}, proto.Chunk{Start: 16, End: 20, Units: 5}, proto.Chunk{Start: 21, End: frames, Units: 20, Node: "b"})
		delivered := map[int]int{}
		file := r.file("x")
		type run struct {
			proto.Claim
			n int
		}
		live := map[string]*run{}
		for step := 0; r.state(id).State == proto.Running; step++ {
			if step > 5000 {
				t.Fatalf("seed %d: stuck: %+v", seed, r.state(id))
			}
			node := []string{"a", "b"}[rnd.IntN(2)]
			r.now = r.now.Add(2 * time.Second)
			r.beat("a")
			r.beat("b")
			w := live[node]
			if w == nil {
				if c, ok := r.claim(node); ok {
					live[node] = &run{Claim: c}
				}
				continue
			}
			switch x := rnd.IntN(20); {
			case x == 0: // the machine dies without a word
				delete(live, node)
			case x == 1: // the program crashes
				r.ok(ignoreGone(r.cl.Finish(ctx, w.ID, proto.Result{Error: "crash"})))
				delete(live, node)
			case x == 2: // the machine sleeps past its lease, then goes on
				r.now = r.now.Add(proto.LeaseTimeout)
			case w.n == w.Chunk.Units:
				r.ok(ignoreGone(r.cl.Finish(ctx, w.ID, proto.Result{})))
				delete(live, node)
			default:
				f := w.Chunk.Start + w.n
				err := r.cl.UploadOutput(ctx, w.ID, fmt.Sprintf("frame_%04d.png", f), w.n, file)
				if err == nil {
					err = r.cl.Ping(ctx, w.ID, proto.Ping{UnitsDone: w.n + 1})
				}
				if client.IsStatus(err, http.StatusGone) {
					delete(live, node)
					continue
				}
				r.ok(err)
				w.n++
				delivered[f]++
			}
		}
		j := r.state(id)
		if j.State != proto.Done || len(j.Outputs) != frames {
			t.Fatalf("seed %d: %s with %d files: %s", seed, j.State, len(j.Outputs), j.Error)
		}
		units := 0
		for _, c := range j.Chunks {
			units += c.Units
		}
		for f := 1; f <= frames; f++ {
			if delivered[f] != 1 {
				t.Fatalf("seed %d: frame %d delivered %d times", seed, f, delivered[f])
			}
		}
		if units != frames {
			t.Fatalf("seed %d: chunks add up to %d", seed, units)
		}
	}
}

func ignoreGone(err error) error {
	if client.IsStatus(err, http.StatusGone) {
		return nil
	}
	return err
}
