package openai

import (
	"encoding/json"
	"strings"
	"testing"
)

func chatPayloads(t *testing.T, frames []string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, f := range frames {
		if f == Done {
			continue
		}
		data := strings.TrimSuffix(strings.TrimPrefix(f, "data: "), "\n\n")
		var m map[string]any
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			t.Fatalf("bad frame %q: %v", f, err)
		}
		out = append(out, m)
	}
	return out
}

func delta(m map[string]any) map[string]any {
	return m["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
}

func finish(m map[string]any) any {
	return m["choices"].([]any)[0].(map[string]any)["finish_reason"]
}

func TestChatStreamText(t *testing.T) {
	s := NewStream(EndpointChat, meta, true)
	var frames []string
	frames = append(frames, s.Delta("Hello")...)
	frames = append(frames, s.Delta("")...) // ignored
	frames = append(frames, s.Delta(" there")...)
	a := Answer{Text: "Hello there, friend"}
	_ = a.Normalize()
	frames = append(frames, s.Finish(BuildChat(meta, a), a)...)

	if frames[len(frames)-1] != Done {
		t.Fatal("stream must end with [DONE]")
	}
	p := chatPayloads(t, frames)
	if delta(p[0])["role"] != "assistant" || delta(p[0])["content"] != "Hello" {
		t.Fatalf("first chunk %v", p[0])
	}
	if _, ok := delta(p[1])["role"]; ok {
		t.Fatal("role only on the first chunk")
	}
	var text strings.Builder
	for _, m := range p[:len(p)-1] {
		if c, ok := m["choices"].([]any); ok && len(c) > 0 {
			if s, ok := delta(m)["content"].(string); ok {
				text.WriteString(s)
			}
		}
	}
	if text.String() != "Hello there, friend" {
		t.Fatalf("reconstructed %q", text.String())
	}
	usage := p[len(p)-1]
	if len(usage["choices"].([]any)) != 0 || usage["usage"] == nil {
		t.Fatalf("usage chunk %v", usage)
	}
	if finish(p[len(p)-2]) != "stop" {
		t.Fatalf("finish chunk %v", p[len(p)-2])
	}
	if p[0]["id"] != "chatcmpl-abc123" || p[0]["object"] != "chat.completion.chunk" {
		t.Fatalf("chunk ids %v", p[0])
	}
}

func TestChatStreamNoUsageUnlessAsked(t *testing.T) {
	s := NewStream(EndpointChat, meta, false)
	a := Answer{Text: "x"}
	_ = a.Normalize()
	for _, m := range chatPayloads(t, s.Finish(BuildChat(meta, a), a)) {
		if _, ok := m["usage"]; ok {
			t.Fatal("usage chunk sent without include_usage")
		}
	}
}

func TestChatStreamToolCalls(t *testing.T) {
	s := NewStream(EndpointChat, meta, false)
	a := Answer{ToolCalls: []ToolCall{{ID: "call_a", Name: "f", Arguments: `{"q":1}`}, {ID: "call_b", Name: "g"}}}
	_ = a.Normalize()
	p := chatPayloads(t, s.Finish(BuildChat(meta, a), a))
	first := delta(p[0])["tool_calls"].([]any)[0].(map[string]any)
	if delta(p[0])["role"] != "assistant" || first["id"] != "call_a" || first["function"].(map[string]any)["name"] != "f" {
		t.Fatalf("first %v", p[0])
	}
	args := map[float64]string{}
	for _, m := range p {
		if tc, ok := delta(m)["tool_calls"].([]any); ok {
			c := tc[0].(map[string]any)
			if fn, ok := c["function"].(map[string]any); ok {
				args[c["index"].(float64)] += fn["arguments"].(string)
			}
		}
	}
	if args[0] != `{"q":1}` || args[1] != "{}" {
		t.Fatalf("args %v", args)
	}
	if finish(p[len(p)-1]) != "tool_calls" {
		t.Fatal("finish reason")
	}
}

func TestChatStreamEmptyAnswerStillSendsRole(t *testing.T) {
	s := NewStream(EndpointChat, meta, false)
	a := Answer{}
	_ = a.Normalize()
	p := chatPayloads(t, s.Finish(BuildChat(meta, a), a))
	if delta(p[0])["role"] != "assistant" {
		t.Fatalf("%v", p)
	}
}

func TestChatStreamError(t *testing.T) {
	frames := NewStream(EndpointChat, meta, false).Error(Discarded())
	p := chatPayloads(t, frames)
	if p[0]["error"].(map[string]any)["code"] != "request_discarded" {
		t.Fatalf("%v", p)
	}
}

type event struct {
	name string
	data map[string]any
}

func parseEvents(t *testing.T, frames []string) []event {
	t.Helper()
	var out []event
	for _, f := range frames {
		head, data, ok := strings.Cut(strings.TrimSuffix(f, "\n\n"), "\n")
		if !ok {
			t.Fatalf("bad frame %q", f)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(data, "data: ")), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, event{strings.TrimPrefix(head, "event: "), m})
	}
	return out
}

