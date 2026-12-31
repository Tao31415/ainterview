package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/interview"
)

var (
	ErrReviewConflict = errors.New("复盘已更新，请核对最新内容")
	ErrReviewActive   = errors.New("会话尚未收尾完成")
	ErrReviewInvalid  = errors.New("请检查本场题目、原文范围和回答")
)

// Review metadata is separate from the immutable transcript. A fragment is
// anchored to the input that elicited it, never a synthetic assistant message.
const reviewSchema = `
CREATE TABLE IF NOT EXISTS review_sources (
 message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
 source TEXT NOT NULL,
 spans TEXT NOT NULL,
 fragment TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS session_reviews (
 session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
 body TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_by_session ON messages(session_id,id);`

type Question struct {
	ID        string `json:"id"`
	MessageID int64  `json:"message_id"`
	Fragment  bool   `json:"fragment,omitempty"`
	interview.Span
	Text  string `json:"text"`
	State string `json:"state"`
}
type Answer struct {
	MessageID  int64  `json:"message_id"`
	Source     string `json:"source"`
	State      string `json:"state"`
	QuestionID string `json:"question_id,omitempty"`
}
type Fragment struct {
	MessageID int64  `json:"message_id"`
	Text      string `json:"text"`
}
type Review struct {
	Version   int64      `json:"version"`
	Questions []Question `json:"questions"`
	Answers   []Answer   `json:"answers"`
	Fragments []Fragment `json:"fragments"`
}
type ReviewEdit struct {
	Version    *int64 `json:"version"`
	Action     string `json:"action"`
	MessageID  int64  `json:"message_id"`
	QuestionID string `json:"question_id"`
	Fragment   bool   `json:"fragment"`
	interview.Span
}

// Turn keeps immutable source information with its message in one transaction.
// Only interviewer turns carry question spans, only voice turns a recording.
type Turn struct {
	Role, Text, Source string
	Spans              []interview.Span
	Recording          *audio.Recording
}

func insertTurn(tx *sql.Tx, id string, turn Turn, now int64) (int64, error) {
	result, err := tx.Exec("INSERT INTO messages (session_id,role,content,created_at) VALUES (?,?,?,?)", id, turn.Role, turn.Text, now)
	if err != nil {
		return 0, err
	}
	mid, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(turn.Spans)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec("INSERT INTO review_sources(message_id,source,spans) VALUES (?,?,?)", mid, turn.Source, string(raw))
	if err == nil && turn.Role == "user" && turn.Source == "voice" && turn.Recording != nil {
		err = saveRecording(tx, mid, turn.Recording)
	}
	return mid, err
}

func (s *Store) SaveTurn(id string, turn Turn, parent int64) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	mid, err := insertTurn(tx, id, turn, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	if parent != 0 {
		if _, err = tx.Exec("UPDATE review_sources SET fragment='' WHERE message_id=? AND fragment<>''", parent); err != nil {
			return 0, err
		}
	}
	return mid, tx.Commit()
}

// Only a rendered prefix of the current response can survive interruption.
func (s *Store) SaveDisplayed(id string, parent int64, text string) error {
	_, err := s.db.Exec(`UPDATE review_sources SET fragment=? WHERE message_id=? AND
 message_id=(SELECT max(id) FROM messages WHERE session_id=?) AND
 EXISTS(SELECT 1 FROM sessions WHERE id=? AND ended_at IS NULL)`, text, parent, id, id)
	return err
}

func newReview(tx *sql.Tx, id string) (*Review, error) {
	rows, err := tx.Query(`SELECT m.id,m.role,m.content,coalesce(r.source,'unknown'),coalesce(r.spans,'null'),coalesce(r.fragment,'')
 FROM messages m LEFT JOIN review_sources r ON m.id=r.message_id WHERE m.session_id=? ORDER BY m.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	r := &Review{Questions: []Question{}, Answers: []Answer{}, Fragments: []Fragment{}}
	current := ""
	// Input reservations cancel the previous generation under the commit lock.
	// No new question can commit between onset and ordered input publication.
	for rows.Next() {
		var mid int64
		var role, text, source, raw, fragment string
		if err := rows.Scan(&mid, &role, &text, &source, &raw, &fragment); err != nil {
			return nil, err
		}
		if role == "user" {
			if strings.TrimSpace(text) != "" {
				state := "pending"
				if source == "unknown" || source == "" {
					source = "unknown"
					current = ""
				}
				if current != "" {
					state = "assigned"
				}
				r.Answers = append(r.Answers, Answer{mid, source, state, current})
			}
			if strings.TrimSpace(fragment) != "" {
				current = ""
				r.Fragments = append(r.Fragments, Fragment{mid, fragment})
				r.Questions = append(r.Questions, makeQuestion(mid, true, interview.Span{Start: 0, End: utf8.RuneCountInString(fragment), Kind: "candidate"}, fragment, "pending"))
			}
			continue
		}
		var spans []interview.Span
		if err := json.Unmarshal([]byte(raw), &spans); err != nil {
			return nil, err
		}
		if len(spans) == 0 {
			continue
		}
		current = ""
		runes := []rune(text)
		for _, span := range spans {
			if span.Start < 0 || span.End > len(runes) || span.End <= span.Start {
				return nil, ErrReviewInvalid
			}
			state := "active"
			if span.Kind == "candidate" {
				state = "pending"
			}
			q := makeQuestion(mid, false, span, string(runes[span.Start:span.End]), state)
			r.Questions = append(r.Questions, q)
			if len(spans) == 1 && state == "active" {
				current = q.ID
			}
		}
	}
	return r, rows.Err()
}

func makeQuestion(mid int64, partial bool, span interview.Span, text, state string) Question {
	key := fmt.Sprintf("%d-%t-%d-%d", mid, partial, span.Start, span.End)
	return Question{key, mid, partial, span, text, state}
}

func loadReview(tx *sql.Tx, id string) (*Review, error) {
	var ended bool
	var body sql.NullString
	err := tx.QueryRow(`SELECT s.ended_at IS NOT NULL,r.body FROM sessions s LEFT JOIN session_reviews r ON r.session_id=s.id WHERE s.id=?`, id).Scan(&ended, &body)
	if err != nil {
		return nil, err
	}
	if !ended {
		return nil, ErrReviewActive
	}
	if !body.Valid {
		return newReview(tx, id)
	}
	var r Review
	if err := json.Unmarshal([]byte(body.String), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Freeze automatic grouping with the end transaction. Legacy sessions remain
// read-only on disk until the first intentional manual classification.
func saveReview(tx *sql.Tx, id string, r *Review) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO session_reviews(session_id,body) VALUES(?,?)
 ON CONFLICT(session_id) DO UPDATE SET body=excluded.body`, id, string(raw))
	return err
}

