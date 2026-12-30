package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Tao31415/ainterview/core/internal/interview"
)

var (
	ErrScoringBusy    = errors.New("本场正在评分，请等待结果。")
	ErrScoringChanged = errors.New("评分条件、回答归属或评分状态已变化，请重新核对。")
)

type RerunPreview struct {
	SessionID     string        `json:"session_id"`
	Attempt       int           `json:"score_attempt"`
	ReviewVersion int64         `json:"review_version"`
	Model         string        `json:"model"`
	Options       []RerunOption `json:"options"`
}

type RerunOption struct {
	Source       string                      `json:"source"`
	Name         string                      `json:"name"`
	Rubric       []interview.RubricDimension `json:"rubric"`
	Confirmation string                      `json:"confirmation"`
}

func scoringOption(source string, p PracticeConfig) RerunOption {
	rubric := p.Rubric
	if rubric == nil {
		rubric = []interview.RubricDimension{}
	}
	return RerunOption{Source: source, Name: p.Name, Rubric: rubric}
}

// A confirmation is a freshness check, never a source of scoring data.
// Include the private service identity without adding it to the response.
func (o RerunOption) confirmation(id string, attempt int, version int64, route ScoreConditions) (string, error) {
	raw, err := json.Marshal([]any{id, attempt, version, route.Model, route.Endpoint, o.Source, o.Name, o.Rubric})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func (s *Store) rerunState(tx *sql.Tx, id string) (ScoreState, error) {
	state, err := s.scoringState(tx, id)
	if err != nil {
		return state, err
	}
	if state.Status == ScoreRunning {
		return state, ErrScoringBusy
	}
	return state, nil
}

func (s *Store) PreviewRerun(ctx context.Context, id string, route ScoreConditions) (*RerunPreview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	scope, err := captureScope(tx, id)
	if err != nil {
		return nil, err
	}
	state, err := s.rerunState(tx, id)
	if err != nil {
		return nil, err
	}
	preview := &RerunPreview{SessionID: id, Attempt: state.Attempt, ReviewVersion: scope.ReviewVersion, Model: route.Model, Options: []RerunOption{}}
	opening, ok, err := sessionPracticeConfig(tx, id)
	if err != nil {
		return nil, err
	}
	if ok {
		preview.Options = append(preview.Options, scoringOption("opening", *opening))
	}
	saved, err := listPracticeConfigs(tx)
	if err != nil {
		return nil, err
	}
	for _, p := range saved {
		preview.Options = append(preview.Options, scoringOption(p.ID, p))
	}
	for i, opt := range preview.Options {
		preview.Options[i].Confirmation, err = opt.confirmation(id, state.Attempt, scope.ReviewVersion, route)
		if err != nil {
			return nil, err
		}
	}
	return preview, nil
}

// Source and Confirmation are empty only for older clients. No caller
// can change the opening snapshot or supply its own model or rubric.
type Rerun struct {
	Conditions   ScoreConditions
	Source       string
	Confirmation string
}

func (r *Rerun) resolve(tx *sql.Tx, id string, attempt int, scope *ScoringScope) (ScoreConditions, error) {
	c := r.Conditions
	c.Scope = scope
	if attempt < 0 { // no-payload v1 command uses loaded YAML
		return c, nil
	}
	var option RerunOption
	if r.Source == "" || r.Source == "opening" {
		p, ok, err := sessionPracticeConfig(tx, id)
		if err != nil {
			return c, err
		}
		if r.Source == "" {
			if ok {
				c.Rubric = p.Rubric
			}
			return c, nil
		}
		if !ok {
			return c, ErrScoringChanged
		}
		option = scoringOption(r.Source, *p)
	} else {
		p, err := scanPractice(tx.QueryRow(`SELECT `+practiceColumns+` FROM practice_configs WHERE id=?`, r.Source))
		if errors.Is(err, sql.ErrNoRows) {
			return c, ErrScoringChanged
		}
		if err != nil {
			return c, err
		}
		option = scoringOption(p.ID, p)
	}
	tag, err := option.confirmation(id, attempt, scope.ReviewVersion, c)
	if err != nil {
		return c, err
	}
	if tag != r.Confirmation {
		return c, ErrScoringChanged
	}
	c.Rubric = option.Rubric
	return c, nil
}
