package coordinator

import (
	"context"
	"testing"
	"time"

	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/proto"
)

func modelJob(t *testing.T, cl *client.Client) proto.Job {
	t.Helper()
	ctx := context.Background()
	for _, n := range []string{"a", "b"} {
		if err := cl.Heartbeat(ctx, proto.Heartbeat{NodeID: n, Hostname: n}); err != nil {
			t.Fatal(err)
		}
	}
	j, err := cl.CreateJob(ctx, proto.JobSpec{Name: "m", Kind: proto.KindModel, Host: "a", Step: 1, Nodes: []string{"a", "b"},
		Chunks: []proto.Chunk{{Units: 1, Node: "a"}, {Start: 1, End: 1, Units: 1, Node: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestModelLosesAPart(t *testing.T) {
	_, cfg := start(t)
	cl, ctx := client.New(cfg), context.Background()
	j := modelJob(t, cl)
	a, ok, err := cl.Claim(ctx, proto.ClaimRequest{NodeID: "a", GPU: "0"})
	if err != nil || !ok || a.Host != "a" || a.Chunk.Node != "a" {
		t.Fatalf("claim %+v %v %v", a, ok, err)
	}
	// b's part is never given to a, even if a has another free GPU.
	if _, ok, _ := cl.Claim(ctx, proto.ClaimRequest{NodeID: "a", GPU: "1"}); ok {
		t.Fatal("a took b's part")
	}
	b, ok, err := cl.Claim(ctx, proto.ClaimRequest{NodeID: "b", GPU: "0"})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := cl.Finish(ctx, b.ID, proto.Result{Error: "boom"}); err != nil {
		t.Fatal(err)
	}
	if j, err = cl.Job(ctx, j.ID); err != nil || j.State != proto.Failed || j.Error != "b: boom" {
		t.Fatalf("job %+v %v", j, err)
	}
	if err := cl.Ping(ctx, a.ID, proto.Ping{}); !client.IsStatus(err, 410) {
		t.Errorf("a still holds its GPU: %v", err)
	}
}

func TestModelWithoutSenderIsDropped(t *testing.T) {
	c, cfg := start(t)
	now := time.Now()
	c.now = func() time.Time { return now }
	cl, ctx := client.New(cfg), context.Background()
	j := modelJob(t, cl)
	now = now.Add(proto.LeaseTimeout - time.Second)
	if _, err := cl.Job(ctx, j.ID); err != nil { // the sender is alive
		t.Fatal(err)
	}
	now = now.Add(proto.LeaseTimeout - time.Second)
	if js, _ := cl.Jobs(ctx); len(js) != 1 {
		t.Fatal("dropped although the sender asked")
	}
	now = now.Add(2 * time.Second)
	if js, _ := cl.Jobs(ctx); len(js) != 0 {
		t.Fatal("kept although the sender is gone")
	}
}
