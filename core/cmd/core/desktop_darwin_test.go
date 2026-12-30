package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestDesktopRejectsOtherServices(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name  string
		serve http.HandlerFunc
	}{
		{"plain health", healthHandler},
		{"timeout", func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(tc.serve)
			defer s.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			_, err := launchDesktop(ctx, s.Listener.Addr().String(), dir, nil)
			if err == nil || !strings.Contains(err.Error(), "端口") {
				t.Fatalf("expected actionable launch failure, got %v", err)
			}
			if (tc.name == "timeout") != strings.Contains(err.Error(), "超时") {
				t.Fatalf("wrong diagnosis: %v", err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatal("occupied port should not touch storage")
			}
		})
	}
}

func TestDesktopLaunch(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	address := func() string {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	addr := address()
	assets := fstest.MapFS{
		"index.html":   {Data: []byte("home")},
		"assets/ui.js": {Data: []byte("app")},
		"other.txt":    {Data: []byte("private")},
	}
	owner, err := launchDesktop(ctx, addr, dir, assets)
	if err != nil || owner == nil {
		t.Fatalf("first launch: %v", err)
	}
	defer owner()
	base := "http://" + addr
	if string(request(t, "GET", base+"/", nil, 200)) != "home" || string(request(t, "GET", base+"/assets/ui.js", nil, 200)) != "app" {
		t.Fatal("missing assets")
	}
	request(t, "GET", base+"/other.txt", nil, 404)
	request(t, "GET", base+"/config.yaml", nil, 404)
	request(t, "GET", base+"/assets/", nil, 404)
	request(t, "GET", base+"/sessions", nil, 200)
	for _, tc := range []struct{ method, host, origin string }{
		{"GET", "unrelated.invalid", ""},
		{"PUT", addr, "https://unrelated.invalid"},
	} {
		req, err := http.NewRequestWithContext(ctx, tc.method, base+"/config", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("unexpected response %d", res.StatusCode)
		}
	}
	// Other listeners may forward the same instance header. A mismatched
	// protocol or redirect to the real server must never count as a match.
	health, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	health.Body.Close()
	instance := health.Header.Get("X-Ainterview-Instance")
	if instance == "" {
		t.Fatal("missing instance header")
	}
	for _, redirect := range []bool{false, true} {
		unrelated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if redirect {
				http.Redirect(w, r, base+"/healthz", http.StatusFound)
				return
			}
			w.Header().Set("X-Ainterview-Desktop", "0")
			w.Header().Set("X-Ainterview-Instance", instance)
			healthHandler(w, r)
		}))
		_, err := launchDesktop(ctx, unrelated.Listener.Addr().String(), dir, assets)
		unrelated.Close()
		if err == nil {
			t.Fatalf("unexpected reuse with redirect=%v", redirect)
		}
	}
	if second, err := launchDesktop(ctx, addr, dir, assets); err != nil || second != nil {
		t.Fatalf("reuse: %v", err)
	}
	if _, err := launchDesktop(ctx, addr, t.TempDir(), assets); err == nil {
		t.Fatal("reused unrelated profile")
	}
	if _, err := launchDesktop(ctx, address(), dir, assets); err == nil {
		t.Fatal("same profile opened on another port")
	}
}

func TestDesktopStartupErrorAndRetry(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configFile, []byte("llm: [invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	addr := "127.0.0.1:0"
	if _, err := launchDesktop(ctx, addr, dir, nil); err == nil || !strings.Contains(err.Error(), "config.yaml") || strings.Contains(err.Error(), "invalid") {
		t.Fatalf("missing sanitized guidance: %v", err)
	}
	if err := os.Remove(configFile); err != nil {
		t.Fatal(err)
	}
	closeCore, err := launchDesktop(ctx, addr, dir, fstest.MapFS{"index.html": {Data: []byte("ok")}})
	if err != nil {
		t.Fatal(err)
	}
	closeCore()
}

func TestDesktopBrowserFailure(t *testing.T) {
	const address = "http://127.0.0.1:8787/"
	err := openBrowser(t.Context(), address, func(context.Context, string) error { return errors.New("unavailable") })
	if err == nil || !strings.Contains(err.Error(), address) || !strings.Contains(err.Error(), "浏览器") {
		t.Fatalf("missing manual recovery: %v", err)
	}
}
