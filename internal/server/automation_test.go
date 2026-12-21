package server

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func TestEmbeddingsFloatAndBase64(t *testing.T) {
	h := newHarness(t)

	r1 := h.do(http.MethodPost, "/v1/embeddings", `{"model":"human-gpt","input":["hello","world"],"dimensions":8}`)
	if r1.status != http.StatusOK {
		t.Fatalf("status=%d body=%s", r1.status, r1.body)
	}
	m1 := decodeMap(t, r1.body)
	if m1["object"] != "list" || m1["model"] != "human-gpt" {
		t.Fatalf("unexpected envelope: %+v", m1)
	}
	data := m1["data"].([]any)
	if len(data) != 2 {
		t.Fatalf("want 2 embeddings, got %d", len(data))
	}
	vec0 := data[0].(map[string]any)["embedding"].([]any)
	if len(vec0) != 8 {
		t.Fatalf("want 8 dims, got %d", len(vec0))
	}

	// Deterministic across calls.
	r2 := h.do(http.MethodPost, "/v1/embeddings", `{"model":"human-gpt","input":["hello","world"],"dimensions":8}`)
	if r2.body != r1.body {
		t.Fatalf("embeddings not deterministic:\n%s\nvs\n%s", r1.body, r2.body)
	}

	// Base64 format encodes the exact same float32 values little-endian.
	r64 := h.do(http.MethodPost, "/v1/embeddings",
		`{"model":"human-gpt","input":"hello","dimensions":8,"encoding_format":"base64"}`)
	if r64.status != http.StatusOK {
		t.Fatalf("base64 status=%d body=%s", r64.status, r64.body)
	}
	m64 := decodeMap(t, r64.body)
	b64str := m64["data"].([]any)[0].(map[string]any)["embedding"].(string)
	raw, err := base64.StdEncoding.DecodeString(b64str)
	if err != nil || len(raw) != 8*4 {
		t.Fatalf("bad base64 %v len=%d", err, len(raw))
	}
	got0 := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[0:4])))
	want0 := vec0[0].(float64)
	if math.Abs(got0-want0) > 1e-6 {
		t.Fatalf("base64 dim0=%v want=%v", got0, want0)
	}

	// Missing input returns 400.
	bad := h.do(http.MethodPost, "/v1/embeddings", `{"model":"human-gpt"}`)
	if bad.status != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", bad.status, bad.body)
	}
}

func TestCompletionsAndStream(t *testing.T) {
	h := newHarness(t)

	// Non-streaming /v1/completions
	ch := h.park("/v1/completions", `{"model":"human-gpt","prompt":"Say hi"}`)
	id := h.pendingID()
	if r := h.answer(id, `{"text":"hi there"}`); r.status != http.StatusOK {
		t.Fatalf("answer failed: %d %s", r.status, r.body)
	}
	res := wait(t, ch)
	if res.status != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.status, res.body)
	}
	m := decodeMap(t, res.body)
	if m["object"] != "text_completion" {
		t.Fatalf("object=%v", m["object"])
	}
	choice := m["choices"].([]any)[0].(map[string]any)
	if choice["text"] != "hi there" || choice["finish_reason"] != "stop" {
		t.Fatalf("choice=%+v", choice)
	}

	// Streaming /v1/completions
	chS := h.park("/v1/completions", `{"model":"human-gpt","prompt":"Stream hi","stream":true,"stream_options":{"include_usage":true}}`)
	idS := h.pendingID()
	if r := h.answer(idS, `{"text":"hello stream"}`); r.status != http.StatusOK {
		t.Fatalf("answer stream failed: %d %s", r.status, r.body)
	}
	resS := wait(t, chS)
	if resS.status != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", resS.status, resS.body)
	}
	if !strings.Contains(resS.body, `"object":"text_completion"`) ||
		!strings.Contains(resS.body, "hello stream") ||
		!strings.Contains(resS.body, "[DONE]") {
		t.Fatalf("unexpected completion SSE body:\n%s", resS.body)
	}
}

