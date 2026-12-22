package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Scorer scores a session transcript against the rubric using the LLM.
type Scorer struct {
	llm    model.LLM
	rubric []interview.RubricDimension
}

// NewScorer creates a scorer for the given rubric.
func NewScorer(llm model.LLM, rubric []interview.RubricDimension) *Scorer {
	return &Scorer{llm: llm, rubric: rubric}
}

// scoreResponse is the JSON shape the LLM is asked to return.
type scoreResponse struct {
	Overall    float64 `json:"overall"`
	Dimensions []struct {
		Name  string  `json:"name"`
		Score float64 `json:"score"`
	} `json:"dimensions"`
}

// Score evaluates the transcript messages and returns a storage.Score.
func (s *Scorer) Score(ctx context.Context, sessionID string, messages []storage.Message) (storage.Score, error) {
	system := s.buildSystemPrompt()

	history := make([]model.Message, len(messages))
	for i, m := range messages {
		history[i] = model.Message{Role: m.Role, Content: m.Content}
	}

	var response strings.Builder
	err := s.llm.StreamChat(ctx, system, history, func(delta string) error {
		response.WriteString(delta)
		return nil
	})
	if err != nil {
		return storage.Score{}, fmt.Errorf("scorer: llm stream: %w", err)
	}

	var parsed scoreResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(response.String())), &parsed); err != nil {
		return storage.Score{}, fmt.Errorf("scorer: parse score json: %w", err)
	}

	score := storage.Score{
		SessionID: sessionID,
		Overall:   parsed.Overall,
	}
	for _, d := range parsed.Dimensions {
		score.Dimensions = append(score.Dimensions, storage.DimensionScore{Name: d.Name, Score: d.Score})
	}
	return score, nil
}

func (s *Scorer) buildSystemPrompt() string {
	var b strings.Builder
	b.WriteString("You are an evaluator scoring a job interview. Given the transcript and the rubric, score the candidate. Respond with ONLY JSON, no prose: {\"overall\": <number 0-100>, \"dimensions\": [{\"name\": \"<dimension>\", \"score\": <number 0-100>}]}.\n")
	if len(s.rubric) > 0 {
		b.WriteString("\n## Rubric\n")
		for _, d := range s.rubric {
			b.WriteString(fmt.Sprintf("- %s (weight %.2f): %s\n", d.Name, d.Weight, d.Criteria))
		}
	}
	return b.String()
}
