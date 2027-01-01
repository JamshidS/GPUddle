package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JamshidS/GPUddle/internal/blender"
	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/job"
	"github.com/JamshidS/GPUddle/internal/llama"
	"github.com/JamshidS/GPUddle/internal/proto"
)

var pollInterval = 2 * time.Second // shorter in tests

// pool runs one worker per GPU.
type pool struct {
	cl    *client.Client
	node  string
	cache string
	mu    sync.Mutex // one input download at a time
	// blender is nil until one is found.
	blender atomic.Pointer[blender.Runtime]
	llama   atomic.Pointer[llama.Runtime] // likewise
}

func (p *pool) work(ctx context.Context, g gpu.GPU) {
	for {
		c, ok, err := p.cl.Claim(ctx, proto.ClaimRequest{NodeID: p.node, GPU: g.UUID})
		if err == nil && ok {
			p.handle(ctx, g, c)
			continue
		}
		// Errors need no log here; the heartbeat reports a lost coordinator.
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollInterval):
		}
	}
}

func (p *pool) handle(parent context.Context, g gpu.GPU, c proto.Claim) {
	log.Printf("GPU %d: %s %d-%d started", g.Index, c.Name, c.Chunk.Start, c.Chunk.End)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var units atomic.Int64 // frames the coordinator has
	go p.keepAlive(ctx, cancel, c.ID, &units)

	begin := time.Now()
	err := p.run(ctx, g, c, &units)
	if ctx.Err() != nil {
		log.Printf("GPU %d: %s %d-%d stopped", g.Index, c.Name, c.Chunk.Start, c.Chunk.End)
		return
	}
	var res proto.Result
	if err != nil {
		res.Error = err.Error()
		log.Printf("GPU %d: %s %d-%d failed: %v", g.Index, c.Name, c.Chunk.Start, c.Chunk.End, err)
	} else {
		log.Printf("GPU %d: %s %d-%d done in %s", g.Index, c.Name, c.Chunk.Start, c.Chunk.End, time.Since(begin).Round(time.Second))
	}
	retry(ctx, func() error { return p.cl.Finish(ctx, c.ID, res) })
}

// keepAlive reports progress and cancels the work when the chunk was taken
// away or the coordinator has been gone for longer than the lease.
func (p *pool) keepAlive(ctx context.Context, cancel func(), id string, units *atomic.Int64) {
	last := time.Now()
	t := time.NewTicker(proto.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		err := p.cl.Ping(ctx, id, proto.Ping{UnitsDone: int(units.Load())})
		if err == nil {
			last = time.Now()
		} else if client.IsStatus(err, http.StatusGone) || time.Since(last) > proto.LeaseTimeout {
			cancel()
			return
		}
	}
}

