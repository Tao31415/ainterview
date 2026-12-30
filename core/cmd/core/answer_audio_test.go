package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

type recognition struct {
	wav    []byte
	result chan string
}
type queuedASR chan recognition

func (q queuedASR) Transcribe(ctx context.Context, wav []byte) (string, error) {
	r := recognition{wav, make(chan string, 1)}
	select {
	case q <- r:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case text := <-r.result:
		return text, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestAnswerAudioOrderedTail(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			dir := t.TempDir()
			q := make(queuedASR, 2)
			start := func(rate int) (string, func()) {
				s, err := storage.NewStore(dir+"/test.db", dir+"/audio")
				if err != nil {
					t.Fatal(err)
				}
				conv, err := restoreConversation(s)
				if err != nil {
					t.Fatal(err)
				}
				vad := config.VADConfig{SampleRate: rate, Threshold: 500, SilenceMS: 60}
				ws := transport.NewServer(&model.Providers{ASR: q}, conv, interview.Constraint{}, nil, vad, 24000)
				app := &coreApp{conversation: conv, ws: ws}
				srv := httptest.NewServer(app.routes(s))
				stop := sync.OnceFunc(func() { srv.Close(); s.Close() })
				t.Cleanup(stop)
				return srv.URL, stop
			}
			base, stop := start(24000)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/ws?audio=pcm", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			read := func(want string) checkEvent {
				t.Helper()
				var e checkEvent
				if err := wsjson.Read(ctx, c, &e); err != nil || e.Type != want {
					t.Fatalf("got %q, want %s (%v)", e.Type, want, err)
				}
				return e
			}
			send := func(kind string) {
				t.Helper()
				if err := wsjson.Write(ctx, c, map[string]any{"type": kind, "data": map[string]string{"text": "补充"}}); err != nil {
					t.Fatal(err)
				}
			}
			frames := func(values ...uint16) {
				t.Helper()
				for _, v := range values {
					pcm := bytes.Repeat(binary.LittleEndian.AppendUint16(nil, v), 960)
					if err := c.Write(ctx, websocket.MessageBinary, pcm); err != nil {
						t.Fatal(err)
					}
				}
			}
			held := func() recognition {
				select {
				case r := <-q:
					return r
				case <-ctx.Done():
					t.Fatal("recognition not started")
					return recognition{}
				}
			}
			read("hello")
			read("session.snapshot")
			send("session.start")
			id := read("session.status").Data.ID
			frames(0, 1100, 0, 0, 1200, 0, 0, 0)
			read("barge-in")
			read("barge-in")
			first := held()
			if len(first.wav) != 44+2*960 {
				t.Fatal("unexpected recognition input")
			}
			frames(0, 2200, 2300, 0)
			read("barge-in")
			send("chat.send")
			send("session.end")
			read("session.status")
			second := held()
			second.result <- "乙"
			read("session.status")
			if restart {
				// Only the resolved suffix should survive the interrupted checkpoint.
				c.CloseNow()
				stop()
				first.result <- "迟到"
			} else {
				first.result <- "甲"
				read("session.idle")
				c.CloseNow()
				stop()
			}
			base, _ = start(8000)
			path := base + "/sessions/" + id
			type clip struct {
				Status string
				Rate   int `json:"sample_rate"`
				Start  int `json:"start_sample"`
				End    int `json:"end_sample"`
			}
			type item struct {
				ID    int64
				Text  string
				Audio *clip
			}
			get := func() []item {
				var detail struct{ Messages []item }
				if err := json.Unmarshal(request(t, "GET", path, nil, 200), &detail); err != nil {
					t.Fatal(err)
				}
				return detail.Messages
			}
			msg := get()
			n := len(msg)
			if (restart && n != 2) || (!restart && (n != 3 || msg[0].Text != "甲")) ||
				msg[n-1].Text != "补充" || msg[n-1].Audio != nil || msg[n-2].Text != "乙" {
				t.Fatalf("unexpected history: %+v", msg)
			}
			url := func(m item) string { return fmt.Sprintf("%s/messages/%d/audio", path, m.ID) }
			check := func(m item, from int, values ...uint16) {
				t.Helper()
				want := clip{"ready", 24000, from * 480, (from + len(values)) * 480}
				if m.Audio == nil || *m.Audio != want {
					t.Fatalf("got audio %+v, want %+v", m.Audio, want)
				}
				wav := request(t, "GET", url(m), nil, 200)
				var pcm []byte
				for _, v := range values {
					pcm = append(pcm, bytes.Repeat(binary.LittleEndian.AppendUint16(nil, v), 480)...)
				}
				if len(wav) != 44+len(pcm) || string(wav[:4]) != "RIFF" || binary.LittleEndian.Uint32(wav[24:]) != 24000 || int(binary.LittleEndian.Uint32(wav[40:])) != len(pcm) || !bytes.Equal(wav[44:], pcm) {
					t.Fatal("wrong WAV header, pause or clip boundary")
				}
			}
			check(msg[n-2], 9, 2200, 2300)
			request(t, "GET", url(msg[n-1]), nil, 404)
			request(t, "GET", strings.Replace(url(msg[n-2]), id, "absent", 1), nil, 404)
			request(t, "POST", url(msg[n-2]), nil, 405)
			if !restart {
				check(msg[0], 1, 1100, 0, 0, 1200)
				file := dir + "/audio/" + id + ".pcm"
				if err := os.Truncate(file, 10*960); err != nil {
					t.Fatal(err)
				}
				got := get()
				if got[1].Audio.Status != "invalid_range" {
					t.Fatal("truncated segment still available")
				}
				request(t, "GET", url(got[1]), nil, 404)
				check(got[0], 1, 1100, 0, 0, 1200)
				// Even a replacement long enough to cover the original range
				// must not play another answer under the old transcript.
				if err := os.WriteFile(file, make([]byte, 10*960), 0600); err != nil {
					t.Fatal(err)
				}
				request(t, "GET", url(got[0]), nil, 404)
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
				if get()[0].Audio.Status != "missing" {
					t.Fatal("missing file still available")
				}
				request(t, "GET", url(got[0]), nil, 404)
			}
		})
	}
}

