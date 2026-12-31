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

// StreamingTTS is implemented by TTS providers that can emit audio chunks as
// the response body is read.
type StreamingTTS interface {
	StreamSynthesize(ctx context.Context, text string, onChunk func([]byte) error) error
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
	var data []byte
	if err := c.StreamSynthesize(ctx, text, func(chunk []byte) error {
		data = append(data, chunk...)
		return nil
	}); err != nil {
		return nil, err
	}
	return data, nil
}

// StreamSynthesize calls the speech endpoint and forwards audio chunks as the
// HTTP response body is read, enabling low-latency downstream encoding.
func (c *TTSClient) StreamSynthesize(ctx context.Context, text string, onChunk func([]byte) error) error {
	params := openai.AudioSpeechNewParams{
		Input:          text,
		Model:          c.model,
		Voice:          c.voice,
		ResponseFormat: c.format,
	}
	res, err := c.client.Audio.Speech.New(ctx, params, checkOptions(ctx)...)
	if err != nil {
		return fmt.Errorf("tts synthesize: %w", err)
	}
	defer res.Body.Close()
	if err := validateAudioResponse(res); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			if err := onChunk(chunk); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("tts read audio: %w", readErr)
		}
	}
}
