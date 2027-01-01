//go:build baseline && loopback

package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/Tao31415/ainterview/core/internal/model"
)

// This binary runs only against the synthetic browser fixture. Its private
// pipes carry no real session IDs, audio, prompts, content or addresses.
var clockStart = time.Now()
var groupNumber, requestNumber atomic.Uint64

func tick() float64 { return float64(time.Since(clockStart).Microseconds()) / 1000 }

func init() {
	if os.Getenv("BASELINE_PROVIDER") == "" {
		return
	}
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			if scanner.Text() == "sync" {
				fmt.Printf("sync %.3f\n", tick())
			}
		}
	}()
}

// Frame is the one-based uplink packet at first onset. Additional onsets
// before the endpoint still belong to that same reserved input.
type baselineInput struct {
	Group   uint64 `json:"group"`
	Input   uint64 `json:"input"`
	Frame   uint64 `json:"frame"`
	Through uint64 `json:"through,omitempty"`
}

type baselineStream struct {
	baselineInput
	appendAt, onsetAt float64
	// Only the slow-writer test stalls the append path.
	stallAppend func()
}

func (s *baselineStream) beforeAppend() {
	if s.Group == 0 {
		s.Group = groupNumber.Add(1)
	}
	s.Frame++
	s.appendAt = tick()
	if s.stallAppend != nil {
		s.stallAppend()
		s.stallAppend = nil
	}
}

func (s *baselineStream) onset() { s.onsetAt = tick() }

func (s *baselineStream) bind(in *baselineInput, first *baselineStream) {
	if in.Input == 0 {
		s.Input++
		*in = s.baselineInput
		in.Frame = first.Frame
	}
	in.emit("append", 0, 0, first.appendAt)
	in.emit("onset", 0, 0, first.onsetAt)
}

// Emit the actual endpoint packet independently of the stored audio range.
func (s *baselineStream) endpoint(in baselineInput) {
	in.Through = s.Frame
	in.mark("endpoint", 0)
}

func (in baselineInput) mark(stage string, reply uint32) {
	if in.Input != 0 {
		in.emit(stage, reply, 0, tick())
	}
}

func (in baselineInput) emit(kind string, reply uint32, id uint64, at float64) {
	event := struct {
		baselineInput
		Kind  string  `json:"kind"`
		Reply uint32  `json:"reply"`
		ID    uint64  `json:"id"`
		At    float64 `json:"at"`
	}{in, kind, reply, id, at}
	line, _ := json.Marshal(event)
	fmt.Printf("trace %s\n", line)
}

func (in baselineInput) context(ctx context.Context, reply uint32) context.Context {
	if in.Input == 0 {
		return ctx
	}
	return model.WithDispatch(ctx, func() string {
		id := requestNumber.Add(1)
		in.emit("dispatch", reply, id, tick())
		return fmt.Sprintf("%d/%d/%d/%d/%d", in.Group, in.Input, in.Frame, reply, id)
	})
}
