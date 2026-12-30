//go:build !desktop

package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func main() {
	addr := envOr("CORE_ADDR", "127.0.0.1:8787")
	configPath := envOr("CORE_CONFIG", "config.yaml")
	dataDir := envOr("CORE_DATA_DIR", "data")

	cfg, err := config.Load(configPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Print("core: could not load config, using defaults")
		}
		cfg = config.Default()
	}
	handler, closeStore, err := openCore(cfg, configPath, dataDir)
	if err != nil {
		log.Fatal(err)
	}
	defer closeStore()

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("core listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("core server error: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("core shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("core shutdown error: %v", err)
	}
}
