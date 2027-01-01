package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JamshidS/GPUddle/internal/blender"
	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/config"
	"github.com/JamshidS/GPUddle/internal/job"
	"github.com/JamshidS/GPUddle/internal/proto"
)

func connect() (*client.Client, string, error) {
	cfg, err := config.LoadClient()
	if err != nil {
		return nil, "", err
	}
	id, err := config.NodeID()
	return client.New(cfg), id, err
}

// readyNodes lists online machines with a GPU that pass the filter.
func readyNodes(ctx context.Context, cl *client.Client, ok func(proto.Node) bool) ([]proto.Node, error) {
	all, err := cl.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	nodes := slices.DeleteFunc(all, func(n proto.Node) bool { return !n.Online || len(n.GPUs) == 0 || !ok(n) })
	if len(nodes) == 0 {
		return nil, errors.New("no machine is ready for this job; see `gpuddle status`")
	}
	return nodes, nil
}

func minor(version string) string {
	p := strings.SplitN(version, ".", 3)
	return strings.Join(p[:min(2, len(p))], ".")
}

// sameBlender refuses machines whose Blender would render differently.
func sameBlender(mine string, shares []job.Share) error {
	for _, s := range shares {
		n := s.Node
		if minor(n.Blender) != minor(mine) {
			return fmt.Errorf("this machine has Blender %s but %s has %s; install the same version, or leave it out with -split",
				mine, n.Hostname, n.Blender)
		}
		if n.Blender != mine {
			fmt.Printf("warning: this machine has Blender %s, %s has %s\n", mine, n.Hostname, n.Blender)
		}
	}
	return nil
}

func runRender(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("render", flag.ExitOnError)
	start := fl.Int("s", 0, "first frame (default: from the scene)")
	end := fl.Int("e", 0, "last frame (default: from the scene)")
	split := fl.String("split", "auto", "auto, 60:40 (this machine first) or name=60,name=40")
	out := fl.String("o", "", "result folder (default: next to the .blend file)")
	video := fl.Bool("video", false, "also join the frames into an MP4 (needs ffmpeg)")
	fl.Usage = func() {
		fmt.Fprintln(fl.Output(), "usage: gpuddle render <file.blend> [options]")
		fl.PrintDefaults()
	}
	// Accept the file before or after the options.
	fl.Parse(args)
	blend := fl.Arg(0)
	if blend == "" {
		fl.Usage()
		return errors.New("no .blend file given")
	}
	fl.Parse(fl.Args()[1:])
	if fl.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fl.Arg(0))
	}
	set := map[string]bool{}
	fl.Visit(func(f *flag.Flag) { set[f.Name] = true })

	blend, err := filepath.Abs(blend)
	if err != nil {
		return err
	}
	if _, err := os.Stat(blend); err != nil {
		return err
	}
	if *video {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			return errors.New("-video needs ffmpeg on this machine")
		}
	}
	bl, err := blender.Find(ctx)
	if err != nil {
		return err
	}
	cl, self, err := connect()
	if err != nil {
		return err
	}
	nodes, err := readyNodes(ctx, cl, func(n proto.Node) bool { return n.Blender != "" })
	if err != nil {
		return err
	}
	all, err := cl.Nodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range all {
		if n.Online && n.Blender == "" {
			fmt.Printf("note: %s does not take part, it has no Blender\n", n.Hostname)
		}
	}
	shares, fixed, err := job.ParseSplit(*split, self, nodes)
	if err != nil {
		return err
	}
	if err := sameBlender(bl.Version, shares); err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "gpuddle-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	fmt.Println("Packing the scene with its textures...")
	packed, info, err := bl.Pack(ctx, blend, tmp)
	if err != nil {
		return err
	}
	for _, w := range info.Warnings {
		fmt.Println("warning:", w)
	}
	if len(info.External) > 0 {
		fmt.Printf("warning: %d files could not be packed and may be missing on other machines:\n  %s\n",
			len(info.External), strings.Join(info.External[:min(5, len(info.External))], "\n  "))
	}
	if set["s"] {
		info.Start = *start
	}
	if set["e"] {
		info.End = *end
	}
	if info.End < info.Start {
		return fmt.Errorf("last frame %d is before first frame %d", info.End, info.Start)
	}
	if *video && info.Step != 1 {
		return fmt.Errorf("-video needs frame step 1; the scene uses %d", info.Step)
	}
	name := strings.TrimSuffix(filepath.Base(blend), filepath.Ext(blend))
	dir, err := resultDir(*out, filepath.Join(filepath.Dir(blend), name+"-render"))
	if err != nil {
		return err
	}
	fmt.Printf("%s: frames %d-%d, %s\n", name, info.Start, info.End, info.Engine)
	spec := proto.JobSpec{Name: name, Kind: proto.KindBlender, File: filepath.Base(packed), Step: info.Step}
	if err := submit(ctx, cl, spec, shares, fixed, info.Start, info.End, packed, dir); err != nil {
		return err
	}
	if *video {
		return joinVideo(ctx, dir, filepath.Join(dir, name+".mp4"), info)
	}
	return nil
}

