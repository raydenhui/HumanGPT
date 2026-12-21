// Package server is the HTTP side of HumanGPT: the OpenAI-compatible /v1 API
// and the operator API under /api that the TUI (or any other client) uses.
package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/queue"
	"github.com/raydenhui/HumanGPT/internal/replay"
	"github.com/raydenhui/HumanGPT/internal/rules"
	"github.com/raydenhui/HumanGPT/internal/store"
)

// Server holds the app state and serves both APIs.
type Server struct {
	cfg      *config.Config
	store    *store.Store
	queue    *queue.Queue
	hub      *queue.Hub
	rules    *rules.Engine
	player   *replay.Player
	recorder *replay.Recorder
	version  string

	mu     sync.RWMutex
	models []config.Model
}

// New builds the server. Requests left pending by an earlier process can no
// longer be answered, so they are marked interrupted first.
func New(cfg *config.Config, st *store.Store, version string) (*Server, error) {
	models, err := config.LoadModels(cfg.ModelsConfig)
	if err != nil {
		return nil, err
	}
	var eng *rules.Engine
	if cfg.RulesFile != "" {
		eng, err = rules.Load(cfg.RulesFile)
		if err != nil {
			return nil, err
		}
	}
	var player *replay.Player
	if cfg.ReplayDir != "" {
		player, err = replay.Load(cfg.ReplayDir)
		if err != nil {
			return nil, err
		}
	}
	var recorder *replay.Recorder
	if cfg.RecordDir != "" {
		recorder, err = replay.NewRecorder(cfg.RecordDir)
		if err != nil {
			return nil, err
		}
	}
	if _, err := st.InterruptPending(); err != nil {
		return nil, err
	}
	hub := queue.NewHub()
	s := &Server{
		cfg: cfg, store: st, hub: hub, rules: eng, player: player, recorder: recorder,
		version: version, models: models, queue: queue.New(st, hub, cfg.RequestTimeout),
	}
	if raw := s.store.GetSetting(settingRequestTimeoutS, ""); raw != "" {
		if timeoutS, err := strconv.Atoi(raw); err == nil && timeoutS >= 0 {
			s.queue.SetTimeout(time.Duration(timeoutS) * time.Second)
		}
	}
	return s, nil
}

func (s *Server) currentRules() *rules.Engine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rules
}

func (s *Server) reloadRules() (int, int, error) {
	path := strings.TrimSpace(s.cfg.RulesFile)
	if path == "" {
		return 0, 0, errors.New("no --rules / RULES_FILE configured")
	}
	eng, err := rules.Load(path)
	if err != nil {
		return 0, 0, err
	}
	s.mu.Lock()
	s.rules = eng
	s.mu.Unlock()
	return eng.RuleCount(), eng.AutoCount(), nil
}

// Queue exposes the queue, for an in-process operator UI and for tests.
func (s *Server) Queue() *queue.Queue { return s.queue }

// Hub exposes the event hub.
func (s *Server) Hub() *queue.Hub { return s.hub }

// Shutdown releases every parked request with a 503, so open connections
// finish quickly instead of holding up the HTTP server's shutdown.
func (s *Server) Shutdown() { s.queue.InterruptAll() }

// Handler returns the full HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.version})
	})

	v1 := http.NewServeMux()
	v1.HandleFunc("GET /v1/models", s.listModels)
	v1.HandleFunc("GET /v1/models/{id...}", s.getModel)
	v1.HandleFunc("POST /v1/chat/completions", s.handleV1(openai.ParseChat))
	v1.HandleFunc("POST /v1/responses", s.handleV1(openai.ParseResponses))
	v1.HandleFunc("GET /v1/responses/{id}", s.getResponse)
	v1.HandleFunc("DELETE /v1/responses/{id}", s.deleteResponse)
	v1.HandleFunc("POST /v1/completions", s.handleV1(openai.ParseCompletions))
	v1.HandleFunc("POST /v1/embeddings", s.handleEmbeddings)
	v1.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, openai.NewError(http.StatusNotFound, "invalid_request_error", "unknown_url",
			"Unknown request URL: %s %s", r.Method, r.URL.Path))
	})
	mux.Handle("/v1/", s.cors(s.requireAPIKey(v1)))

	api := http.NewServeMux()
	s.operatorRoutes(api)
	mux.Handle("/api/", s.requireOperator(api))

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"name": "HumanGPT", "version": s.version,
			"api": "/v1", "operator_api": "/api",
			"hint": "Answer requests with the humangpt TUI: run `humangpt attach <this url>`.",
		})
	})
	return mux
}

