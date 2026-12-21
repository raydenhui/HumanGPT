// Package config reads settings from a .env file, the environment, and flags.
// Flags win over the environment, and the environment wins over the file.
package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Config is the server configuration.
type Config struct {
	Host           string
	Port           int
	DBPath         string
	APIKey         string // OPENAI_API_KEY: when set, /v1 calls must send it
	OperatorToken  string // OPERATOR_TOKEN: when set, /api calls must send it
	RequestTimeout time.Duration
	ChunkDelay     time.Duration
	CharGrace      time.Duration
	StreamMode     string
	ModelsConfig   string
	RulesFile      string
	RecordDir      string
	ReplayDir      string
	CORSOrigins    []string
	SSEKeepalive   time.Duration
}

// Keys lists every environment variable Config reads.
var Keys = []string{
	"HOST", "PORT", "DB_PATH", "OPENAI_API_KEY", "OPERATOR_TOKEN", "MOCK_REQUEST_TIMEOUT_S",
	"MOCK_STREAM_CHUNK_DELAY_MS", "MOCK_CHAR_GRACE_MS", "MOCK_STREAM_MODE", "MODELS_CONFIG", "RULES_FILE",
	"RECORD_DIR", "REPLAY_DIR", "CORS_ORIGINS", "UI_SSE_KEEPALIVE_S",
}

// DefaultDBPath is the database location when DB_PATH is not set: the user's
// data folder, so a downloaded binary works from any directory.
func DefaultDBPath() string {
	var base string
	switch runtime.GOOS {
	case "windows":
		base = os.Getenv("LOCALAPPDATA")
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, "Library", "Application Support")
		}
	default:
		base = os.Getenv("XDG_DATA_HOME")
		if base == "" {
			if home, err := os.UserHomeDir(); err == nil {
				base = filepath.Join(home, ".local", "share")
			}
		}
	}
	if base == "" {
		return filepath.Join("data", "humangpt.db")
	}
	return filepath.Join(base, "humangpt", "humangpt.db")
}

// ReadDotenv parses a KEY=VALUE file. A missing file is not an error.
// Values may be wrapped in single or double quotes.
func ReadDotenv(path string) (map[string]string, error) {
	out := map[string]string{}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		text = strings.TrimPrefix(text, "export ")
		key, value, ok := strings.Cut(text, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("%s:%d: expected KEY=VALUE", path, line)
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		out[key] = value
	}
	return out, sc.Err()
}

// Load builds a Config from a .env file and an environment lookup. Pass
// os.LookupEnv for the real environment.
func Load(dotenvPath string, lookup func(string) (string, bool)) (*Config, error) {
	file, err := ReadDotenv(dotenvPath)
	if err != nil {
		return nil, err
	}
	get := func(key, def string) string {
		if v, ok := lookup(key); ok {
			return v
		}
		if v, ok := file[key]; ok {
			return v
		}
		return def
	}
	intVal := func(key, def string) (int, error) {
		raw := get(key, def)
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer, got %q", key, raw)
		}
		if n < 0 {
			return 0, fmt.Errorf("%s must be >= 0, got %d", key, n)
		}
		return n, nil
	}

	c := &Config{
		Host:          get("HOST", "127.0.0.1"),
		DBPath:        get("DB_PATH", DefaultDBPath()),
		APIKey:        get("OPENAI_API_KEY", ""),
		OperatorToken: get("OPERATOR_TOKEN", ""),
		StreamMode:    get("MOCK_STREAM_MODE", "word-chunk"),
		ModelsConfig:  get("MODELS_CONFIG", ""),
		RulesFile:     get("RULES_FILE", ""),
		RecordDir:     get("RECORD_DIR", ""),
		ReplayDir:     get("REPLAY_DIR", ""),
	}
	if c.Port, err = intVal("PORT", "8000"); err != nil {
		return nil, err
	}
	timeout, err := intVal("MOCK_REQUEST_TIMEOUT_S", "600")
	if err != nil {
		return nil, err
	}
	delay, err := intVal("MOCK_STREAM_CHUNK_DELAY_MS", "0")
	if err != nil {
		return nil, err
	}
	charGrace, err := intVal("MOCK_CHAR_GRACE_MS", "250")
	if err != nil {
		return nil, err
	}
	keepalive, err := intVal("UI_SSE_KEEPALIVE_S", "25")
	if err != nil {
		return nil, err
	}
	c.RequestTimeout = time.Duration(timeout) * time.Second
	c.ChunkDelay = time.Duration(delay) * time.Millisecond
	c.CharGrace = time.Duration(charGrace) * time.Millisecond
	c.SSEKeepalive = time.Duration(max(keepalive, 1)) * time.Second
	for _, o := range strings.Split(get("CORS_ORIGINS", "*"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			c.CORSOrigins = append(c.CORSOrigins, o)
		}
	}
	return c, c.Validate()
}

// Validate checks values that flags may have changed.
func (c *Config) Validate() error {
	if c.StreamMode != "word-chunk" && c.StreamMode != "char-chunk" && c.StreamMode != "once" {
		return fmt.Errorf("MOCK_STREAM_MODE must be word-chunk, char-chunk, or once, got %q", c.StreamMode)
	}
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("PORT must be 0-65535, got %d", c.Port)
	}
	return nil
}

// Addr is the listen address.
func (c *Config) Addr() string { return fmt.Sprintf("%s:%d", c.Host, c.Port) }

// Loopback reports whether the server only listens on this machine.
func (c *Config) Loopback() bool {
	return c.Host == "127.0.0.1" || c.Host == "localhost" || c.Host == "::1"
}

// Model is one entry served by /v1/models.
type Model struct {
	ID          string `json:"id"`
	Created     int64  `json:"created"`
	OwnedBy     string `json:"owned_by"`
	Vision      *bool  `json:"vision,omitempty"`
	ToolUse     *bool  `json:"tool_use,omitempty"`
	MaxModelLen int    `json:"max_model_len,omitempty"`
}

// DefaultModels is the model list when MODELS_CONFIG is not set.
var DefaultModels = []Model{{ID: "human-gpt", Created: 1715367049, OwnedBy: "humangpt"}}

// LoadModels reads a models file: {"models": [...]} where each entry is an id
// string or an object with id, created, and owned_by.
func LoadModels(path string) ([]Model, error) {
	if path == "" {
		return append([]Model(nil), DefaultModels...), nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read models config: %w", err)
	}
	var doc struct {
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var out []Model
	for i, entry := range doc.Models {
		m := Model{Created: 1715367049, OwnedBy: "humangpt"}
		var id string
		if json.Unmarshal(entry, &id) == nil {
			m.ID = id
		} else if err := json.Unmarshal(entry, &m); err != nil {
			return nil, fmt.Errorf("%s: models[%d]: %w", path, i, err)
		}
		if m.ID == "" {
			return nil, fmt.Errorf("%s: models[%d]: id is required", path, i)
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no models listed", path)
	}
	return out, nil
}
