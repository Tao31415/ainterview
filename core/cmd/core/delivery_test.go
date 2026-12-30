package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"reflect"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

type measuredDelivery struct {
	Characters int
	Duration   float64 `json:"duration_ms"`
	Rate       float64 `json:"characters_per_minute"`
	Pauses     int     `json:"pause_count"`
	PauseMS    float64 `json:"pause_ms"`
}

type deliveryResponse struct {
	Session  string `json:"session_id"`
	Version  int64  `json:"review_version"`
	Total    *measuredDelivery
	Segments []struct {
		ID      int64 `json:"message_id"`
		Status  string
		Metrics *measuredDelivery
	}
}

func readDelivery(t *testing.T, path string) deliveryResponse {
	t.Helper()
	var got deliveryResponse
	if err := json.Unmarshal(request(t, "GET", path+"/delivery", nil, 200), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// Durations alternate between signal and quiet, in milliseconds. Each
// utterance uses the rate from its own connection, not the current config.
func addDeliveryClip(t *testing.T, s *storage.Store, id, text string, rate int, durations ...int) int64 {
	t.Helper()
	var pcm []byte
	for i, ms := range durations {
		level := uint16(1600)
		if i%2 != 0 {
			level = 0
		}
		pcm = append(pcm, bytes.Repeat(binary.LittleEndian.AppendUint16(nil, level), ms*rate/1000)...)
	}
	start, err := s.AppendAudio(pcm)
	if err != nil {
		t.Fatal(err)
	}
	mid, err := s.SaveTurn(id, storage.Turn{Role: "user", Source: "voice", Text: text, Recording: &audio.Recording{
		SampleRate: rate, Start: start, End: start + int64(len(pcm)/2), CRC32: crc32.ChecksumIEEE(pcm),
	}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return mid
}

func TestDeliveryMixedRates(t *testing.T) {
	dir, s := exportFixture(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveTurn(id, storage.Turn{Role: "assistant", Source: "interviewer", Text: "你会怎么做？"}, 0); err != nil {
		t.Fatal(err)
	}
	first := addDeliveryClip(t, s, id, "断网也能用。", 16000, 400, 200, 400)
	extra, err := s.SaveTurn(id, storage.Turn{Role: "user", Source: "text", Text: "补充文字不计入语速"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	second := addDeliveryClip(t, s, id, "再试 API 123。🙂", 24000, 600, 100, 300, 300, 700)
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	base, _ := contextCore(t, dir, config.Default())
	got := readDelivery(t, base+"/sessions/"+id)
	if got.Session != id || len(got.Segments) != 3 || got.Total == nil || *got.Total != (measuredDelivery{13, 3000, 260, 2, 500}) {
		t.Fatalf("wrong coverage or aggregate: %+v, total %+v", got, got.Total)
	}
	a, txt, b := got.Segments[0], got.Segments[1], got.Segments[2]
	if a.ID != first || a.Status != "measured" || a.Metrics == nil || *a.Metrics != (measuredDelivery{5, 1000, 300, 1, 200}) ||
		b.ID != second || b.Status != "measured" || b.Metrics == nil || *b.Metrics != (measuredDelivery{8, 2000, 240, 1, 300}) ||
		txt.ID != extra || txt.Status != "text" || txt.Metrics != nil {
		t.Fatalf("unexpected per-turn delivery: %+v, %+v, %+v", a.Metrics, txt, b.Metrics)
	}
}

func TestDeliveryUnavailableAndExcluded(t *testing.T) {
	dir, s := exportFixture(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	add := func(turn storage.Turn) {
		if _, err := s.SaveTurn(id, turn, 0); err != nil {
			t.Fatal(err)
		}
	}
	add(storage.Turn{Role: "user", Source: "voice", Text: "旧转录"})
	if err := s.SaveMessage("user", "旧发言"); err != nil {
		t.Fatal(err)
	}
	add(storage.Turn{Role: "user", Source: "voice", Text: "缺失", Recording: &audio.Recording{SampleRate: 16000, End: -1}})
	addDeliveryClip(t, s, id, "…?!", 8000, 300)
	addDeliveryClip(t, s, id, "静音", 12000, 0, 500)
	last := addDeliveryClip(t, s, id, "嗯", 48000, 0, 200, 150, 150, 100, 140, 60, 200)
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	base, _ := contextCore(t, dir, config.Default())
	path := base + "/sessions/" + id
	got := readDelivery(t, path)
	if len(got.Segments) != 6 {
		t.Fatalf("unexpected segments: %+v", got)
	}
	for i, status := range []string{"unlocated", "unknown", "incomplete", "no_characters", "no_signal"} {
		if seg := got.Segments[i]; seg.Status != status || seg.Metrics != nil {
			t.Errorf("segment %d: got %+v, want %q without metrics", i, seg, status)
		}
	}
	// Only a bounded gap of at least 150 ms counts. The unassigned voice
	// clip contributes until it is explicitly marked as a non-answer.
	if got.Total == nil || *got.Total != (measuredDelivery{1, 1000, 60, 1, 150}) {
		t.Errorf("aggregate: %+v", got.Total)
	}
	editEvidenceReview(t, path, map[string]any{"action": "ignore", "message_id": last, "version": 0})
	after := readDelivery(t, path)
	if after.Version != 1 || after.Total != nil || after.Segments[5].Status != "ignored" || after.Segments[5].Metrics != nil {
		t.Fatalf("ignored speech included: %+v", after)
	}
}

func TestDeliveryRecordingIntegrityAndDeletion(t *testing.T) {
	dir, s := exportFixture(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	addDeliveryClip(t, s, id, "甲", 16000, 1000)
	addDeliveryClip(t, s, id, "乙", 16000, 300, 400, 300)
	file := s.AudioPath(id)
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScore(storage.Score{SessionID: id, Overall: 87}); err != nil {
		t.Fatal(err)
	}
	active, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	base, stop := contextCore(t, dir, config.Default())
	path := base + "/sessions/" + id
	request(t, "GET", base+"/sessions/"+active+"/delivery", nil, 404)
	request(t, "GET", base+"/sessions/absent/delivery", nil, 404)
	request(t, "POST", path+"/delivery", nil, 405)
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	replace := func(b []byte) {
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(first, second string, measured bool) {
		t.Helper()
		got := readDelivery(t, path)
		if len(got.Segments) != 2 || got.Segments[0].Status != first || got.Segments[1].Status != second || (got.Total != nil) != measured {
			t.Fatalf("bad coverage: %+v", got)
		}
		for _, seg := range got.Segments {
			if (seg.Metrics != nil) != (seg.Status == "measured") {
				t.Fatal("fabricated or absent metrics")
			}
		}
		if measured && *got.Total != (measuredDelivery{1, 1000, 60, 0, 0}) {
			t.Fatalf("zero pauses or scope: %+v", got.Total)
		}
	}
	replace(original[:33000])
	check("measured", "invalid_range", true)
	replace(bytes.Repeat(original[:32000], 2))
	check("measured", "changed", true)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check("missing", "missing", false)
	replace(original)
	before := request(t, "GET", path, nil, 200)
	deleteSelection(t, base, id, "audio", 200)
	replace(original)
	check("deleted", "deleted", false)
	stop()
	base, _ = contextCore(t, dir, config.Default())
	path = base + "/sessions/" + id
	check("deleted", "deleted", false)
	after := request(t, "GET", path, nil, 200)
	if !reflect.DeepEqual(reportList(t, before, id, 1), reportList(t, after, id, 1)) {
		t.Fatal("report changed")
	}
	deleteSelection(t, base, id, "session", 200)
	request(t, "GET", path+"/delivery", nil, 404)
}
