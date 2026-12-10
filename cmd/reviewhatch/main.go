package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/NerdsWhoFish/ReviewHatch/internal/cli"
	"go.opentelemetry.io/otel"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {
		logger.Warn("OpenTelemetry reported an error")
	}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := cli.New(serveWith(logger), agentCommands())
	app.Version = appVersion()
	if err := app.Run(ctx, os.Args); err != nil {
		logger.Error("ReviewHatch could not run", "error", err.Error())
		os.Exit(1)
	}
}
