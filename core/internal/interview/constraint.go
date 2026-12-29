package interview

import (
	"fmt"
	"strings"
)

// RubricDimension is a scoring dimension with a weight and criteria.
type RubricDimension struct {
	Name     string  `yaml:"name" json:"name"`
	Weight   float64 `yaml:"weight" json:"weight"`
	Criteria string  `yaml:"criteria" json:"criteria"`
}

// Constraint is the interview constraint: a persona prompt plus the structured
// rubric and question bank that constrain the assistant to interview behavior
// (ADR 0005, ADR 0013).
type Constraint struct {
	Persona      string            `yaml:"persona" json:"persona"`
	Rubric       []RubricDimension `yaml:"rubric" json:"rubric"`
	QuestionBank []string          `yaml:"question_bank" json:"question_bank"`
}

// SystemPrompt builds the system prompt that constrains the LLM to interview
// behavior, weaving in the persona, rubric, and question bank.
func (c Constraint) SystemPrompt() string { return c.PlainPrompt() + MarkerInstruction }

// PlainPrompt preserves configurations that predate the marker instruction.
func (c Constraint) PlainPrompt() string {
	var b strings.Builder
	if c.Persona != "" {
		b.WriteString(c.Persona)
		b.WriteString("\n\n")
	}
	b.WriteString("You are conducting a structured interview. Stay in the interviewer persona, ask probing follow-up questions, and evaluate the candidate against the rubric below.\n")

	if len(c.Rubric) > 0 {
		b.WriteString("\n## Scoring rubric\n")
		for _, d := range c.Rubric {
			b.WriteString(fmt.Sprintf("- %s (weight %.2f): %s\n", d.Name, d.Weight, d.Criteria))
		}
	}

	if len(c.QuestionBank) > 0 {
		b.WriteString("\n## Question bank\n")
		b.WriteString("Use these as a guide for the interview; you may adapt follow-ups:\n")
		for _, q := range c.QuestionBank {
			b.WriteString("- " + q + "\n")
		}
	}
	return b.String()
}
