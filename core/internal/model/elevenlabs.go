package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Tao31415/ainterview/core/internal/config"
)

const (
	elevenLabsDefaultBaseURL = "https://api.elevenlabs.io"
	elevenLabsDefaultModel   = "eleven_multilingual_v2"
)

var elevenLabsPCMFormats = map[int]bool{
	16000: true,
	22050: true,
	24000: true,
	44100: true,
	48000: true,
}

// ElevenLabsTTS adapts ElevenLabs' text-to-speech API to the unified TTS
// interface. It requests raw 16-bit PCM at the configured sample rate.
type ElevenLabsTTS struct {
	endpoint string
	apiKey   string
	model    string
	client   *http.Client
}

// NewElevenLabsTTS creates an ElevenLabs text-to-speech adapter.
func NewElevenLabsTTS(cfg config.TTSConfig) (TTS, error) {
	voice := strings.TrimSpace(cfg.Voice)
	if voice == "" {
		return nil, fmt.Errorf("voice id is required")
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = elevenLabsDefaultModel
	}
	if cfg.Format != "" && cfg.Format != "pcm" {
		return nil, fmt.Errorf("format %q is unsupported (pcm required)", cfg.Format)
	}
	rate := cfg.SampleRate
	if rate <= 0 {
		rate = 24000
	}
	if !elevenLabsPCMFormats[rate] {
		return nil, fmt.Errorf("sample_rate %d is unsupported (supported: 16000, 22050, 24000, 44100, 48000)", rate)
	}
	endpoint, err := url.Parse(endpointURL(cfg.BaseURL, elevenLabsDefaultBaseURL, "/v1/text-to-speech/"+url.PathEscape(voice)))
	if err != nil {
		return nil, fmt.Errorf("invalid base_url: %w", err)
	}
	query := endpoint.Query()
	query.Set("output_format", "pcm_"+strconv.Itoa(rate))
	endpoint.RawQuery = query.Encode()
	return &ElevenLabsTTS{
		endpoint: endpoint.String(),
		apiKey:   cfg.APIKey,
		model:    model,
		client:   &http.Client{},
	}, nil
}

// Synthesize returns the full PCM response body.
func (c *ElevenLabsTTS) Synthesize(ctx context.Context, text string) ([]byte, error) {
	var data []byte
	if err := c.StreamSynthesize(ctx, text, func(chunk []byte) error {
		data = append(data, chunk...)
		return nil
	}); err != nil {
		return nil, err
	}
	return data, nil
}

// StreamSynthesize requests raw PCM and forwards response chunks as they
// arrive.
func (c *ElevenLabsTTS) StreamSynthesize(ctx context.Context, text string, onChunk func([]byte) error) error {
	payload, err := json.Marshal(struct {
		Text    string `json:"text"`
		ModelID string `json:"model_id"`
	}{Text: text, ModelID: c.model})
	if err != nil {
		return fmt.Errorf("elevenlabs: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("elevenlabs: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/pcm")
	if c.apiKey != "" {
		req.Header.Set("xi-api-key", c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("elevenlabs: request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpError("elevenlabs", resp)
	}
	if err := validateAudioResponse(resp); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	for {
		n, readErr := resp.Body.Read(buf)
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
			return fmt.Errorf("elevenlabs: read audio: %w", readErr)
		}
	}
}
