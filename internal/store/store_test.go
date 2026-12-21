package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newReq(id string) *Request {
	return &Request{ID: id, Endpoint: "/v1/chat/completions", Model: "m", Body: []byte(`{"a":1}`),
		Summary: []byte(`{"snippet":"hello"}`), StreamMode: "word-chunk"}
}

func TestCreateGetList(t *testing.T) {
	s := open(t)
	for _, id := range []string{"req_1", "req_2"} {
		if err := s.CreateRequest(newReq(id)); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.GetRequest("req_1")
	if err != nil || r.State != StatePending || string(r.Body) != `{"a":1}` || r.CreatedAt == 0 {
		t.Fatalf("%v %+v", err, r)
	}
	if _, err := s.GetRequest("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	pending, _ := s.ListRequests(ListFilter{Pending: true})
	if len(pending) != 2 || pending[0].ID != "req_1" {
		t.Fatalf("pending oldest first: %v", pending)
	}
	n, _ := s.CountPending()
	if n != 2 {
		t.Fatal(n)
	}
	found, _ := s.ListRequests(ListFilter{Pending: true, Search: "req_2"})
	if len(found) != 1 {
		t.Fatalf("search %v", found)
	}
}

func TestCompleteIsAtomic(t *testing.T) {
	s := open(t)
	_ = s.CreateRequest(newReq("req_1"))
	resp := &Response{Body: []byte(`{"id":"x"}`), Answer: []byte(`{"text":"hi"}`), FinishReason: "stop"}
	if err := s.Complete("req_1", StateAnswered, "alice", resp); err != nil {
		t.Fatal(err)
	}
	if err := s.Complete("req_1", StateAnswered, "bob", resp); !errors.Is(err, ErrNotPending) {
		t.Fatalf("second answer: %v", err)
	}
	if err := s.Complete("missing", StateAnswered, "bob", resp); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	r, _ := s.GetRequest("req_1")
	if r.State != StateAnswered || *r.AnsweredBy != "alice" || r.AnsweredAt == nil {
		t.Fatalf("%+v", r)
	}
	got, err := s.GetResponse("req_1")
	if err != nil || string(got.Body) != `{"id":"x"}` || got.FinishReason != "stop" {
		t.Fatalf("%v %+v", err, got)
	}
	done, _ := s.ListRequests(ListFilter{})
	if len(done) != 1 {
		t.Fatal("finished list")
	}
}

func TestReleaseAndRequeue(t *testing.T) {
	s := open(t)
	_ = s.CreateRequest(newReq("req_1"))
	if err := s.Release("req_1", StateDiscarded); err != nil {
		t.Fatal(err)
	}
	if err := s.Release("req_1", StateTimedOut); !errors.Is(err, ErrNotPending) {
		t.Fatalf("release twice: %v", err)
	}
	if err := s.Release("nope", StateTimedOut); !errors.Is(err, ErrNotFound) {
		t.Fatalf("release missing: %v", err)
	}
	if err := s.Requeue("req_1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Requeue("req_1"); err == nil {
		t.Fatal("requeue of a pending request must fail")
	}
	if err := s.Requeue("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal("requeue missing")
	}
	r, _ := s.GetRequest("req_1")
	if r.State != StatePending {
		t.Fatal(r.State)
	}
}

func TestRequeueDropsTheAnswer(t *testing.T) {
	s := open(t)
	_ = s.CreateRequest(newReq("req_1"))
	_ = s.Complete("req_1", StateAnswered, "a", &Response{Body: []byte(`{}`), Answer: []byte(`{}`), FinishReason: "stop"})
	_ = s.Requeue("req_1")
	if _, err := s.GetResponse("req_1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("answer should be gone")
	}
}

func TestClaim(t *testing.T) {
	s := open(t)
	_ = s.CreateRequest(newReq("req_1"))
	if err := s.Claim("req_1", "alice"); err != nil {
		t.Fatal(err)
	}
	r, _ := s.GetRequest("req_1")
	if *r.ClaimedBy != "alice" {
		t.Fatal("claim")
	}
	if err := s.Claim("nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatal("claim missing")
	}
}

func TestInterruptPending(t *testing.T) {
	s := open(t)
	_ = s.CreateRequest(newReq("req_1"))
	_ = s.CreateRequest(newReq("req_2"))
	_ = s.Release("req_2", StateDiscarded)
	ids, err := s.InterruptPending()
	if err != nil || len(ids) != 1 || ids[0] != "req_1" {
		t.Fatalf("%v %v", ids, err)
	}
	r, _ := s.GetRequest("req_1")
	if r.State != StateInterrupted {
		t.Fatal(r.State)
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	s, _ := Open(path)
	_ = s.CreateRequest(newReq("req_1"))
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.GetRequest("req_1"); err != nil {
		t.Fatal(err)
	}
}

func TestTemplates(t *testing.T) {
	s := open(t)
	if err := s.SaveTemplate(" ", "x"); err == nil {
		t.Fatal("empty name")
	}
	_ = s.SaveTemplate("b", "two")
	_ = s.SaveTemplate("a", "one")
	_ = s.SaveTemplate("a", "uno")
	ts, _ := s.ListTemplates()
	if len(ts) != 2 || ts[0].Name != "a" || ts[0].Body != "uno" {
		t.Fatalf("%+v", ts)
	}
	if err := s.DeleteTemplate("a"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTemplate("a"); !errors.Is(err, ErrNotFound) {
		t.Fatal("delete twice")
	}
}

func TestModelsAndSettings(t *testing.T) {
	s := open(t)
	if err := s.SaveModelMeta(ModelMeta{ID: ""}); err == nil {
		t.Fatal("empty id")
	}
	_ = s.SaveModelMeta(ModelMeta{ID: "gpt-x", Description: "d", Pricing: `{"in":1}`})
	_ = s.SaveModelMeta(ModelMeta{ID: "gpt-x", Description: "d2"})
	ms, _ := s.ListModelMeta()
	if len(ms) != 1 || ms[0].Description != "d2" || ms[0].Pricing != "" {
		t.Fatalf("%+v", ms)
	}
	if err := s.DeleteModelMeta("gpt-x"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteModelMeta("gpt-x"); !errors.Is(err, ErrNotFound) {
		t.Fatal("delete twice")
	}
	if s.GetSetting("k", "def") != "def" {
		t.Fatal("default")
	}
	_ = s.SetSetting("k", "v1")
	_ = s.SetSetting("k", "v2")
	if s.GetSetting("k", "def") != "v2" {
		t.Fatal("setting")
	}
}

func TestLegacyModelsTableMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE models (id TEXT PRIMARY KEY, description TEXT NOT NULL DEFAULT '', pricing TEXT NOT NULL DEFAULT '')`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO models (id, description, pricing) VALUES ('old-m', 'legacy', '')`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy db failed: %v", err)
	}
	defer s.Close()

	ms, err := s.ListModelMeta()
	if err != nil || len(ms) != 1 || ms[0].ID != "old-m" || ms[0].Vision != nil || ms[0].ToolUse != nil || ms[0].MaxModelLen != 0 {
		t.Fatalf("unexpected migrated row: err=%v ms=%+v", err, ms)
	}

	vis, tools := false, true
	if err := s.SaveModelMeta(ModelMeta{ID: "old-m", Description: "upgraded", Vision: &vis, ToolUse: &tools, MaxModelLen: 64000}); err != nil {
		t.Fatal(err)
	}
	ms, err = s.ListModelMeta()
	if err != nil || len(ms) != 1 || ms[0].Vision == nil || *ms[0].Vision != false || ms[0].ToolUse == nil || *ms[0].ToolUse != true || ms[0].MaxModelLen != 64000 {
		t.Fatalf("unexpected round-trip row: err=%v ms=%+v", err, ms)
	}
}

func TestListFiltersDeleteFinishedAndPrune(t *testing.T) {
	s := open(t)
	_ = s.CreateRequest(&Request{ID: "req_a", Endpoint: "/v1/chat/completions", Model: "m", Body: []byte(`{}`), Summary: []byte(`{}`), StreamMode: "once"})
	_ = s.Complete("req_a", StateAnswered, "alice", &Response{Body: []byte(`{}`), Answer: []byte(`{}`), FinishReason: "stop"})
	_ = s.CreateRequest(&Request{ID: "req_b", Endpoint: "/v1/responses", Model: "m", Body: []byte(`{}`), Summary: []byte(`{}`), StreamMode: "once"})
	_ = s.Release("req_b", StateDiscarded)
	_ = s.CreateRequest(&Request{ID: "req_p", Endpoint: "/v1/chat/completions", Model: "m", Body: []byte(`{}`), Summary: []byte(`{}`), StreamMode: "once"})

	ansRows, err := s.ListRequests(ListFilter{Status: StateAnswered})
	if err != nil || len(ansRows) != 1 || ansRows[0].ID != "req_a" {
		t.Fatalf("status filter err=%v rows=%+v", err, ansRows)
	}
	respRows, err := s.ListRequests(ListFilter{Endpoint: "/v1/responses"})
	if err != nil || len(respRows) != 1 || respRows[0].ID != "req_b" {
		t.Fatalf("endpoint filter err=%v rows=%+v", err, respRows)
	}
	offRows, err := s.ListRequests(ListFilter{Limit: 1, Offset: 1})
	if err != nil || len(offRows) != 1 || offRows[0].ID != "req_a" {
		t.Fatalf("offset filter err=%v rows=%+v", err, offRows)
	}

	deleted, err := s.PruneRequests(0, true)
	if err != nil || deleted != 2 {
		t.Fatalf("prune err=%v deleted=%d", err, deleted)
	}
	if _, err := s.GetResponse("req_a"); !errors.Is(err, ErrNotFound) {
		t.Fatal("expected response deleted with finished request")
	}
	if _, err := s.GetRequest("req_p"); err != nil {
		t.Fatalf("expected pending request preserved: %v", err)
	}
}
