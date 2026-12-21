package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestHistoryFiltersClearAndDiscardAll(t *testing.T) {
	h := newHarness(t)

	// Create 1 answered chat request, 1 discarded responses request, and 2 pending requests.
	ch1 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"one"}]}`)
	id1 := h.pendingID()
	if r := h.answer(id1, `{"text":"done1"}`); r.status != http.StatusOK {
		t.Fatalf("answer1 failed: %d %s", r.status, r.body)
	}
	wait(t, ch1)

	ch2 := h.park("/v1/responses", `{"model":"human-gpt","input":"two"}`)
	id2 := h.pendingID()
	if r := h.do(http.MethodPost, "/api/requests/"+id2+"/discard", ""); r.status != http.StatusOK {
		t.Fatalf("discard2 failed: %d %s", r.status, r.body)
	}
	wait(t, ch2)

	// Filter history by status and endpoint.
	rAns := h.do(http.MethodGet, "/api/requests?state=done&status=answered", "")
	if rAns.status != http.StatusOK {
		t.Fatalf("list answered failed: %d %s", rAns.status, rAns.body)
	}
	var list struct {
		Requests []struct {
			ID       string `json:"id"`
			State    string `json:"state"`
			Endpoint string `json:"endpoint"`
		} `json:"requests"`
	}
	if err := json.Unmarshal([]byte(rAns.body), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Requests) != 1 || list.Requests[0].ID != id1 {
		t.Fatalf("expected only answered %s, got %+v", id1, list.Requests)
	}

	rResp := h.do(http.MethodGet, "/api/requests?state=done&endpoint=/v1/responses", "")
	if err := json.Unmarshal([]byte(rResp.body), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Requests) != 1 || list.Requests[0].ID != id2 {
		t.Fatalf("expected only responses %s, got %+v", id2, list.Requests)
	}

	rOff := h.do(http.MethodGet, "/api/requests?state=done&limit=1&offset=1", "")
	if err := json.Unmarshal([]byte(rOff.body), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Requests) != 1 || list.Requests[0].ID != id1 {
		t.Fatalf("expected offset=1 to return older %s, got %+v", id1, list.Requests)
	}

	// Park 2 pending requests and discard all in bulk.
	ch3 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"three"}]}`)
	ch4 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"four"}]}`)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rPend := h.do(http.MethodGet, "/api/requests", "")
		_ = json.Unmarshal([]byte(rPend.body), &list)
		if len(list.Requests) == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	rDisc := h.do(http.MethodPost, "/api/requests/discard-all", "")
	if rDisc.status != http.StatusOK {
		t.Fatalf("discard-all failed: %d %s", rDisc.status, rDisc.body)
	}
	if got := decodeMap(t, rDisc.body)["discarded"].(float64); got != 2 {
		t.Fatalf("expected discarded=2, got %v", got)
	}
	if wait(t, ch3).status != http.StatusServiceUnavailable || wait(t, ch4).status != http.StatusServiceUnavailable {
		t.Fatal("expected 503 on both discarded clients")
	}

	// Clear history removes all 4 finished rows.
	rDel := h.do(http.MethodDelete, "/api/requests", "")
	if rDel.status != http.StatusOK {
		t.Fatalf("DELETE /api/requests failed: %d %s", rDel.status, rDel.body)
	}
	if got := decodeMap(t, rDel.body)["deleted"].(float64); got != 4 {
		t.Fatalf("expected deleted=4, got %v", got)
	}
	rCheck := h.do(http.MethodGet, "/api/requests?state=done", "")
	if err := json.Unmarshal([]byte(rCheck.body), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Requests) != 0 {
		t.Fatalf("expected empty history after clear, got %+v", list.Requests)
	}
}
