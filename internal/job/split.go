// Package job prepares work on the sending machine: it splits the range,
// packs the input and collects the results.
package job

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/JamshidS/GPUddle/internal/proto"
)

// chunksPerNode trades program start-up time against even load: a fast GPU
// takes more chunks, and a lost node costs only one.
const chunksPerNode = 4

// Share is a node's part of the work.
type Share struct {
	Node   proto.Node
	Weight int
}

// ParseSplit reads "auto", "60:40" (this machine first, two nodes only) or
// "name=60,other=40". Nodes without a share do not take part. fixed is false
// for auto, where nodes take chunks as they become free.
func ParseSplit(s, self string, nodes []proto.Node) (shares []Share, fixed bool, err error) {
	if s == "" || s == "auto" {
		for _, n := range nodes {
			shares = append(shares, Share{n, 1})
		}
		return shares, false, nil
	}
	weight := func(v string) (int, error) {
		w, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), "%"))
		if err != nil || w < 0 || w > 1_000_000 {
			return 0, fmt.Errorf("bad share %q in -split", v)
		}
		return w, nil
	}
	if a, b, ok := strings.Cut(s, ":"); ok {
		if len(nodes) != 2 || (nodes[0].NodeID != self && nodes[1].NodeID != self) {
			return nil, false, fmt.Errorf("-split %s needs this machine and exactly one other ready machine (%d ready); use name=share,name=share", s, len(nodes))
		}
		mine, other := nodes[0], nodes[1]
		if mine.NodeID != self {
			mine, other = other, mine
		}
		s = mine.NodeID + "=" + a + "," + other.NodeID + "=" + b
	}
	seen := map[string]bool{}
	for part := range strings.SplitSeq(s, ",") {
		name, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return nil, false, fmt.Errorf("bad -split %q; use auto, 60:40 or name=60,name=40", s)
		}
		w, err := weight(v)
		if err != nil {
			return nil, false, err
		}
		var found []proto.Node
		for _, n := range nodes {
			if n.NodeID == name || strings.EqualFold(n.Hostname, name) {
				found = append(found, n)
			}
		}
		if len(found) != 1 {
			return nil, false, fmt.Errorf("-split: %d ready machines are called %q; see `gpuddle status`", len(found), name)
		}
		if seen[found[0].NodeID] {
			return nil, false, fmt.Errorf("-split names %q twice", name)
		}
		seen[found[0].NodeID] = true
		if w > 0 {
			shares = append(shares, Share{found[0], w})
		}
	}
	if len(shares) == 0 {
		return nil, false, fmt.Errorf("-split gives no machine any work")
	}
	return shares, true, nil
}

// Split cuts start..end (inclusive, every step-th unit) into chunks.
func Split(start, end, step int, shares []Share, fixed bool) []proto.Chunk {
	n := (end-start)/step + 1
	var out []proto.Chunk
	cut := func(from, count, pieces int, node string) {
		size := max(1, (count+pieces-1)/pieces)
		for a := from; a < from+count; a += size {
			units := min(size, from+count-a)
			out = append(out, proto.Chunk{Start: start + a*step, End: start + (a+units-1)*step, Units: units, Node: node})
		}
	}
	if !fixed {
		cut(0, n, chunksPerNode*len(shares), "")
		return out
	}
	total, sum, from := 0, 0, 0
	for _, s := range shares {
		total += s.Weight
	}
	for _, s := range shares {
		sum += s.Weight
		// Rounding the running total keeps the counts adding up to n.
		to := (n*sum + total/2) / total
		if to > from {
			cut(from, to-from, chunksPerNode, s.Node.NodeID)
		}
		from = to
	}
	return out
}
