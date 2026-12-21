package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestReasoningChatAndResponsesNonStreamAndStream(t *testing.T) {
	h := newHarness(t)

	// 1. Chat non-stream with reasoning + reasoning_tokens.
	chChat := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"2+2?"}]}`)
	idChat := h.pendingID()
	if r := h.answer(idChat, `{"text":"4","reasoning":"Adding two and two gives four."}`); r.status != http.StatusOK {
		t.Fatalf("chat answer failed: %d %s", r.status, r.body)
	}
	resChat := wait(t, chChat)
	if resChat.status != http.StatusOK {
		t.Fatalf("chat status=%d body=%s", resChat.status, resChat.body)
	}
	chatDoc := decodeMap(t, resChat.body)
	choices := chatDoc["choices"].([]any)
	msg := choices[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "4" || msg["reasoning_content"] != "Adding two and two gives four." {
		t.Fatalf("unexpected chat message: %+v", msg)
	}
	usage := chatDoc["usage"].(map[string]any)
	details, ok := usage["completion_tokens_details"].(map[string]any)
	if !ok || details["reasoning_tokens"].(float64) <= 0 {
		t.Fatalf("expected positive completion_tokens_details.reasoning_tokens, got %+v", usage)
	}

	// 2. Chat stream emits reasoning_content chunk before content.
	chChatStream := h.park("/v1/chat/completions", `{"model":"human-gpt","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	idChatStream := h.pendingID()
	if r := h.answer(idChatStream, `{"text":"Hello!","reasoning":"Greeting step."}`); r.status != http.StatusOK {
		t.Fatalf("chat stream answer failed: %d %s", r.status, r.body)
	}
	resChatStream := wait(t, chChatStream)
	if resChatStream.status != http.StatusOK {
		t.Fatalf("chat stream status=%d body=%s", resChatStream.status, resChatStream.body)
	}
	rIdx := strings.Index(resChatStream.body, `"reasoning_content":"Greeting step."`)
	cIdx := strings.Index(resChatStream.body, `"content":"Hello!"`)
	if rIdx < 0 || cIdx < 0 || rIdx >= cIdx {
		t.Fatalf("expected reasoning_content before content in chat stream:\n%s", resChatStream.body)
	}

	// 3. Responses non-stream prepends reasoning item at output[0] and includes reasoning_tokens.
	chResp := h.park("/v1/responses", `{"model":"human-gpt","input":"solve"}`)
	idResp := h.pendingID()
	if r := h.answer(idResp, `{"text":"Done.","reasoning":"Think first."}`); r.status != http.StatusOK {
		t.Fatalf("responses answer failed: %d %s", r.status, r.body)
	}
	resResp := wait(t, chResp)
	if resResp.status != http.StatusOK {
		t.Fatalf("responses status=%d body=%s", resResp.status, resResp.body)
	}
	respDoc := decodeMap(t, resResp.body)
	output := respDoc["output"].([]any)
	if len(output) != 2 {
		t.Fatalf("expected 2 output items [reasoning, message], got %+v", output)
	}
	rItem := output[0].(map[string]any)
	mItem := output[1].(map[string]any)
	if rItem["type"] != "reasoning" || mItem["type"] != "message" {
		t.Fatalf("expected [reasoning, message] output, got %+v", output)
	}
	summary := rItem["summary"].([]any)
	if len(summary) != 1 || summary[0].(map[string]any)["text"] != "Think first." {
		t.Fatalf("unexpected reasoning summary: %+v", summary)
	}
	respUsage := respDoc["usage"].(map[string]any)
	outDetails, ok := respUsage["output_tokens_details"].(map[string]any)
	if !ok || outDetails["reasoning_tokens"].(float64) <= 0 {
		t.Fatalf("expected positive output_tokens_details.reasoning_tokens, got %+v", respUsage)
	}

	// 4. Responses stream emits all 6 reasoning summary events and keeps message at output_index 1.
	chRespStream := h.park("/v1/responses", `{"model":"human-gpt","stream":true,"input":"stream solve"}`)
	idRespStream := h.pendingID()
	if r := h.answer(idRespStream, `{"text":"Final answer.","reasoning":"Step A."}`); r.status != http.StatusOK {
		t.Fatalf("responses stream answer failed: %d %s", r.status, r.body)
	}
	resRespStream := wait(t, chRespStream)
	if resRespStream.status != http.StatusOK {
		t.Fatalf("responses stream status=%d body=%s", resRespStream.status, resRespStream.body)
	}
	for _, needle := range []string{
		"event: response.output_item.added",
		"event: response.reasoning_summary_part.added",
		"event: response.reasoning_summary_text.delta",
		"event: response.reasoning_summary_text.done",
		"event: response.reasoning_summary_part.done",
		"event: response.output_item.done",
		`"summary_index":0`,
		`"type":"reasoning"`,
		`"Step A."`,
		`"Final answer."`,
	} {
		if !strings.Contains(resRespStream.body, needle) {
			t.Fatalf("missing %q in responses stream:\n%s", needle, resRespStream.body)
		}
	}
}
