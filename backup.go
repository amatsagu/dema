package dema

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amatsagu/lumo"
	"github.com/mattn/go-sqlite3"
)

const (
	defaultBackupPagesPerStep = 256
	defaultBackupBusyWait     = time.Second
)

// Reports online backup progress in SQLite pages.
type BackupProgressFunc = func(copiedPages, totalPages int)

// Creates an atomic, consistent single-file snapshot of the database at
// filePath using SQLite's online backup API while keeping the source database
// operational. Optional arguments in opts may include an int specifying pages
// copied per step (default 256).
func (db *DB) Backup(ctx context.Context, filePath string, opts ...any) error {
	return db.BackupWithProgress(ctx, filePath, nil, opts...)
}

// Creates an atomic, consistent single-file snapshot of the
// database at filePath and invokes progress monotonically in SQLite pages while
// keeping the source database operational. Optional arguments in opts may include
// an int specifying pages copied per step (default 256).
func (db *DB) BackupWithProgress(ctx context.Context, filePath string, progress BackupProgressFunc, opts ...any) error {
	if ctx == nil {
		ctx = context.Background()
	}

	pagesPerStep := defaultBackupPagesPerStep
	for _, opt := range opts {
		if n, ok := opt.(int); ok && n > 0 {
			pagesPerStep = n
		}
	}

	if err := ctx.Err(); err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "active context")
	}

	if db == nil || db.pool == nil {
		return lumo.WrapString("database is not open").
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "open *DB instance")
	}

	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" || filePath == ":memory:" || strings.Contains(filePath, "mode=memory") {
		return lumo.WrapString("invalid backup destination path %q", filePath).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "filesystem database path")
	}

	cleanPath := filepath.Clean(filePath)
	if info, err := os.Stat(cleanPath); err == nil && info.IsDir() {
		return lumo.WrapString("backup path %q is a directory, not a database file", filePath).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "database file path instead of a directory")
	}

	dir := filepath.Dir(cleanPath)
	tmpFile, err := os.CreateTemp(dir, ".dema-backup-*.tmp")
	if err != nil {
		le := lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath)
		hint, expected := diagnoseOpenError(cleanPath, cleanPath)
		if hint != "" {
			le.Include("dema_hint", hint)
		}
		return le.Include("dema_expected", expected)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	absTmpPath, err := filepath.Abs(tmpPath)
	if err != nil {
		absTmpPath = tmpPath
	}

	destDSN := (&url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(absTmpPath),
		RawQuery: "_journal_mode=DELETE&_synchronous=NORMAL",
	}).String()

	rawDestConn, err := (&sqlite3.SQLiteDriver{}).Open(destDSN)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "valid backup destination connection")
	}
	destConn := rawDestConn.(*sqlite3.SQLiteConn)
	destClosed := false
	closeDest := func() error {
		if destClosed {
			return nil
		}
		destClosed = true
		return destConn.Close()
	}
	defer func() {
		_ = closeDest()
	}()

	srcConn, err := db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "connection from pool")
	}
	defer db.pool.Put(srcConn)

	backup, err := destConn.Backup("main", srcConn.raw, "main")
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "sqlite backup initialization")
	}

	var done bool
	prevRemaining := -1
	lastCopied := -1
	for !done {
		if err := ctx.Err(); err != nil {
			_ = backup.Close()
			return lumo.WrapError(err).
				Include("dema_operation", "BACKUP").
				Include("dema_path", filePath).
				Include("dema_expected", "active context during backup")
		}

		done, err = backup.Step(pagesPerStep)
		if err != nil {
			_ = backup.Close()
			return lumo.WrapError(err).
				Include("dema_operation", "BACKUP").
				Include("dema_path", filePath).
				Include("dema_expected", "sqlite backup step")
		}

		rem := backup.Remaining()
		total := backup.PageCount()
		copied := max(0, total-rem)
		if done {
			copied = total
		}
		if progress != nil && (done || copied != lastCopied) {
			progress(copied, total)
			lastCopied = copied
		}

		if !done {
			if prevRemaining >= 0 && rem >= prevRemaining {
				timer := time.NewTimer(defaultBackupBusyWait)
				select {
				case <-ctx.Done():
					timer.Stop()
					_ = backup.Close()
					return lumo.WrapError(ctx.Err()).
						Include("dema_operation", "BACKUP").
						Include("dema_path", filePath).
						Include("dema_expected", "active context during backup")
				case <-timer.C:
				}
			}
			prevRemaining = rem
		}
	}

	if err := backup.Close(); err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "sqlite backup finalization")
	}

	if err := closeDest(); err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "clean backup file close")
	}

	if err := os.Rename(tmpPath, cleanPath); err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "BACKUP").
			Include("dema_path", filePath).
			Include("dema_expected", "atomic backup rename")
	}
	keepTmp = true
	return nil
}