func runCommand(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("run", flag.ExitOnError)
	start := fl.Int("s", 1, "first number")
	end := fl.Int("e", 1, "last number")
	split := fl.String("split", "auto", "auto, 60:40 (this machine first) or name=60,name=40")
	input := fl.String("i", "", "file or folder to send; the command runs inside it")
	out := fl.String("o", "gpuddle-result", "result folder")
	fl.Usage = func() {
		fmt.Fprintln(fl.Output(), "usage: gpuddle run [options] -- <command> with {start} {end} {out} {gpu}")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	if fl.NArg() == 0 {
		fl.Usage()
		return errors.New("no command given")
	}
	if *end < *start {
		return errors.New("-e is smaller than -s")
	}
	cl, self, err := connect()
	if err != nil {
		return err
	}
	nodes, err := readyNodes(ctx, cl, func(proto.Node) bool { return true })
	if err != nil {
		return err
	}
	shares, fixed, err := job.ParseSplit(*split, self, nodes)
	if err != nil {
		return err
	}
	dir, err := resultDir(*out, "")
	if err != nil {
		return err
	}
	spec := proto.JobSpec{Name: filepath.Base(fl.Arg(0)), Kind: proto.KindCommand, Argv: fl.Args(), Step: 1}
	return submit(ctx, cl, spec, shares, fixed, *start, *end, *input, dir)
}

// resultDir uses the given folder, or the first unused variant of def.
func resultDir(given, def string) (string, error) {
	if given != "" {
		return filepath.Abs(given)
	}
	dir := def
	for i := 2; ; i++ {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return dir, nil
		} else if err != nil {
			return "", err
		}
		dir = def + "-" + strconv.Itoa(i)
	}
}

// submit splits and sends a job, then waits for its results.
func submit(ctx context.Context, cl *client.Client, spec proto.JobSpec, shares []job.Share, fixed bool, start, end int, input, dir string) error {
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	spec.Sender = host
	spec.Chunks = job.Split(start, end, spec.Step, shares, fixed)
	for _, s := range shares {
		spec.Nodes = append(spec.Nodes, s.Node.NodeID)
		units := 0
		for _, c := range spec.Chunks {
			if c.Node == s.Node.NodeID {
				units += c.Units
			}
		}
		if fixed {
			fmt.Printf("  %s: %d\n", s.Node.Hostname, units)
		} else {
			fmt.Printf("  %s: takes work as it becomes free\n", s.Node.Hostname)
		}
	}
	zip, err := os.CreateTemp("", "gpuddle-*.zip")
	if err != nil {
		return err
	}
	zip.Close()
	defer os.Remove(zip.Name())
	if err := job.Zip(input, zip.Name()); err != nil {
		return err
	}
	j, err := cl.CreateJob(ctx, spec)
	if err != nil {
		return err
	}
	fmt.Printf("Sending job %s...\n", j.ID)
	if err := cl.UploadInput(ctx, j.ID, zip.Name()); err != nil {
		cancelJob(cl, j.ID)
		return err
	}
	return collect(ctx, cl, j.ID, dir)
}

func cancelJob(cl *client.Client, id string) {
	// The caller's context is usually cancelled by now.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cl.DeleteJob(ctx, id); err != nil && !client.IsStatus(err, http.StatusNotFound) {
		fmt.Fprintf(os.Stderr, "could not cancel job %s: %v\n", id, err)
	}
}