func TestInjectErrorAndMidStreamDrop(t *testing.T) {
	h := newHarness(t)

	// 429 with Retry-After header.
	ch429 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"rate limit"}]}`)
	id429 := h.pendingID()
	errResp := h.do(http.MethodPost, "/api/requests/"+id429+"/error",
		`{"status":429,"code":"rate_limit_exceeded","message":"slow down","retry_after_s":7}`)
	if errResp.status != http.StatusOK {
		t.Fatalf("api error status=%d body=%s", errResp.status, errResp.body)
	}
	res429 := wait(t, ch429)
	if res429.status != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d body=%s", res429.status, res429.body)
	}
	if got := res429.header.Get("Retry-After"); got != "7" {
		t.Fatalf("Retry-After=%q, want 7", got)
	}
	row, err := h.st.GetRequest(id429)
	if err != nil || row.State != store.StateErrored {
		t.Fatalf("state=%q err=%v", row.State, err)
	}

	// 500 server error.
	ch500 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"boom"}]}`)
	id500 := h.pendingID()
	if r := h.do(http.MethodPost, "/api/requests/"+id500+"/error", `{"status":500,"message":"server boom"}`); r.status != http.StatusOK {
		t.Fatalf("api 500 failed: %d %s", r.status, r.body)
	}
	res500 := wait(t, ch500)
	if res500.status != http.StatusInternalServerError || !strings.Contains(res500.body, "server boom") {
		t.Fatalf("500 response: %d %s", res500.status, res500.body)
	}

	// Mid-stream drop aborts connection before [DONE].
	chDrop := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"drop"}],"stream":true}`)
	idDrop := h.pendingID()
	if r := h.do(http.MethodPost, "/api/requests/"+idDrop+"/error", `{"drop_mid_stream":true}`); r.status != http.StatusOK {
		t.Fatalf("api drop failed: %d %s", r.status, r.body)
	}
	resDrop := wait(t, chDrop)
	// httptest/http.Client either returns status=-1 (EOF during read) or a truncated body without [DONE].
	if resDrop.status == http.StatusOK && strings.Contains(resDrop.body, "[DONE]") {
		t.Fatalf("mid-stream drop unexpectedly reached [DONE]: %s", resDrop.body)
	}
}

func TestRulesEngineIntegration(t *testing.T) {
	dir := t.TempDir()
	rulesPath := filepath.Join(dir, "rules.yaml")
	yamlBody := `
unmatched: wait
rules:
  - name: echo-user
    mode: auto
    match:
      user_regex: "^ping (.+)$"
    reply:
      text: "pong {{match.1}} on {{model}}"
  - name: weather-tool
    mode: auto
    match:
      has_tool: get_weather
    tool_call:
      name: get_weather
      auto_args: true
  - name: fail-trigger
    mode: auto
    match:
      user_regex: "trigger 429"
    error:
      status: 429
      code: rate_limit_exceeded
      message: rule limit
      retry_after_s: 3
  - name: suggest-hi
    mode: suggest
    match:
      user_regex: "^suggest me"
    reply:
      text: "suggested reply for {{last_user}}"
