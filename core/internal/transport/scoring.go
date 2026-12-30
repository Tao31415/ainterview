package transport

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// All open sockets share the latest provider pair for manual requests.
// A running attempt keeps the exact pair it acquired before a config reload.
type scoringService struct {
	providers *model.Providers
	scorer    *analysis.Scorer
}

func (c *Conversation) PreviewRerun(ctx context.Context, id string) (*storage.RerunPreview, error) {
	service := c.manualScoring.Load()
	if service == nil || service.scorer == nil {
		return nil, errors.New("scoring unavailable")
	}
	return c.store.PreviewRerun(ctx, id, *service.scorer.Conditions(service.providers))
}

// Only the original no-payload v1 command may select the latest session.
// A targeted retry must never silently switch to a different session.
func (s *Server) handleScoring(ctx context.Context, v *voicePipeline, env Envelope) {
	s.transitions.Lock()
	defer s.transitions.Unlock()
	payload, _ := env.Data.(map[string]any)
	id, _ := payload["session_id"].(string)
	previous, hasAttempt := payload["score_attempt"].(float64)
	reject := func(kind, message string) {
		_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{SessionID: id, Kind: kind, Message: message}})
	}
	service := s.manualScoring.Load()
	if service == nil || service.scorer == nil {
		reject("score_request", "未配置评分服务。")
		return
	}
	scorer := service.scorer
	var rerun *storage.Rerun
	if env.Type == FrameScoreRerun && env.Data == nil {
		latest, err := s.store.LatestEndedSessionID()
		if err != nil || latest == "" {
			reject("score_request", "no ended session to score")
			return
		}
		id, previous = latest, -1
	} else if id == "" || !hasAttempt || previous < 0 || float64(int(previous)) != previous {
		reject("score_request", "请指定目标会话和对应的评分次数。")
		return
	}
	if env.Type == FrameScoreRerun {
		rerun = &storage.Rerun{Conditions: *scorer.Conditions(service.providers)}
		if env.Data != nil && len(payload) != 2 {
			rerun.Source, _ = payload["source"].(string)
			rerun.Confirmation, _ = payload["confirmation"].(string)
			if len(payload) != 4 || rerun.Source == "" || rerun.Confirmation == "" {
				reject("score_request", "请重新核对本次评分条件。")
				return
			}
		}
	} else if previous < 1 || len(payload) != 2 {
		reject("score_request", "请指定失败会话和对应的评分次数。")
		return
	}

	msgs, err := s.store.Messages(id)
	if err != nil {
		reject("score_request", "无法读取本场回答，请检查本机存储后重试。")
		return
	}
	attempt, conditions, err := s.store.StartScoring(id, int(previous), rerun)
	switch {
	case errors.Is(err, storage.ErrNoAnswers):
		reject("no_answers", "没有可评分的回答。")
		return
	case errors.Is(err, storage.ErrReviewActive), errors.Is(err, storage.ErrScoringBusy), errors.Is(err, storage.ErrScoringChanged):
		reject("score_request", err.Error())
		return
	case rerun != nil && errors.Is(err, sql.ErrNoRows):
		reject("score_request", "会话不存在或已删除。")
		return
	case err != nil:
		reject("score_request", "无法开始评分，请核对本场最新状态后重试。")
		return
	}
	if rerun == nil {
		scorer, err = scorer.Retry(service.providers, conditions)
		if err != nil {
			s.finishScoring(id, attempt, storage.Score{}, "请恢复原评分服务商和服务地址后重试。")
			return
		}
	} else {
		scorer = scorer.WithRubric(conditions.Rubric)
	}
	if env.Data != nil {
		s.broadcast(context.Background(), FrameScoreStatus, struct {
			SessionRef
			storage.ScoreState
		}{SessionRef{id}, storage.ScoreState{Status: storage.ScoreRunning, Attempt: attempt}}, "")
	}
	s.startScoring(id, msgs, attempt, scorer, conditions.Scope)
}

// Scoring outlives the requesting connection but only updates its own session.
// Called with transitions held, before deletion can invalidate the job.
func (s *Server) startScoring(id string, msgs []storage.Message, attempt int, scorer *analysis.Scorer, scope *storage.ScoringScope) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if s.scoring == nil {
		s.scoring = make(map[string]context.CancelFunc)
	}
	s.scoring[id] = cancel
	go func() {
		defer cancel()
		score, err := scorer.Score(ctx, id, msgs, scope)
		if err == nil {
			err = ctx.Err()
		}
		var failure string
		if err != nil {
			failure = model.FailureMessage(err)
			if errors.Is(err, analysis.ErrInvalidScore) {
				failure = "评分结果无效，请检查分数、维度和逐题原句依据后重试。"
			}
		} else {
			score.CreatedAt = time.Now()
		}
		s.transitions.Lock()
		defer s.transitions.Unlock()
		if s.scoring[id] == nil {
			return
		}
		delete(s.scoring, id)
		s.finishScoring(id, attempt, score, failure)
	}()
}

func (s *Server) finishScoring(id string, attempt int, score storage.Score, failure string) {
	failure = s.store.CompleteScoring(id, attempt, score, failure)
	if failure != "" {
		s.broadcast(context.Background(), FrameError, ErrorPayload{SessionID: id, Kind: "scoring", Message: "scoring failed: " + failure}, "")
		return
	}
	s.broadcast(context.Background(), FrameScoreResult, scoreResultData(score), "")
}
