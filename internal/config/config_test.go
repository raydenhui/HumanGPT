package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "missing.env"), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "127.0.0.1" || c.Port != 8000 || c.RequestTimeout != 600*time.Second || c.StreamMode != "word-chunk" ||
		c.ChunkDelay != 0 || c.CharGrace != 250*time.Millisecond || c.SSEKeepalive != 25*time.Second || len(c.CORSOrigins) != 1 || c.APIKey != "" {
		t.Fatalf("%+v", c)
	}
	if !strings.HasSuffix(c.DBPath, filepath.Join("humangpt", "humangpt.db")) {
		t.Fatalf("db path %q", c.DBPath)
	}
	if c.Addr() != "127.0.0.1:8000" || !c.Loopback() {
		t.Fatal("addr")
	}
}

func TestEnvBeatsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	_ = os.WriteFile(path, []byte("# comment\nPORT=9000\nexport HOST=\"0.0.0.0\"\nOPENAI_API_KEY='sk-file'\n\nCORS_ORIGINS=a.com, b.com\n"), 0o600)
	c, err := Load(path, env(map[string]string{"PORT": "9100", "MOCK_REQUEST_TIMEOUT_S": "0"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Port != 9100 || c.Host != "0.0.0.0" || c.APIKey != "sk-file" || c.RequestTimeout != 0 || c.Loopback() {
		t.Fatalf("%+v", c)
	}
	if len(c.CORSOrigins) != 2 || c.CORSOrigins[1] != "b.com" {
		t.Fatalf("cors %v", c.CORSOrigins)
	}
}

func TestBadValues(t *testing.T) {
	for k, v := range map[string]string{
		"PORT": "abc", "MOCK_REQUEST_TIMEOUT_S": "-1", "MOCK_STREAM_MODE": "fast", "MOCK_STREAM_CHUNK_DELAY_MS": "x", "MOCK_CHAR_GRACE_MS": "x",
	} {
		if _, err := Load("", env(map[string]string{k: v})); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
	path := filepath.Join(t.TempDir(), ".env")
	_ = os.WriteFile(path, []byte("JUSTAWORD\n"), 0o600)
	if _, err := Load(path, env(nil)); err == nil || !strings.Contains(err.Error(), ":1:") {
		t.Fatalf("malformed line: %v", err)
	}
}

func TestLoadModels(t *testing.T) {
	ms, err := LoadModels("")
	if err != nil || len(ms) != 1 || ms[0].ID != "human-gpt" {
		t.Fatal("default models")
	}
	dir := t.TempDir()
	good := filepath.Join(dir, "m.json")
	_ = os.WriteFile(good, []byte(`{"models":["a",{"id":"b","owned_by":"me","created":5}]}`), 0o600)
	ms, err = LoadModels(good)
	if err != nil || len(ms) != 2 || ms[0].OwnedBy != "humangpt" || ms[1].OwnedBy != "me" || ms[1].Created != 5 {
		t.Fatalf("%v %+v", err, ms)
	}
	for name, body := range map[string]string{
		"empty.json": `{"models":[]}`, "noid.json": `{"models":[{}]}`, "bad.json": `{`,
	} {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, []byte(body), 0o600)
		if _, err := LoadModels(p); err == nil {
			t.Errorf("%s should fail", name)
		}
	}
	if _, err := LoadModels(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file")
	}
}

func TestDefaultDBPathUsesXDG(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg")
	if p := DefaultDBPath(); p != filepath.Join("/tmp/xdg", "humangpt", "humangpt.db") && os.Getenv("LOCALAPPDATA") == "" {
		t.Fatalf("%q", p)
	}
}
