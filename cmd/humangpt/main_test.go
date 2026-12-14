package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/raydenhui/HumanGPT/internal/config"
)

func TestVersionAndHelp(t *testing.T) {
	var out, errb bytes.Buffer
	if run([]string{"version"}, &out, &errb) != 0 || !strings.Contains(out.String(), "humangpt dev") {
		t.Fatalf("%q", out.String())
	}
	out.Reset()
	if run([]string{"help"}, &out, &errb) != 0 || !strings.Contains(out.String(), "humangpt serve") {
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
	f := serverFlags{envFile: filepath.Join(t.TempDir(), "none"), host: "0.0.0.0", port: 9999, db: "/tmp/x.db", models: "m.json"}
	cfg, err := f.load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "0.0.0.0" || cfg.Port != 9999 || cfg.DBPath != "/tmp/x.db" || cfg.ModelsConfig != "m.json" {
		t.Fatalf("%+v", cfg)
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