// retry rides out short network failures. A reply from the coordinator is
// final; the lease bounds the rest through ctx.
func retry(ctx context.Context, f func() error) error {
	for {
		err := f()
		var se *client.StatusError
		if err == nil || ctx.Err() != nil || errors.As(err, &se) || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func (p *pool) run(ctx context.Context, g gpu.GPU, c proto.Claim, units *atomic.Int64) error {
	if c.Kind == proto.KindModel {
		return p.lend(ctx, g, c, units)
	}
	in, err := p.input(ctx, c.JobID)
	if err != nil {
		return fmt.Errorf("get input: %w", err)
	}
	work := filepath.Join(p.cache, "work", c.ID)
	out := filepath.Join(work, "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(work)

	var argv []string
	module := false
	if c.Kind == proto.KindBlender {
		b := p.blender.Load()
		if b == nil {
			return errors.New("this machine has no Blender")
		}
		module = b.Module
		device := "CUDA"
		if strings.Contains(g.Name, "RTX") {
			device = "OPTIX"
		}
		argv, err = b.RenderArgs(work, filepath.Join(in, filepath.FromSlash(c.File)), out, c.Chunk.Start, c.Chunk.End, c.Step, device)
		if err != nil {
			return err
		}
	} else {
		argv = fill(c.Argv, out, g, c)
	}
	cctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	killTree(cmd)
	cmd.Dir = in
	cmd.WaitDelay = 5 * time.Second
	// The program sees only its own GPU, whatever its settings say.
	cmd.Env = append(os.Environ(), "CUDA_DEVICE_ORDER=PCI_BUS_ID", "CUDA_VISIBLE_DEVICES="+g.UUID)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	d := &delivery{p: p, c: c, dir: out, units: units, sent: map[string]bool{}}
	// The buffer holds every frame, so a slow network never stalls the GPU.
	frames, sent := make(chan []string, c.Chunk.Units+1), make(chan error, 1)
	go func() {
		err := d.sendAll(ctx, frames)
		if err != nil {
			stop() // more frames would be lost work
		}
		sent <- err
	}()
	type end struct {
		text string
		oom  bool
	}
	ended := make(chan end, 1)
	go func() {
		text, oom := follow(pr, c.Kind, module, out, frames, stop)
		ended <- end{text, oom}
	}()
	err = cmd.Run()
	pw.Close()
	e := <-ended
	close(frames)
	// Finished frames count even if the program crashed afterwards.
	serr := <-sent
	switch {
	case e.oom:
		return fmt.Errorf("out of memory\n%s", e.text)
	case serr != nil:
		return serr
	case err != nil:
		return fmt.Errorf("%s: %w\n%s", filepath.Base(argv[0]), err, e.text)
	}
	return d.rest(ctx, e.text)
}

// delivery sends result files and remembers which ones have arrived.
type delivery struct {
	p     *pool
	c     proto.Claim
	dir   string
	units *atomic.Int64
	sent  map[string]bool
}

func (d *delivery) send(ctx context.Context, path string, unit int) error {
	rel, err := filepath.Rel(d.dir, path)
	if err != nil {
		return err
	}
	if err := retry(ctx, func() error { return d.p.cl.UploadOutput(ctx, d.c.ID, filepath.ToSlash(rel), unit, path) }); err != nil {
		return fmt.Errorf("send %s: %w", rel, err)
	}
	d.sent[path] = true
	return nil
}

// sendAll delivers finished frames in order, each as soon as it exists.
func (d *delivery) sendAll(ctx context.Context, frames <-chan []string) error {
	for files := range frames {
		if err := d.frame(ctx, files); err != nil {
			return err
		}
	}
	return nil
}

func (d *delivery) frame(ctx context.Context, files []string) error {
	n := int(d.units.Load())
	want := d.c.Chunk.Start + n*d.c.Step
	for _, f := range files {
		if got, ok := frameNumber(f); !ok || got != want {
			return fmt.Errorf("expected frame %d, blender wrote %s", want, filepath.Base(f))
		}
		if err := d.send(ctx, f, n); err != nil {
			return err
		}
	}
	n++
	// The ping makes the frame final before the next one counts.
	if err := retry(ctx, func() error { return d.p.cl.Ping(ctx, d.c.ID, proto.Ping{UnitsDone: n}) }); err != nil {
		return err
	}
	d.units.Store(int64(n))
	return nil
}

// rest checks a finished program's work and sends what is left.
func (d *delivery) rest(ctx context.Context, text string) error {
	c, out := d.c, d.dir
	// Blender can exit with 0 although it rendered nothing.
	if n := int(d.units.Load()); c.Kind == proto.KindBlender {
		if n < c.Chunk.Units {
			return fmt.Errorf("blender wrote %d of %d frames\n%s", n, c.Chunk.Units, text)
		}
		return nil
	}
	var files []string
	err := filepath.WalkDir(out, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := d.send(ctx, f, proto.WholeChunk); err != nil {
			return err
		}
	}
	return nil
}

var (
	savedLine  = regexp.MustCompile(`Saved: '(.+)'`)
	moduleDone = regexp.MustCompile(`^GPUDDLE_FRAME (-?\d+)`)
	frameDone  = regexp.MustCompile(`Time: .*\(Saving: `)
	frameFile  = regexp.MustCompile(`^frame_(-?\d+)`)
	outOfMem   = regexp.MustCompile(`(?i)out of (gpu )?memory`)
	importance = regexp.MustCompile(`(?i)error|memory|fail|traceback`)
)

func frameNumber(path string) (int, bool) {
	m := frameFile.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// follow drains the program's output and returns its last lines for error
// reports. For Blender it passes on each frame once all its files are saved.
// After running out of memory Blender may go on and save broken frames, so the
// first such message stops it.
func follow(r io.Reader, kind string, module bool, dir string, frames chan<- []string, stop func()) (string, bool) {
	var text string
	var files []string
	oom := false
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, _, err := br.ReadLine()
		if err != nil {
			return blender.Tail(text, 600), oom
		}
		if kind == proto.KindBlender && !oom {
			if outOfMem.Match(line) {
				oom = true
				stop()
			} else if m := moduleDone.FindSubmatch(line); m != nil {
				// The module announces frames itself, after saving them.
				n, _ := strconv.Atoi(string(m[1]))
				frames <- filesOf(dir, n)
			} else if m := savedLine.FindSubmatch(line); m != nil && !module {
				files = append(files, string(m[1]))
			} else if frameDone.Match(line) && len(files) > 0 {
				frames <- files
				files = nil
			}
			// Progress lines would push the real error out of the report.
			if !importance.Match(line) {
				continue
			}
		}
		text += string(line) + "\n"
		if len(text) > 16<<10 {
			text = text[len(text)-4<<10:]
		}
	}
}

// filesOf lists the result files of one frame; stereo scenes have several.
func filesOf(dir string, frame int) []string {
	entries, _ := os.ReadDir(dir)
	var files []string
	for _, e := range entries {
		if n, ok := frameNumber(e.Name()); ok && n == frame {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	return files
}

func fill(argv []string, out string, g gpu.GPU, c proto.Claim) []string {
	r := strings.NewReplacer(
		"{start}", strconv.Itoa(c.Chunk.Start), "{end}", strconv.Itoa(c.Chunk.End),
		"{step}", strconv.Itoa(c.Step), "{out}", out, "{gpu}", strconv.Itoa(g.Index))
	res := make([]string, len(argv))
	for i, a := range argv {
		res[i] = r.Replace(a)
	}
	return res
}

// input downloads and unpacks a job's files once per machine.
func (p *pool) input(ctx context.Context, jobID string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !filepath.IsLocal(jobID) {
		return "", errors.New("bad job ID")
	}
	dir := filepath.Join(p.cache, "inputs", jobID)
	if _, err := os.Stat(dir); err == nil {
		return dir, nil
	}
	tmp, zip := dir+".tmp", dir+".zip"
	defer os.Remove(zip)
	if err := retry(ctx, func() error { return p.cl.DownloadInput(ctx, jobID, zip) }); err != nil {
		return "", err
	}
	os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return "", err
	}
	if err := job.Unzip(zip, tmp); err != nil {
		return "", err
	}
	return dir, os.Rename(tmp, dir)
}

// clean removes inputs of old jobs and leftovers of a crash.
func (p *pool) clean() {
	os.RemoveAll(filepath.Join(p.cache, "work"))
	entries, _ := os.ReadDir(filepath.Join(p.cache, "inputs"))
	for _, e := range entries {
		if i, err := e.Info(); err == nil && time.Since(i.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(p.cache, "inputs", e.Name()))
		}
	}
}