`
	if err := os.WriteFile(rulesPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, func(c *config.Config) { c.RulesFile = rulesPath })

	// Meta reports auto_rules = 3.
	metaRes := h.do(http.MethodGet, "/api/meta", "")
	if metaRes.status != http.StatusOK {
		t.Fatalf("meta failed: %d", metaRes.status)
	}
	if int(decodeMap(t, metaRes.body)["auto_rules"].(float64)) != 3 {
		t.Fatalf("meta=%s", metaRes.body)
	}

	// Auto text reply with capture template.
	rPing := h.do(http.MethodPost, "/v1/chat/completions",
		`{"model":"human-gpt","messages":[{"role":"user","content":"ping mars"}]}`)
	if rPing.status != http.StatusOK {
		t.Fatalf("ping failed: %d %s", rPing.status, rPing.body)
	}
	if got := decodeMap(t, rPing.body)["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"]; got != "pong mars on human-gpt" {
		t.Fatalf("auto reply=%v", got)
	}

	// Auto tool call with auto_args.
	rTool := h.do(http.MethodPost, "/v1/chat/completions", `{
		"model":"human-gpt",
		"messages":[{"role":"user","content":"weather?"}],
		"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}]
	}`)
	if rTool.status != http.StatusOK {
		t.Fatalf("tool failed: %d %s", rTool.status, rTool.body)
	}
	msg := decodeMap(t, rTool.body)["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	tcs := msg["tool_calls"].([]any)
	if len(tcs) != 1 || tcs[0].(map[string]any)["function"].(map[string]any)["name"] != "get_weather" {
		t.Fatalf("unexpected tool calls: %+v", tcs)
	}

	// Auto error injection.
	rErr := h.do(http.MethodPost, "/v1/chat/completions",
		`{"model":"human-gpt","messages":[{"role":"user","content":"trigger 429"}]}`)
	if rErr.status != http.StatusTooManyRequests || rErr.header.Get("Retry-After") != "3" {
		t.Fatalf("auto error: status=%d retry=%q body=%s", rErr.status, rErr.header.Get("Retry-After"), rErr.body)
	}

	// Suggest rule parks the request and exposes suggestion in GET /api/requests/{id}.
	chSug := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"suggest me please"}]}`)
	idSug := h.pendingID()
	detailRes := h.do(http.MethodGet, "/api/requests/"+idSug, "")
	if detailRes.status != http.StatusOK {
		t.Fatalf("detail failed: %d", detailRes.status)
	}
	det := decodeMap(t, detailRes.body)
	sug := det["suggestion"].(map[string]any)
	if sug["rule_name"] != "suggest-hi" || sug["text"] != "suggested reply for suggest me please" {
		t.Fatalf("suggestion=%+v", sug)
	}
	h.answer(idSug, `{"text":"done"}`)
	wait(t, chSug)
}

func TestRulesUnmatchedPolicies(t *testing.T) {
	dir := t.TempDir()

	errRules := filepath.Join(dir, "err.yaml")
	if err := os.WriteFile(errRules, []byte("unmatched: error\nrules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hErr := newHarness(t, func(c *config.Config) { c.RulesFile = errRules })
	r1 := hErr.do(http.MethodPost, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"hi"}]}`)
	if r1.status != http.StatusServiceUnavailable || !strings.Contains(r1.body, "no_matching_rule") {
		t.Fatalf("unmatched error: %d %s", r1.status, r1.body)
	}

	defRules := filepath.Join(dir, "def.yaml")
	if err := os.WriteFile(defRules, []byte("unmatched: default\ndefault_reply: fallback ok\nrules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hDef := newHarness(t, func(c *config.Config) { c.RulesFile = defRules })
	r2 := hDef.do(http.MethodPost, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"hi"}]}`)
	if r2.status != http.StatusOK || !strings.Contains(r2.body, "fallback ok") {
		t.Fatalf("unmatched default: %d %s", r2.status, r2.body)
	}
}

