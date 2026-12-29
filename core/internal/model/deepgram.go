package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Tao31415/ainterview/core/internal/config"
)

const (
	deepgramDefaultBaseURL = "https://api.deepgram.com"
	deepgramDefaultModel   = "nova-3"
)

// DeepgramASR adapts Deepgram's pre-recorded listen API to the unified ASR
// interface.
type DeepgramASR struct {
	endpoint string
	apiKey   string
	client   *http.Client
}

// NewDeepgramASR creates a Deepgram speech-to-text adapter.
func NewDeepgramASR(cfg config.ASRConfig) (ASR, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = deepgramDefaultModel
	}
	endpoint, err := url.Parse(endpointURL(cfg.BaseURL, deepgramDefaultBaseURL, "/v1/listen"))
	if err != nil {
		return nil, fmt.Errorf("invalid base_url: %w", err)
	}
	query := endpoint.Query()
	query.Set("model", model)
	query.Set("smart_format", "true")
	endpoint.RawQuery = query.Encode()
	return &DeepgramASR{
		endpoint: endpoint.String(),
		apiKey:   cfg.APIKey,
		client:   &http.Client{},
	}, nil
}

type deepgramResponse struct {
	Results struct {
		Channels []struct {
			Alternatives []struct {
				Transcript *string `json:"transcript"`
			} `json:"alternatives"`
		} `json:"channels"`
	} `json:"results"`
}

// Transcribe posts a WAV utterance to Deepgram and returns the first channel's
// top transcript.
func (c *DeepgramASR) Transcribe(ctx context.Context, wav []byte) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(wav))
	if err != nil {
		return "", fmt.Errorf("deepgram: create request: %w", err)
	}
	req.Header.Set("Content-Type", "audio/wav")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Token "+c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("deepgram: request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", httpError("deepgram", resp)
	}
	var result deepgramResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("deepgram: decode response: %w", err)
	}
	if result.Results.Channels == nil {
		return "", fmt.Errorf("deepgram: missing channels")
	}
	if len(result.Results.Channels) == 0 {
		return "", nil
	}
	alternatives := result.Results.Channels[0].Alternatives
	if alternatives == nil {
		return "", fmt.Errorf("deepgram: missing alternatives")
	}
	if len(alternatives) == 0 {
		return "", nil
	}
	if alternatives[0].Transcript == nil {
		return "", fmt.Errorf("deepgram: missing transcript")
	}
	return strings.TrimSpace(*alternatives[0].Transcript), nil
}
