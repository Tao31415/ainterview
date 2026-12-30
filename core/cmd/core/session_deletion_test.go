package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func deletionRequest(t *testing.T, url, method, body string, status int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		t.Fatalf("%s %s: got %d, want %d (%v)", method, req.URL.Path, res.StatusCode, status, err)
	}
	return data
}

func deleteSelection(t *testing.T, base, id, scope string, status int) []byte {
	t.Helper()
	return deletionRequest(t, base+"/sessions/"+id+"/deletion", "DELETE", fmt.Sprintf(`{"session_id":%q,"scope":%q}`, id, scope), status)
}

func deletionSession(t *testing.T, s *storage.Store, text string, score float64) (string, int64) {
	t.Helper()
	id, err := s.StartSessionWithPracticeConfig(storage.PracticeConfig{ID: "default", Name: text})
	if err != nil {
		t.Fatal(err)
	}
	pcm := []byte(text + "0011")
	if len(pcm)%2 == 1 {
		pcm = append(pcm, 0)
	}
	if _, err = s.AppendAudio(pcm); err != nil {
		t.Fatal(err)
	}
	mid, err := s.SaveTurn(id, storage.Turn{Role: "user", Source: "voice", Text: text, Recording: &audio.Recording{SampleRate: 16000, End: int64(len(pcm) / 2), CRC32: crc32.ChecksumIEEE(pcm)}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.CompleteFinalization(&storage.Finalization{}, nil, &storage.ScoreConditions{Model: "local"}); err != nil {
		t.Fatal(err)
	}
	sc := storage.Score{SessionID: id, Overall: score, Dimensions: []storage.DimensionScore{{Name: "depth", Score: score}}}
	if failure := s.CompleteScoring(id, 1, sc, ""); failure != "" {
		t.Fatal(failure)
	}
	return id, mid
}

func TestSessionDeletion(t *testing.T) {
	dir, s := exportFixture(t)
	b, _ := deletionSession(t, s, "keep-B", 93)
	a, mid := deletionSession(t, s, "remove-A", 81)
	pcmPath := s.AudioPath(a)
	pcm, err := os.ReadFile(pcmPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	base, stop := contextCore(t, dir, config.Default())
	get := func(path string, status int) []byte { return deletionRequest(t, base+path, "GET", "", status) }
	path := "/sessions/" + a
	wav := fmt.Sprintf("%s/messages/%d/audio", path, mid)
	before := get(path, 200)
	other := get("/sessions/"+b, 200)
	original := get(wav, 200)
	_, tag := exportRequest(t, base+path+"/export", "GET", "", 200)
	for _, body := range []string{
		fmt.Sprintf(`{"session_id":%q,"scope":"audio","scope":"session"}`, a),
		fmt.Sprintf(`{"session_id":%q,"scope":"audio","Scope":"session"}`, a),
		fmt.Sprintf(`{"session_id":%q,"scope":"session"}{}`, a),
		"", `{}`, `{"scope":"session","session_id":"wrong"}`, fmt.Sprintf(`{"scope":"all","session_id":%q}`, a), fmt.Sprintf(`{"scope":"audio","session_id":%q,"file":"other"}`, a)} {
		status := 400
		if body == "" {
			status = 415
		}
		deletionRequest(t, base+path+"/deletion", "DELETE", body, status)
	}
	get(path+"/deletion", 405)
	deleteSelection(t, base, "absent", "session", 404)
	if !bytes.Equal(before, get(path, 200)) || !bytes.Equal(original, get(wav, 200)) {
		t.Fatal("invalid confirmation changed materials")
	}
	_, read, closeSocket := connectCore(t, base, a)
	deleteSelection(t, base, a, "audio", 200)
	if read("session.deleted").Data.ID != a {
		t.Fatal("wrong deletion notification")
	}
	closeSocket()
	if _, err := os.Stat(pcmPath); !os.IsNotExist(err) {
		t.Fatal("PCM still on disk")
	}
	get(wav, 404)
	exportRequest(t, base+path+"/export", "POST", tag, 412)
	deleteSelection(t, base, a, "audio", 200)
	// A stale restored file cannot make the original audio available again.
	if err := os.WriteFile(pcmPath, pcm, 0600); err != nil {
		t.Fatal(err)
	}
	stop()
	base, stop = contextCore(t, dir, config.Default())
	get(wav, 404)
	data := get(path, 200)
	var old, after sessionDetailResponse
	if json.Unmarshal(before, &old) != nil || json.Unmarshal(data, &after) != nil || !reflect.DeepEqual(old.Score, after.Score) || !reflect.DeepEqual(old.Review, after.Review) || !bytes.Contains(data, []byte(`"recording_deleted":true`)) || !bytes.Contains(data, []byte(`"status":"deleted"`)) || bytes.Contains(data, []byte("start_sample")) {
		t.Fatal("lost review or retained recording after restart")
	}
	entries := readExport(t, base+path+"/export")
	if len(entries) != 2 || !bytes.Contains(entries["index.html"], []byte("录音已删除")) || !bytes.Contains(entries["index.html"], []byte("remove-A")) {
		t.Fatal("wrong export after recording deletion")
	}
	deleteSelection(t, base, a, "session", 200)
	deleteSelection(t, base, a, "session", 404)
	if _, err = os.Stat(pcmPath); !os.IsNotExist(err) {
		t.Fatal("stale PCM not removed")
	}
	checkGone := func() {
		get(path, 404)
		get(wav, 404)
		get(path+"/export", 404)
		if bytes.Contains(get("/sessions", 200), []byte(a)) || bytes.Contains(get("/score", 200), []byte(a)) || !bytes.Equal(other, get("/sessions/"+b, 200)) {
			t.Fatal("session isolation lost")
		}
		if len(readExport(t, base+"/sessions/"+b+"/export")) != 3 {
			t.Fatal("other WAV lost")
		}
	}
	checkGone()
	stop()
	base, _ = contextCore(t, dir, config.Default())
	checkGone()
	send, read, closeSocket := connectCore(t, base, b)
	defer closeSocket()
	send("score.rerun", map[string]any{"session_id": a})
	read("error")
	send("session.start", nil)
	active := read("session.status").Data.ID
	for _, scope := range []string{"session", "audio"} {
		deleteSelection(t, base, active, scope, 409)
	}
	get("/sessions/"+active, 200)
	db, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"sessions", "messages", "review_sources", "answer_recordings", "session_reviews", "finalizations", "scoring_jobs", "scores", "dimension_scores", "session_cleanups"} {
		column, arg := "session_id", any(a)
		if table == "sessions" {
			column = "id"
		}
		if table == "review_sources" || table == "answer_recordings" {
			column, arg = "message_id", mid
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE "+column+"=?", arg).Scan(&n); err != nil || n != 0 {
			t.Fatalf("remaining %s: %d, %v", table, n, err)
		}
	}
}

func TestSessionDeletionRetry(t *testing.T) {
	for _, scope := range []string{"audio", "session"} {
		t.Run(scope, func(t *testing.T) {
			dir, s := exportFixture(t)
			id, mid := deletionSession(t, s, "temporary", 81)
			path := s.AudioPath(id)
			s.Close()
			base, stop := contextCore(t, dir, config.Default())
			if err := os.Rename(path, path+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			checkpoint := filepath.Join(dir, "audio", id+".finalizing.json")
			if err := os.WriteFile(checkpoint, []byte("residual"), 0600); err != nil {
				t.Fatal(err)
			}
			deleteSelection(t, base, id, scope, 202)
			stop()
			base, _ = contextCore(t, dir, config.Default())
			pending := deletionRequest(t, base+"/sessions/pending-cleanups", "GET", "", 200)
			if !bytes.Contains(pending, []byte(id)) || !bytes.Contains(pending, []byte(scope)) || bytes.Contains(pending, []byte("temporary")) {
				t.Fatal("missing or excessive retry metadata")
			}
			opposite, status := "session", 200
			if scope == "session" {
				opposite, status = "audio", 404
			}
			deleteSelection(t, base, id, opposite, 409)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".saved", path); err != nil {
				t.Fatal(err)
			}
			url := base + "/sessions/" + id
			deletionRequest(t, url, "GET", "", status)
			deletionRequest(t, fmt.Sprintf("%s/messages/%d/audio", url, mid), "GET", "", 404)
			deleteSelection(t, base, id, scope, 200)
			for _, file := range []string{path, checkpoint} {
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatal("retry missed a file")
				}
			}
			if data := deletionRequest(t, base+"/sessions/pending-cleanups", "GET", "", 200); strings.TrimSpace(string(data)) != "[]" {
				t.Fatal("pending cleanup after retry")
			}
		})
	}
}

// A legacy PCM can contain unlocated speech even if the review has no
// playable rows. File cleanup must not depend on per-message metadata.
func TestSessionDeletionLegacyAndRollback(t *testing.T) {
	dir, s := exportFixture(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SaveMessage("user", "legacy words"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AppendAudio([]byte{12, 13, 14, 15}); err != nil {
		t.Fatal(err)
	}
	if err = s.EndSession(); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveScore(storage.Score{SessionID: id, Overall: 0}); err != nil {
		t.Fatal(err)
	}
	file := s.AudioPath(id)
	s.Close()
	base, _ := contextCore(t, dir, config.Default())
	path := base + "/sessions/" + id
	before := deletionRequest(t, path, "GET", "", 200)
	db, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER reject_pending BEFORE INSERT ON session_cleanups BEGIN SELECT RAISE(ABORT,'simulated failure'); END`); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"session", "audio"} {
		deleteSelection(t, base, id, scope, 500)
		if !bytes.Equal(before, deletionRequest(t, path, "GET", "", 200)) {
			t.Fatal("changed history after failed commit")
		}
		if data, err := os.ReadFile(file); err != nil || !bytes.Equal(data, []byte{12, 13, 14, 15}) {
			t.Fatal("changed file before commit")
		}
	}
	if _, err := db.Exec("DROP TRIGGER reject_pending"); err != nil {
		t.Fatal(err)
	}
	entries := readExport(t, path+"/export")
	if !bytes.Contains(entries["index.html"], []byte("来源未知")) {
		t.Fatal("legacy source not reported")
	}
	deleteSelection(t, base, id, "audio", 200)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("legacy file remains")
	}
	entries = readExport(t, path+"/export")
	for _, want := range []string{"录音已删除", "legacy words", "总分 0"} {
		if !bytes.Contains(entries["index.html"], []byte(want)) {
			t.Fatalf("missing %s", want)
		}
	}
	deleteSelection(t, base, id, "session", 200)
	deletionRequest(t, base+"/score", "GET", "", 404)
	deletionRequest(t, path, "GET", "", 404)
	_, _, closeSocket := connectCore(t, base)
	closeSocket()
}

// An audio-only deletion never cancels a content score. A full deletion
// cancels even a later rerun and leaves no latest score or resumable session.
func TestSessionDeletionScoring(t *testing.T) {
	dir, s := exportFixture(t)
	id, _ := deletionSession(t, s, "score me", 73)
	s.Close()
	started := make(chan struct{}, 2)
	release := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			cancelled <- struct{}{}
			return
		case <-t.Context().Done():
			return
		case <-release:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"overall\\\":87,\\\"dimensions\\\":[]}\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(mock.Close)
	cfg := config.Default()
	cfg.LLM.BaseURL = mock.URL + "/v1"
	cfg.LLM.Model = "local"
	cfg.Interview.Rubric = nil
	base, _ := contextCore(t, dir, cfg)
	send, read, closeSocket := connectCore(t, base, id)
	defer closeSocket()
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("scoring transition timed out")
		}
	}
	send("score.rerun", map[string]any{"session_id": id, "score_attempt": 1})
	read("score.status")
	await(started)
	deleteSelection(t, base, id, "audio", 200)
	read("session.deleted")
	release <- struct{}{}
	read("score.result")
	if !bytes.Contains(deletionRequest(t, base+"/score", "GET", "", 200), []byte(`"overall":87`)) {
		t.Fatal("text score lost")
	}
	send("score.rerun", map[string]any{"session_id": id, "score_attempt": 2})
	read("score.status")
	await(started)
	deleteSelection(t, base, id, "session", 200)
	read("session.deleted")
	await(cancelled)
	send("score.retry", map[string]any{"session_id": id, "score_attempt": 2})
	if read("error").Data.Kind != "score_request" {
		t.Fatal("unexpected late score event")
	}
	deletionRequest(t, base+"/score", "GET", "", 404)
	deletionRequest(t, base+"/sessions/"+id, "GET", "", 404)
}

// Hold both TCP readers after the response headers. Unlink alone would let
// the existing file descriptors deliver the entire recording and archive.
func TestSessionDeletionInterruptsDownloads(t *testing.T) {
	dir, s := exportFixture(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, 8<<20)
	if _, err = s.AppendAudio(pcm); err != nil {
		t.Fatal(err)
	}
	mid, err := s.SaveTurn(id, storage.Turn{Role: "user", Source: "voice", Text: "long answer", Recording: &audio.Recording{
		SampleRate: 16000, End: int64(len(pcm) / 2), CRC32: crc32.ChecksumIEEE(pcm),
	}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EndSession(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	base, _ := contextCore(t, dir, config.Default())
	path := base + "/sessions/" + id
	_, tag := exportRequest(t, path+"/export", "GET", "", 200)
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if err := conn.(*net.TCPConn).SetReadBuffer(64 << 10); err != nil {
				conn.Close()
				return nil, err
			}
			return conn, nil
		},
	}}
	hold := func(method, url string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if method == "POST" {
			req.Header.Set("If-Match", tag)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != 200 || res.ContentLength < int64(len(pcm)) {
			t.Fatal("download did not start")
		}
		return res
	}
	wav := hold("GET", fmt.Sprintf("%s/messages/%d/audio", path, mid))
	archive := hold("POST", path+"/export")
	deleteSelection(t, base, id, "audio", 200)
	for _, res := range []*http.Response{wav, archive} {
		n, err := io.Copy(io.Discard, res.Body)
		if err == nil || n >= res.ContentLength || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected interrupted %s at %d/%d, got %v", res.Header.Get("Content-Type"), n, res.ContentLength, err)
		}
	}
}

func TestSessionDeletionKeepsActiveSession(t *testing.T) {
	dir, s := exportFixture(t)
	prior, _ := deletionSession(t, s, "old", 80)
	s.Close()
	base, _ := contextCore(t, dir, config.Default())
	send, read, closeSocket := connectCore(t, base, prior)
	defer closeSocket()
	send("session.start", nil)
	current := read("session.status").Data.ID
	if current == prior || current == "" {
		t.Fatal("no active practice")
	}
	deleteSelection(t, base, prior, "session", 200)
	if read("session.deleted").Data.ID != prior {
		t.Fatal("wrong session")
	}
	send("session.start", nil)
	if read("session.status").Data.ID != current {
		t.Fatal("active practice changed")
	}
	send("session.end", map[string]any{"session_id": current})
	if read("session.idle").Data.ID != current {
		t.Fatal("lost control of new practice")
	}
	deletionRequest(t, base+"/sessions/"+current, "GET", "", 200)
}
