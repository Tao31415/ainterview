package storage

import (
	"database/sql"
	"os"
	"slices"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/interview"
)

func TestPracticeConfigMigratesOnceAndSnapshotsSessions(t *testing.T) {
	s := newTestStore(t)
	legacy := interview.Constraint{
		Persona:      "甲面试官",
		Rubric:       []interview.RubricDimension{{Name: "depth", Weight: 1, Criteria: "深入"}},
		QuestionBank: []string{"第一题"},
	}
	first, err := s.EnsurePracticeConfig(legacy)
	if err != nil {
		t.Fatalf("EnsurePracticeConfig: %v", err)
	}
	if first.ID != "default" || first.Persona != "甲面试官" {
		t.Fatalf("unexpected imported config: %+v", first)
	}
	second, err := s.EnsurePracticeConfig(interview.Constraint{Persona: "不应覆盖"})
	if err != nil {
		t.Fatalf("EnsurePracticeConfig second: %v", err)
	}
	configs, err := s.ListPracticeConfigs()
	if err != nil || len(configs) != 1 || second.ID != first.ID {
		t.Fatalf("migration duplicated or changed config: %+v err=%v", configs, err)
	}

	created, err := s.CreatePracticeConfig(PracticeConfig{
		Name:         "乙岗位",
		Persona:      "乙面试官",
		Rubric:       []interview.RubricDimension{{Name: "clarity", Weight: 1, Criteria: "清晰"}},
		QuestionBank: []string{"第二题"},
	})
	if err != nil {
		t.Fatalf("CreatePracticeConfig: %v", err)
	}
	if _, err := s.UpdatePracticeConfig(created.ID, PracticeConfig{Name: "乙岗位改后", Persona: "乙面试官改后", Rubric: created.Rubric, QuestionBank: created.QuestionBank}); err != nil {
		t.Fatalf("UpdatePracticeConfig: %v", err)
	}
	updated, ok, err := s.PracticeConfig(created.ID)
	if err != nil || !ok || updated.Name != "乙岗位改后" {
		t.Fatalf("unexpected updated config: %+v ok=%v err=%v", updated, ok, err)
	}

	id, err := s.StartSessionWithPracticeConfig(first)
	if err != nil {
		t.Fatalf("StartSessionWithPracticeConfig: %v", err)
	}
	saved, ok, err := s.SessionPracticeConfig(id)
	if err != nil || !ok || saved.ID != first.ID || saved.Persona != first.Persona {
		t.Fatalf("unexpected session snapshot: %+v ok=%v err=%v", saved, ok, err)
	}
	if _, err := s.UpdatePracticeConfig(first.ID, PracticeConfig{Name: first.Name, Persona: "甲后来编辑", Rubric: first.Rubric, QuestionBank: first.QuestionBank}); err != nil {
		t.Fatalf("edit active config: %v", err)
	}
	saved, ok, err = s.SessionPracticeConfig(id)
	if err != nil || !ok || saved.Persona != "甲面试官" {
		t.Fatalf("session snapshot changed after edit: %+v ok=%v err=%v", saved, ok, err)
	}
}

func TestLegacySessionHasUnknownPracticeConfig(t *testing.T) {
	s := newTestStore(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	practice, ok, err := s.SessionPracticeConfig(id)
	if err != nil || ok || practice != nil {
		t.Fatalf("legacy session should have unknown config: %+v ok=%v err=%v", practice, ok, err)
	}
}

func TestPracticeUpgradeAndRestart(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", dir+"/db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE sessions(id TEXT PRIMARY KEY,started_at INTEGER,ended_at INTEGER);
		INSERT INTO sessions VALUES('old',1,2)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	open := func() *Store {
		s, err := NewStore(dir+"/db", dir+"/audio")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	// v1 also accepted dimensions without criteria. Migration must not
	// prevent startup or silently change the user's original interview.
	legacy := interview.Constraint{Persona: "original", Rubric: []interview.RubricDimension{{Name: "depth", Weight: 1}}, QuestionBank: []string{"first question"}}
	p, err := s.EnsurePracticeConfig(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.SessionPracticeConfig("old"); err != nil || ok {
		t.Fatalf("legacy snapshot invented: %v", err)
	}
	id, err := s.StartSessionWithPracticeConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	p.QuestionBank[0] = "edited"
	p.Rubric[0].Criteria = "new"
	if _, err := s.UpdatePracticeConfig(p.ID, p); err != nil {
		t.Fatal(err)
	}
	if active := s.ActivePracticeConfig(); active == nil || active.QuestionBank[0] != "first question" || active.Rubric[0].Criteria != "" {
		t.Fatal("opening snapshot aliased a later edit")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = open()
	if _, err := s.EnsurePracticeConfig(interview.Constraint{Persona: "changed yaml"}); err != nil {
		t.Fatal(err)
	}
	configs, err := s.ListPracticeConfigs()
	if err != nil || len(configs) != 1 || configs[0].QuestionBank[0] != "edited" {
		t.Fatalf("migration overwrote or duplicated edits: %+v, %v", configs, err)
	}
	active := s.ActivePracticeConfig()
	if s.SessionID() != id || active == nil || active.Persona != "original" || active.QuestionBank[0] != "first question" || !slices.Equal(active.Rubric, []interview.RubricDimension{{Name: "depth", Weight: 1}}) {
		t.Fatalf("lost active snapshot: %+v", active)
	}
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	if s.ActivePracticeConfig() != nil {
		t.Fatal("active snapshot retained after end")
	}
	items, err := s.ListSessions()
	if err != nil || len(items) != 2 || items[0].Practice == nil || items[0].Practice.QuestionBank[0] != "first question" || items[1].Practice != nil {
		t.Fatalf("unexpected historical snapshots: %+v %v", items, err)
	}
}

// A failed audio open must not leave a practice that takes control on restart.
func TestPracticeStartFailureLeavesNoRestorableSession(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir+"/db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	practice, err := store.EnsurePracticeConfig(interview.Constraint{Persona: "original"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+"/audio", dir+"/offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartSessionWithPracticeConfig(practice); err == nil {
		t.Fatal("started without audio directory")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewStore(dir+"/db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.SessionID() != "" || reopened.ActivePracticeConfig() != nil {
		t.Fatal("failed start restored a phantom practice")
	}
}