func names(evs []event) []string {
	var n []string
	for _, e := range evs {
		n = append(n, e.name)
	}
	return n
}

func TestResponsesStreamText(t *testing.T) {
	s := NewStream(EndpointResponses, meta, false)
	var frames []string
	frames = append(frames, s.Delta("How")...)
	frames = append(frames, s.Delta(" now")...)
	a := Answer{Text: "How now brown cow"}
	_ = a.Normalize()
	frames = append(frames, s.Finish(BuildResponse(meta, a), a)...)
	evs := parseEvents(t, frames)
	want := []string{
		"response.created", "response.in_progress", "response.output_item.added", "response.content_part.added",
		"response.output_text.delta", "response.output_text.delta", "response.output_text.delta",
		"response.output_text.done", "response.content_part.done", "response.output_item.done", "response.completed",
	}
	if strings.Join(names(evs), ",") != strings.Join(want, ",") {
		t.Fatalf("events %v", names(evs))
	}
	for i, e := range evs {
		if e.data["type"] != e.name || int(e.data["sequence_number"].(float64)) != i {
			t.Fatalf("event %d: %v", i, e.data)
		}
	}
	if evs[0].data["response"].(map[string]any)["status"] != "in_progress" {
		t.Fatal("created status")
	}
	if evs[6].data["delta"] != " brown cow" || evs[7].data["text"] != "How now brown cow" {
		t.Fatalf("reconcile %v %v", evs[6].data, evs[7].data)
	}
	if evs[4].data["item_id"] != "msg_abc123" {
		t.Fatal("item id")
	}
}

func TestResponsesStreamToolCallOnly(t *testing.T) {
	s := NewStream(EndpointResponses, meta, false)
	a := Answer{ToolCalls: []ToolCall{{ID: "call_1", Name: "get_weather", Arguments: `{"city":"Paris"}`}}}
	_ = a.Normalize()
	evs := parseEvents(t, s.Finish(BuildResponse(meta, a), a))
	want := "response.created,response.in_progress,response.output_item.added,response.function_call_arguments.delta," +
		"response.function_call_arguments.done,response.output_item.done,response.completed"
	if strings.Join(names(evs), ",") != want {
		t.Fatalf("events %v", names(evs))
	}
	added := evs[2].data["item"].(map[string]any)
	if added["type"] != "function_call" || added["arguments"] != "" || added["status"] != "in_progress" {
		t.Fatalf("added %v", added)
	}
	if evs[4].data["name"] != "get_weather" || evs[4].data["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("done %v", evs[4].data)
	}
}

func TestResponsesStreamTextThenToolCalls(t *testing.T) {
	s := NewStream(EndpointResponses, meta, false)
	frames := s.Delta("Checking")
	a := Answer{Text: "Checking", ToolCalls: []ToolCall{{Name: "a"}, {Name: "b", Arguments: `{"x":2}`}}}
	_ = a.Normalize()
	evs := parseEvents(t, append(frames, s.Finish(BuildResponse(meta, a), a)...))
	idx := map[string][]float64{}
	for _, e := range evs {
		if oi, ok := e.data["output_index"].(float64); ok {
			idx[e.name] = append(idx[e.name], oi)
		}
	}
	if idx["response.output_text.done"][0] != 0 {
		t.Fatal("message at index 0")
	}
	if got := idx["response.function_call_arguments.done"]; len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("function calls at %v", got)
	}
}

func TestResponsesStreamIncomplete(t *testing.T) {
	s := NewStream(EndpointResponses, meta, false)
	a := Answer{Text: "cut off", FinishReason: FinishLength}
	_ = a.Normalize()
	evs := parseEvents(t, s.Finish(BuildResponse(meta, a), a))
	if evs[len(evs)-1].name != "response.incomplete" {
		t.Fatalf("%v", names(evs))
	}
}

func TestResponsesStreamError(t *testing.T) {
	s := NewStream(EndpointResponses, meta, false)
	frames := s.Delta("partial")
	evs := parseEvents(t, append(frames, s.Error(Timeout(5))...))
	last := evs[len(evs)-1]
	if last.name != "error" || last.data["code"] != "request_timeout" || last.data["type"] != "error" {
		t.Fatalf("%v", last)
	}
}