func (s *Store) Review(id string) (*Review, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return loadReview(tx, id)
}

func (s *Store) EditReview(id string, e ReviewEdit) (*Review, error) {
	if e.Version == nil {
		return nil, ErrReviewInvalid
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	r, err := loadReview(tx, id)
	if err != nil {
		return nil, err
	}
	if r.Version != *e.Version {
		return nil, ErrReviewConflict
	}
	if err := r.apply(tx, id, e); err != nil {
		return nil, err
	}
	r.Version++
	if err := saveReview(tx, id, r); err != nil {
		return nil, err
	}
	return r, tx.Commit()
}

func (r *Review) question(id string) *Question {
	for i := range r.Questions {
		if r.Questions[i].ID == id {
			return &r.Questions[i]
		}
	}
	return nil
}

func (r *Review) apply(tx *sql.Tx, id string, e ReviewEdit) error {
	q := r.question(e.QuestionID)
	switch e.Action {
	case "assign", "ignore", "unassign":
		for i := range r.Answers {
			a := &r.Answers[i]
			if a.MessageID != e.MessageID {
				continue
			}
			switch e.Action {
			case "assign":
				if q == nil || q.State != "active" {
					return ErrReviewInvalid
				}
				a.QuestionID, a.State = q.ID, "assigned"
			case "ignore":
				a.QuestionID, a.State = "", "ignored"
			case "unassign":
				a.QuestionID, a.State = "", "pending"
			}
			return nil
		}
		return ErrReviewInvalid
	case "dismiss":
		if q == nil || q.State == "dismissed" {
			return ErrReviewInvalid
		}
		q.State = "dismissed"
		for i := range r.Answers {
			if r.Answers[i].QuestionID == q.ID {
				r.Answers[i].QuestionID = ""
				r.Answers[i].State = "pending"
			}
		}
		return nil
	case "restore", "confirm":
		if q == nil || (e.Action == "restore" && q.State != "dismissed") || (e.Action == "confirm" && q.State != "pending") {
			return ErrReviewInvalid
		}
		if e.Action == "confirm" {
			if e.Kind != "question" && e.Kind != "followup" {
				return ErrReviewInvalid
			}
			q.Kind = e.Kind
		}
		return r.placeQuestion(*q)
	case "mark":
		if e.Kind != "question" && e.Kind != "followup" {
			return ErrReviewInvalid
		}
		var text string
		if e.Fragment {
			for _, f := range r.Fragments {
				if f.MessageID == e.MessageID {
					text = f.Text
					break
				}
			}
		} else {
			err := tx.QueryRow("SELECT content FROM messages WHERE id=? AND session_id=? AND role='assistant'", e.MessageID, id).Scan(&text)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrReviewInvalid
			}
			if err != nil {
				return err
			}
		}
		runes := []rune(text)
		if e.Start < 0 || e.End <= e.Start || e.End > len(runes) {
			return ErrReviewInvalid
		}
		selected := string(runes[e.Start:e.End])
		if strings.TrimSpace(selected) == "" {
			return ErrReviewInvalid
		}
		return r.placeQuestion(makeQuestion(e.MessageID, e.Fragment, e.Span, selected, "active"))
	}
	return ErrReviewInvalid
}

// A restored candidate must be possible to confirm. Once the original
// passage has been split, its active subranges also block restoration.
func (r *Review) placeQuestion(q Question) error {
	for i := range r.Questions {
		other := &r.Questions[i]
		if other.MessageID != q.MessageID || other.Fragment != q.Fragment || other.End <= q.Start || other.Start >= q.End {
			continue
		}
		if other.State == "active" {
			return ErrReviewInvalid
		}
		if other.State == "pending" {
			other.State = "dismissed"
		}
	}
	q.State = "active"
	if q.Kind == "candidate" {
		q.State = "pending"
	}
	if old := r.question(q.ID); old != nil {
		*old = q
		return nil
	}
	r.Questions = append(r.Questions, q)
	sort.SliceStable(r.Questions, func(i, j int) bool {
		a, b := r.Questions[i], r.Questions[j]
		if a.MessageID != b.MessageID {
			return a.MessageID < b.MessageID
		}
		return a.Start < b.Start
	})
	return nil
}
