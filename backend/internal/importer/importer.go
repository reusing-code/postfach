// Package importer imports a directory of .eml files (a Mailstore Home
// export) into an import account, through the same ingest pipeline as the
// IMAP backup plus the import-only duplicate rule.
package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/auth"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/db"
)

// DefaultMaxMessageSize is the largest file imported (100 MiB).
const DefaultMaxMessageSize = 100 << 20

const progressEvery = 500

// RootFolder is the folder of files directly in the import directory.
const RootFolder = "/"

type Options struct {
	UserEmail string
	Label     string
	Dir       string
	MaxSize   int64
	// Out receives progress and the summary: counts only, plus the relative
	// paths of files that failed. Never headers or contents.
	Out io.Writer
}

type Summary struct {
	Files, Stored, Duplicates, Skipped, Failed int
}

func (s Summary) String() string {
	return fmt.Sprintf("files=%d stored=%d duplicates=%d skipped=%d failed=%d", s.Files, s.Stored, s.Duplicates, s.Skipped, s.Failed)
}

var (
	ErrUnknownUser = errors.New("unknown user")
	ErrBadDir      = errors.New("import directory is missing or unreadable")

	errEmpty = errors.New("empty file")
)

// Run imports every *.eml file below Dir (case-insensitive, recursive,
// symlinks skipped). It returns an error only when the import cannot start
// (unknown user, bad directory, invalid label) or the context ended; files
// that fail are counted and the import goes on.
func Run(ctx context.Context, sqlDB *sql.DB, blobs *blobstore.Store, opts Options) (Summary, error) {
	var sum Summary
	if opts.MaxSize <= 0 {
		opts.MaxSize = DefaultMaxMessageSize
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}

	user, err := auth.NewStore(sqlDB).ByEmail(ctx, strings.TrimSpace(opts.UserEmail))
	if errors.Is(err, db.ErrNotFound) {
		return sum, ErrUnknownUser
	}
	if err != nil {
		return sum, err
	}
	if info, err := os.Stat(opts.Dir); err != nil || !info.IsDir() {
		return sum, ErrBadDir
	}
	root, err := os.OpenRoot(opts.Dir)
	if err != nil {
		return sum, ErrBadDir
	}
	defer root.Close()
	if _, err := fs.ReadDir(root.FS(), "."); err != nil {
		return sum, ErrBadDir
	}

	account, err := accounts.NewStore(sqlDB, nil, nil).FindOrCreateImport(ctx, user.ID, opts.Label)
	if err != nil {
		return sum, fmt.Errorf("import account: %w", err)
	}
	ingester := archive.NewIngester(sqlDB, blobs)

	failed := func(p string) {
		sum.Failed++
		fmt.Fprintf(opts.Out, "failed: %s\n", p)
	}
	walkErr := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if p != "." {
				failed(p)
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		if !strings.EqualFold(path.Ext(p), ".eml") {
			return nil
		}
		sum.Files++
		switch outcome, err := importFile(ctx, root, blobs, ingester, user.ID, account.ID, p, opts.MaxSize); {
		case errors.Is(err, blobstore.ErrTooLarge), errors.Is(err, errEmpty):
			sum.Skipped++
		case err != nil:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failed(p)
		case outcome == archive.Stored:
			sum.Stored++
		default:
			sum.Duplicates++
		}
		if sum.Files%progressEvery == 0 {
			fmt.Fprintf(opts.Out, "progress: %s\n", sum)
		}
		return nil
	})
	fmt.Fprintf(opts.Out, "summary: %s\n", sum)
	if walkErr != nil {
		return sum, walkErr
	}
	return sum, nil
}

func importFile(ctx context.Context, root *os.Root, blobs *blobstore.Store, ingester *archive.Ingester, userID, accountID, p string, maxSize int64) (archive.Outcome, error) {
	f, err := root.Open(p)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() > maxSize {
		return 0, blobstore.ErrTooLarge
	}
	if info.Size() == 0 {
		return 0, errEmpty
	}
	st, err := blobs.Stage(f, maxSize)
	if err != nil {
		return 0, err
	}
	if st.Size == 0 {
		blobs.Discard(st)
		return 0, errEmpty
	}
	folder := path.Dir(p)
	if folder == "." {
		folder = RootFolder
	}
	loc := archive.Location{AccountID: accountID, Folder: folder, FileName: path.Base(p)}
	return ingester.Ingest(ctx, userID, st, loc, archive.IngestOptions{InternalDate: info.ModTime(), ImportRule: true})
}
