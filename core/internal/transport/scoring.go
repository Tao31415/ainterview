package transport

import (
	"context"
	"errors"
	"time"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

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
	if s.scorer == nil {
		reject("score_request", "未配置评分服务。")
		return
	}
	scorer := s.scorer
	var rerun *storage.ScoreConditions
	if env.Type == FrameScoreRerun {
		latest, err := s.store.LatestEndedSessionID()
		if err != nil || latest == "" {
			reject("score_request", "no ended session to score")
			return
		}
		if env.Data == nil {
			previous = -1 // v1 supplied no precondition
		} else if latest != id || previous < 0 || float64(int(previous)) != previous || (!hasAttempt && payload["score_attempt"] != nil) {
			reject("score_request", "请指定最近结束的会话。")
			return
		}
		id = latest
		// The model can change on reload. A targeted rerun still belongs
		// to this session's practice, independent of the next selection.
		if env.Data != nil {
			practice, ok, err := s.store.SessionPracticeConfig(id)
			if err != nil {
				reject("score_request", "无法读取本场练习配置，请重试。")
				return
			}
			if ok {
				scorer = scorer.WithRubric(practice.Rubric)
			}
		}
		rerun = scorer.Conditions(s.providers)
	} else if id == "" || previous < 1 || float64(int(previous)) != previous {
		reject("score_request", "请指定失败会话和对应的评分次数。")
		return
	}

	msgs, err := s.store.Messages(id)
	if err != nil {
		reject("score_request", "无法读取本场回答，请检查本机存储后重试。")
		return
	}
	attempt, conditions, err := s.store.StartScoring(id, int(previous), rerun)
	if errors.Is(err, storage.ErrNoAnswers) {
		reject("no_answers", "没有可评分的回答。")
		return
	}
	if err != nil {
		reject("score_request", "无法开始评分，请核对本场最新状态后重试。")
		return
	}
	if rerun == nil {
		scorer, err = s.scorer.Retry(s.providers, conditions)
		if err != nil {
			s.finishScoring(id, attempt, storage.Score{}, "请恢复原评分服务商和服务地址后重试。")
			return
		}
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
