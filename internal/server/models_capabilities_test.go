package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestModelCapabilitiesOverrideAndParallelToolCallsFalse(t *testing.T) {
	h := newHarness(t)

	// Override human-gpt capabilities via PUT /api/models/human-gpt.
	rPut := h.do(http.MethodPut, "/api/models/human-gpt", `{"description":"Text only","vision":false,"tool_use":false,"max_model_len":32000}`)
	if rPut.status != http.StatusOK {
		t.Fatalf("PUT model failed: %d %s", rPut.status, rPut.body)
	}
	if rBad := h.do(http.MethodPut, "/api/models/human-gpt", `{"max_model_len":-5}`); rBad.status != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative max_model_len, got %d %s", rBad.status, rBad.body)
	}

	rGet := h.do(http.MethodGet, "/v1/models/human-gpt", "")
	if rGet.status != http.StatusOK {
		t.Fatalf("GET model failed: %d %s", rGet.status, rGet.body)
	}
	doc := decodeMap(t, rGet.body)
	if doc["supports_vision"] != false {
		t.Fatalf("expected supports_vision=false, got %+v", doc["supports_vision"])
	}
	if doc["max_model_len"].(float64) != 32000 || doc["context_length"].(float64) != 32000 {
		t.Fatalf("expected max_model_len/context_length=32000, got %+v", doc)
	}
	inMods := doc["input_modalities"].([]any)
	if len(inMods) != 1 || inMods[0] != "text" {
		t.Fatalf("expected input_modalities=[text], got %+v", inMods)
	}
	arch := doc["architecture"].(map[string]any)
	archMods := arch["input_modalities"].([]any)
	if len(archMods) != 1 || archMods[0] != "text" {
		t.Fatalf("expected architecture.input_modalities=[text], got %+v", archMods)
	}
	caps := doc["capabilities"].(map[string]any)
	if caps["vision"] != false || caps["tool_use"] != false {
		t.Fatalf("expected capabilities vision=false tool_use=false, got %+v", caps)
	}

	// Responses parallel_tool_calls: false propagates to response envelope.
	ch := h.park("/v1/responses", `{"model":"human-gpt","input":"check","parallel_tool_calls":false}`)
	id := h.pendingID()
	if r := h.answer(id, `{"text":"ok"}`); r.status != http.StatusOK {
		t.Fatalf("answer failed: %d %s", r.status, r.body)
	}
	res := wait(t, ch)
	if res.status != http.StatusOK || !strings.Contains(res.body, `"parallel_tool_calls":false`) {
		t.Fatalf("expected parallel_tool_calls:false in envelope, got %d %s", res.status, res.body)
	}
}