// collect downloads results while the job runs. Ctrl+C cancels the job; a lost
// connection does not, so `gpuddle fetch` can resume.
func collect(ctx context.Context, cl *client.Client, id, dir string) error {
	got, warned, last := map[string]bool{}, 0, ""
	lastOK := time.Now()
	for {
		j, err := cl.Job(ctx, id)
		if err == nil {
			lastOK = time.Now()
			for _, w := range j.Warnings[min(warned, len(j.Warnings)):] {
				fmt.Println("warning:", w)
			}
			warned = len(j.Warnings)
			if line := progress(j); line != last {
				fmt.Println(line)
				last = line
			}
			for name := range j.Outputs {
				if got[name] {
					continue
				}
				local := filepath.FromSlash(name)
				if !filepath.IsLocal(local) {
					return fmt.Errorf("unsafe result name %q", name)
				}
				if err = cl.DownloadOutput(ctx, id, name, filepath.Join(dir, local)); err != nil {
					break
				}
				got[name] = true
			}
		}
		switch {
		case ctx.Err() != nil:
			cancelJob(cl, id)
			return fmt.Errorf("job %s cancelled", id)
		case client.IsStatus(err, http.StatusNotFound):
			return fmt.Errorf("job %s is gone: it was cancelled or the coordinator restarted", id)
		case err != nil:
			if time.Since(lastOK) > 2*time.Minute {
				return fmt.Errorf("lost the coordinator: %w\nThe job may still run. Collect it later with: gpuddle fetch %s %q", err, id, dir)
			}
		case j.State == proto.Failed && len(got) == len(j.Outputs):
			cancelJob(cl, id)
			var missing []string
			for _, c := range j.Chunks {
				if c.State != proto.Done {
					missing = append(missing, fmt.Sprintf("%d-%d", c.Start+c.UnitsDone, c.End))
				}
			}
			return fmt.Errorf("job failed: %s\n%d finished files are in %s\nmissing: %s (send only these again with -s and -e, and the same -o)",
				j.Error, len(got), dir, strings.Join(missing, ", "))
		case j.State == proto.Done && len(got) == len(j.Outputs):
			fmt.Printf("Done in %s: %d files in %s\n%s", time.Since(j.Created).Round(time.Second), len(got), dir, summary(j))
			cancelJob(cl, id) // everything is here; free the space
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func counts(j proto.Job) (done, total int, byNode map[string]int, names []string) {
	byNode = map[string]int{}
	for _, c := range j.Chunks {
		total += c.Units
		done += c.UnitsDone
		if c.RunsOn != "" {
			if _, ok := byNode[c.RunsOn]; !ok {
				names = append(names, c.RunsOn)
			}
			byNode[c.RunsOn] += c.UnitsDone
		}
	}
	slices.Sort(names)
	return
}

func progress(j proto.Job) string {
	done, total, by, names := counts(j)
	s := fmt.Sprintf("%3d%%  %d/%d", done*100/max(total, 1), done, total)
	for _, n := range names {
		s += fmt.Sprintf("  %s: %d", n, by[n])
	}
	return s
}

func summary(j proto.Job) string {
	_, total, by, names := counts(j)
	var s string
	for _, n := range names {
		s += fmt.Sprintf("  %s did %d of %d (%.0f%%)\n", n, by[n], total, math.Round(float64(by[n])*100/float64(max(total, 1))))
	}
	return s
}

func joinVideo(ctx context.Context, dir, out string, info blender.SceneInfo) error {
	first, err := filepath.Glob(filepath.Join(dir, fmt.Sprintf("frame_%04d.*", info.Start)))
	if err != nil {
		return err
	}
	if len(first) != 1 {
		return fmt.Errorf("-video: found %d files for frame %d", len(first), info.Start)
	}
	// ffmpeg reads % in the folder name as a pattern, so run it inside.
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-y", "-framerate", strconv.FormatFloat(info.FPS, 'f', -1, 64),
		"-start_number", strconv.Itoa(info.Start), "-i", "frame_%04d"+filepath.Ext(first[0]),
		"-frames:v", strconv.Itoa(info.End-info.Start+1),
		"-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2", "-c:v", "libx264", "-crf", "16", "-pix_fmt", "yuv420p", "-movflags", "+faststart", out)
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the frames are in %s, but ffmpeg failed: %w\n%s", dir, err, b)
	}
	fmt.Println("Video:", out)
	return nil
}

func runJobs(ctx context.Context) error {
	cl, _, err := connect()
	if err != nil {
		return err
	}
	jobs, err := cl.Jobs(ctx)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		fmt.Println("No jobs.")
	}
	for _, j := range jobs {
		fmt.Printf("%s  %-9s  %s from %s  %s\n", j.ID, j.State, j.Name, j.Sender, progress(j))
	}
	return nil
}

func runFetch(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return errors.New("usage: gpuddle fetch <job> <folder>")
	}
	cl, _, err := connect()
	if err != nil {
		return err
	}
	return collect(ctx, cl, args[0], args[1])
}

func runCancel(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: gpuddle cancel <job>")
	}
	cl, _, err := connect()
	if err != nil {
		return err
	}
	return cl.DeleteJob(ctx, args[0])
}
