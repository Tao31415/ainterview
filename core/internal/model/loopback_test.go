//go:build baseline && loopback

package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestLoopbackDispatchScope(t *testing.T) {
	const header = "X-Baseline-Request"
	respond := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"ok"}`))
	}
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(header) != "" {
			t.Error("trace sent outside the fixture")
		}
		respond(w)
	}))
	defer outside.Close()
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/check/") {
			if r.Header.Get(header) != "" {
				t.Error("tagged a preflight")
			}
		} else if r.Header.Get(header) != "1/2/3/4/5" {
			t.Error("missing dispatch")
		}
		if strings.HasPrefix(r.URL.Path, "/redirect/") {
			http.Redirect(w, r, outside.URL, http.StatusFound)
			return
		}
		respond(w)
	}))
	defer fixture.Close()
	t.Setenv("BASELINE_PROVIDER", strings.TrimPrefix(fixture.URL, "http://"))
	calls := 0
	ctx := WithDispatch(t.Context(), func() string {
		calls++
		return "1/2/3/4/5"
	})
	for _, url := range []string{fixture.URL, outside.URL, fixture.URL + "/check/", fixture.URL + "/redirect/"} {
		request := ctx
		if strings.HasSuffix(url, "/check/") {
			request = context.WithValue(ctx, providerCheckKey{}, true)
		}
		client := NewASRClient(config.ASRConfig{BaseURL: url})
		_, err := client.Transcribe(request, []byte("sample"))
		if strings.HasSuffix(url, "/redirect/") {
			if err == nil {
				t.Error("unexpectedly followed a fixture redirect")
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Errorf("dispatched %d tagged requests, expected two", calls)
	}
}
