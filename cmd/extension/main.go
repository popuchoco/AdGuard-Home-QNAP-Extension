package main

import (
	"context"
	"flag"
	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/internal/bridge"
	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/internal/config"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	configPath := flag.String("config", "/etc/adguard-qnap-extension/config.yaml", "configuration file")
	flag.Parse()
	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	app, err := bridge.New(cfg)
	if err != nil {
		log.Fatalf("initialize bridge: %v", err)
	}
	defer app.Close()
	log.Printf("AdGuard QNAP Extension listening on %s%s", cfg.Listen, cfg.BasePath)
	server := &http.Server{Addr: cfg.Listen, Handler: app.Handler(), ReadHeaderTimeout: cfg.Timeouts.RequestHeader.Value(), IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 * 1024}
	shutdown, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()
	select {
	case err := <-serveErr:
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server: %v", err)
		}
	case <-shutdown.Done():
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("HTTP shutdown: %v", err)
		}
	}
}
