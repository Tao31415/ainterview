package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	s, err := NewStore(filepath.Join(dir, "test.db"), filepath.Join(dir, "audio"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStorePersistsMessagesAndAudio(t *testing.T) {
	s := newTestStore(t)

	id, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if err := s.SaveMessage("user", "hello"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if start, err := s.AppendAudio([]byte{1, 2, 3, 4}); err != nil || start != 0 {
		t.Fatalf("AppendAudio: start=%d err=%v", start, err)
	}
	if err := s.SaveMessage("assistant", "hi there"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	msgs, err := s.Messages(id)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[0].Content != "hello" {
		t.Fatalf("unexpected first message: %+v", msgs[0])
	}
	if msgs[1].Role != "assistant" || msgs[1].Content != "hi there" {
		t.Fatalf("unexpected second message: %+v", msgs[1])
	}

	audio, err := os.ReadFile(filepath.Join(s.audioDir, id+".pcm"))
	if err != nil {
		t.Fatalf("read audio: %v", err)
	}
	if len(audio) != 4 {
		t.Fatalf("expected 4 audio bytes, got %d", len(audio))
	}

	if err := s.EndSession(); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
}

func TestStoreRequiresActiveSessionForMessages(t *testing.T) {
	s := newTestStore(t)
	if err := s.SaveMessage("user", "x"); err == nil {
		t.Fatalf("expected error saving message without active session")
	}
}

func TestStoreSaveAndReadScore(t *testing.T) {
	s := newTestStore(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := s.SaveScore(Score{
		SessionID: id,
		Overall:   88,
		Dimensions: []DimensionScore{
			{Name: "depth", Score: 90},
			{Name: "clarity", Score: 85},
		},
	}); err != nil {
		t.Fatalf("SaveScore: %v", err)
	}

	got, err := s.Score(id)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if got.Overall != 88 || got.SessionID != id {
		t.Fatalf("unexpected score: %+v", got)
	}
	if len(got.Dimensions) != 2 || got.Dimensions[0].Name != "depth" || got.Dimensions[1].Score != 85 {
		t.Fatalf("unexpected dimensions: %+v", got.Dimensions)
	}
}

func TestStoreScoreRerunKeepsBothReports(t *testing.T) {
	s := newTestStore(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := s.SaveScore(Score{
		SessionID: id,
		Overall:   70,
		Dimensions: []DimensionScore{
			{Name: "depth", Score: 70},
			{Name: "clarity", Score: 70},
		},
	}); err != nil {
		t.Fatalf("first SaveScore: %v", err)
	}
	if err := s.SaveScore(Score{
		SessionID: id,
		Overall:   90,
		Dimensions: []DimensionScore{
			{Name: "depth", Score: 92},
			{Name: "clarity", Score: 88},
		},
	}); err != nil {
		t.Fatalf("second SaveScore: %v", err)
	}

	got, err := s.Score(id)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if got.Overall != 90 {
		t.Fatalf("expected latest overall 90, got %+v", got)
	}
	if len(got.Dimensions) != 2 || got.Dimensions[0].Score != 92 || got.Dimensions[1].Score != 88 {
		t.Fatalf("expected only latest dimensions, got %+v", got.Dimensions)
	}

	_, reports, err := s.SessionReports(id)
	if err != nil || len(reports) != 2 || reports[0].Version != 2 || reports[0].Overall != 90 || reports[1].Version != 1 || reports[1].Overall != 70 || len(reports[1].Dimensions) != 2 || reports[1].Dimensions[1].Score != 70 {
		t.Fatal("rerun did not keep both versions")
	}

	latest, err := s.LatestScore()
	if err != nil {
		t.Fatalf("LatestScore: %v", err)
	}
	if latest.SessionID != id || latest.Overall != 90 {
		t.Fatalf("unexpected latest score: %+v", latest)
	}
}

func TestStoreLatestScoreAndEndedSession(t *testing.T) {
	s := newTestStore(t)
	if sc, err := s.LatestScore(); err != nil || sc.SessionID != "" {
		t.Fatalf("expected empty latest score, got %+v err=%v", sc, err)
	}
	if id, err := s.LatestEndedSessionID(); err != nil || id != "" {
		t.Fatalf("expected no ended session, got %q err=%v", id, err)
	}

	id, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := s.EndSession(); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	got, err := s.LatestEndedSessionID()
	if err != nil {
		t.Fatalf("LatestEndedSessionID: %v", err)
	}
	if got != id {
		t.Fatalf("expected latest ended session %q, got %q", id, got)
	}
}

func TestStoreResumesOpenSessionAfterRestart(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	audioDir := filepath.Join(dir, "audio")

	first, err := NewStore(dbPath, audioDir)
	if err != nil {
		t.Fatalf("NewStore first: %v", err)
	}
	id, err := first.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := first.SaveMessage("user", "hello"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if start, err := first.AppendAudio([]byte{1, 2}); err != nil || start != 0 {
		t.Fatalf("AppendAudio: start=%d err=%v", start, err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close first: %v", err)
	}

	second, err := NewStore(dbPath, audioDir)
	if err != nil {
		t.Fatalf("NewStore second: %v", err)
	}
	if second.SessionID() != id {
		t.Fatalf("expected resumed session %q, got %q", id, second.SessionID())
	}
	msgs, err := second.Messages(id)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "hello" {
		t.Fatalf("expected persisted message after resume, got %+v err=%v", msgs, err)
	}
	if start, err := second.AppendAudio([]byte{3, 4}); err != nil || start != 1 {
		t.Fatalf("AppendAudio after resume: start=%d err=%v", start, err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("Close second: %v", err)
	}

	audio, err := os.ReadFile(filepath.Join(audioDir, id+".pcm"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(audio) != string([]byte{1, 2, 3, 4}) {
		t.Fatalf("expected appended audio 1,2,3,4, got %v", audio)
	}
}

func TestStoreDoesNotResumeEndedSession(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	audioDir := filepath.Join(dir, "audio")

	first, err := NewStore(dbPath, audioDir)
	if err != nil {
		t.Fatalf("NewStore first: %v", err)
	}
	if _, err := first.StartSession(); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := first.EndSession(); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close first: %v", err)
	}

	second, err := NewStore(dbPath, audioDir)
	if err != nil {
		t.Fatalf("NewStore second: %v", err)
	}
	t.Cleanup(func() { second.Close() })
	if second.SessionID() != "" {
		t.Fatalf("expected no resumed session, got %q", second.SessionID())
	}
}

func TestStoreListsEndedSessionsWithScores(t *testing.T) {
	s := newTestStore(t)

	firstID, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession first: %v", err)
	}
	if err := s.SaveMessage("user", "first"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if err := s.EndSession(); err != nil {
		t.Fatalf("EndSession first: %v", err)
	}
	time.Sleep(2 * time.Millisecond)

	secondID, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession second: %v", err)
	}
	if err := s.SaveMessage("user", "second"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if err := s.EndSession(); err != nil {
		t.Fatalf("EndSession second: %v", err)
	}
	if err := s.SaveScore(Score{
		SessionID:  secondID,
		Overall:    88,
		Dimensions: []DimensionScore{{Name: "depth", Score: 90}},
	}); err != nil {
		t.Fatalf("SaveScore: %v", err)
	}

	activeID, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession active: %v", err)
	}

	list, err := s.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 ended sessions, got %d: %+v", len(list), list)
	}
	if list[0].ID != secondID || !list[0].Scored || list[0].Overall != 88 {
		t.Fatalf("unexpected first session: %+v", list[0])
	}
	if list[1].ID != firstID || list[1].Scored {
		t.Fatalf("unexpected second session: %+v", list[1])
	}

	exists, err := s.SessionExists(activeID)
	if err != nil || !exists {
		t.Fatalf("expected active session exists, exists=%v err=%v", exists, err)
	}
	exists, err = s.SessionExists("missing")
	if err != nil || exists {
		t.Fatalf("expected missing session absent, exists=%v err=%v", exists, err)
	}
}
