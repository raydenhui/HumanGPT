// Package rules matches incoming /v1 requests against YAML rules to either
// answer automatically or suggest a reply to the operator.
package rules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/schema"
)

// Unmatched policies when rules are active and none match.
const (
	UnmatchedWait    = "wait"
	UnmatchedError   = "error"
	UnmatchedDefault = "default"
)

// Rule modes.
const (
	ModeAuto    = "auto"
	ModeSuggest = "suggest"
)

// File is the top-level YAML rules document.
type File struct {
	Unmatched    string `yaml:"unmatched"`
	DefaultReply string `yaml:"default_reply"`
	Rules        []Rule `yaml:"rules"`
}

// Rule is one match + action entry.
type Rule struct {
	Name         string         `yaml:"name"`
	Mode         string         `yaml:"mode"`
	Once         bool           `yaml:"once"`
	Match        MatchSpec      `yaml:"match"`
	DelayMS      int            `yaml:"delay_ms"`
	ChunkDelayMS int            `yaml:"chunk_delay_ms"`
	Reply        *ReplySpec     `yaml:"reply"`
	ToolCall     *ToolCallSpec  `yaml:"tool_call"`
	ToolCalls    []ToolCallSpec `yaml:"tool_calls"`
	Error        *ErrorSpec     `yaml:"error"`
}

// MatchSpec filters which requests a rule applies to.
type MatchSpec struct {
	Endpoint        string `yaml:"endpoint"`
	Model           string `yaml:"model"`
	UserRegex       string `yaml:"user_regex"`
	SystemRegex     string `yaml:"system_regex"`
	ToolResultRegex string `yaml:"tool_result_regex"`
	LastRole        string `yaml:"last_role"`
	HasImages       *bool  `yaml:"has_images"`
	MinMessages     int    `yaml:"min_messages"`
	MaxMessages     int    `yaml:"max_messages"`
	Turn            int    `yaml:"turn"`
	HasTool         string `yaml:"has_tool"`
	ToolChoice      string `yaml:"tool_choice"`
}

// ReplySpec defines a text, JSON schema, or refusal answer.
type ReplySpec struct {
	Text         string `yaml:"text"`
	Reasoning    string `yaml:"reasoning"`
	AutoJSON     bool   `yaml:"auto_json"`
	FinishReason string `yaml:"finish_reason"`
	Refusal      string `yaml:"refusal"`
}

// ToolCallSpec defines a tool call action.
type ToolCallSpec struct {
	Name      string `yaml:"name"`
	AutoArgs  bool   `yaml:"auto_args"`
	Arguments any    `yaml:"arguments"`
}

// ErrorSpec defines an injected error action.
type ErrorSpec struct {
	Status        int    `yaml:"status"`
	Type          string `yaml:"type"`
	Code          string `yaml:"code"`
	Message       string `yaml:"message"`
	RetryAfterS   int    `yaml:"retry_after_s"`
	DropMidStream bool   `yaml:"drop_mid_stream"`
}

// Suggestion is surfaced to the operator UI for mode: suggest rules.
type Suggestion struct {
	RuleName     string              `json:"rule_name"`
	Text         string              `json:"text"`
	Reasoning    string              `json:"reasoning,omitempty"`
	ToolCalls    []openai.ToolCall   `json:"tool_calls,omitempty"`
	FinishReason string              `json:"finish_reason,omitempty"`
	Refusal      string              `json:"refusal,omitempty"`
	Error        *openai.InjectError `json:"error,omitempty"`
}

// Result is the outcome of matching a request against an Engine.
type Result struct {
	Mode         string
	RuleName     string
	DelayMS      int
	ChunkDelayMS int
	Answer       *openai.Answer
	Error        *openai.InjectError
	Suggestion   *Suggestion
}

type compiledRule struct {
	rule         Rule
	re           *regexp.Regexp
	sysRe        *regexp.Regexp
	toolResultRe *regexp.Regexp
}

// Engine evaluates compiled rules against requests.
type Engine struct {
	unmatched    string
	defaultReply string
	rules        []compiledRule

	mu   sync.Mutex
	used []bool
}

var validLastRoles = map[string]bool{
	"system":    true,
	"developer": true,
	"user":      true,
	"assistant": true,
	"tool":      true,
}

