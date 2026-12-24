package model

import (
	"fmt"
	"io"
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

func httpError(provider string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPErrorBody))
	detail := strings.TrimSpace(string(body))
	if detail == "" {
		return fmt.Errorf("%s: http status %d", provider, resp.StatusCode)
	}
	return fmt.Errorf("%s: http status %d: %s", provider, resp.StatusCode, detail)
}
