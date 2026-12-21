package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/tui"
)

func TestVersionAndHelp(t *testing.T) {
	var out, errb bytes.Buffer
	if run([]string{"version"}, &out, &errb) != 0 || !strings.Contains(out.String(), "humangpt dev") {
		t.Fatalf("%q", out.String())
	}
	out.Reset()
	if run([]string{"--version"}, &out, &errb) != 0 || !strings.Contains(out.String(), "humangpt dev") {
		t.Fatalf("--version: %q", out.String())
	}
	out.Reset()
	if run([]string{"help"}, &out, &errb) != 0 || !strings.Contains(out.String(), "humangpt attach") {
		t.Fatalf("%q", out.String())
	}
	if run([]string{"nope"}, &out, &errb) != 2 || !strings.Contains(errb.String(), "unknown command") {
		t.Fatalf("%q", errb.String())
	}
}

func TestServeRejectsBadConfig(t *testing.T) {
	t.Setenv("MOCK_STREAM_MODE", "fast")
	var out, errb bytes.Buffer
	if code := run([]string{"serve", "--env-file", filepath.Join(t.TempDir(), "none")}, &out, &errb); code != 1 {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(errb.String(), "MOCK_STREAM_MODE") {
		t.Fatalf("%q", errb.String())
	}
	if code := run([]string{"serve", "--bogus"}, &out, &errb); code != 2 {
		t.Fatalf("bad flag code %d", code)
	}
}

func TestFlagsOverrideConfig(t *testing.T) {
	f := serverFlags{
		envFile:   filepath.Join(t.TempDir(), "none"),
		host:      "0.0.0.0",
		port:      9999,
		db:        "/tmp/x.db",
		models:    "m.json",
		rulesFile: "rules.yaml",
		recordDir: "rec",
		replayDir: "rep",
	}
	cfg, err := f.load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "0.0.0.0" || cfg.Port != 9999 || cfg.DBPath != "/tmp/x.db" || cfg.ModelsConfig != "m.json" ||
		cfg.RulesFile != "rules.yaml" || cfg.RecordDir != "rec" || cfg.ReplayDir != "rep" {
		t.Fatalf("%+v", cfg)
	}
}

func TestRulesCheckCLI(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.yaml")
	if err := os.WriteFile(good, []byte(`
unmatched: wait
rules:
  - name: ping
    mode: auto
    match:
      user_regex: "^ping$"
    reply:
      text: pong
`), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("bogus_field: 123\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if code := run([]string{"rules", "check", good}, &out, &errb); code != 0 || !strings.Contains(out.String(), "ok (1 rules, 1 auto)") {
		t.Fatalf("good rules check: code=%d out=%q err=%q", code, out.String(), errb.String())
	}

	out.Reset()
	errb.Reset()
	if code := run([]string{"rules", "check", bad}, &out, &errb); code != 1 {
		t.Fatalf("bad rules check: code=%d err=%q", code, errb.String())
	}

	out.Reset()
	errb.Reset()
	if code := run([]string{"rules"}, &out, &errb); code != 2 {
		t.Fatalf("missing subcommand code=%d", code)
	}
}

func TestDefaultRunsServerAndTUI(t *testing.T) {
	orig := tuiRunner
	t.Cleanup(func() { tuiRunner = orig })

	for _, args := range [][]string{nil, {"tui"}} {
		var gotLabel string
		var gotVersion string
		tuiRunner = func(ctx context.Context, opts tui.Options) error {
			gotLabel = opts.ServerLabel
			meta, err := opts.Client.Meta(ctx)
			if err != nil {
				return err
			}
			gotVersion = meta.Version
			return nil
		}

		db := filepath.Join(t.TempDir(), "tui.db")
		fullArgs := append(args, "--port", "0", "--db", db, "--env-file", filepath.Join(t.TempDir(), "none"))
		var out, errb bytes.Buffer
		if code := run(fullArgs, &out, &errb); code != 0 {
			t.Fatalf("args=%v code=%d err=%s", args, code, errb.String())
		}
		if gotLabel == "" || gotVersion != version {
			t.Fatalf("label=%q version=%q", gotLabel, gotVersion)
		}
	}
}

func TestAttachValidatesConnectionAndToken(t *testing.T) {
	orig := tuiRunner
	t.Cleanup(func() { tuiRunner = orig })

	cfg, _ := config.Load("", func(string) (string, bool) { return "", false })
	cfg.Port = 0
	cfg.DBPath = filepath.Join(t.TempDir(), "attach.db")
	cfg.OperatorToken = "secret"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- runServer(ctx, cfg, io.Discard, ready) }()
	addr := <-ready
	t.Cleanup(func() {
		cancel()
		<-done
	})

	called := false
	var gotOp string
	tuiRunner = func(_ context.Context, opts tui.Options) error {
		called = true
		gotOp = opts.Client.Operator()
		return nil
	}

	var out, errb bytes.Buffer
	if code := run([]string{"attach", "http://" + addr, "--token", "wrong"}, &out, &errb); code != 1 {
		t.Fatalf("wrong token code=%d", code)
	}
	if called || !strings.Contains(errb.String(), "operator token") {
		t.Fatalf("called=%v err=%q", called, errb.String())
	}

	errb.Reset()
	if code := run([]string{"attach", addr, "--token", "secret", "--operator", "bob"}, &out, &errb); code != 0 {
		t.Fatalf("valid attach code=%d err=%s", code, errb.String())
	}
	if !called || gotOp != "bob" {
		t.Fatalf("called=%v op=%q", called, gotOp)
	}
}

func TestAttachUnreachableReturnsOne(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"attach", "http://127.0.0.1:1"}, &out, &errb); code != 1 {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(errb.String(), "humangpt attach") {
		t.Fatalf("err=%q", errb.String())
	}
}

