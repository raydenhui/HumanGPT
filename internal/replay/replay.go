// Package replay records operator answers as JSON fixtures and replays them
// automatically against matching requests.
package replay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/raydenhui/HumanGPT/internal/openai"
)

// Fixture is one recorded request/answer pair saved on disk.
type Fixture struct {
	Endpoint   string        `json:"endpoint"`
	Model      string        `json:"model"`
	PromptHash string        `json:"prompt_hash"`
	LastUser   string        `json:"last_user"`
	Answer     openai.Answer `json:"answer"`
	RecordedAt int64         `json:"recorded_at"`
}

// PromptHash computes a deterministic digest of endpoint, model, and messages.
func PromptHash(endpoint, model string, sum openai.Summary) string {
	b, _ := json.Marshal(struct {
		Endpoint string           `json:"endpoint"`
		Model    string           `json:"model"`
		Messages []openai.Message `json:"messages"`
	}{Endpoint: endpoint, Model: model, Messages: sum.Messages})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// LastUserText returns the text of the most recent user message (or the last message).
func LastUserText(sum openai.Summary) string {
	for i := len(sum.Messages) - 1; i >= 0; i-- {
		if sum.Messages[i].Role == "user" {
			return sum.Messages[i].Text
		}
	}
	if len(sum.Messages) > 0 {
		return sum.Messages[len(sum.Messages)-1].Text
	}
	return ""
}

// Recorder writes answered requests to a fixture directory.
type Recorder struct {
	dir string
	mu  sync.Mutex
	seq int
}

// NewRecorder creates dir if missing and returns a Recorder that appends
// numbered fixture files.
func NewRecorder(dir string) (*Recorder, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create record dir: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	seq := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			seq++
		}
	}
	return &Recorder{dir: dir, seq: seq}, nil
}

// Record saves one request/answer pair as <dir>/<0001>_<reqID>.json.
func (r *Recorder) Record(reqID, endpoint, model string, sum openai.Summary, a openai.Answer) error {
	fix := Fixture{
		Endpoint:   endpoint,
		Model:      model,
		PromptHash: PromptHash(endpoint, model, sum),
		LastUser:   LastUserText(sum),
		Answer:     a,
		RecordedAt: time.Now().Unix(),
	}
	raw, err := json.MarshalIndent(fix, "", "  ")
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.seq++
	name := fmt.Sprintf("%04d_%s.json", r.seq, reqID)
	r.mu.Unlock()
	return os.WriteFile(filepath.Join(r.dir, name), append(raw, '\n'), 0o644)
}

// Player replays recorded fixtures for matching /v1 requests.
type Player struct {
	mu       sync.Mutex
	fixtures []Fixture
	used     []bool
}

// Load reads every *.json fixture in dir sorted by filename.
func Load(dir string) (*Player, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read replay dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	fixtures := make([]Fixture, 0, len(names))
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		var f Fixture
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		fixtures = append(fixtures, f)
	}
	return &Player{fixtures: fixtures, used: make([]bool, len(fixtures))}, nil
}

// Count returns the number of loaded fixtures.
func (p *Player) Count() int {
	if p == nil {
		return 0
	}
	return len(p.fixtures)
}

// Match finds an answer for req. It checks exact (endpoint, model, prompt_hash)
// first and falls back to (endpoint, last_user), preferring unused fixtures so
// multi-turn sequences with repeated prompts replay in order.
func (p *Player) Match(req *openai.Request) (*openai.Answer, bool) {
	if p == nil || req == nil || len(p.fixtures) == 0 {
		return nil, false
	}
	hash := PromptHash(req.Endpoint, req.Model, req.Summary)
	last := LastUserText(req.Summary)

	p.mu.Lock()
	defer p.mu.Unlock()

	if idx := p.find(func(f Fixture) bool {
		return f.Endpoint == req.Endpoint && f.Model == req.Model && f.PromptHash == hash
	}); idx >= 0 {
		return copyAnswer(p.fixtures[idx].Answer), true
	}
	if last != "" {
		if idx := p.find(func(f Fixture) bool {
			return f.Endpoint == req.Endpoint && f.LastUser == last
		}); idx >= 0 {
			return copyAnswer(p.fixtures[idx].Answer), true
		}
	}
	return nil, false
}

func (p *Player) find(pred func(Fixture) bool) int {
	lastMatch := -1
	for i, f := range p.fixtures {
		if !pred(f) {
			continue
		}
		if !p.used[i] {
			p.used[i] = true
			return i
		}
		lastMatch = i
	}
	return lastMatch
}

func copyAnswer(a openai.Answer) *openai.Answer {
	cp := a
	if len(a.ToolCalls) > 0 {
		cp.ToolCalls = append([]openai.ToolCall(nil), a.ToolCalls...)
	}
	_ = cp.Normalize()
	return &cp
}