// Parse validates YAML rules bytes and builds an Engine.
func Parse(data []byte) (*Engine, error) {
	var f File
	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&f); err != nil {
			return nil, fmt.Errorf("parse rules: %w", err)
		}
	}

	unmatched := f.Unmatched
	if unmatched == "" {
		unmatched = UnmatchedWait
	}
	switch unmatched {
	case UnmatchedWait, UnmatchedError, UnmatchedDefault:
	default:
		return nil, fmt.Errorf("unmatched must be wait, error, or default, got %q", unmatched)
	}
	defReply := f.DefaultReply
	if unmatched == UnmatchedDefault && defReply == "" {
		defReply = "Default mock response"
	}

	compiled := make([]compiledRule, 0, len(f.Rules))
	for i, r := range f.Rules {
		if r.Name == "" {
			r.Name = fmt.Sprintf("rule_%d", i+1)
		}
		if r.Mode == "" {
			r.Mode = ModeAuto
		}
		if r.Mode != ModeAuto && r.Mode != ModeSuggest {
			return nil, fmt.Errorf("rule %q: mode must be auto or suggest, got %q", r.Name, r.Mode)
		}
		if r.DelayMS < 0 || r.ChunkDelayMS < 0 {
			return nil, fmt.Errorf("rule %q: delays must be >= 0", r.Name)
		}
		if r.Match.LastRole != "" && !validLastRoles[r.Match.LastRole] {
			return nil, fmt.Errorf("rule %q: invalid last_role %q", r.Name, r.Match.LastRole)
		}
		if r.Match.MinMessages < 0 || r.Match.MaxMessages < 0 {
			return nil, fmt.Errorf("rule %q: min_messages and max_messages must be >= 0", r.Name)
		}
		if r.Match.MaxMessages > 0 && r.Match.MinMessages > r.Match.MaxMessages {
			return nil, fmt.Errorf("rule %q: min_messages (%d) exceeds max_messages (%d)", r.Name, r.Match.MinMessages, r.Match.MaxMessages)
		}
		if r.Match.Turn < 0 {
			return nil, fmt.Errorf("rule %q: turn must be >= 0", r.Name)
		}

		var re, sysRe, toolResultRe *regexp.Regexp
		if r.Match.UserRegex != "" {
			var err error
			re, err = regexp.Compile(r.Match.UserRegex)
			if err != nil {
				return nil, fmt.Errorf("rule %q: invalid user_regex: %w", r.Name, err)
			}
		}
		if r.Match.SystemRegex != "" {
			var err error
			sysRe, err = regexp.Compile(r.Match.SystemRegex)
			if err != nil {
				return nil, fmt.Errorf("rule %q: invalid system_regex: %w", r.Name, err)
			}
		}
		if r.Match.ToolResultRegex != "" {
			var err error
			toolResultRe, err = regexp.Compile(r.Match.ToolResultRegex)
			if err != nil {
				return nil, fmt.Errorf("rule %q: invalid tool_result_regex: %w", r.Name, err)
			}
		}

		hasTools := r.ToolCall != nil || len(r.ToolCalls) > 0
		hasAction := r.Reply != nil || hasTools || r.Error != nil
		if !hasAction {
			return nil, fmt.Errorf("rule %q: must define reply, tool_call(s), or error", r.Name)
		}
		if r.Error != nil && (r.Reply != nil || hasTools) {
			return nil, fmt.Errorf("rule %q: cannot combine error with reply or tool_call", r.Name)
		}

		for _, tc := range collectToolSpecs(r) {
			if strings.TrimSpace(tc.Name) == "" {
				return nil, fmt.Errorf("rule %q: tool_call name is required", r.Name)
			}
		}

		if r.Reply != nil {
			probe := openai.Answer{Text: r.Reply.Text, Refusal: r.Reply.Refusal, FinishReason: r.Reply.FinishReason}
			if err := probe.Normalize(); err != nil {
				return nil, fmt.Errorf("rule %q: %w", r.Name, err)
			}
		}

		compiled = append(compiled, compiledRule{rule: r, re: re, sysRe: sysRe, toolResultRe: toolResultRe})
	}

	return &Engine{
		unmatched:    unmatched,
		defaultReply: defReply,
		rules:        compiled,
		used:         make([]bool, len(compiled)),
	}, nil
}

