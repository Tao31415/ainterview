package session

import (
	"strings"
	"testing"
)

func TestSessionKeepsRecentWindowAndSummarizesOlder(t *testing.T) {
	s := NewSession(2)

	s.AddMessage("user", "first")
	s.AddMessage("assistant", "second")
	ctx := s.BuildContext()
	if ctx.Summary != "" {
		t.Fatalf("expected no summary within window, got %q", ctx.Summary)
	}
	if len(ctx.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(ctx.Messages))
	}

	s.AddMessage("user", "third")
	ctx = s.BuildContext()
	if ctx.Summary == "" {
		t.Fatalf("expected summary after window overflow")
	}
	if len(ctx.Messages) != 2 {
		t.Fatalf("expected window of 2, got %d", len(ctx.Messages))
	}
	if ctx.Messages[0].Content != "second" || ctx.Messages[1].Content != "third" {
		t.Fatalf("expected recent window [second, third], got %v", ctx.Messages)
	}
	if !strings.Contains(ctx.Summary, "first") {
		t.Fatalf("expected folded first message in summary, got %q", ctx.Summary)
	}
}
