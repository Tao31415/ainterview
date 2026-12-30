package storage

import "database/sql"

// ScoringScope is frozen with the job, before the first model call. It contains
// no recordings, dismissed questions or ignored answers. A retry can reproduce
// the same input even after review edits and a restart.
type ScoringScope struct {
	ReviewVersion int64             `json:"review_version"`
	Pending       []int64           `json:"pending"`
	Questions     []ScoringQuestion `json:"questions"`
}

type ScoringQuestion struct {
	ID        string  `json:"question_id"`
	Text      string  `json:"text"`
	Kind      string  `json:"kind"`
	State     string  `json:"state"`
	AnswerIDs []int64 `json:"answer_message_ids"`
}

// Snapshot the saved assignments, never infer an answer from similar text.
// Unassigned turns can support the overall score, but no question score.
func scoringScope(r *Review) *ScoringScope {
	scope := &ScoringScope{ReviewVersion: r.Version}
	assigned := make(map[string][]int64)
	for _, a := range r.Answers {
		switch a.State {
		case "pending":
			scope.Pending = append(scope.Pending, a.MessageID)
		case "assigned":
			assigned[a.QuestionID] = append(assigned[a.QuestionID], a.MessageID)
		}
	}
	// An unresolved turn can change the evidence for any question in the
	// preceding prompt, even if some other turns are already assigned.
	// Questions presented together share this boundary.
	pendingAfter := make(map[int64]bool)
	var next int64
	i := len(scope.Pending) - 1
	for j := len(r.Questions) - 1; j >= 0; j-- {
		q := r.Questions[j]
		if q.State == "dismissed" || next == q.MessageID {
			continue
		}
		for i >= 0 && scope.Pending[i] > q.MessageID {
			pendingAfter[q.MessageID] = true
			i--
		}
		next = q.MessageID
	}
	for _, q := range r.Questions {
		if q.State == "dismissed" {
			continue
		}
		item := ScoringQuestion{ID: q.ID, Text: q.Text, Kind: q.Kind, AnswerIDs: []int64{}}
		switch {
		case q.State != "active":
			item.State = "pending_question"
		case pendingAfter[q.MessageID]:
			item.State = "pending_answer"
		case len(assigned[q.ID]) > 0:
			item.State = "answered"
		default:
			item.State = "unanswered"
		}
		item.AnswerIDs = append(item.AnswerIDs, assigned[q.ID]...)
		scope.Questions = append(scope.Questions, item)
	}
	return scope
}

// QuestionFeedback is part of one successful report. A nil pointer denotes a
// report created before per-question feedback was available.
type QuestionFeedback struct {
	ReviewVersion int64            `json:"review_version"`
	PendingCount  int              `json:"pending_count"`
	Questions     []QuestionResult `json:"questions"`
}

type QuestionResult struct {
	ScoringQuestion
	Dimensions []DimensionFeedback `json:"dimensions"`
}

type DimensionFeedback struct {
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	Score      *float64 `json:"score,omitempty"`
	MessageID  int64    `json:"message_id,omitempty"`
	Quote      string   `json:"quote,omitempty"`
	Reason     string   `json:"reason"`
	Suggestion string   `json:"suggestion,omitempty"`
}

func captureScope(tx *sql.Tx, id string) (*ScoringScope, error) {
	review, err := loadReview(tx, id)
	if err != nil {
		return nil, err
	}
	for _, a := range review.Answers {
		if a.State == "pending" || a.State == "assigned" {
			return scoringScope(review), nil
		}
	}
	return nil, ErrNoAnswers
}