func TestRunServerShutsDownCleanly(t *testing.T) {
	cfg, _ := config.Load("", func(string) (string, bool) { return "", false })
	cfg.Port = 0
	cfg.Host = "0.0.0.0"
	cfg.DBPath = filepath.Join(t.TempDir(), "run.db")
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- runServer(ctx, cfg, &out, ready) }()
	addr := strings.Replace(<-ready, "0.0.0.0", "127.0.0.1", 1)
	addr = strings.Replace(addr, "[::]", "127.0.0.1", 1)

	// A parked call is released with a 503 when the server stops.
	result := make(chan int, 1)
	go func() {
		resp, err := http.Post("http://"+addr+"/v1/chat/completions", "application/json",
			strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			result <- -1
			return
		}
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		result <- resp.StatusCode
	}()
	waitPending(t, addr)
	cancel()
	select {
	case code := <-result:
		if code != 503 {
			t.Fatalf("parked call got %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("parked call hung on shutdown")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "WARNING") {
		t.Fatalf("expected a warning for 0.0.0.0 without OPERATOR_TOKEN: %q", out.String())
	}
}

func waitPending(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/api/meta")
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if strings.Contains(string(b), `"pending":1`) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("request never parked")
}

func TestNoMouseFlagPassedToTUI(t *testing.T) {
	orig := tuiRunner
	t.Cleanup(func() { tuiRunner = orig })

	// Default runTUI with --no-mouse.
	var gotDisable bool
	tuiRunner = func(ctx context.Context, opts tui.Options) error {
		gotDisable = opts.DisableMouse
		return nil
	}
	var out, errb bytes.Buffer
	db := filepath.Join(t.TempDir(), "nomouse.db")
	env := filepath.Join(t.TempDir(), "none")
	if code := run([]string{"--env-file", env, "--db", db, "--port", "0", "--no-mouse"}, &out, &errb); code != 0 {
		t.Fatalf("runTUI --no-mouse code=%d err=%s", code, errb.String())
	}
	if !gotDisable {
		t.Fatal("expected DisableMouse=true for humangpt --no-mouse")
	}

	// Attach with --no-mouse against a live server.
	cfg, _ := config.Load("", func(string) (string, bool) { return "", false })
	cfg.Port = 0
	cfg.DBPath = filepath.Join(t.TempDir(), "attach-nm.db")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- runServer(ctx, cfg, io.Discard, ready) }()
	addr := "http://" + localAddr(<-ready)

	gotDisable = false
	errb.Reset()
	if code := run([]string{"attach", addr, "--no-mouse"}, &out, &errb); code != 0 {
		t.Fatalf("attach --no-mouse code=%d err=%s", code, errb.String())
	}
	if !gotDisable {
		t.Fatal("expected DisableMouse=true for humangpt attach --no-mouse")
	}
	cancel()
	<-done
}