func TestRecordAndReplayRoundtrip(t *testing.T) {
	recDir := filepath.Join(t.TempDir(), "fixtures")

	hRec := newHarness(t, func(c *config.Config) { c.RecordDir = recDir })
	ch1 := hRec.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"first question"}]}`)
	id1 := hRec.pendingID()
	if r := hRec.answer(id1, `{"text":"recorded answer"}`); r.status != http.StatusOK {
		t.Fatalf("answer failed: %d %s", r.status, r.body)
	}
	res1 := wait(t, ch1)
	if res1.status != http.StatusOK {
		t.Fatalf("record status=%d body=%s", res1.status, res1.body)
	}

	entries, err := os.ReadDir(recDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 fixture file, got %d err=%v", len(entries), err)
	}

	// Second server in replay mode answers immediately without parking.
	hRep := newHarness(t, func(c *config.Config) { c.ReplayDir = recDir })
	res2 := hRep.do(http.MethodPost, "/v1/chat/completions",
		`{"model":"human-gpt","messages":[{"role":"user","content":"first question"}]}`)
	if res2.status != http.StatusOK {
		t.Fatalf("replay failed: %d %s", res2.status, res2.body)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(res2.body), &m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res2.body, "recorded answer") {
		t.Fatalf("replay body missing recorded answer: %s", res2.body)
	}
	rows, err := hRep.st.ListRequests(store.ListFilter{Pending: true})
	if err != nil || len(rows) != 0 {
		t.Fatalf("replay should not leave pending requests: len=%d err=%v", len(rows), err)
	}
}

func TestCharChunkStreamAndSettingsExtrasAndRulesReload(t *testing.T) {
	rulesPath := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(rulesPath, []byte(`
unmatched: wait
rules:
  - name: ping
    mode: auto
    match:
      user_regex: "^ping$"
    reply:
      text: pong v1
`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, func(c *config.Config) { c.RulesFile = rulesPath })

	// 1. Char-chunk SSE emits single-character delta frames.
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"ab"}],"stream":true,"stream_mode":"char-chunk"}`)
	id := h.pendingID()
	if r := h.answer(id, `{"text":"hi!","chunk_delay_ms":1}`); r.status != http.StatusOK {
		t.Fatalf("answer failed: %d %s", r.status, r.body)
	}
	res := wait(t, ch)
	if res.status != http.StatusOK || !strings.Contains(res.body, `"content":"h"`) ||
		!strings.Contains(res.body, `"content":"i"`) || !strings.Contains(res.body, `"content":"!"`) {
		t.Fatalf("expected char-by-char deltas in body:\n%s", res.body)
	}

	// 2. Settings validate & persist theme, bell, request_timeout_s, char_grace_ms, and rules_paused.
	rBad := h.do(http.MethodPut, "/api/settings", `{"theme":"neon"}`)
	if rBad.status != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad theme, got %d", rBad.status)
	}
	rBadGrace := h.do(http.MethodPut, "/api/settings", `{"char_grace_ms":-1}`)
	if rBadGrace.status != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative char_grace_ms, got %d", rBadGrace.status)
	}
	rSet := h.do(http.MethodPut, "/api/settings",
		`{"stream_mode":"char-chunk","stream_chunk_delay_ms":150,"char_grace_ms":350,"request_timeout_s":15,"theme":"light","bell":true,"rules_paused":true}`)
	if rSet.status != http.StatusOK {
		t.Fatalf("put settings failed: %d %s", rSet.status, rSet.body)
	}
	sm := decodeMap(t, rSet.body)
	if sm["stream_mode"] != "char-chunk" || sm["theme"] != "light" || sm["bell"] != true ||
		sm["rules_paused"] != true || int(sm["request_timeout_s"].(float64)) != 15 ||
		int(sm["char_grace_ms"].(float64)) != 350 {
		t.Fatalf("unexpected settings: %+v", sm)
	}

	// Paused rules should park instead of auto-answering.
	chPaused := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"ping"}]}`)
	pausedID := h.pendingID()
	h.answer(pausedID, `{"text":"manual"}`)
	wait(t, chPaused)

	// Resume rules and reload edited rules.yaml from disk.
	h.do(http.MethodPut, "/api/settings", `{"rules_paused":false}`)
	if err := os.WriteFile(rulesPath, []byte(`
unmatched: wait
rules:
  - name: ping
    mode: auto
    match:
      user_regex: "^ping$"
    reply:
      text: pong v2
`), 0o600); err != nil {
		t.Fatal(err)
	}
	rReload := h.do(http.MethodPost, "/api/rules/reload", "")
	if rReload.status != http.StatusOK {
		t.Fatalf("reload failed: %d %s", rReload.status, rReload.body)
	}
	rAuto := h.do(http.MethodPost, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"ping"}]}`)
	if rAuto.status != http.StatusOK || !strings.Contains(rAuto.body, "pong v2") {
		t.Fatalf("expected pong v2 after reload, got %d %s", rAuto.status, rAuto.body)
	}
}

