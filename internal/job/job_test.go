package job

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"github.com/JamshidS/GPUddle/internal/proto"
)

func node(id, host string) proto.Node {
	return proto.Node{Heartbeat: proto.Heartbeat{NodeID: id, Hostname: host}}
}

// perNode also checks that the chunks cover the range once, in order.
func perNode(t *testing.T, chunks []proto.Chunk, start, end, step int) map[string]int {
	t.Helper()
	got, next := map[string]int{}, start
	for _, c := range chunks {
		if c.Start != next || c.Units != (c.End-c.Start)/step+1 || c.Units < 1 {
			t.Fatalf("bad chunk %+v, want start %d", c, next)
		}
		next = c.End + step
		got[c.Node] += c.Units
	}
	if last := next - step; last > end || last+step <= end {
		t.Fatalf("range ends at %d, want %d", last, end)
	}
	return got
}

func TestSplit(t *testing.T) {
	nodes := []proto.Node{node("a", "alpha"), node("b", "beta")}
	for _, tc := range []struct {
		split            string
		start, end, step int
		a, b             int
	}{
		{"50:50", 1, 100, 1, 50, 50},
		{"40:60", 1, 100, 1, 60, 40}, // this machine is b
		{"ALPHA=60,beta=40", 1, 10, 1, 6, 4},
		{"alpha=100", 5, 7, 1, 3, 0},
		{"50:50", 1, 1, 1, 1, 0},
		{"50:50", 0, 99, 3, 17, 17},
		{"1:2", -5, 5, 1, 0, 0},
	} {
		shares, fixed, err := ParseSplit(tc.split, "b", nodes)
		if err != nil || !fixed {
			t.Fatalf("%s: fixed=%v err=%v", tc.split, fixed, err)
		}
		got := perNode(t, Split(tc.start, tc.end, tc.step, shares, fixed), tc.start, tc.end, tc.step)
		if tc.a+tc.b > 1 && (got["a"] != tc.a || got["b"] != tc.b) {
			t.Errorf("%s: got %v", tc.split, got)
		}
	}
	shares, fixed, err := ParseSplit("auto", "b", nodes)
	if err != nil || fixed {
		t.Fatal(fixed, err)
	}
	chunks := Split(1, 100, 1, shares, fixed)
	if got := perNode(t, chunks, 1, 100, 1); got[""] != 100 || len(chunks) != 8 {
		t.Errorf("auto: %d chunks, %v", len(chunks), got)
	}
	for _, bad := range []string{"60", "x:y", "nobody=1", "alpha=0", "alpha=1,alpha=2", "-1:2"} {
		if _, _, err := ParseSplit(bad, "b", nodes); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestZipRoundTripAndUnsafeEntry(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	os.WriteFile(filepath.Join(src, "sub", "a b.txt"), []byte("hi"), 0o644)
	z := filepath.Join(dir, "x.zip")
	if err := Zip(src, z); err != nil {
		t.Fatal(err)
	}
	if err := Unzip(z, filepath.Join(dir, "dst")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "dst", "sub", "a b.txt")); string(b) != "hi" {
		t.Fatalf("got %q", b)
	}

	f, _ := os.Create(z)
	zw := zip.NewWriter(f)
	zw.Create("../evil")
	zw.Close()
	f.Close()
	if err := Unzip(z, filepath.Join(dir, "dst")); err == nil {
		t.Fatal("unsafe entry accepted")
	}
}
