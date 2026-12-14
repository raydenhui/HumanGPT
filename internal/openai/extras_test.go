package openai

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestInjectErrorDefaults(t *testing.T) {
	apiErr := (&InjectError{}).ToAPIError()
	if apiErr.Status != 500 || apiErr.Type != "server_error" || apiErr.Message != "Injected error" {
		t.Fatalf("default inject error: %+v", apiErr)
	}
	rl := (&InjectError{Status: 429, Code: "rate_limit_exceeded", Message: "slow down", RetryAfterS: 5}).ToAPIError()
	if rl.Status != 429 || rl.Type != "rate_limit_error" || rl.CodeString() != "rate_limit_exceeded" {
		t.Fatalf("rate limit: %+v", rl)
	}
}

func TestRefusalChatAndResponses(t *testing.T) {
	a := Answer{Refusal: "Cannot comply.", FinishReason: FinishContentFilter}
	if err := a.Normalize(); err != nil {
		t.Fatal(err)
	}
	chat := BuildChat(meta, a)
	msg := chat.Choices[0].Message
	if msg.Content != nil || msg.Refusal == nil || *msg.Refusal != "Cannot comply." {
		t.Fatalf("chat refusal: %+v", msg)
	}
	stream := NewStream(EndpointChat, meta, false)
	frames := stream.Finish(chat, a)
	if !strings.Contains(strings.Join(frames, ""), `"refusal":"Cannot comply."`) {
		t.Fatalf("chat stream refusal: %v", frames)
	}

	resp := BuildResponse(meta, a)
	if resp.Status != "incomplete" || resp.Output[0].(MessageItem).Content[0].Type != "refusal" ||
		resp.Output[0].(MessageItem).Content[0].Refusal != "Cannot comply." {
		t.Fatalf("responses refusal: %+v", resp)
	}
}

func TestParseAndBuildCompletions(t *testing.T) {
	req, err := ParseCompletions([]byte(`{"model":"human-gpt","prompt":"Say hi","stream":true,"stream_options":{"include_usage":true}}`))
	if err != nil {
		t.Fatal(err.Message)
	}
	if req.Endpoint != EndpointCompletions || !req.Stream || !req.IncludeUsage || req.Summary.Snippet != "Say hi" {
		t.Fatalf("req: %+v", req)
	}

	// Array of strings prompt.
	req2, err := ParseCompletions([]byte(`{"model":"human-gpt","prompt":["line1","line2"]}`))
	if err != nil || req2.Summary.Messages[0].Text != "line1\nline2" {
		t.Fatalf("array prompt: %v %+v", err, req2)
	}

	for _, bad := range []string{`{"model":"m"}`, `{"prompt":"x"}`, `{"model":"m","prompt":5}`, `{"model":"m","prompt":[5]}`} {
		if _, err := ParseCompletions([]byte(bad)); err == nil {
			t.Errorf("%s should fail", bad)
		}
	}

	a := Answer{Text: "Hello world"}
	_ = a.Normalize()
	env := BuildCompletion(meta, a)
	if env.Object != "text_completion" || env.ID != "cmpl-abc123" || env.Choices[0].Text != "Hello world" {
		t.Fatalf("env: %+v", env)
	}

	st := NewStream(EndpointCompletions, meta, true)
	var frames []string
	frames = append(frames, st.Delta("Hello")...)
	frames = append(frames, st.Finish(env, a)...)
	joined := strings.Join(frames, "")
	if !strings.Contains(joined, `"text":"Hello"`) || !strings.Contains(joined, `"text":" world"`) ||
		!strings.Contains(joined, `"finish_reason":"stop"`) || !strings.Contains(joined, `"usage"`) ||
		frames[len(frames)-1] != Done {
		t.Fatalf("completion stream: %s", joined)
	}
}

func TestEmbeddingsDeterminismNormAndFormats(t *testing.T) {
	req, err := ParseEmbeddings([]byte(`{"model":"human-gpt","input":["hello","world"],"dimensions":64}`))
	if err != nil {
		t.Fatal(err.Message)
	}
	r1 := BuildEmbeddings(req)
	r2 := BuildEmbeddings(req)
	if !reflect.DeepEqual(r1, r2) {
		t.Fatal("embeddings must be deterministic")
	}
	if r1.Object != "list" || len(r1.Data) != 2 || r1.Usage.PromptTokens != Tokens("hello")+Tokens("world") {
		t.Fatalf("resp: %+v", r1)
	}
	vec := r1.Data[0].Embedding.([]float32)
	if len(vec) != 64 {
		t.Fatalf("dims %d", len(vec))
	}
	var sumSq float64
	for _, v := range vec {
		sumSq += float64(v) * float64(v)
	}
	if math.Abs(math.Sqrt(sumSq)-1.0) > 1e-5 {
		t.Fatalf("not unit length: norm=%v", math.Sqrt(sumSq))
	}

	// Base64 encoding decodes to exact same float32 slice.
	reqB64, err := ParseEmbeddings([]byte(`{"model":"human-gpt","input":"hello","dimensions":64,"encoding_format":"base64"}`))
	if err != nil {
		t.Fatal(err.Message)
	}
	rB64 := BuildEmbeddings(reqB64)
	rawBytes, decErr := base64.StdEncoding.DecodeString(rB64.Data[0].Embedding.(string))
	if decErr != nil || len(rawBytes) != 64*4 {
		t.Fatalf("b64 decode err=%v len=%d", decErr, len(rawBytes))
	}
	for i, want := range vec {
		got := math.Float32frombits(binary.LittleEndian.Uint32(rawBytes[i*4:]))
		if got != want {
			t.Fatalf("index %d: got %v want %v", i, got, want)
		}
	}

	// Token array input accepted.
	if _, err := ParseEmbeddings([]byte(`{"model":"m","input":[1,2,3]}`)); err != nil {
		t.Fatalf("token array failed: %v", err)
	}
	// Errors.
	for _, bad := range []string{
		`{"model":"m"}`,
		`{"model":"m","input":[]}`,
		`{"model":"m","input":"x","dimensions":0}`,
		`{"model":"m","input":"x","encoding_format":"hex"}`,
		`{"model":"m","input":[true]}`,
	} {
		if _, err := ParseEmbeddings([]byte(bad)); err == nil {
			t.Errorf("%s should fail", bad)
		}
	}
	_ = json.Valid
}
