package storage

import "testing"

func TestOpeningSurvivesRestartAndCommitsOnce(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		s, err := NewStore(dir+"/db", dir+"/audio")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	p := PracticeConfig{ID: "first", Name: "A"}
	id, err := s.StartSessionWithOpening(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if o := s.ActiveOpening(); o == nil || o.Text != "pending" || o.Audio != "idle" {
		t.Fatalf("initial: %+v", o)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	o := s.ActiveOpening()
	if o == nil || o.Text != "failed" || o.Message == "" || s.SessionID() != id {
		t.Fatalf("interrupted: %+v", o)
	}
	o.Text = "pending"
	o.Message = ""
	if err := s.SaveOpening(id, *o); err != nil {
		t.Fatal(err)
	}
	o.Text, o.Question, o.Audio = "ready", "First question?", "pending"
	if err := s.SaveOpening(id, *o); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOpening(id, *o); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	o = s.ActiveOpening()
	if o == nil || o.Text != "ready" || o.Audio != "failed" || o.Question != "First question?" {
		t.Fatalf("lost opening: %+v", o)
	}
	msgs, err := s.Messages(id)
	if err != nil || len(msgs) != 1 || msgs[0].Role != "assistant" || msgs[0].Content != "First question?" {
		t.Fatalf("saved turns: %+v, %v", msgs, err)
	}
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartSessionWithPracticeConfig(p); err != nil {
		t.Fatal(err)
	}
	if s.ActiveOpening() != nil || s.SaveOpening(id, *o) == nil {
		t.Fatal("old opening leaked into legacy session")
	}
}
