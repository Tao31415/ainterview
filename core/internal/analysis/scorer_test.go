package analysis

import (
	"context"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// fakeLLM returns a fixed JSON score.
type fakeLLM struct {
	response string
}

func (f fakeLLM) StreamChat(_ context.Context, _ string, _ []model.Message, onDelta func(string) error) error {
	err := onDelta(f.response)
	return err
}

func TestScorerScoresTranscript(t *testing.T) {
	llm := fakeLLM{response: `{"overall": 82, "dimensions": [{"name": "depth", "score": 85}, {"name": "clarity", "score": 78}]}`}
	scorer := NewScorer(llm, []interview.RubricDimension{
		{Name: "depth", Weight: 0.6, Criteria: "deep"},
		{Name: "clarity", Weight: 0.4, Criteria: "clear"},
	})

	msgs := []storage.Message{
		{ID: 1, Role: "user", Content: "I built a compiler."},
		{Role: "assistant", Content: "Tell me more."},
	}
	score, err := scorer.Score(context.Background(), "sess-1", msgs, &storage.ScoringScope{Pending: []int64{1}})
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if score.SessionID != "sess-1" || score.Overall != 82 {
		t.Fatalf("unexpected score: %+v", score)
	}
	if len(score.Dimensions) != 2 || score.Dimensions[0].Name != "depth" || score.Dimensions[0].Score != 85 {
		t.Fatalf("unexpected dimensions: %+v", score.Dimensions)
	}
}

func TestScorerRejectsNonJSON(t *testing.T) {
	llm := fakeLLM{response: "not json"}
	scorer := NewScorer(llm, nil)
	_, err := scorer.Score(context.Background(), "sess-1", []storage.Message{{ID: 1, Role: "user", Content: "sample"}}, &storage.ScoringScope{Pending: []int64{1}})
	if err == nil {
		t.Fatalf("expected error for non-JSON response")
	}
}
