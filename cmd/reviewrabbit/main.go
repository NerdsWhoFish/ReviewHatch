package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/cli"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
	"go.opentelemetry.io/otel"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == reviewtools.GoBuildCacheCommand {
		if err := reviewtools.RunGoBuildCache(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {
		logger.Warn("OpenTelemetry reported an error")
	}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := cli.New(serveWith(logger), agentCommands(), reviewerCommand(), queueCommand())
	app.Version = appVersion()
	if err := app.Run(ctx, os.Args); err != nil {
		logger.Error("ReviewRabbit could not run", "error", err.Error())
		os.Exit(1)
	}
}
