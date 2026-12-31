package model

import (
	"context"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"

	"github.com/Tao31415/ainterview/core/internal/config"
)

// Message is a single turn in the conversation sent to the LLM.
type Message struct {
	Role    string // "user" or "assistant"
	Content string
}

// LLM is the interface the transport layer depends on, so a fake can stand in
// for a real provider in tests.
type LLM interface {
	// StreamChat sends a conversation with a system prompt and a message
	// history, invoking onDelta for each streamed text fragment.
	StreamChat(ctx context.Context, system string, messages []Message, onDelta func(string) error) error
}

// LLMClient is the OpenAI-compatible LLM implementation backed by openai-go.
type LLMClient struct {
	client openai.Client
	model  string
}

// NewLLMClient creates an OpenAI-compatible LLM client from configuration.
func NewLLMClient(cfg config.LLMConfig) *LLMClient {
	var opts []option.RequestOption
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	}
	return &LLMClient{
		client: openai.NewClient(opts...),
		model:  cfg.Model,
	}
}

// StreamChat implements LLM using streaming chat completions.
func (c *LLMClient) StreamChat(ctx context.Context, system string, messages []Message, onDelta func(string) error) error {
	params := openai.ChatCompletionNewParams{
		Model:    c.model,
		Messages: []openai.ChatCompletionMessageParamUnion{openai.SystemMessage(system)},
	}
	for _, m := range messages {
		switch m.Role {
		case "assistant":
			params.Messages = append(params.Messages, openai.AssistantMessage(m.Content))
		default:
			params.Messages = append(params.Messages, openai.UserMessage(m.Content))
		}
	}
	var opts []option.RequestOption
	if ctx.Value(chatCheckKey{}) == true {
		opts = append(opts, option.WithMaxRetries(0))
	}
	stream := c.client.Chat.Completions.NewStreaming(ctx, params, opts...)
	defer stream.Close()

	for stream.Next() {
		chunk := stream.Current()
		for _, choice := range chunk.Choices {
			if delta := choice.Delta.Content; delta != "" {
				if err := onDelta(delta); err != nil {
					return err
				}
			}
		}
	}
	return stream.Err()
}
