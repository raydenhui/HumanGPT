package tui

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/replay"
	"github.com/raydenhui/HumanGPT/internal/rules"
)

func TestExportYAMLRuleAndReplayFixture(t *testing.T) {
	ansBytes, _ := json.Marshal(openai.Answer{Text: "42", FinishReason: openai.FinishStop})
	det := &client.RequestDetail{
		Request: client.RequestItem{
			ID:       "req_abc123456",
			Endpoint: openai.EndpointChat,
			Model:    "human-gpt",
		},
		Summary: openai.Summary{
			Messages: []openai.Message{{Role: "user", Text: "What is the answer?"}},
		},
		Answer: ansBytes,
	}

	yamlText, err := BuildYAMLRuleFromDetail(det)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := rules.Parse([]byte(yamlText))
	if err != nil {
		t.Fatalf("exported YAML did not parse: %v\n%s", err, yamlText)
	}
	res := eng.Match(&openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    "human-gpt",
		Summary:  det.Summary,
	})
	if res == nil || res.Answer == nil || res.Answer.Text != "42" {
		t.Fatalf("exported rule did not match: %+v", res)
	}

	dir := filepath.Join(t.TempDir(), "fixtures")
	if err := SaveReplayFixtureFromDetail(dir, det); err != nil {
		t.Fatal(err)
	}
	pl, err := replay.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := pl.Match(&openai.Request{Endpoint: openai.EndpointChat, Model: "human-gpt", Summary: det.Summary})
	if !ok || got.Text != "42" {
		t.Fatalf("saved fixture did not replay: ok=%v ans=%+v", ok, got)
	}
}
