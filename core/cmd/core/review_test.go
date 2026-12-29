package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

func TestReviewLegacyEditConflictAndRestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *storage.Store {
		store, err := storage.NewStore(dir+"/old.db", dir+"/audio")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		return store
	}
	store := open()
	handler := func(store *storage.Store) http.Handler {
		app := &coreApp{conversation: transport.NewConversation(session.NewSession(0), store)}
		return app.routes(store)
	}
	mux := handler(store)
	get := func(id string) sessionDetailResponse {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/sessions/"+id, nil))
		var body sessionDetailResponse
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatal(rec.Code)
		}
		return body
	}
	edit := func(id string, v any) int {
		raw, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", "/sessions/"+id+"/review", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	insist := func(id string, payload any, want int) {
		t.Helper()
		if got := edit(id, payload); got != want {
			t.Fatalf("status %d, want %d", got, want)
		}
	}
	legacy := func() string {
		id, err := store.StartSession()
		if err != nil {
			t.Fatal(err)
		}
		if err = store.SaveMessage("assistant", "🙂甲？乙？"); err != nil {
			t.Fatal(err)
		}
		if err = store.SaveMessage("user", "回答"); err != nil {
			t.Fatal(err)
		}
		if get(id).Review != nil {
			t.Fatal("active review")
		}
		insist(id, map[string]any{"version": 0, "action": "ignore"}, 409)
		if err = store.EndSession(); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := legacy(), legacy()
	if err := store.SaveScore(storage.Score{SessionID: a, Overall: 88}); err != nil {
		t.Fatal(err)
	}
	initial := get(a)
	other := get(b)
	if len(initial.Review.Questions) != 0 || initial.Review.Answers[0].Source != "unknown" || initial.Review.Answers[0].State != "pending" {
		t.Fatal("guessed legacy grouping")
	}
	mid, answer := initial.Messages[0].ID, initial.Messages[1].ID
	mark := func(id int64, start, end int, version int) map[string]any {
		return map[string]any{"action": "mark", "version": version, "kind": "question", "message_id": id, "start": start, "end": end}
	}
	insist("absent", mark(mid, 1, 3, 0), 404)
	insist(a, mark(answer, 0, 2, 0), 400)
	insist(a, mark(other.Messages[0].ID, 0, 2, 0), 400)
	insist(a, mark(mid, -1, 2, 0), 400)
	insist(a, mark(mid, 0, 6, 0), 400)
	insist(a, mark(mid, 1, 3, 0), 200)
	insist(a, mark(mid, 2, 4, 1), 400)
	insist(a, mark(mid, 3, 5, 1), 200)
	q := get(a).Review.Questions
	if len(q) != 2 || q[0].Text != "甲？" || q[1].Text != "乙？" {
		t.Fatal(q)
	}
	assign := func(question string, version int) map[string]any {
		return map[string]any{"action": "assign", "version": version, "message_id": answer, "question_id": question}
	}
	insist(a, assign("not-a-question", 2), 400)
	insist(a, assign(q[0].ID, 1), 409)
	insist(b, assign(q[0].ID, 0), 400)
	var wg sync.WaitGroup
	responses := make(chan int, 2)
	for _, item := range q {
		wg.Add(1)
		go func() { defer wg.Done(); responses <- edit(a, assign(item.ID, 2)) }()
	}
	wg.Wait()
	close(responses)
	statuses := map[int]int{}
	for code := range responses {
		statuses[code]++
	}
	if statuses[200] != 1 || statuses[409] != 1 {
		t.Fatal(statuses)
	}
	committed := get(a)
	if committed.Review.Version != 3 || committed.Review.Answers[0].State != "assigned" {
		t.Fatal(committed.Review)
	}
	insist(a, map[string]any{"version": 3, "action": "ignore", "message_id": answer}, 200)
	insist(a, map[string]any{"version": 4, "action": "unassign", "message_id": answer}, 200)
	insist(a, assign(q[1].ID, 5), 200)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	mux = handler(open())
	after := get(a)
	if after.Review.Answers[0].QuestionID != q[1].ID || after.Review.Version != 6 || !reflect.DeepEqual(initial.Messages, after.Messages) || !reflect.DeepEqual(initial.Score, after.Score) || !reflect.DeepEqual(other, get(b)) {
		t.Fatal("history changed or edit lost on restart")
	}
}
