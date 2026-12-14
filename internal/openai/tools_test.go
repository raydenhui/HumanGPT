package openai

import (
	"encoding/json"
	"testing"
)

func TestParseToolChoice(t *testing.T) {
	if got := ParseToolChoice(nil); got.Mode != ToolChoiceAuto || got.ForcedTool != "" {
		t.Fatalf("nil: %+v", got)
	}
	if got := ParseToolChoice("auto"); got.Mode != ToolChoiceAuto {
		t.Fatalf("auto: %+v", got)
	}
	if got := ParseToolChoice("none"); got.Mode != ToolChoiceNone {
		t.Fatalf("none: %+v", got)
	}
	if got := ParseToolChoice("required"); got.Mode != ToolChoiceRequired {
		t.Fatalf("required: %+v", got)
	}
	chatForced := map[string]any{"type": "function", "function": map[string]any{"name": "get_weather"}}
	if got := ParseToolChoice(chatForced); got.Mode != ToolChoiceSpecific || got.ForcedTool != "get_weather" {
		t.Fatalf("chat forced: %+v", got)
	}
	respForced := map[string]any{"type": "function", "name": "book_flight"}
	if got := ParseToolChoice(respForced); got.Mode != ToolChoiceSpecific || got.ForcedTool != "book_flight" {
		t.Fatalf("responses forced: %+v", got)
	}
}

func TestParseResponseFormat(t *testing.T) {
	if got := ParseResponseFormat(nil); got.Kind != "" {
		t.Fatalf("nil: %+v", got)
	}
	if got := ParseResponseFormat(map[string]any{"type": "text"}); got.Kind != "" {
		t.Fatalf("text: %+v", got)
	}
	if got := ParseResponseFormat(map[string]any{"type": "json_object"}); got.Kind != "json_object" {
		t.Fatalf("json_object: %+v", got)
	}

	chatSchema := map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "weather_reply",
			"strict": true,
			"schema": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
		},
	}
	got := ParseResponseFormat(chatSchema)
	if got.Kind != "json_schema" || got.Name != "weather_reply" || !got.Strict || !json.Valid(got.Schema) {
		t.Fatalf("chat json_schema: %+v", got)
	}

	respSchema := map[string]any{
		"type":   "json_schema",
		"name":   "flat_reply",
		"strict": false,
		"schema": map[string]any{"type": "object"},
	}
	got = ParseResponseFormat(respSchema)
	if got.Kind != "json_schema" || got.Name != "flat_reply" || got.Strict || string(got.Schema) != `{"type":"object"}` {
		t.Fatalf("responses json_schema: %+v", got)
	}
}
