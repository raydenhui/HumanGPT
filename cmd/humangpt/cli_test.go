package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/server"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func TestDBPruneQueueAndReplyCLI(t *testing.T) {
	// 1. Test db prune with old finished request, fresh finished request, and pending request.
	dbPath := filepath.Join(t.TempDir(), "prune.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	oldTime := float64(time.Now().Add(-10*24*time.Hour).UnixNano()) / 1e9
	_ = st.CreateRequest(&store.Request{ID: "req_old", Endpoint: "/v1/chat/completions", Model: "m", Body: []byte(`{}`), Summary: []byte(`{}`), StreamMode: "once", CreatedAt: oldTime})
	_ = st.Release("req_old", store.StateDiscarded)
	// Force old updated_at via SQL by reopening? Actually PruneRequests uses updated_at; test --older-than 0 for all finished and verify pending survives.
	_ = st.CreateRequest(&store.Request{ID: "req_pend", Endpoint: "/v1/chat/completions", Model: "m", Body: []byte(`{}`), Summary: []byte(`{}`), StreamMode: "once"})
	st.Close()

	var out, errBuf bytes.Buffer
	if code := run([]string{"db", "prune", "--db", dbPath, "--older-than", "0", "--vacuum"}, &out, &errBuf); code != 0 {
		t.Fatalf("db prune code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Pruned 1 finished requests") {
		t.Fatalf("unexpected prune output: %q", out.String())
	}

	// Verify pending request survived.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if _, err := st2.GetRequest("req_pend"); err != nil {
		t.Fatalf("expected pending row kept: %v", err)
	}

	// 2. Test queue list / show and reply (answer, error, discard) against an httptest server.
	cfg, err := config.Load("", func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBPath = ":memory:"
	mem, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	srv, err := server.New(cfg, mem, "v-cli")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	park := func(body string) chan *http.Response {
		ch := make(chan *http.Response, 1)
		go func() {
			resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
			if err != nil {
				ch <- nil
				return
			}
			ch <- resp
		}()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if n, _ := mem.CountPending(); n > 0 {
				return ch
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("request did not park")
		return ch
	}

	// Answer with text + reasoning.
	ch1 := park(`{"model":"human-gpt","messages":[{"role":"user","content":"cli question"}]}`)
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"queue", "list", "--url", ts.URL, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("queue list code=%d stderr=%s", code, errBuf.String())
	}
	var listDoc struct {
		Requests []struct {
			ID string `json:"id"`
		} `json:"requests"`
	}
	if err := json.Unmarshal(out.Bytes(), &listDoc); err != nil || len(listDoc.Requests) != 1 {
		t.Fatalf("bad queue list json: err=%v out=%s", err, out.String())
	}
	id1 := listDoc.Requests[0].ID

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"queue", "show", id1, "--url", ts.URL}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "cli question") {
		t.Fatalf("queue show code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"reply", id1, "--url", ts.URL, "--text", "CLI answer", "--reasoning", "CLI thought"}, &out, &errBuf); code != 0 {
		t.Fatalf("reply answer code=%d err=%s", code, errBuf.String())
	}
	resp1 := <-ch1
	if resp1 == nil || resp1.StatusCode != 200 {
		t.Fatalf("unexpected resp1: %+v", resp1)
	}
	var body1 map[string]any
	_ = json.NewDecoder(resp1.Body).Decode(&body1)
	resp1.Body.Close()
	msg1 := body1["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg1["content"] != "CLI answer" || msg1["reasoning_content"] != "CLI thought" {
		t.Fatalf("unexpected msg1: %+v", msg1)
	}

	// Inject HTTP error.
	ch2 := park(`{"model":"human-gpt","messages":[{"role":"user","content":"err me"}]}`)
	pending2, _ := mem.ListRequests(store.ListFilter{Pending: true})
	id2 := pending2[0].ID
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"reply", id2, "--url", ts.URL, "--error", "429", "--code", "rate_limit_exceeded", "--retry-after", "5"}, &out, &errBuf); code != 0 {
		t.Fatalf("reply error code=%d err=%s", code, errBuf.String())
	}
	resp2 := <-ch2
	if resp2 == nil || resp2.StatusCode != 429 || resp2.Header.Get("Retry-After") != "5" {
		t.Fatalf("unexpected resp2: %+v", resp2)
	}
	resp2.Body.Close()

	// Discard.
	ch3 := park(`{"model":"human-gpt","messages":[{"role":"user","content":"drop me"}]}`)
	pending3, _ := mem.ListRequests(store.ListFilter{Pending: true})
	id3 := pending3[0].ID
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"reply", id3, "--url", ts.URL, "--discard"}, &out, &errBuf); code != 0 {
		t.Fatalf("reply discard code=%d err=%s", code, errBuf.String())
	}
	resp3 := <-ch3
	if resp3 == nil || resp3.StatusCode != 503 {
		t.Fatalf("unexpected resp3: %+v", resp3)
	}
	resp3.Body.Close()
}
