// Command server runs the mock US address HTTP service.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"mockaddress/internal/api"
	"mockaddress/internal/store"
	"mockaddress/internal/vinstore"
	"mockaddress/internal/zipstore"
)

func main() {
	dbPath := flag.String("db", envOr("DB_PATH", "data/mockaddress.sqlite"), "path to mockaddress.sqlite")
	vinDBPath := flag.String("vin-db", envOr("VIN_DB_PATH", "data/mockvin.sqlite"), "optional path to mockvin.sqlite (empty disables)")
	zipDBPath := flag.String("zip-db", envOr("ZIP_DB_PATH", "data/mockzip.sqlite"), "optional path to mockzip.sqlite (empty disables)")
	addr := flag.String("addr", envOr("LISTEN_ADDR", ":8080"), "listen address")
	cacheMB := flag.Int("cache-mb", envInt("CACHE_MB", 32), "SQLite page cache size in MB")
	vinCacheMB := flag.Int("vin-cache-mb", envInt("VIN_CACHE_MB", 8), "VIN SQLite page cache size in MB")
	zipCacheMB := flag.Int("zip-cache-mb", envInt("ZIP_CACHE_MB", 4), "ZIP SQLite page cache size in MB")
	ratePerMin := flag.Float64("rate", envFloat("RATE_LIMIT_PER_MIN", 600), "per-IP requests per minute for /api/* (0 disables)")
	burst := flag.Int("burst", envInt("RATE_LIMIT_BURST", 120), "per-IP burst size")
	trustProxy := flag.Bool("trust-proxy", envBool("TRUST_PROXY", false), "read client IP from X-Real-IP / X-Forwarded-For")
	flag.Parse()

	logger := newLogger(envOr("LOG_LEVEL", "info"))
	slog.SetDefault(logger)

	st, err := store.Open(*dbPath, *cacheMB)
	if err != nil {
		logger.Error("failed to open database", "path", *dbPath, "err", err)
		os.Exit(1)
	}
	defer st.Close()

	var vst *vinstore.Store
	if *vinDBPath != "" {
		if _, statErr := os.Stat(*vinDBPath); statErr == nil {
			vst, err = vinstore.Open(*vinDBPath, *vinCacheMB)
			if err != nil {
				logger.Error("failed to open vin database", "path", *vinDBPath, "err", err)
				os.Exit(1)
			}
			defer vst.Close()
		} else {
			logger.Warn("vin database not found; VIN generator disabled (validation still active)", "path", *vinDBPath)
		}
	}

	var zst *zipstore.Store
	if *zipDBPath != "" {
		if _, statErr := os.Stat(*zipDBPath); statErr == nil {
			zst, err = zipstore.Open(*zipDBPath, *zipCacheMB)
			if err != nil {
				logger.Error("failed to open zip database", "path", *zipDBPath, "err", err)
				os.Exit(1)
			}
			defer zst.Close()
		} else {
			logger.Warn("zip database not found; ZIP/area code lookup disabled", "path", *zipDBPath)
		}
	}

	handler := api.New(st, api.Config{
		RatePerMin: *ratePerMin,
		Burst:      *burst,
		TrustProxy: *trustProxy,
		Logger:     logger,
		VINStore:   vst,
		ZipStore:   zst,
	})
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logArgs := []any{
			"addr", *addr, "db", *dbPath,
			"db_version", st.Version(), "addresses", st.TotalAddresses(),
		}
		if vst != nil {
			logArgs = append(logArgs, "vin_db", *vinDBPath,
				"vin_db_version", vst.Version(), "vin_templates", vst.TotalTemplates())
		}
		if zst != nil {
			logArgs = append(logArgs, "zip_db", *zipDBPath,
				"zip_db_version", zst.Version(), "zip_meta", zst.ZipCount(), "area_codes", zst.AreaCodeCount())
		}
		logger.Info("listening", logArgs...)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	select {
	case sig := <-stop:
		logger.Info("shutting down", "signal", sig.String())
	case err := <-errCh:
		logger.Error("server error", "err", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", "err", err)
	}
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lv}))
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}
