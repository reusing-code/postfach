package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/db"
	"github.com/reusing-code/postfach/backend/internal/importer"
	"github.com/reusing-code/postfach/backend/internal/server"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage: postfach [command]

commands:
  serve        run the web server (default)
  import-eml   import a directory of .eml files:
               postfach import-eml --user <email> --account-label <label> <dir>
`

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "serve" {
		return serve(stdout, stderr)
	}
	if args[0] == "import-eml" {
		return importEML(args[1:], stdout, stderr)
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

	sqlDB, err := openDB(cfg)
	if err != nil {
		logger.Error("opening database", "error", err)
		return 1
	}
	// Run returns only after the background work stopped, so the close
	// always runs after the last write.
	defer func() {
		if err := sqlDB.Close(); err != nil {
			logger.Error("closing database", "error", err)
		}
	}()

	if err := server.New(cfg, logger, sqlDB).Run(); err != nil {
		logger.Error("server error", "error", err)
		return 1
	}
	return 0
}

func openDB(cfg config.Config) (*sql.DB, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data dir: %w", err)
	}
	return db.Open(context.Background(), filepath.Join(cfg.DataDir, "postfach.db"))
}

// importEML runs the importer; it may run next to the server (same DATA_DIR
// and config). Exit codes: 2 usage, 1 the import could not start, else 0.
func importEML(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import-eml", flag.ContinueOnError)
	fs.SetOutput(stderr)
	user := fs.String("user", "", "email of the Postfach user that owns the import")
	label := fs.String("account-label", "", "name of the import account (reused by later runs)")
	fs.Usage = func() { fmt.Fprint(stderr, usage) }

	// Flags may come before or after the directory.
	var dirs []string
	for {
		if err := fs.Parse(args); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		dirs = append(dirs, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if *user == "" || *label == "" || len(dirs) != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "postfach: config: %v\n", err)
		return 1
	}
	sqlDB, err := openDB(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "postfach: opening database: %v\n", err)
		return 1
	}
	defer sqlDB.Close()
	blobs, err := blobstore.New(cfg.DataDir)
	if err != nil {
		fmt.Fprintf(stderr, "postfach: data dir: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	_, err = importer.Run(ctx, sqlDB, blobs, importer.Options{
		UserEmail: *user, Label: *label, Dir: dirs[0], MaxSize: importer.DefaultMaxMessageSize, Out: stdout,
	})
	switch {
	case errors.Is(err, importer.ErrUnknownUser):
		fmt.Fprintln(stderr, "postfach: no Postfach user with this email")
		return 1
	case errors.Is(err, importer.ErrBadDir):
		fmt.Fprintln(stderr, "postfach: the import directory is missing or not readable")
		return 1
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(stderr, "postfach: import interrupted; run it again to continue")
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "postfach: import failed: %v\n", err)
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