// Source-aware history from slice 33 may have a whole PCM file but no
// reliable positions. Older sessions may not even have a voice/text source.
func TestAnswerAudioLegacy(t *testing.T) {
	dir := t.TempDir()
	s, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendAudio(make([]byte, 640)); err != nil {
		t.Fatal(err)
	}
	for _, turn := range []storage.Turn{
		{Role: "assistant", Text: "问题", Source: "interviewer"},
		{Role: "user", Text: "旧转录", Source: "voice"},
		{Role: "user", Text: "补充", Source: "text"},
	} {
		if _, err := s.SaveTurn(id, turn, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveMessage("user", "来源未知"); err != nil {
		t.Fatal(err)
	}
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScore(storage.Score{SessionID: id, Overall: 90}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	base, _ := contextCore(t, dir, config.Default())
	path := base + "/sessions/" + id
	var d sessionDetailResponse
	if err := json.Unmarshal(request(t, "GET", path, nil, 200), &d); err != nil {
		t.Fatal(err)
	}
	if d.Score == nil || d.Score.Overall != 90 || len(d.Messages) != 4 || d.Messages[1].Text != "旧转录" {
		t.Fatal("lost legacy history")
	}
	for i, m := range d.Messages {
		if i == 1 {
			if m.Audio == nil || m.Audio.Status != "unlocated" || m.Audio.SampleRange != nil {
				t.Fatal("invented legacy position")
			}
		} else if m.Audio != nil {
			t.Fatal("offered audio without a known voice source")
		}
		request(t, "GET", fmt.Sprintf("%s/messages/%d/audio", path, m.ID), nil, 404)
	}
}
