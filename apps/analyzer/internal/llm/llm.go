// Package llm is the analyzer's only door to a language model. The pipeline sees the Model interface; Bedrock is the
// one implementation (bedrock.go), and the tests use a fake, so nothing but the replay with -method model calls AWS.
package llm

import "context"

// Usage is what one call cost, in tokens.
type Usage struct {
	InputTokens  int `json:"input"`
	OutputTokens int `json:"output"`
}

// Add sums two usages.
func (u Usage) Add(o Usage) Usage {
	return Usage{InputTokens: u.InputTokens + o.InputTokens, OutputTokens: u.OutputTokens + o.OutputTokens}
}

// Model answers one prompt with text.
type Model interface {
	Ask(ctx context.Context, system, prompt string) (string, Usage, error)
}
