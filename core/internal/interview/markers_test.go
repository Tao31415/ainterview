package interview

import (
	"reflect"
	"strings"
	"testing"
)

func TestQuestionMarkers(t *testing.T) {
	raw := "好。<q>甲🙂。</q><followup>乙？</followup>谢谢。"
	for i := 0; i <= len(raw); i++ {
		if i < len(raw) && raw[i]&0xc0 == 0x80 {
			continue
		}
		var m Markers
		text := m.Push(raw[:i], false) + m.Push(raw[i:], true)
		if text != "好。甲🙂。乙？谢谢。" || !reflect.DeepEqual(m.Spans(text, false), []Span{{2, 5, "question"}, {5, 7, "followup"}}) {
			t.Fatal(i, text, m)
		}
	}
	for _, raw := range []string{"<q>坏标记？", "<Q>大小写</Q>", "<q id=1>带属性</q>", "没有标记？", "<q>甲</followup>", "<q>甲<q>乙</q></q>", "<q>甲</q>乙？", "<q>甲</q"} {
		var m Markers
		text := m.Push(raw, true)
		if got := m.Spans(text, false); len(got) != 1 || got[0].Kind != "candidate" || strings.Contains(text, "<") {
			t.Error(raw, text, got)
		}
	}
	var m Markers
	if m.Push("<q>第一句。</", false) != "第一句。" {
		t.Fatal("delayed speech")
	}
	var plain Markers
	if plain.Push("1 < 2。", true) != "1 < 2。" || len(plain.Spans("1 < 2。", false)) > 0 {
		t.Fatal("changed plain text")
	}
}

func TestQuestionMarkersAmbiguousPrompt(t *testing.T) {
	for _, opening := range []bool{false, true} {
		var m Markers
		text := m.Push("<q>甲？？</q>好。<followup> 乙？\r", false) + m.Push("\n丙? </followup>", true)
		want := []Span{{0, 3, "question"}, {6, 12, "candidate"}}
		if spans := m.Spans(text, opening); text != "甲？？好。 乙？\r\n丙? " || !reflect.DeepEqual(spans, want) {
			t.Errorf("opening=%v: %q, spans=%v", opening, text, spans)
		}
	}
}
