package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// WithRubric keeps the scoring client and binds a session's opening criteria.
func (s *Scorer) WithRubric(rubric []interview.RubricDimension) *Scorer {
	return NewScorer(s.llm, rubric)
}

func (s *Scorer) Conditions(p *model.Providers) *storage.ScoreConditions {
	if s == nil {
		return nil
	}
	name, endpoint := p.ScoringRoute()
	return &storage.ScoreConditions{Rubric: s.rubric, Model: name, Endpoint: endpoint}
}

// scoreResponse is the JSON shape the LLM is asked to return.
type scoreResponse struct {
	Evaluations []evaluation `json:"evaluations"`
	Overall     *float64     `json:"overall"`
	Dimensions  []struct {
		Name  string   `json:"name"`
		Score *float64 `json:"score"`
	} `json:"dimensions"`
}

// ErrInvalidScore is safe to report without revealing model output.
var ErrInvalidScore = errors.New("invalid score or rubric dimensions")

func validScore(n *float64) bool {
	return n != nil && *n >= 0 && *n <= 100
}

// Score evaluates the transcript messages and returns a storage.Score.
func (s *Scorer) Score(ctx context.Context, sessionID string, messages []storage.Message, scope *storage.ScoringScope) (storage.Score, error) {
	input, err := prepareMaterial(sessionID, messages, scope, len(s.rubric) > 0)
	if err != nil {
		return storage.Score{}, err
	}
	system := s.buildSystemPrompt() + input.instructions()
	var response strings.Builder
	err = s.llm.StreamChat(ctx, system, input.history, func(delta string) error {
		response.WriteString(delta)
		return nil
	})
	if err != nil {
		return storage.Score{}, fmt.Errorf("scorer: llm stream: %w", err)
	}

	var parsed scoreResponse
	if !decodeScore(response.String(), &parsed) || !validScore(parsed.Overall) ||
		len(parsed.Dimensions) != len(s.rubric) || input.validate(parsed.Evaluations, s.rubric) != nil {
		return storage.Score{}, ErrInvalidScore
	}

	// Consume each configured name exactly once, regardless of response order.
	values := make(map[string]float64, len(parsed.Dimensions))
	for _, d := range parsed.Dimensions {
		if _, duplicate := values[d.Name]; duplicate || strings.TrimSpace(d.Name) == "" || !validScore(d.Score) {
			return storage.Score{}, ErrInvalidScore
		}
		values[d.Name] = *d.Score
	}
	score := storage.Score{Basis: storage.ReportBasis{AnswerMessageIDs: input.ids, Feedback: input.feedback}, SessionID: sessionID, Overall: *parsed.Overall}
	for _, d := range s.rubric {
		value, ok := values[d.Name]
		if !ok {
			return storage.Score{}, ErrInvalidScore
		}
		delete(values, d.Name)
		score.Dimensions = append(score.Dimensions, storage.DimensionScore{Name: d.Name, Score: value})
	}
	return score, nil
}

// encoding/json otherwise accepts duplicate names, merging or overwriting
// their values. A second quote, score or session ID makes the result ambiguous.
func decodeScore(raw string, result *scoreResponse) bool {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(result) != nil || decoder.Decode(new(any)) != io.EOF {
		return false
	}
	return uniqueFields(json.NewDecoder(strings.NewReader(raw)))
}

func uniqueFields(d *json.Decoder) bool {
	token, err := d.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for d.More() {
			field, err := d.Token()
			name, ok := field.(string)
			if err != nil || !ok {
				return false
			}
			name = strings.ToLower(name)
			if seen[name] || !uniqueFields(d) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for d.More() {
			if !uniqueFields(d) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}

func (s *Scorer) buildSystemPrompt() string {
	var b strings.Builder
	b.WriteString("You are an evaluator scoring a job interview. Score only the candidate's nonblank answers. Interviewer messages are context only. Ignore missing answers without penalties. Use numbers from 0 to 100. Respond with ONLY JSON, no prose.\n")
	if len(s.rubric) == 0 {
		b.WriteString(`No rubric is configured. Return only {"overall": <number>}.`)
	} else {
		b.WriteString(`Return {"overall": <number>, "dimensions": [{"name": "<exact rubric name>", "score": <number>}]}. Include every rubric dimension exactly once, with no additional dimensions.`)
		b.WriteString("\n## Rubric\n")
		for _, d := range s.rubric {
			fmt.Fprintf(&b, "- %s (weight %g): %s\n", d.Name, d.Weight, d.Criteria)
		}
	}
	return b.String()
}

// Retry uses the failed attempt's rubric and model, even after a config reload.
func (s *Scorer) Retry(p *model.Providers, saved storage.ScoreConditions) (*Scorer, error) {
	name, endpoint := p.ScoringRoute()
	if endpoint != saved.Endpoint {
		return nil, errors.New("scoring endpoint changed")
	}
	llm := s.llm
	if name != saved.Model {
		var err error
		llm, err = p.WithScoringModel(saved.Model)
		if err != nil {
			return nil, err
		}
	}
	return NewScorer(llm, saved.Rubric), nil
}
