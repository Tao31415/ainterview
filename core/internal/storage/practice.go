package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tao31415/ainterview/core/internal/interview"
)

const DefaultPracticeID = "default"

var ErrInvalidPractice = errors.New("练习配置无效")

// PracticeConfig is the user-editable part of an interview. Provider
// addresses, model names and credentials deliberately do not belong here.
// The same shape is also stored as a session snapshot when a session starts.
type PracticeConfig struct {
	ID           string                      `json:"id"`
	Name         string                      `json:"name"`
	Persona      string                      `json:"persona"`
	Rubric       []interview.RubricDimension `json:"rubric"`
	QuestionBank []string                    `json:"question_bank"`
	CreatedAt    time.Time                   `json:"created_at"`
	UpdatedAt    time.Time                   `json:"updated_at"`
}

func (p PracticeConfig) clone() *PracticeConfig {
	// Empty fields are JSON lists, including on a fresh installation.
	p.Rubric = append([]interview.RubricDimension{}, p.Rubric...)
	p.QuestionBank = append([]string{}, p.QuestionBank...)
	return &p
}

// ActivePracticeConfig returns a detached copy of the opening snapshot.
// Like SessionID, it is read while the conversation holds its transition lock.
func (s *Store) ActivePracticeConfig() *PracticeConfig {
	if s.practice == nil {
		return nil
	}
	return s.practice.clone()
}

func (p PracticeConfig) Constraint() interview.Constraint {
	return interview.Constraint{Persona: p.Persona, Rubric: p.Rubric, QuestionBank: p.QuestionBank}
}

func validatePracticeConfig(p PracticeConfig) error {
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("%w，名称不能为空", ErrInvalidPractice)
	}
	names := make(map[string]bool)
	for i, d := range p.Rubric {
		name := strings.TrimSpace(d.Name)
		switch {
		case name == "":
			return fmt.Errorf("%w，第 %d 个评分维度的名称不能为空", ErrInvalidPractice, i+1)
		case names[name]:
			return fmt.Errorf("%w，第 %d 个评分维度的名称重复", ErrInvalidPractice, i+1)
		case strings.TrimSpace(d.Criteria) == "":
			return fmt.Errorf("%w，第 %d 个评分维度的标准不能为空", ErrInvalidPractice, i+1)
		case d.Weight < 0:
			return fmt.Errorf("%w，第 %d 个评分维度的权重不能为负数", ErrInvalidPractice, i+1)
		}
		names[name] = true
	}
	return nil
}

// EnsurePracticeConfig imports even partial v1 configurations. Only new
// edits must satisfy the editor's validation rules. Never replace an edit
// when a second startup sees the same YAML or races the first import.
func (s *Store) EnsurePracticeConfig(c interview.Constraint) (PracticeConfig, error) {
	if p, ok, err := s.PracticeConfig(DefaultPracticeID); err != nil || ok {
		return p, err
	}
	p := PracticeConfig{ID: DefaultPracticeID, Name: "默认练习", Persona: c.Persona, Rubric: c.Rubric, QuestionBank: c.QuestionBank}
	saved, err := s.insertPracticeConfig(p)
	if errors.Is(err, sql.ErrNoRows) {
		saved, _, err = s.PracticeConfig(DefaultPracticeID)
	}
	return saved, err
}

const practiceColumns = "id,name,persona,rubric,question_bank,created_at,updated_at"

func scanPractice(row interface{ Scan(...any) error }) (PracticeConfig, error) {
	var p PracticeConfig
	var rubric, questions string
	var created, updated int64
	if err := row.Scan(&p.ID, &p.Name, &p.Persona, &rubric, &questions, &created, &updated); err != nil {
		return PracticeConfig{}, err
	}
	if err := json.Unmarshal([]byte(rubric), &p.Rubric); err != nil {
		return PracticeConfig{}, fmt.Errorf("decode practice rubric: %w", err)
	}
	if err := json.Unmarshal([]byte(questions), &p.QuestionBank); err != nil {
		return PracticeConfig{}, fmt.Errorf("decode practice question bank: %w", err)
	}
	p.CreatedAt, p.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	return p, nil
}

func (p PracticeConfig) encodedLists() (string, string, error) {
	copy := p.clone()
	rubric, err := json.Marshal(copy.Rubric)
	if err != nil {
		return "", "", err
	}
	questions, err := json.Marshal(copy.QuestionBank)
	return string(rubric), string(questions), err
}

func (s *Store) insertPracticeConfig(p PracticeConfig) (PracticeConfig, error) {
	rubric, questions, err := p.encodedLists()
	if err != nil {
		return PracticeConfig{}, err
	}
	now := time.Now().UnixMilli()
	return scanPractice(s.db.QueryRow(`
		INSERT INTO practice_configs(`+practiceColumns+`)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING RETURNING `+practiceColumns,
		p.ID, p.Name, p.Persona, rubric, questions, now, now))
}

// ListPracticeConfigs returns saved configurations in stable creation order.
func (s *Store) ListPracticeConfigs() ([]PracticeConfig, error) {
	return listPracticeConfigs(s.db)
}

func listPracticeConfigs(q interface {
	Query(string, ...any) (*sql.Rows, error)
}) ([]PracticeConfig, error) {
	rows, err := q.Query(`SELECT ` + practiceColumns + ` FROM practice_configs ORDER BY created_at,id`)
	if err != nil {
		return nil, fmt.Errorf("query practice configs: %w", err)
	}
	defer rows.Close()
	out := []PracticeConfig{}
	for rows.Next() {
		p, err := scanPractice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PracticeConfig(id string) (PracticeConfig, bool, error) {
	p, err := scanPractice(s.db.QueryRow(`SELECT `+practiceColumns+` FROM practice_configs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return PracticeConfig{}, false, nil
	}
	return p, err == nil, err
}

func (s *Store) CreatePracticeConfig(p PracticeConfig) (PracticeConfig, error) {
	if err := validatePracticeConfig(p); err != nil {
		return PracticeConfig{}, err
	}
	p.ID = fmt.Sprintf("practice-%d", time.Now().UnixNano())
	return s.insertPracticeConfig(p)
}

func (s *Store) UpdatePracticeConfig(id string, p PracticeConfig) (PracticeConfig, error) {
	if err := validatePracticeConfig(p); err != nil {
		return PracticeConfig{}, err
	}
	rubric, questions, err := p.encodedLists()
	if err != nil {
		return PracticeConfig{}, err
	}
	return scanPractice(s.db.QueryRow(`
		UPDATE practice_configs SET name=?,persona=?,rubric=?,question_bank=?,updated_at=?
		WHERE id=? RETURNING `+practiceColumns,
		p.Name, p.Persona, rubric, questions, time.Now().UnixMilli(), id))
}