// ---------------------------------------------------------------- middleware

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := s.effectiveAPIKey()
		if key != "" && !bearerMatches(r, key) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, openai.InvalidAPIKey())
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireOperator(next http.Handler) http.Handler {
	if s.cfg.OperatorToken == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !bearerMatches(r, s.cfg.OperatorToken) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, openai.NewError(http.StatusUnauthorized, "invalid_request_error", "invalid_operator_token",
				"Missing or wrong operator token"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearerMatches(r *http.Request, want string) bool {
	auth := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(auth, "Bearer ")
	return ok && strings.TrimSpace(token) == want
}

func (s *Server) cors(next http.Handler) http.Handler {
	if len(s.cfg.CORSOrigins) == 0 {
		return next
	}
	allowAll := false
	allowed := map[string]bool{}
	for _, o := range s.cfg.CORSOrigins {
		if o == "*" {
			allowAll = true
		}
		allowed[o] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && (allowAll || allowed[origin]) {
			h := w.Header()
			if allowAll {
				h.Set("Access-Control-Allow-Origin", "*")
			} else {
				h.Set("Access-Control-Allow-Origin", origin)
				h.Add("Vary", "Origin")
			}
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
				reqHeaders := r.Header.Get("Access-Control-Request-Headers")
				if reqHeaders == "" {
					reqHeaders = "Authorization, Content-Type"
				}
				h.Set("Access-Control-Allow-Headers", reqHeaders)
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeRawJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeError(w http.ResponseWriter, e *openai.APIError) {
	writeRawJSON(w, e.Status, e.JSON())
}

func (s *Server) buildEnvelope(endpoint string, meta openai.Meta, a openai.Answer) any {
	switch endpoint {
	case openai.EndpointResponses:
		return openai.BuildResponse(meta, a)
	case openai.EndpointCompletions:
		return openai.BuildCompletion(meta, a)
	default:
		return openai.BuildChat(meta, a)
	}
}

// storeError maps store and queue errors to operator API errors.
func storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, openai.NewError(http.StatusNotFound, "invalid_request_error", "request_not_found", "No such request"))
	case errors.Is(err, store.ErrNotPending):
		writeError(w, openai.NewError(http.StatusConflict, "invalid_request_error", "request_not_pending",
			"The request is not pending; only pending requests can be changed"))
	case errors.Is(err, queue.ErrNotStreaming):
		writeError(w, openai.NewError(http.StatusConflict, "invalid_request_error", "request_not_streaming",
			"Live deltas only apply to streaming requests"))
	default:
		writeError(w, openai.NewError(http.StatusInternalServerError, "server_error", "", "%s", err.Error()))
	}
}

// ---------------------------------------------------------------- settings

const (
	settingStreamMode      = "stream_mode"
	settingChunkDelay      = "stream_chunk_delay_ms"
	settingCharGrace       = "char_grace_ms"
	settingAPIKey          = "api_key"
	settingRequestTimeoutS = "request_timeout_s"
	settingTheme           = "theme"
	settingBell            = "bell"
	settingRulesPaused     = "rules_paused"
)

// ValidTheme reports whether name is a supported TUI theme preset.
func ValidTheme(name string) bool {
	return name == "dark" || name == "light" || name == "high-contrast"
}

// Settings are the defaults the operator can change at run time.
type Settings struct {
	StreamMode      string `json:"stream_mode"`
	ChunkDelayMS    int    `json:"stream_chunk_delay_ms"`
	CharGraceMS     int    `json:"char_grace_ms"`
	APIKey          string `json:"api_key"`
	RequestTimeoutS int    `json:"request_timeout_s"`
	Theme           string `json:"theme"`
	Bell            bool   `json:"bell"`
	RulesPaused     bool   `json:"rules_paused"`
}

func (s *Server) effectiveAPIKey() string {
	return strings.TrimSpace(s.store.GetSetting(settingAPIKey, s.cfg.APIKey))
}

func (s *Server) settings() Settings {
	mode := s.store.GetSetting(settingStreamMode, s.cfg.StreamMode)
	if !openai.ValidMode(mode) {
		mode = s.cfg.StreamMode
	}
	delay, err := strconv.Atoi(s.store.GetSetting(settingChunkDelay, ""))
	if err != nil || delay < 0 {
		delay = int(s.cfg.ChunkDelay / time.Millisecond)
	}
	charGrace, err := strconv.Atoi(s.store.GetSetting(settingCharGrace, ""))
	if err != nil || charGrace < 0 {
		charGrace = int(s.cfg.CharGrace / time.Millisecond)
	}
	timeoutS, err := strconv.Atoi(s.store.GetSetting(settingRequestTimeoutS, ""))
	if err != nil || timeoutS < 0 {
		timeoutS = int(s.cfg.RequestTimeout / time.Second)
	}
	themeName := s.store.GetSetting(settingTheme, "dark")
	if !ValidTheme(themeName) {
		themeName = "dark"
	}
	bell := s.store.GetSetting(settingBell, "") == "true"
	rulesPaused := s.store.GetSetting(settingRulesPaused, "") == "true"
	return Settings{
		StreamMode:      mode,
		ChunkDelayMS:    delay,
		CharGraceMS:     charGrace,
		APIKey:          s.effectiveAPIKey(),
		RequestTimeoutS: timeoutS,
		Theme:           themeName,
		Bell:            bell,
		RulesPaused:     rulesPaused,
	}
}

// ---------------------------------------------------------------- models

// ModelArchitecture describes model input/output modalities in OpenAI/vLLM catalogs.
type ModelArchitecture struct {
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
}

// ModelCapabilities advertises optional model capabilities for client discovery.
type ModelCapabilities struct {
	Vision    bool `json:"vision"`
	ToolUse   bool `json:"tool_use"`
	Streaming bool `json:"streaming"`
}

// ModelEntry is one item of the merged model catalog.
type ModelEntry struct {
	ID              string             `json:"id"`
	Object          string             `json:"object"`
	Created         int64              `json:"created"`
	OwnedBy         string             `json:"owned_by"`
	Description     string             `json:"description,omitempty"`
	Pricing         any                `json:"pricing,omitempty"`
	MaxModelLen     int                `json:"max_model_len,omitempty"`
	ContextLength   int                `json:"context_length,omitempty"`
	InputModalities []string           `json:"input_modalities,omitempty"`
	Architecture    *ModelArchitecture `json:"architecture,omitempty"`
	Capabilities    *ModelCapabilities `json:"capabilities,omitempty"`
	SupportsVision  bool               `json:"supports_vision"`
	Source          string             `json:"-"`
}

func defaultModelEntry(id string, created int64, ownedBy, source string) ModelEntry {
	return ModelEntry{
		ID:              id,
		Object:          "model",
		Created:         created,
		OwnedBy:         ownedBy,
		MaxModelLen:     128000,
		ContextLength:   128000,
		InputModalities: []string{"text", "image"},
		Architecture: &ModelArchitecture{
			InputModalities:  []string{"text", "image"},
			OutputModalities: []string{"text"},
		},
		Capabilities: &ModelCapabilities{
			Vision:    true,
			ToolUse:   true,
			Streaming: true,
		},
		SupportsVision: true,
		Source:         source,
	}
}

func ensureModality(list []string, mod string, present bool) []string {
	var out []string
	found := false
	for _, m := range list {
		if m == mod {
			if present {
				out = append(out, m)
				found = true
			}
			continue
		}
		out = append(out, m)
	}
	if present && !found {
		out = append(out, mod)
	}
	return out
}

func applyModelOverrides(e *ModelEntry, vision, toolUse *bool, maxModelLen int) {
	if maxModelLen > 0 {
		e.MaxModelLen = maxModelLen
		e.ContextLength = maxModelLen
	}
	if vision != nil {
		e.SupportsVision = *vision
		if e.Capabilities == nil {
			e.Capabilities = &ModelCapabilities{Streaming: true, ToolUse: true}
		}
		e.Capabilities.Vision = *vision
		e.InputModalities = ensureModality(e.InputModalities, "image", *vision)
		if e.Architecture != nil {
			e.Architecture.InputModalities = ensureModality(e.Architecture.InputModalities, "image", *vision)
		}
	}
	if toolUse != nil {
		if e.Capabilities == nil {
			e.Capabilities = &ModelCapabilities{Streaming: true, Vision: e.SupportsVision}
		}
		e.Capabilities.ToolUse = *toolUse
	}
}

// Catalog merges the configured models with the ones added or described in
// the operator UI. The config file sets the ids; the store can add ids and
// override description, pricing, or capability metadata.
func (s *Server) Catalog() []ModelEntry {
	s.mu.RLock()
	base := s.models
	s.mu.RUnlock()
	var out []ModelEntry
	index := map[string]int{}
	for _, m := range base {
		index[m.ID] = len(out)
		entry := defaultModelEntry(m.ID, m.Created, m.OwnedBy, "config")
		applyModelOverrides(&entry, m.Vision, m.ToolUse, m.MaxModelLen)
		out = append(out, entry)
	}
	metas, _ := s.store.ListModelMeta()
	for _, meta := range metas {
		i, ok := index[meta.ID]
		if !ok {
			i = len(out)
			out = append(out, defaultModelEntry(meta.ID, 1715367049, "humangpt", "store"))
		}
		out[i].Description = meta.Description
		if meta.Pricing != "" {
			var p any
			if json.Unmarshal([]byte(meta.Pricing), &p) == nil {
				out[i].Pricing = p
			}
		}
		applyModelOverrides(&out[i], meta.Vision, meta.ToolUse, meta.MaxModelLen)
	}
	return out
}

func (s *Server) listModels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": s.Catalog()})
}

func (s *Server) getModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	for _, m := range s.Catalog() {
		if m.ID == id {
			writeJSON(w, http.StatusOK, m)
			return
		}
	}
	writeError(w, openai.ModelNotFound(id))
}
