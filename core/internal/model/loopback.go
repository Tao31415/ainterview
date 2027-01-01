//go:build baseline && loopback

package model

import (
	"context"
	"net/http"
	"os"

	"github.com/openai/openai-go/option"
)

type dispatchKey struct{}

// WithDispatch identifies each individual HTTP attempt in the synthetic lab.
// Only the fixture's exact loopback destination may receive the opaque tag.
func WithDispatch(ctx context.Context, tag func() string) context.Context {
	return context.WithValue(ctx, dispatchKey{}, tag)
}

func loopbackOptions(ctx context.Context) []option.RequestOption {
	tag, ok := ctx.Value(dispatchKey{}).(func() string)
	if !ok {
		return nil
	}
	// Redirects are followed inside Client.Do, below the middleware. A
	// redirected request must neither inherit this header nor escape the lab.
	return []option.RequestOption{
		option.WithHTTPClient(&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}),
		option.WithMiddleware(func(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			if r.URL.Scheme == "http" && r.URL.Hostname() == "127.0.0.1" && r.URL.Host == os.Getenv("BASELINE_PROVIDER") {
				r.Header.Set("X-Baseline-Request", tag())
			}
			return next(r)
		}),
	}
}
