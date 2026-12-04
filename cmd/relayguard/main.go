package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"relayguard/internal/api"
	"relayguard/internal/config"
	"relayguard/internal/ledger"
	"relayguard/internal/metrics"
	"relayguard/internal/provider"
	"relayguard/internal/router"
)

func main() {
	cfgPath := flag.String("config", "config/relayguard.json", "path to config file")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}

	provs := map[string]provider.Provider{}
	for _, p := range cfg.Providers {
		key := os.Getenv(p.APIKeyEnv)
		switch p.Type {
		case "mock":
			provs[p.Name] = provider.NewMock(p.Name, time.Duration(p.BaseDelayMs)*time.Millisecond)
		case "openai":
			if key == "" {
				log.Warn("api key env var is empty", "provider", p.Name, "env", p.APIKeyEnv)
			}
			provs[p.Name] = provider.NewOpenAI(p.Name, p.BaseURL, key, p.Model)
		case "anthropic":
			if key == "" {
				log.Warn("api key env var is empty", "provider", p.Name, "env", p.APIKeyEnv)
			}
			provs[p.Name] = provider.NewAnthropic(p.Name, p.BaseURL, key, p.Model)
		}
	}

	mem := ledger.NewMemory(10000)
	store := ledger.Multi{mem}
	if cfg.LedgerPath != "" {
		f, err := os.OpenFile(cfg.LedgerPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		if err != nil {
			log.Error("ledger file", "err", err)
			os.Exit(1)
		}
		defer f.Close()
		store = append(store, ledger.NewJSONL(f))
	}

	reg := metrics.New()
	rt := router.New(cfg, provs, reg)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           api.New(cfg, rt, store, reg, provs, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Info("relayguard listening", "addr", cfg.Listen, "providers", len(provs), "routes", len(cfg.Routes))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server", "err", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	log.Info("shutdown complete")
}
