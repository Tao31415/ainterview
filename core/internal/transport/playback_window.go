package transport

import (
	"context"
	"encoding/binary"
	"time"
	"unicode/utf8"

	"github.com/Tao31415/ainterview/core/internal/audio"
)

// Counts are cumulative 48 kHz mono samples in one attempt. Progress frees
// sample credit only. Only a contiguous ready acknowledgement frees a segment.
type playbackWindow struct {
	written, played int64
	ends            []int64
}

func (r *replySpeech) resetWindow(duplex bool) {
	r.window = nil
	if duplex && r.sentence {
		r.window = &playbackWindow{}
	}
}

func (r *replySpeech) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Called under transitions. Do not edit a batch that has entered synthesis,
// including one that may be retried from a known playback boundary.
func (r *replySpeech) appendParts(parts []string) {
	for _, part := range parts {
		i := len(r.segments) - 1
		if r.window != nil && i > 0 && i >= r.claimed && r.batchSize < 4 &&
			utf8.RuneCountInString(r.segments[i])+utf8.RuneCountInString(part) <= 60 {
			r.segments[i] += part
			r.batchSize++
		} else {
			r.segments = append(r.segments, part)
			r.batchSize = 1
		}
	}
}

// A missing acknowledgement or stalled player must not leave the consumer
// waiting indefinitely. Keep generation independent so the text can finish.
func (v *voicePipeline) waitForCredit(ctx context.Context, r *replySpeech, samples int64) error {
	var timeout *time.Timer
	for {
		v.transitions.Lock()
		if ctx.Err() != nil || v.speech != r || r.Result != "sending" {
			v.transitions.Unlock()
			return context.Canceled
		}
		w := r.window
		// samples == 0 reserves the next HTTP call. Delay it even at a
		// full audio window, before any provider work has started.
		if r.sent-r.Confirmed < 2 && w.written-w.played+max(samples, 1) <= audio.OpusSampleRate {
			w.written += samples
			v.transitions.Unlock()
			return nil
		}
		v.transitions.Unlock()
		if timeout == nil {
			timeout = time.NewTimer(5 * time.Second)
			defer timeout.Stop()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.wake:
		case <-timeout.C:
			v.transitions.Lock()
			if ctx.Err() == nil && v.speech == r && r.Result == "sending" {
				r.Result = "unknown"
				_ = v.writeEnv(ctx, Envelope{Type: FrameReplyEnd, Data: r.ReplyState})
				r.stop()
			}
			v.transitions.Unlock()
			return context.Canceled
		}
	}
}

func (v *voicePipeline) writeSegment(ctx context.Context, r *replySpeech, index int, chunk []byte, limited bool, emitted *bool) error {
	for len(chunk) > 0 {
		n := len(chunk)
		if limited {
			samples := audio.OpusFrameSamples
			if v.pcmMode {
				n = min(n, 2*audio.OpusFrameSamples)
				samples = n / 2
			}
			if err := v.waitForCredit(ctx, r, int64(samples)); err != nil {
				return err
			}
		}
		first := !*emitted
		if first {
			v.transitions.Lock()
			if ctx.Err() != nil || v.speech != r {
				v.transitions.Unlock()
				return context.Canceled
			}
			// Once the first write is attempted it is unsafe to replay this segment.
			r.started = index
			*emitted = true
			v.transitions.Unlock()
		}
		data := make([]byte, 8+n)
		binary.BigEndian.PutUint32(data, r.ReplyID)
		binary.BigEndian.PutUint32(data[4:], uint32(index))
		copy(data[8:], chunk[:n])
		if err := v.writeBinary(ctx, data); err != nil {
			return err
		}
		if first {
			v.transitions.Lock()
			r.delivered = index
			v.transitions.Unlock()
		}
		chunk = chunk[n:]
	}
	return nil
}

func (r *replySpeech) progress(data map[string]any) {
	w := r.window
	n, ok := data["played_samples"].(float64)
	if w == nil || !ok || data["attempt"] != float64(r.Attempt) ||
		n <= float64(w.played) || n > float64(w.written) || n != float64(int64(n)) {
		return
	}
	w.played = int64(n)
	r.signal()
}
