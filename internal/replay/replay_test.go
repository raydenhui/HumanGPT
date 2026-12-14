package replay

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/raydenhui/HumanGPT/internal/openai"
)

func TestRecordAndReplayOrderAndFallback(t *testing.T) {
	dir := t.TempDir()
	rec, err := NewRecorder(filepath.Join(dir, "fixtures"))
	if err != nil {
		t.Fatal(err)
	}

	sum := openai.Summary{Messages: []openai.Message{{Role: "user", Text: "ping"}}}
	a1 := openai.Answer{Text: "first"}
	a2 := openai.Answer{Text: "second"}
	_ = a1.Normalize()
	_ = a2.Normalize()

	if err := rec.Record("req_1", openai.EndpointChat, "m1", sum, a1); err != nil {
		t.Fatal(err)
	}
	if err := rec.Record("req_2", openai.EndpointChat, "m1", sum, a2); err != nil {
		t.Fatal(err)
	}

	entries, _ := os.ReadDir(filepath.Join(dir, "fixtures"))
	if len(entries) != 2 {
		t.Fatalf("expected 2 files, got %d", len(entries))
	}

	player, err := Load(filepath.Join(dir, "fixtures"))
	if err != nil || player.Count() != 2 {
		t.Fatalf("load err=%v count=%d", err, player.Count())
	}

	req := &openai.Request{Endpoint: openai.EndpointChat, Model: "m1", Summary: sum}
	got1, ok := player.Match(req)
	if !ok || got1.Text != "first" {
		t.Fatalf("hit 1: ok=%v got=%+v", ok, got1)
	}
	got2, ok := player.Match(req)
	if !ok || got2.Text != "second" {
		t.Fatalf("hit 2: ok=%v got=%+v", ok, got2)
	}
	// Subsequent calls reuse the last matching fixture.
	got3, ok := player.Match(req)
	if !ok || got3.Text != "second" {
		t.Fatalf("hit 3: ok=%v got=%+v", ok, got3)
	}

	// Fallback matches same endpoint + last user even if model differs.
	otherModel := &openai.Request{Endpoint: openai.EndpointChat, Model: "m2", Summary: sum}
	if got, ok := player.Match(otherModel); !ok || got.Text != "second" {
		t.Fatalf("fallback: ok=%v got=%+v", ok, got)
	}

	// Different prompt does not match.
	miss := &openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    "m1",
		Summary:  openai.Summary{Messages: []openai.Message{{Role: "user", Text: "other"}}},
	}
	if _, ok := player.Match(miss); ok {
		t.Fatal("expected miss for unknown prompt")
	}
}
