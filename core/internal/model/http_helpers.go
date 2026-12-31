package model

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

const maxHTTPErrorBody = 1 << 20

// endpointURL joins a configured base URL with an API path. A base URL may be
// given with or without the trailing /v1 segment.
func endpointURL(baseURL, defaultBaseURL, path string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	if strings.HasSuffix(base, "/v1") && strings.HasPrefix(path, "/v1/") {
		return base + strings.TrimPrefix(path, "/v1")
	}
	return base + path
}

type providerHTTPError struct {
	status int
	error
}

func httpError(provider string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPErrorBody))
	detail := strings.TrimSpace(string(body))
	if detail == "" {
		return &providerHTTPError{resp.StatusCode, fmt.Errorf("%s: http status %d", provider, resp.StatusCode)}
	}
	return &providerHTTPError{resp.StatusCode, fmt.Errorf("%s: http status %d: %s", provider, resp.StatusCode, detail)}
}

// ErrExpectedPCM indicates missing, malformed or unsupported speech audio.
var ErrExpectedPCM = errors.New("expected PCM audio")

// Raw PCM may be served as generic binary data. Never feed a declared
// container, compressed stream or error page to the S16LE playback path.
func validateAudioResponse(resp *http.Response) error {
	header := resp.Header.Get("Content-Type")
	if header == "" {
		return nil
	}
	contentType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return ErrExpectedPCM
	}
	switch contentType {
	case "audio/pcm", "audio/x-pcm", "audio/raw", "audio/x-raw", "application/pcm", "application/octet-stream", "binary/octet-stream":
		return nil
	default:
		return ErrExpectedPCM
	}
}

// HTTP chunks need not end at a sample boundary. Keep a dangling low
// byte for the next read so the resampler only receives complete S16LE
// samples. A final partial sample or an empty response is not playable.
func streamPCMResponse(resp *http.Response, onChunk func([]byte) error) error {
	if err := validateAudioResponse(resp); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	pending := 0
	emitted := false
	for {
		n, err := resp.Body.Read(buf[pending:])
		n += pending
		whole := n - n%2
		if whole > 0 {
			if err := onChunk(append([]byte(nil), buf[:whole]...)); err != nil {
				return err
			}
			emitted = true
		}
		pending = n - whole
		if pending != 0 {
			buf[0] = buf[whole]
		}
		if err == io.EOF {
			if !emitted || pending != 0 {
				return ErrExpectedPCM
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read speech audio: %w", err)
		}
	}
}
