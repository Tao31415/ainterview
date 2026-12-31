package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"

	"github.com/Tao31415/ainterview/core/internal/config"
)

// ASR converts speech audio to text. The audio passed to Transcribe must be a
// WAV container (ASR endpoints do not accept bare PCM); the pipeline wraps
// uplink PCM before calling it.
type ASR interface {
	Transcribe(ctx context.Context, wav []byte) (string, error)
}

// ASRClient is the OpenAI-compatible ASR implementation.
type ASRClient struct {
	client openai.Client
	model  string
}

// NewASRClient creates an OpenAI-compatible ASR client from configuration.
func NewASRClient(cfg config.ASRConfig) *ASRClient {
	var opts []option.RequestOption
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	}
	model := cfg.Model
	if model == "" {
		model = "whisper-1"
	}
	return &ASRClient{
		client: openai.NewClient(opts...),
		model:  model,
	}
}

// Transcribe uploads a WAV audio buffer and returns the transcript text.
func (c *ASRClient) Transcribe(ctx context.Context, wav []byte) (string, error) {
	params := openai.AudioTranscriptionNewParams{
		File:  bytes.NewReader(wav),
		Model: openai.AudioModel(c.model),
	}
	tr, err := c.client.Audio.Transcriptions.New(ctx, params, checkOptions(ctx)...)
	if err != nil {
		return "", fmt.Errorf("asr transcribe: %w", err)
	}
	// The SDK may coerce a numeric field to a string. Only an actual
	// JSON string, including the empty string for silence, is a transcript.
	var text *string
	if tr == nil || json.Unmarshal([]byte(tr.JSON.Text.Raw()), &text) != nil || text == nil {
		return "", fmt.Errorf("asr: missing or invalid transcription text")
	}
	return *text, nil
}
