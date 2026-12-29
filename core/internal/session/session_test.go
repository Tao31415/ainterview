package session

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func checkedPrompt(t *testing.T, c Context, base string) (string, []Message) {
	t.Helper()
	system, messages, err := c.Prompt(base)
	if err != nil {
		t.Fatal(err)
	}
	summary, ok := strings.CutPrefix(system, base)
	if !ok || !utf8.ValidString(system) || utf8.RuneCountInString(summary) > 2048 {
		t.Fatal("changed base prompt, invalid UTF-8, or oversized summary")
	}
	total := utf8.RuneCountInString(system)
	for _, m := range messages {
		if !utf8.ValidString(m.Content) {
			t.Fatal("invalid UTF-8 in recent text")
		}
		total += utf8.RuneCountInString(m.Content)
	}
	if total > 8192 {
		t.Fatalf("model input is %d runes", total)
	}
	return summary, messages
}

func TestSessionKeepsRecentWindowAndSummarizesOlder(t *testing.T) {
	s := NewSession(2)
	s.AddMessage("user", "first")
	s.AddMessage("assistant", "second")
	early := s.BuildContext()
	s.AddMessage("user", "third")
	summary, messages := checkedPrompt(t, early, "base")
	if summary != "" || !slices.Equal(messages, []Message{{"user", "first"}, {"assistant", "second"}}) {
		t.Fatal("in-flight request changed or anchor was duplicated")
	}
	summary, messages = checkedPrompt(t, s.BuildContext(), "base")
	if !strings.Contains(summary, "Earlier key points:") || !strings.Contains(summary, "user: first") ||
		!slices.Equal(messages, []Message{{"assistant", "second"}, {"user", "third"}}) {
		t.Fatal("incorrect window after eviction")
	}
}

func TestContextFirstNonblankUserAndReset(t *testing.T) {
	s := NewSession(0)
	s.AddMessage("assistant", "首题")
	s.AddMessage("user", "  \t")
	s.AddMessage("user", "必须使用甲区。")
	for range 18 {
		s.AddMessage("user", "补充发言")
	}
	summary, messages := checkedPrompt(t, s.BuildContext(), "base")
	if summary != "" || len(messages) != 21 {
		t.Fatal("a short history should not be limited to ten messages")
	}
	for i := range 60 {
		s.AddMessage("assistant", fmt.Sprintf("问题%02d ", i)+strings.Repeat("〇", 506))
		s.AddMessage("user", fmt.Sprintf("回答%02d ", i)+strings.Repeat("🐋", 506))
	}
	frozen := s.BuildContext()
	s.Reset()
	s.AddMessage("user", "下一场")
	summary, messages = checkedPrompt(t, s.BuildContext(), "")
	if summary != "" || !slices.Equal(messages, []Message{{"user", "下一场"}}) {
		t.Fatal("reset leaked history")
	}
	summary, messages = checkedPrompt(t, frozen, "提示")
	if strings.Count(summary, "必须使用甲区。") != 1 || strings.Contains(summary, "首题") || !strings.Contains(summary, "assistant: 问题") || !strings.Contains(summary, "user: 回答") || strings.Contains(summary, "回答00") {
		t.Fatal("wrong anchor or ordinary excerpts")
	}
	if len(messages) != 15 || !strings.HasPrefix(messages[0].Content, "回答52 ") || !strings.HasPrefix(messages[14].Content, "回答59 ") {
		t.Fatal("did not retain most recent complete messages")
	}
	a, b := strings.Index(summary, "assistant: 问题51 "), strings.Index(summary, "user: 回答51 ")
	if a < 0 || b < a || !strings.Contains(summary, "assistant: 问题52 ") || strings.Contains(summary, "回答52 ") {
		t.Fatal("summary is not chronological and disjoint from the recent window")
	}
	for _, line := range strings.Split(summary, "\n") {
		if strings.Contains(line, "〇") || strings.Contains(line, "🐋") {
			_, excerpt, _ := strings.Cut(line, ": ")
			if utf8.RuneCountInString(excerpt) != 120 || !strings.HasSuffix(excerpt, "…") {
				t.Fatal("bad excerpt size")
			}
		}
	}
}