func TestMidStreamModeSwitchToOnce(t *testing.T) {
	h := newHarness(t)
	h.do(http.MethodPut, "/api/settings", `{"stream_mode":"word-chunk","stream_chunk_delay_ms":50}`)

	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"switch"}],"stream":true}`)
	id := h.pendingID()

	if r := h.do(http.MethodPost, "/api/requests/"+id+"/delta", `{"text":"Hello"}`); r.status != http.StatusOK {
		t.Fatalf("delta failed: %d %s", r.status, r.body)
	}
	// Reject invalid stream_mode override on answer.
	if rBad := h.answer(id, `{"text":"Hello world today","stream_mode":"bogus"}`); rBad.status != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid stream_mode, got %d", rBad.status)
	}
	// Switch to once on answer: remaining suffix is emitted in a single chunk.
	if r := h.answer(id, `{"text":"Hello world today","stream_mode":"once"}`); r.status != http.StatusOK {
		t.Fatalf("answer failed: %d %s", r.status, r.body)
	}
	res := wait(t, ch)
	if res.status != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.status, res.body)
	}
	if !strings.Contains(res.body, `"content":"Hello"`) || !strings.Contains(res.body, `"content":" world today"`) {
		t.Fatalf("expected locked prefix + single once suffix delta:\n%s", res.body)
	}
}

func TestExportRuleAndFixtureAPI(t *testing.T) {
	dir := t.TempDir()
	rulesPath := filepath.Join(dir, "rules.yaml")
	recordDir := filepath.Join(dir, "recorded")
	if err := os.WriteFile(rulesPath, []byte("unmatched: wait\nrules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, func(c *config.Config) {
		c.RulesFile = rulesPath
		c.RecordDir = recordDir
	})

	meta := decodeMap(t, h.do(http.MethodGet, "/api/meta", "").body)
	if meta["record_dir"] != recordDir {
		t.Fatalf("meta record_dir=%v, want %q", meta["record_dir"], recordDir)
	}

	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"export me"}]}`)
	id := h.pendingID()
	if r := h.answer(id, `{"text":"exported ok"}`); r.status != http.StatusOK {
		t.Fatalf("answer failed: %d %s", r.status, r.body)
	}
	wait(t, ch)

	// Export as YAML rule targeting configured rulesPath -> reloads rules automatically.
	expRule := h.do(http.MethodPost, "/api/requests/"+id+"/export/rule", `{}`)
	if expRule.status != http.StatusOK {
		t.Fatalf("export rule failed: %d %s", expRule.status, expRule.body)
	}
	rm := decodeMap(t, expRule.body)
	if rm["path"] != rulesPath || rm["reloaded"] != true || int(rm["auto_rules"].(float64)) != 1 {
		t.Fatalf("unexpected export rule response: %+v", rm)
	}
	// Exported auto rule immediately answers a matching request without parking.
	rAuto := h.do(http.MethodPost, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"export me"}]}`)
	if rAuto.status != http.StatusOK || !strings.Contains(rAuto.body, "exported ok") {
		t.Fatalf("expected exported rule to auto-answer, got %d %s", rAuto.status, rAuto.body)
	}

	// Export as replay fixture into configured RecordDir.
	customDir := filepath.Join(dir, "custom-fixtures")
	expFix := h.do(http.MethodPost, "/api/requests/"+id+"/export/fixture", `{"dir":`+strconvQuote(customDir)+`}`)
	if expFix.status != http.StatusOK {
		t.Fatalf("export fixture failed: %d %s", expFix.status, expFix.body)
	}
	entries, err := os.ReadDir(customDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 fixture in %s, got len=%d err=%v", customDir, len(entries), err)
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
