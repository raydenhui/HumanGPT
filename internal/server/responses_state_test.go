package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/raydenhui/HumanGPT/internal/openai"
)

func TestResponsesPreviousResponseIDAndRetrieveDelete(t *testing.T) {
	h := newHarness(t)

	// Turn 1: create response.
	ch1 := h.park("/v1/responses", `{"model":"human-gpt","input":"My favorite color is teal."}`)
	id1 := h.pendingID()
	if r := h.answer(id1, `{"text":"Got it, teal!"}`); r.status != http.StatusOK {
		t.Fatalf("answer1 failed: %d %s", r.status, r.body)
	}
	res1 := wait(t, ch1)
	if res1.status != http.StatusOK {
		t.Fatalf("turn1 status=%d body=%s", res1.status, res1.body)
	}
	resp1 := decodeMap(t, res1.body)
	respID1 := resp1["id"].(string)

	// GET /v1/responses/{id} returns the stored response.
	rGet := h.do(http.MethodGet, "/v1/responses/"+respID1, "")
	if rGet.status != http.StatusOK || decodeMap(t, rGet.body)["id"] != respID1 {
		t.Fatalf("GET response failed: %d %s", rGet.status, rGet.body)
	}

	// Turn 2: chain using previous_response_id.
	ch2 := h.park("/v1/responses", `{"model":"human-gpt","previous_response_id":"`+respID1+`","input":"What color did I say?"}`)
	id2 := h.pendingID()

	// Operator detail should include reconstructed turn 1 user + assistant messages.
	rDet := h.do(http.MethodGet, "/api/requests/"+id2, "")
	if rDet.status != http.StatusOK {
		t.Fatalf("detail2 failed: %d %s", rDet.status, rDet.body)
	}
	var det struct {
		Summary openai.Summary `json:"summary"`
	}
	if err := json.Unmarshal([]byte(rDet.body), &det); err != nil {
		t.Fatal(err)
	}
	if len(det.Summary.Messages) != 3 ||
		det.Summary.Messages[0].Role != "user" || !strings.Contains(det.Summary.Messages[0].Text, "teal") ||
		det.Summary.Messages[1].Role != "assistant" || !strings.Contains(det.Summary.Messages[1].Text, "Got it, teal!") ||
		det.Summary.Messages[2].Role != "user" || !strings.Contains(det.Summary.Messages[2].Text, "What color") {
		t.Fatalf("unexpected merged thread messages: %+v", det.Summary.Messages)
	}

	if r := h.answer(id2, `{"text":"You said teal."}`); r.status != http.StatusOK {
		t.Fatalf("answer2 failed: %d %s", r.status, r.body)
	}
	res2 := wait(t, ch2)
	resp2 := decodeMap(t, res2.body)
	if resp2["previous_response_id"] != respID1 {
		t.Fatalf("expected previous_response_id=%s, got %+v", respID1, resp2["previous_response_id"])
	}

	// DELETE /v1/responses/{id} removes response, then GET and chaining return 404.
	rDel := h.do(http.MethodDelete, "/v1/responses/"+respID1, "")
	delDoc := decodeMap(t, rDel.body)
	if rDel.status != http.StatusOK || delDoc["id"] != respID1 || delDoc["object"] != "response.deleted" || delDoc["deleted"] != true {
		t.Fatalf("DELETE failed: %d %s", rDel.status, rDel.body)
	}
	if rMissing := h.do(http.MethodGet, "/v1/responses/"+respID1, ""); rMissing.status != http.StatusNotFound || !strings.Contains(rMissing.body, "response_not_found") {
		t.Fatalf("expected 404 response_not_found after delete, got %d %s", rMissing.status, rMissing.body)
	}
	if rChain := h.do(http.MethodPost, "/v1/responses", `{"model":"human-gpt","previous_response_id":"`+respID1+`","input":"hi"}`); rChain.status != http.StatusNotFound {
		t.Fatalf("expected 404 chaining deleted response, got %d %s", rChain.status, rChain.body)
	}
	if rDel2 := h.do(http.MethodDelete, "/v1/responses/"+respID1, ""); rDel2.status != http.StatusNotFound {
		t.Fatalf("expected 404 deleting twice, got %d %s", rDel2.status, rDel2.body)
	}
}