func TestContextAnchorSelection(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{"简短。必须离线。", []string{"简短。必须离线。"}},
		{"项目甲。" + strings.Repeat("背景。", 700) + "只能离线。中间细节。不得跨区！", []string{"项目甲。", "只能离线。", "不得跨区！"}},
		{"首句" + strings.Repeat("长", 5000) + "必须使用冷备节点甲", []string{"首句", "必须使用冷备节点甲"}},
		{"禁止共享。首个案例" + strings.Repeat("背景。", 600) + "只能本机。", []string{"禁止共享。首个案例", "只能本机。"}},
		{strings.Repeat("🙂", 3000), []string{strings.Repeat("🙂", 1023) + "…"}},
		{strings.Repeat("示例。", 400) + "The service must work offline.", []string{"must work offline."}},
	} {
		got := firstAnchor(tc.input)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > 1024 {
			t.Fatal("invalid anchor")
		}
		for _, want := range tc.want {
			if strings.Count(got, want) != 1 {
				t.Errorf("missed or repeated a %d-rune constraint", utf8.RuneCountInString(want))
			}
		}
	}
}

func TestContextPriorityAndExactBudget(t *testing.T) {
	s := NewSession(0)
	s.AddMessage("user", "甲")
	s.AddMessage("assistant", strings.Repeat("旧", 8100))
	s.AddMessage("user", "最近一条")
	s.AddMessage("user", "🙂字新")
	c := s.BuildContext()
	exact := strings.Repeat("角", 8192-8108)
	if a, m := checkedPrompt(t, c, exact); a != "" || len(m) != 4 {
		t.Fatal("exact fit needlessly evicted a message")
	}
	// Preserve both recent user messages even when there is only room for
	// the anchor, not a single ordinary summary line.
	anchor := header + "\nuser: 甲"
	base := strings.Repeat("题", 8192-utf8.RuneCountInString(anchor)-7)
	if a, m := checkedPrompt(t, c, base); a != anchor || len(m) != 2 || m[0].Content != "最近一条" {
		t.Fatal("ordinary summary displaced a complete recent turn")
	}
	if a, m := checkedPrompt(t, c, base+"甲乙丙丁戊"); a != anchor || !slices.Equal(m, []Message{{"user", "🙂…"}}) {
		t.Fatal("did not reserve the anchor and clip latest as last resort")
	}
	for _, prompt := range []string{base + "甲乙丙丁戊己", strings.Repeat("角", 8193)} {
		if sys, msgs, err := c.Prompt(prompt); !errors.Is(err, ErrBudget) || sys != "" || len(msgs) != 0 {
			t.Fatal("expected explicit failure instead of a partial request")
		}
	}
}

func TestContextReplayAndBoundedProjection(t *testing.T) {
	s := NewSession(0)
	var replay []Message
	for i := range 800 {
		m := Message{[]string{"user", "assistant"}[i%2], fmt.Sprintf("%03d ", i) + strings.Repeat("日🍎", 1+(i*79)%720)}
		replay = append(replay, m)
		s.AddMessage(m.Role, m.Content)
		if s.size > 8192 || s.olderSize > 1024 {
			t.Fatal("session accumulated unbounded history")
		}
		if i%41 == 0 {
			restored := NewSession(0)
			for _, old := range replay {
				restored.AddMessage(old.Role, old.Content)
			}
			sys := strings.Repeat("甲", i)
			a, x := checkedPrompt(t, s.BuildContext(), sys)
			b, y := checkedPrompt(t, restored.BuildContext(), sys)
			if a != b || !slices.Equal(x, y) {
				t.Fatalf("replay diverged at %d", i)
			}
		}
	}
}

func FuzzContextRuneBudget(f *testing.F) {
	f.Add("首轮只允许本机", "长句🍉", uint16(53))
	f.Add("必须离线", "三", uint16(8192))
	f.Add(strings.Repeat("首句。必须在本地。", 150), "次轮", uint16(647))
	f.Add(strings.Repeat("没有标点", 500)+"只能本地运行", strings.Repeat("🙂", 8200), uint16(64))
	f.Fuzz(func(t *testing.T, first, latest string, pad uint16) {
		if !utf8.ValidString(first) || !utf8.ValidString(latest) || len(first)+len(latest) > 64000 {
			t.Skip()
		}
		s := NewSession(0)
		s.AddMessage("user", first)
		s.AddMessage("assistant", strings.Repeat("旧", 5000))
		s.AddMessage("user", latest)
		c := s.BuildContext()
		base := strings.Repeat("题", int(pad)%8194)
		if _, _, err := c.Prompt(base); err == nil {
			checkedPrompt(t, c, base)
		} else if !errors.Is(err, ErrBudget) {
			t.Fatal(err)
		}
	})
}
