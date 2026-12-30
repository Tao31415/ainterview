package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/google/uuid"
)

// Increment when the packaged UI and Core can no longer be reused together.
const desktopProtocol = "1"

// A nil closer means another instance owns the server. Claim the listener
// before touching SQLite, including practice imports and recovery of sessions.
func launchDesktop(ctx context.Context, addr, dir string, assets fs.FS) (func(), error) {
	listener, err := net.Listen("tcp4", addr)
	lockPath := filepath.Join(dir, "instance.lock")
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil, checkDesktop(ctx, addr, lockPath)
	}
	if err != nil {
		return nil, fmt.Errorf("无法监听本机端口 %s。请检查网络设置后重新打开应用。", addr)
	}
	owned := false
	defer func() {
		if !owned {
			listener.Close()
		}
	}()
	storageError := errors.New("无法打开本机资料。请检查应用数据目录的读写权限、磁盘空间和配置文件后重新打开应用。")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, storageError
	}
	// A second port must not allow two processes to write the same profile.
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, storageError
	}
	defer func() {
		if !owned {
			lock.Close()
		}
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.New("本机资料正在使用。请先退出其他端口上的 AI 面试机，再重新打开应用。")
	}
	instance := uuid.NewString()
	if err := lock.Truncate(0); err != nil {
		return nil, storageError
	}
	if _, err := lock.WriteString(instance); err != nil {
		return nil, storageError
	}
	configPath := filepath.Join(dir, "config.yaml")
	cfg, err := config.Load(configPath)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Default()
	} else if err != nil {
		return nil, errors.New("无法读取 config.yaml。请检查应用数据目录中的配置格式和权限，修复后重新打开应用。")
	}
	api, closeStore, err := openCore(cfg, configPath, dir)
	if err != nil {
		return nil, storageError
	}
	if err := ctx.Err(); err != nil {
		closeStore()
		return nil, err
	}
	addr = listener.Addr().String()
	srv := &http.Server{
		Handler:           desktopRoutes(addr, instance, api, assets),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Print("desktop: HTTP listener stopped")
		}
	}()
	owned = true
	stop := func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if srv.Shutdown(shutdown) != nil {
			srv.Close()
		}
		closeStore()
		lock.Close()
	}
	// Only advertise a URL once the actual HTTP stack accepts requests.
	if err := checkDesktop(ctx, addr, lockPath); err != nil {
		stop()
		return nil, err
	}
	return stop, nil
}

func desktopRoutes(addr, instance string, api http.Handler, assets fs.FS) http.Handler {
	mux := http.NewServeMux()
	files := http.FileServerFS(assets)
	mux.Handle("GET /{$}", files)
	mux.Handle("GET /wave.svg", files)
	mux.Handle("GET /assets/{name}", files)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Ainterview-Desktop", desktopProtocol)
		w.Header().Set("X-Ainterview-Instance", instance)
		healthHandler(w, r)
	})
	mux.Handle("/", api)
	handler := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr {
			http.Error(w, "unexpected host", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

// A concurrent launch may reach the listener before SQLite is ready. Let
// that single request wait for startup. Never follow redirects or use a proxy.
func checkDesktop(ctx context.Context, addr, lockPath string) error {
	conflict := fmt.Errorf("端口 %s 已被其他程序或不兼容的 Core 占用。请先退出占用该端口的程序，再重新打开 AI 面试机。", addr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return conflict
	}
	transport := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 4096}
	res, err := transport.RoundTrip(req)
	if err == nil {
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 3))
		if err == nil && res.StatusCode == http.StatusOK && string(body) == "ok" && res.Header.Get("X-Ainterview-Desktop") == desktopProtocol {
			id, err := os.ReadFile(lockPath)
			if err == nil && len(id) == 36 && string(id) == res.Header.Get("X-Ainterview-Instance") {
				return nil
			}
		}
	}
	if ctx.Err() != nil {
		return desktopTimeout(addr)
	}
	return conflict
}

func desktopTimeout(addr string) error {
	return fmt.Errorf("等待本机端口 %s 的 Core 启动超时。请检查磁盘空间及端口占用，稍后重新打开应用。", addr)
}

func openBrowser(ctx context.Context, address string, open func(context.Context, string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if open(ctx, address) != nil {
		return fmt.Errorf("无法打开浏览器。请在浏览器中访问 %s 或设置默认浏览器后再从菜单栏打开练习。", address)
	}
	return nil
}
