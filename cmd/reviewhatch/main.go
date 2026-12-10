package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/NerdsWhoFish/ReviewHatch/internal/server"
	"github.com/NerdsWhoFish/ReviewHatch/internal/telemetry"
	"github.com/NerdsWhoFish/ReviewHatch/web"
	"go.opentelemetry.io/otel"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {
		logger.Warn("OpenTelemetry reported an error")
	}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, logger); err != nil {
		logger.Error("ReviewHatch could not run", "error", err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	listener, err := server.Listen(os.Getenv("REVIEWHATCH_PORT"))
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()

	diagnostics, err := telemetry.New(ctx, logger, os.Getenv("REVIEWHATCH_OTLP_ENDPOINT"))
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := diagnostics.Shutdown(shutdownCtx); err != nil {
			logger.Warn("OpenTelemetry shutdown could not flush all signals")
		}
	}()
	logger.Info("ReviewHatch is listening", "url", "http://"+listener.Addr().String())
	return server.Serve(ctx, listener, diagnostics.Handler(server.Handler(web.Assets())))
}
