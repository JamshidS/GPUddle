package coordinator

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/config"
	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/proto"
)

func start(t *testing.T) (*Coordinator, config.Client) {
	t.Helper()
	id, err := config.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := id.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	c := New(id.Token, t.TempDir())
	srv := httptest.NewUnstartedServer(c.Handler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	cfg, err := id.ClientFor(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// Go through the join code, as a real second machine would.
	cfg, err = config.ParseJoinCode(cfg.JoinCode())
	if err != nil {
		t.Fatal(err)
	}
	return c, cfg
}

func TestNodesAppearAndGoOffline(t *testing.T) {
	c, cfg := start(t)
	now := time.Now()
	c.now = func() time.Time { return now }
	cl, ctx := client.New(cfg), context.Background()

	for _, hb := range []proto.Heartbeat{
		{NodeID: "2", Hostname: "pc-b", GPUs: []gpu.GPU{{Name: "RTX 4060"}, {Index: 1, Name: "RTX 4060"}}},
		{NodeID: "1", Hostname: "pc-a", GPUs: []gpu.GPU{{Name: "RTX 4070"}}},
	} {
		if err := cl.Heartbeat(ctx, hb); err != nil {
			t.Fatal(err)
		}
	}
	nodes, err := cl.Nodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 || nodes[0].Hostname != "pc-a" || len(nodes[1].GPUs) != 2 || !nodes[0].Online {
		t.Fatalf("unexpected nodes: %+v", nodes)
	}

	now = now.Add(proto.OfflineAfter + time.Second)
	if err := cl.Heartbeat(ctx, proto.Heartbeat{NodeID: "1", Hostname: "pc-a"}); err != nil {
		t.Fatal(err)
	}
	if nodes, err = cl.Nodes(ctx); err != nil {
		t.Fatal(err)
	}
	if !nodes[0].Online || nodes[1].Online {
		t.Fatalf("want pc-a online and pc-b offline: %+v", nodes)
	}
}

func TestRejectsWrongToken(t *testing.T) {
	_, cfg := start(t)
	cfg.Token = "wrong"
	if _, err := client.New(cfg).Nodes(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("want 401, got %v", err)
	}
}

func TestClientRejectsImpostorCertificate(t *testing.T) {
	_, cfg := start(t)
	cfg.Fingerprint = strings.Repeat("0", 64)
	if _, err := client.New(cfg).Nodes(context.Background()); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("want a pinning error, got %v", err)
	}
}
