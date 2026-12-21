// Command humangpt is a human-in-the-loop, OpenAI-compatible mock API.
//
//	humangpt                    run the API server and TUI together
//	humangpt serve              run the API server (headless)
//	humangpt attach <url>       attach the TUI to a running server
//	humangpt rules check <file> validate a YAML rules file
//	humangpt version            print the version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/rules"
	"github.com/raydenhui/HumanGPT/internal/server"
	"github.com/raydenhui/HumanGPT/internal/store"
	"github.com/raydenhui/HumanGPT/internal/tui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// tuiRunner launches the TUI; replaced in CLI tests without a terminal.
var tuiRunner = tui.Run

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "version", "--version":
			fmt.Fprintln(stdout, "humangpt", version)
			return 0
		case "help", "-h", "--help":
			usage(stdout)
			return 0
		}
	}

	cmd := "tui"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "tui":
		return runTUI(args, stderr)
	case "serve":
		return serve(args, stdout, stderr)
	case "attach":
		return attach(args, stderr)
	case "rules":
		return runRules(args, stdout, stderr)
	case "db":
		return runDB(args, stdout, stderr)
	case "queue":
		return runQueue(args, stdout, stderr)
	case "reply":
		return runReply(args, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "humangpt: unknown command %q\n\n", cmd)
		usage(stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `HumanGPT: an OpenAI-compatible mock API answered by a human.

Usage:
  humangpt [flags]                  run the API server and TUI together
  humangpt serve [flags]            run the headless API server (for Docker or CI)
  humangpt attach [url] [flags]     attach the TUI to a running server
  humangpt queue list|show ...      inspect queued or finished requests via /api
  humangpt reply <id> [flags]       answer, discard, timeout, or error a request
  humangpt db prune [flags]         prune old finished requests from SQLite
  humangpt rules check <file>       validate a YAML rules file
  humangpt version                  print the version

Run "humangpt <command> -h" for command flags.
`)
}

// serverFlags binds the flags shared by every command that runs a server.
type serverFlags struct {
	envFile, host, db, models       string
	rulesFile, recordDir, replayDir string
	port                            int
}

func (f *serverFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.envFile, "env-file", ".env", "path to a .env file (missing is fine)")
	fs.StringVar(&f.host, "host", "", "listen address (default HOST or 127.0.0.1)")
	fs.IntVar(&f.port, "port", -1, "listen port (default PORT or 8000)")
	fs.StringVar(&f.db, "db", "", "SQLite file (default DB_PATH or the user data folder)")
	fs.StringVar(&f.models, "models", "", "models JSON file (default MODELS_CONFIG or one model, human-gpt)")
	fs.StringVar(&f.rulesFile, "rules", "", "YAML rules file (default RULES_FILE)")
	fs.StringVar(&f.recordDir, "record", "", "directory to record operator answers as JSON fixtures")
	fs.StringVar(&f.replayDir, "replay", "", "directory of recorded JSON fixtures to replay automatically")
}

func (f *serverFlags) load() (*config.Config, error) {
	cfg, err := config.Load(f.envFile, os.LookupEnv)
	if err != nil {
		return nil, err
	}
	if f.host != "" {
		cfg.Host = f.host
	}
	if f.port >= 0 {
		cfg.Port = f.port
	}
	if f.db != "" {
		cfg.DBPath = f.db
	}
	if f.models != "" {
		cfg.ModelsConfig = f.models
	}
	if f.rulesFile != "" {
		cfg.RulesFile = f.rulesFile
	}
	if f.recordDir != "" {
		cfg.RecordDir = f.recordDir
	}
	if f.replayDir != "" {
		cfg.ReplayDir = f.replayDir
	}
	return cfg, cfg.Validate()
}