// Load reads and parses a YAML rules file.
func Load(path string) (*Engine, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Check validates a YAML rules file on disk.
func Check(path string) error {
	_, err := Load(path)
	return err
}

// UnmatchedMode returns the configured fallback ("wait", "error", or "default").
func (e *Engine) UnmatchedMode() string {
	if e == nil {
		return UnmatchedWait
	}
	return e.unmatched
}

// DefaultReply returns the reply used when unmatched is "default".
func (e *Engine) DefaultReply() string {
	if e == nil {
		return ""
	}
	return e.defaultReply
}

// RuleCount returns the total number of rules.
func (e *Engine) RuleCount() int {
	if e == nil {
		return 0
	}
	return len(e.rules)
}

// AutoCount returns the number of rules with mode "auto".
func (e *Engine) AutoCount() int {
	if e == nil {
		return 0
	}
	n := 0
	for _, cr := range e.rules {
		if cr.rule.Mode == ModeAuto {
			n++
		}
	}
	return n
}

// Match returns the Result for the first matching rule, consuming once:true auto rules.
func (e *Engine) Match(req *openai.Request) *Result {
	return e.match(req, true)
}

// MatchSuggest returns the first matching rule without consuming once:true rules.
func (e *Engine) MatchSuggest(req *openai.Request) *Result {
	return e.match(req, false)
}

// Reset clears consumption state for all once:true rules.
func (e *Engine) Reset() {
	if e == nil {
		return
	}
	e.mu.Lock()
	for i := range e.used {
		e.used[i] = false
	}
	e.mu.Unlock()
}

func (e *Engine) match(req *openai.Request, consume bool) *Result {
	if e == nil || req == nil {
		return nil
	}
	lastUser := lastUserMessage(req.Summary)
	lastTool := lastToolResult(req.Summary)
	sysText := systemText(req.Summary)
	turns := userTurnCount(req.Summary)

	e.mu.Lock()
	defer e.mu.Unlock()

	for i, cr := range e.rules {
		if cr.rule.Once && e.used[i] {
			continue
		}
		captures, ok := matchRule(cr, req, lastUser, lastTool, sysText, turns)
		if !ok {
			continue
		}
		if consume && cr.rule.Once && cr.rule.Mode == ModeAuto {
			e.used[i] = true
		}
		return buildResult(cr.rule, req, lastUser, lastTool, captures)
	}
	return nil
}

func matchRule(cr compiledRule, req *openai.Request, lastUser, lastTool, sysText string, turns int) ([]string, bool) {
	m := cr.rule.Match
	if m.Endpoint != "" && m.Endpoint != req.Endpoint {
		return nil, false
	}
	if m.Model != "" && !matchGlob(m.Model, req.Model) {
		return nil, false
	}
	if m.HasTool != "" && !hasTool(req.Summary.Tools, m.HasTool) {
		return nil, false
	}
	if m.ToolChoice != "" && !matchToolChoice(m.ToolChoice, req.Summary.ToolChoice) {
		return nil, false
	}
	if m.LastRole != "" {
		if len(req.Summary.Messages) == 0 || req.Summary.Messages[len(req.Summary.Messages)-1].Role != m.LastRole {
			return nil, false
		}
	}
	if m.HasImages != nil && (req.Summary.Images > 0) != *m.HasImages {
		return nil, false
	}
	if m.MinMessages > 0 && len(req.Summary.Messages) < m.MinMessages {
		return nil, false
	}
	if m.MaxMessages > 0 && len(req.Summary.Messages) > m.MaxMessages {
		return nil, false
	}
	if m.Turn > 0 && turns != m.Turn {
		return nil, false
	}
	if cr.sysRe != nil && !cr.sysRe.MatchString(sysText) {
		return nil, false
	}
	if cr.toolResultRe != nil && !cr.toolResultRe.MatchString(lastTool) {
		return nil, false
	}
	if cr.re != nil {
		sub := cr.re.FindStringSubmatch(lastUser)
		if sub == nil {
			return nil, false
		}
		return sub, true
	}
	return nil, true
}

func matchGlob(pattern, value string) bool {
	if pattern == value || pattern == "*" {
		return true
	}
	ok, err := filepath.Match(pattern, value)
	return err == nil && ok
}

func hasTool(tools []openai.Tool, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func matchToolChoice(want string, raw any) bool {
	info := openai.ParseToolChoice(raw)
	if want == info.Mode {
		return true
	}
	if info.Mode == openai.ToolChoiceSpecific {
		return want == "specific:"+info.ForcedTool || want == info.ForcedTool
	}
	return false
}

func buildResult(r Rule, req *openai.Request, lastUser, lastTool string, captures []string) *Result {
	res := &Result{
		Mode:         r.Mode,
		RuleName:     r.Name,
		DelayMS:      r.DelayMS,
		ChunkDelayMS: r.ChunkDelayMS,
	}
	if r.Error != nil {
		inj := &openai.InjectError{
			Status:        r.Error.Status,
			Type:          r.Error.Type,
			Code:          r.Error.Code,
			Message:       renderVars(r.Error.Message, req, lastUser, lastTool, captures),
			RetryAfterS:   r.Error.RetryAfterS,
			DropMidStream: r.Error.DropMidStream,
		}
		res.Error = inj
		res.Suggestion = &Suggestion{RuleName: r.Name, Error: inj}
		return res
	}

	ans := openai.Answer{}
	if r.Reply != nil {
		if r.Reply.AutoJSON {
			rf := openai.ParseResponseFormat(req.Summary.ResponseFormat)
			if len(rf.Schema) > 0 {
				if gen, err := schema.GenerateJSON(rf.Schema, false); err == nil && gen != "" {
					ans.Text = gen
				}
			}
			if ans.Text == "" {
				if r.Reply.Text != "" {
					ans.Text = renderVars(r.Reply.Text, req, lastUser, lastTool, captures)
				} else {
					ans.Text = "{}"
				}
			}
		} else {
			ans.Text = renderVars(r.Reply.Text, req, lastUser, lastTool, captures)
		}
		ans.FinishReason = r.Reply.FinishReason
		ans.Reasoning = renderVars(r.Reply.Reasoning, req, lastUser, lastTool, captures)
		ans.Refusal = renderVars(r.Reply.Refusal, req, lastUser, lastTool, captures)
	}
	for _, spec := range collectToolSpecs(r) {
		args := buildToolArgs(spec, req, lastUser, lastTool, captures)
		ans.ToolCalls = append(ans.ToolCalls, openai.ToolCall{
			Name:      spec.Name,
			Arguments: args,
		})
	}
	_ = ans.Normalize()
	res.Answer = &ans
	res.Suggestion = &Suggestion{
		RuleName:     r.Name,
		Text:         ans.Text,
		Reasoning:    ans.Reasoning,
		ToolCalls:    ans.ToolCalls,
		FinishReason: ans.FinishReason,
		Refusal:      ans.Refusal,
	}
	return res
}

func collectToolSpecs(r Rule) []ToolCallSpec {
	var out []ToolCallSpec
	if r.ToolCall != nil {
		out = append(out, *r.ToolCall)
	}
	out = append(out, r.ToolCalls...)
	return out
}

func buildToolArgs(spec ToolCallSpec, req *openai.Request, lastUser, lastTool string, captures []string) string {
	if spec.AutoArgs {
		for _, t := range req.Summary.Tools {
			if t.Name == spec.Name {
				gen, err := schema.GenerateJSON(t.Parameters, false)
				if err == nil && gen != "" {
					return gen
				}
			}
		}
		return "{}"
	}
	if spec.Arguments == nil {
		return "{}"
	}
	if s, ok := spec.Arguments.(string); ok {
		s = renderVars(s, req, lastUser, lastTool, captures)
		if strings.TrimSpace(s) == "" {
			return "{}"
		}
		return s
	}
	rendered := renderAny(spec.Arguments, req, lastUser, lastTool, captures)
	b, err := json.Marshal(rendered)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func renderAny(v any, req *openai.Request, lastUser, lastTool string, captures []string) any {
	switch x := v.(type) {
	case string:
		return renderVars(x, req, lastUser, lastTool, captures)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = renderAny(val, req, lastUser, lastTool, captures)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = renderAny(val, req, lastUser, lastTool, captures)
		}
		return out
	default:
		return v
	}
}

func renderVars(s string, req *openai.Request, lastUser, lastTool string, captures []string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	out := strings.ReplaceAll(s, "{{last_user}}", lastUser)
	out = strings.ReplaceAll(out, "{{last_tool_result}}", lastTool)
	out = strings.ReplaceAll(out, "{{model}}", req.Model)
	out = strings.ReplaceAll(out, "{{endpoint}}", req.Endpoint)
	for i, cap := range captures {
		out = strings.ReplaceAll(out, "{{match."+strconv.Itoa(i)+"}}", cap)
	}
	return out
}

func lastUserMessage(sum openai.Summary) string {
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

func lastToolResult(sum openai.Summary) string {
	for i := len(sum.Messages) - 1; i >= 0; i-- {
		if sum.Messages[i].Role == "tool" {
			return sum.Messages[i].Text
		}
	}
	return ""
}

func systemText(sum openai.Summary) string {
	var parts []string
	for _, msg := range sum.Messages {
		if (msg.Role == "system" || msg.Role == "developer") && msg.Text != "" {
			parts = append(parts, msg.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func userTurnCount(sum openai.Summary) int {
	n := 0
	for _, msg := range sum.Messages {
		if msg.Role == "user" {
			n++
		}
	}
	return n
}
