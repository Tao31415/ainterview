package interview

import (
	"strings"
	"testing"
)

func TestConstraintSystemPrompt(t *testing.T) {
	c := Constraint{
		Persona: "You are a rigorous technical interviewer.",
		Rubric: []RubricDimension{
			{Name: "depth", Weight: 0.6, Criteria: "demonstrates deep understanding"},
			{Name: "clarity", Weight: 0.4, Criteria: "communicates clearly"},
		},
		QuestionBank: []string{"Explain your hardest project.", "How do you debug?"},
	}

	prompt := c.SystemPrompt()
	for _, want := range []string{
		"rigorous technical interviewer",
		"structured interview",
		"Scoring rubric",
		"depth",
		"clarity",
		"Question bank",
		"Explain your hardest project.",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("expected prompt to contain %q, got:\n%s", want, prompt)
		}
	}
}

func TestConstraintSystemPromptMinimal(t *testing.T) {
	prompt := Constraint{}.SystemPrompt()
	if !strings.Contains(prompt, "structured interview") {
		t.Fatalf("expected base prompt, got:\n%s", prompt)
	}
}
