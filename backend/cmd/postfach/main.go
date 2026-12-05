package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/server"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage: postfach [command]

commands:
  serve    run the web server (default)
`

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "serve" {
		return serve(stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return 2
}

func serve(stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "postfach: config: %v\n", err)
		return 1
	}
	logger := newLogger(cfg, stdout)
	slog.SetDefault(logger)

	if err := server.New(cfg, logger).Run(); err != nil {
		logger.Error("server error", "error", err)
		return 1
	}
	return 0
}

func newLogger(cfg config.Config, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.SlogLevel()}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
