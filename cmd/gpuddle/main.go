// Command gpuddle shares the GPUs of several machines on a private network.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/JamshidS/GPUddle/internal/agent"
	"github.com/JamshidS/GPUddle/internal/client"
	"github.com/JamshidS/GPUddle/internal/config"
	"github.com/JamshidS/GPUddle/internal/coordinator"
	"github.com/JamshidS/GPUddle/internal/gpu"
	"github.com/JamshidS/GPUddle/internal/proto"
	"github.com/JamshidS/GPUddle/internal/ui"
)

const usage = `gpuddle - pool the GPUs of several machines

  gpuddle up            start everything this machine needs, including the panel
  gpuddle join <code>   connect this machine to a cluster
  gpuddle status        show every node and GPU in the cluster
  gpuddle gpus          show local GPUs only

  gpuddle render <file.blend> [-s 1] [-e 250] [-split auto|60:40] [-o folder] [-video]
                      render on all machines and collect the frames here
  gpuddle run [-s 1] [-e 10] [-split ...] [-i input] [-o folder] -- <command>
                      run any command in parts; {start} {end} {out} {gpu} are filled in
  gpuddle model [-port 8080] [-split ...] <file.gguf> [-- llama-server options]
                      run one language model on the GPUs of all machines
  gpuddle jobs          list jobs
  gpuddle cancel <job>  stop a job
  gpuddle fetch <job> <folder>
                      collect a job whose sender lost its connection

Single parts, if you want to run them separately:
  gpuddle server [-listen :7337] [-advertise host:port]
                      run the coordinator and print the join code
  gpuddle agent         share this machine's GPUs
  gpuddle ui [-port 7338]
                      open a web panel on this machine only
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch args := os.Args[2:]; os.Args[1] {
	case "up":
		err = runUp(ctx)
	case "server":
		err = runServer(ctx, args)
	case "join":
		err = runJoin(ctx, args)
	case "agent":
		err = runAgent(ctx)
	case "status":
		err = runStatus(ctx)
	case "ui":
		err = runUI(ctx, args)
	case "gpus":
		err = runGPUs(ctx)
	case "render":
		err = runRender(ctx, args)
	case "run":
		err = runCommand(ctx, args)
	case "model":
		err = runModel(ctx, args)
	case "jobs":
		err = runJobs(ctx)
	case "fetch":
		err = runFetch(ctx, args)
	case "cancel":
		err = runCancel(ctx, args)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("unknown command %q\n\n%s", os.Args[1], usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// runUp runs the agent and the panel, plus the coordinator unless this machine
// has joined another machine's cluster. If one part fails, all stop.
func runUp(ctx context.Context) error {
	id, err := config.LoadOrCreateServer()
	if err != nil {
		return err
	}
	own, err := id.ClientFor("")
	if err != nil {
		return err
	}
	parts := []func(context.Context) error{runAgent, func(ctx context.Context) error { return runUI(ctx, nil) }}
	if cur, err := config.LoadClient(); err == nil && cur.Fingerprint != own.Fingerprint {
		fmt.Printf("Using the coordinator at %s\n", cur.Addr)
	} else {
		serve, err := prepareServer(nil)
		if err != nil {
			return err
		}
		parts = append(parts, serve)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, len(parts))
	for _, p := range parts {
		go func() { errs <- p(ctx) }()
	}
	var first error
	for range parts {
		if err := <-errs; err != nil && first == nil {
			first = err
		}
		cancel()
	}
	return first
}

func runServer(ctx context.Context, args []string) error {
	serve, err := prepareServer(args)
	if err != nil {
		return err
	}
	return serve(ctx)
}

// prepareServer opens the port and writes this machine's client config, so the
// agent and the panel can start as soon as it returns.
func prepareServer(args []string) (func(context.Context) error, error) {
	fl := flag.NewFlagSet("server", flag.ExitOnError)
	listen := fl.String("listen", ":7337", "address to listen on")
	advertise := fl.String("advertise", "", "host:port other machines use (default: detected)")
	fl.Parse(args)

	id, err := config.LoadOrCreateServer()
	if err != nil {
		return nil, err
	}
	cert, err := id.Certificate()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return nil, err
	}
	if *advertise == "" {
		if *advertise, err = detectAddr(ln.Addr().(*net.TCPAddr)); err != nil {
			return nil, fmt.Errorf("cannot detect the LAN address, pass -advertise host:port: %w", err)
		}
	}
	self, err := id.ClientFor(*advertise)
	if err != nil {
		return nil, err
	}
	// Let the coordinator machine use `agent` and `status` right away, but
	// never silently replace its membership of another cluster.
	if cur, err := config.LoadClient(); err == nil && cur.Fingerprint != self.Fingerprint {
		log.Printf("this machine belongs to another cluster (%s); leaving that as is", cur.Addr)
	} else if err := config.SaveClient(self); err != nil {
		return nil, err
	}
	fmt.Printf("Coordinator at %s\n\nOn each other machine run (the code is a secret):\n\n  gpuddle join %s\n  gpuddle up\n\n", *advertise, self.JoinCode())

	cache, err := config.CacheDir()
	if err != nil {
		return nil, err
	}
	// Jobs live in memory, so files of an earlier run have no owner.
	jobs := filepath.Join(cache, "jobs")
	if err := os.RemoveAll(jobs); err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler:           coordinator.New(id.Token, jobs).Handler(),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 10 * time.Second,
	}
	return func(ctx context.Context) error {
		return serve(ctx, srv, func() error { return srv.ServeTLS(ln, "", "") })
	}, nil
}

// serve runs start until ctx is cancelled, then lets open requests finish.
func serve(ctx context.Context, srv *http.Server, start func() error) error {
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	if err := start(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runUI(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("ui", flag.ExitOnError)
	port := fl.Int("port", 7338, "local port")
	fl.Parse(args)
	cfg, err := config.LoadClient()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	host := ln.Addr().String()
	fmt.Printf("Panel: http://%s  (Ctrl+C to stop)\n", host)
	srv := &http.Server{Handler: ui.Handler(client.New(cfg), host), ReadHeaderTimeout: 10 * time.Second}
	return serve(ctx, srv, func() error { return srv.Serve(ln) })
}

// detectAddr finds the address other machines should dial. Connecting a UDP
// socket only picks a route; no packet is sent.
func detectAddr(l *net.TCPAddr) (string, error) {
	if !l.IP.IsUnspecified() {
		return l.String(), nil
	}
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return "", err
	}
	defer c.Close()
	return (&net.TCPAddr{IP: c.LocalAddr().(*net.UDPAddr).IP, Port: l.Port}).String(), nil
}

func runJoin(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: gpuddle join <code>")
	}
	cfg, err := config.ParseJoinCode(args[0])
	if err != nil {
		return err
	}
	if _, err := client.New(cfg).Nodes(ctx); err != nil {
		return fmt.Errorf("cannot reach the coordinator at %s: %w", cfg.Addr, err)
	}
	if err := config.SaveClient(cfg); err != nil {
		return err
	}
	fmt.Printf("Joined %s. Run `gpuddle up` to share this machine's GPUs.\n", cfg.Addr)
	return nil
}

func runAgent(ctx context.Context) error {
	cfg, err := config.LoadClient()
	if err != nil {
		return err
	}
	id, err := config.NodeID()
	if err != nil {
		return err
	}
	return agent.Run(ctx, client.New(cfg), id)
}

func runStatus(ctx context.Context) error {
	cfg, err := config.LoadClient()
	if err != nil {
		return err
	}
	nodes, err := client.New(cfg).Nodes(ctx)
	if err != nil {
		return err
	}
	printStatus(os.Stdout, nodes)
	return nil
}

func printStatus(out io.Writer, nodes []proto.Node) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NODE\tSTATE\tRTT\tGPU\tVRAM FREE/TOTAL\tUTIL\tTEMP\tTOOLS")
	var online, gpus, free, total int
	for _, n := range nodes {
		state, rtt := "offline", "-"
		if n.Online {
			state = "online"
			online++
			if n.RTTMs > 0 {
				rtt = fmt.Sprintf("%.1f ms", n.RTTMs)
			}
		}
		tools := strings.Join(n.Tools, ",")
		if n.Blender != "" {
			tools += " (Blender " + n.Blender + ")"
		}
		if n.Llama != "" {
			tools += " (llama.cpp " + n.Llama + ")"
		}
		if len(n.GPUs) == 0 {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t-\t-\t-\t%s\n", n.Hostname, state, rtt, "none", tools)
		}
		for _, g := range n.GPUs {
			fmt.Fprintf(w, "%s\t%s\t%s\t%d: %s\t%s / %.1f GB\t%s\t%s\t%s\n", n.Hostname, state, rtt, g.Index,
				strings.TrimPrefix(g.Name, "NVIDIA GeForce "), gb(g.MemFreeMiB), float64(g.MemTotalMiB)/1024,
				sensor(g.UtilPercent, "%"), sensor(g.TempC, "°C"), tools)
			if n.Online {
				gpus++
				free += max(g.MemFreeMiB, 0)
				total += g.MemTotalMiB
			}
		}
	}
	w.Flush()
	for _, n := range nodes {
		if n.Error != "" {
			fmt.Fprintf(out, "! %s: %s\n", n.Hostname, n.Error)
		}
	}
	fmt.Fprintf(out, "\n%d/%d nodes online, %d GPUs, %.1f / %.1f GB VRAM free\n", online, len(nodes), gpus, float64(free)/1024, float64(total)/1024)
}

func gb(mib int) string {
	if mib < 0 {
		return "?"
	}
	return fmt.Sprintf("%.1f", float64(mib)/1024)
}

func sensor(v int, unit string) string {
	if v < 0 {
		return "?"
	}
	return fmt.Sprintf("%d%s", v, unit)
}

func runGPUs(ctx context.Context) error {
	gpus, err := gpu.Discover(ctx)
	if err != nil {
		return err
	}
	if len(gpus) == 0 {
		fmt.Println("No NVIDIA GPU found (nvidia-smi is not installed).")
	}
	for _, g := range gpus {
		fmt.Printf("%d: %s, %s / %.1f GB VRAM free, driver %s\n", g.Index, g.Name, gb(g.MemFreeMiB), float64(g.MemTotalMiB)/1024, g.Driver)
	}
	return nil
}
