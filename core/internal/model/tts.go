package model

import (
	"context"
	"fmt"
	"io"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"

	"github.com/Tao31415/ainterview/core/internal/config"
)

// TTS synthesizes text into speech audio.
type TTS interface {
	Synthesize(ctx context.Context, text string) ([]byte, error)
}

// TTSClient is the OpenAI-compatible TTS implementation. The standard protocol
// returns a whole audio buffer per call (ADR 0015); a streaming variant is a
// later enhancement.
type TTSClient struct {
	client openai.Client
	model  openai.SpeechModel
	voice  openai.AudioSpeechNewParamsVoice
	format openai.AudioSpeechNewParamsResponseFormat
}

// NewTTSClient creates an OpenAI-compatible TTS client from configuration.
func NewTTSClient(cfg config.TTSConfig) *TTSClient {
	var opts []option.RequestOption
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	}
	model := cfg.Model
	if model == "" {
		model = "tts-1"
	}
	voice := cfg.Voice
	if voice == "" {
		voice = "alloy"
	}
	format := cfg.Format
	if format == "" {
		format = "pcm"
	}
	return &TTSClient{
		client: openai.NewClient(opts...),
		model:  openai.SpeechModel(model),
		voice:  openai.AudioSpeechNewParamsVoice(voice),
		format: openai.AudioSpeechNewParamsResponseFormat(format),
	}
}

// Synthesize calls the speech endpoint and returns the whole audio buffer.
func (c *TTSClient) Synthesize(ctx context.Context, text string) ([]byte, error) {
	params := openai.AudioSpeechNewParams{
		Input:          text,
		Model:          c.model,
		Voice:          c.voice,
		ResponseFormat: c.format,
	}
	res, err := c.client.Audio.Speech.New(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("tts synthesize: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("tts read audio: %w", err)
	}
	return data, nil
}
