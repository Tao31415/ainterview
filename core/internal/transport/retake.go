package transport

import (
	"context"
	"errors"
	"regexp"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

var retakeKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,64}$`)

// A distinct frame keeps incomplete selections out of the legacy start path.
func parseRetake(payload map[string]any) (*storage.RetakeRequest, string, error) {
	var r storage.RetakeRequest
	r.SessionID, _ = payload["session_id"].(string)
	r.QuestionID, _ = payload["question_id"].(string)
	r.RequestID, _ = payload["request_id"].(string)
	version, _ := payload["report_version"].(float64)
	r.ReportVersion = int(version)
	mode, _ := payload["opening_mode"].(string)
	if len(payload) != 5 || r.SessionID == "" || r.QuestionID == "" ||
		!retakeKey.MatchString(r.RequestID) || r.ReportVersion < 1 ||
		float64(r.ReportVersion) != version || (mode != "text" && mode != "voice") {
		return nil, "", errors.New("请从指定报告重新选择题目和重练方式。")
	}
	return &r, mode, nil
}

func (v *voicePipeline) rejectRetake(ctx context.Context, err error) {
	_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Kind: "retake", Message: err.Error()}})
}
