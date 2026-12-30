package analysis

import (
	"context"
	"errors"
	"unicode"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Fixed playback analysis parameters, independent of the live endpoint
// detector and any changes to the user's microphone settings.
const (
	deliveryWindowMS  = 10
	deliveryThreshold = 500
	minimumPauseMS    = 150
)

type Delivery struct {
	SessionID     string            `json:"session_id"`
	ReviewVersion int64             `json:"review_version"`
	Missing       int               `json:"missing_count"`
	Segments      []DeliverySegment `json:"segments"`
	Total         *DeliveryMetrics  `json:"total"`
}

type DeliverySegment struct {
	MessageID int64            `json:"message_id"`
	Status    string           `json:"status"`
	Metrics   *DeliveryMetrics `json:"metrics"`
}

type DeliveryMetrics struct {
	Characters          int     `json:"characters"`
	DurationMS          float64 `json:"duration_ms"`
	CharactersPerMinute float64 `json:"characters_per_minute"`
	PauseCount          int     `json:"pause_count"`
	PauseMS             int     `json:"pause_ms"`
}

// MeasureDelivery uses only the current review and verified local audio.
// Pending assignment does not change the speaker. Never infer times from
// the transcript, the model request or the gap between two messages.
func MeasureDelivery(ctx context.Context, m *storage.ReviewMaterials) *Delivery {
	out := &Delivery{
		SessionID: m.ID, ReviewVersion: m.Review.Version, Missing: len(m.Missing),
		Segments: make([]DeliverySegment, 0, len(m.Review.Answers)),
	}
	text := make(map[int64]string)
	for _, msg := range m.Messages {
		if msg.Role == "user" {
			text[msg.ID] = msg.Content
		}
	}
	var total DeliveryMetrics
	for _, a := range m.Review.Answers {
		if ctx.Err() != nil {
			return nil
		}
		metrics, status := measureSegment(ctx, m, a, text[a.MessageID])
		out.Segments = append(out.Segments, DeliverySegment{MessageID: a.MessageID, Status: status, Metrics: metrics})
		if metrics != nil {
			total.Characters += metrics.Characters
			total.DurationMS += metrics.DurationMS
			total.PauseCount += metrics.PauseCount
			total.PauseMS += metrics.PauseMS
		}
	}
	if total.DurationMS > 0 {
		total.CharactersPerMinute = float64(total.Characters) * 60000 / total.DurationMS
		out.Total = &total
	}
	return out
}

func measureSegment(ctx context.Context, m *storage.ReviewMaterials, a storage.Answer, text string) (*DeliveryMetrics, string) {
	switch {
	case a.State == "ignored":
		return nil, "ignored"
	case a.Source == "text":
		return nil, "text"
	case a.Source != "voice":
		return nil, "unknown"
	case m.RecordingDeleted:
		return nil, "deleted"
	}
	span, status := m.RecordingRange(a.MessageID)
	if status != "ready" {
		return nil, status
	}
	var chars int
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			chars++
		}
	}
	if chars == 0 {
		return nil, "no_characters"
	}
	size := 2 * span.SampleRate * deliveryWindowMS / 1000
	meter := pauseMeter{ctx: ctx, vad: audio.NewVAD(deliveryThreshold), window: make([]byte, 0, size)}
	if err := m.CopyPCM(&meter, a.MessageID); err != nil {
		if errors.Is(err, storage.ErrRecordingChanged) {
			return nil, "changed"
		}
		return nil, "unreadable"
	}
	if len(meter.window) > 0 {
		meter.consume()
	}
	if !meter.started {
		return nil, "no_signal"
	}
	duration := float64(span.End-span.Start) * 1000 / float64(span.SampleRate)
	return &DeliveryMetrics{
		Characters: chars, DurationMS: duration, CharactersPerMinute: float64(chars) * 60000 / duration,
		PauseCount: meter.count, PauseMS: meter.duration,
	}, "measured"
}

// Keep a single window across arbitrary I/O boundaries. A quiet run is
// counted only when bounded by signal inside this very same recording.
type pauseMeter struct {
	ctx                    context.Context
	vad                    *audio.VAD
	window                 []byte
	started                bool
	quiet, count, duration int
}

func (p *pauseMeter) Write(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n := len(b)
	for len(b) > 0 {
		k := min(cap(p.window)-len(p.window), len(b))
		p.window = append(p.window, b[:k]...)
		b = b[k:]
		if len(p.window) == cap(p.window) {
			p.consume()
		}
	}
	return n, nil
}

func (p *pauseMeter) consume() {
	signal, _ := p.vad.Process(p.window)
	p.window = p.window[:0]
	if !signal {
		if p.started {
			p.quiet += deliveryWindowMS
		}
		return
	}
	if p.quiet >= minimumPauseMS {
		p.count++
		p.duration += p.quiet
	}
	p.started = true
	p.quiet = 0
}