func runRules(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] != "check" || strings.TrimSpace(args[1]) == "" {
		fmt.Fprintln(stderr, "Usage: humangpt rules check <file>")
		return 2
	}
	path := args[1]
	eng, err := rules.Load(path)
	if err != nil {
		fmt.Fprintln(stderr, "humangpt rules check:", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: ok (%d rules, %d auto)\n", path, eng.RuleCount(), eng.AutoCount())
	return 0
}

func runTUI(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("humangpt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var f serverFlags
	var operator string
	var noMouse bool
	f.bind(fs)
	fs.StringVar(&operator, "operator", "", "operator name shown on claims and answers")
	fs.BoolVar(&noMouse, "no-mouse", false, "disable TUI mouse capture (use terminal native selection)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := f.load()
	if err != nil {
		fmt.Fprintln(stderr, "humangpt:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srvCtx, cancelSrv := context.WithCancel(ctx)
	defer cancelSrv()

	ready := make(chan string, 1)
	srvErr := make(chan error, 1)
	go func() { srvErr <- runServer(srvCtx, cfg, io.Discard, ready) }()

	var addr string
	select {
	case addr = <-ready:
	case err := <-srvErr:
		if err != nil {
			fmt.Fprintln(stderr, "humangpt:", err)
		}
		return 1
	}

	c := client.New("http://"+localAddr(addr), cfg.OperatorToken, operator)
	tuiErr := tuiRunner(ctx, tui.Options{Client: c, ServerLabel: addr, DisableMouse: noMouse})

	cancelSrv()
	if err := <-srvErr; err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "humangpt:", err)
		return 1
	}
	if tuiErr != nil && !errors.Is(tuiErr, context.Canceled) {
		fmt.Fprintln(stderr, "humangpt:", tuiErr)
		return 1
	}
	return 0
}

func localAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "0.0.0.0" || host == "::" || host == "" {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

func serve(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var f serverFlags
	f.bind(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := f.load()
	if err != nil {
		fmt.Fprintln(stderr, "humangpt:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runServer(ctx, cfg, stdout, nil); err != nil {
		fmt.Fprintln(stderr, "humangpt:", err)
		return 1
	}
	return 0
}

func attach(args []string, stderr io.Writer) int {
	var target string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		target, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var token, operator string
	var noMouse bool
	fs.StringVar(&token, "token", os.Getenv("OPERATOR_TOKEN"), "operator token when the server requires OPERATOR_TOKEN")
	fs.StringVar(&operator, "operator", os.Getenv("HUMANGPT_OPERATOR"), "operator name shown on claims and answers")
	fs.BoolVar(&noMouse, "no-mouse", false, "disable TUI mouse capture (use terminal native selection)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if target == "" && fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	if target == "" {
		target = "http://127.0.0.1:8000"
	}
	if !strings.Contains(target, "://") {
		target = "http://" + target
	}

	c := client.New(target, token, operator)
	checkCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, err := c.Meta(checkCtx)
	cancel()
	if err != nil {
		fmt.Fprintf(stderr, "humangpt attach %s: %v\n", target, err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := tuiRunner(ctx, tui.Options{Client: c, ServerLabel: target, DisableMouse: noMouse}); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "humangpt:", err)
		return 1
	}
	return 0
}

// runServer serves until ctx ends. ready, when set, receives the bound
// address once the listener is open (port 0 picks a free port).
func runServer(ctx context.Context, cfg *config.Config, stdout io.Writer, ready chan<- string) error {
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	srv, err := server.New(cfg, st, version)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		return err
	}
	addr := ln.Addr().String()

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}

	banner(stdout, cfg, addr)
	if ready != nil {
		ready <- addr
	}

	errc := make(chan error, 1)
	go func() { errc <- httpServer.Serve(ln) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	// Release parked clients with a 503 first, then give their handlers a
	// moment to write it before cancelling long-lived streams.
	srv.Shutdown()
	go func() {
		time.Sleep(250 * time.Millisecond)
		cancelBase()
	}()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

func banner(w io.Writer, cfg *config.Config, addr string) {
	mode := "any key accepted"
	if cfg.APIKey != "" {
		mode = "OPENAI_API_KEY required"
	}
	fmt.Fprintf(w, "HumanGPT %s listening on http://%s\n", version, addr)
	fmt.Fprintf(w, "  OpenAI-compatible API : http://%s/v1  (%s)\n", addr, mode)
	fmt.Fprintf(w, "  Operator API          : http://%s/api\n", addr)
	fmt.Fprintf(w, "  Database              : %s\n", cfg.DBPath)
	if !cfg.Loopback() && cfg.OperatorToken == "" {
		fmt.Fprintln(w, "  WARNING: listening beyond localhost without OPERATOR_TOKEN; anyone who can reach this port can answer requests.")
	}
}
