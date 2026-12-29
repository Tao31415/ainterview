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

var errExpectedPCM = errors.New("expected PCM audio")

// Raw PCM may be served as generic binary data. Never feed a declared
// container, compressed stream or error page to the S16LE playback path.
func validateAudioResponse(resp *http.Response) error {
	header := resp.Header.Get("Content-Type")
	if header == "" {
		return nil
	}
	contentType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return errExpectedPCM
	}
	switch contentType {
	case "audio/pcm", "audio/x-pcm", "audio/raw", "audio/x-raw", "application/pcm", "application/octet-stream", "binary/octet-stream":
		return nil
	default:
		return errExpectedPCM
	}
}
