package main

import (
	"strings"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Deliberately independent of the mutable practice and scoring job. The
// compatibility score stays unchanged for older clients and socket events.
type reportResponse struct {
	Feedback         *storage.QuestionFeedback `json:"feedback"`
	SessionID        string                    `json:"session_id"`
	Version          int                       `json:"version"`
	CreatedAt        int64                     `json:"created_at"`
	Overall          float64                   `json:"overall"`
	Model            *string                   `json:"model"`
	Dimensions       []reportDimension         `json:"dimensions"`
	AnswerMessageIDs []int64                   `json:"answer_message_ids"`
}

type reportDimension struct {
	Name     string   `json:"name"`
	Score    float64  `json:"score"`
	Weight   *float64 `json:"weight"`
	Criteria *string  `json:"criteria"`
}

func knownText(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func reportResponses(scores []storage.Score) (*scoreResponse, []reportResponse) {
	reports := make([]reportResponse, 0, len(scores))
	if len(scores) == 0 {
		return nil, reports
	}
	for _, sc := range scores {
		r := reportResponse{
			Feedback:         sc.Basis.Feedback,
			SessionID:        sc.SessionID,
			Version:          sc.Version,
			CreatedAt:        sc.CreatedAt.UnixMilli(),
			Overall:          sc.Overall,
			Model:            knownText(sc.Basis.Model),
			AnswerMessageIDs: sc.Basis.AnswerMessageIDs,
			Dimensions:       make([]reportDimension, 0, len(sc.Dimensions)),
		}
		rubric := make(map[string]storage.ReportCriterion, len(sc.Basis.Rubric))
		for _, d := range sc.Basis.Rubric {
			rubric[d.Name] = d
		}
		for _, d := range sc.Dimensions {
			criterion := rubric[d.Name]
			r.Dimensions = append(r.Dimensions, reportDimension{
				Name: d.Name, Score: d.Score,
				Weight: criterion.Weight, Criteria: knownText(criterion.Criteria),
			})
		}
		reports = append(reports, r)
	}
	latest := toScoreResponse(scores[0])
	return &latest, reports
}
