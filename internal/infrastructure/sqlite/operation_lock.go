package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var ErrDatabaseInUse = errors.New("database is in use by an active service or operation")

// OperationLock serializes processes which can replace, compact, or snapshot
// the database. flock is released by the kernel if a process dies, so the
// lock file itself never becomes a stale lock.
type OperationLock struct{ file *os.File }

func AcquireOperationLock(ctx context.Context, databasePath string) (*OperationLock, error) {
	return acquireOperationLock(ctx, databasePath, true)
}

func AcquireSharedOperationLock(ctx context.Context, databasePath string) (*OperationLock, error) {
	return acquireOperationLock(ctx, databasePath, false)
}

func AcquireServiceLock(ctx context.Context, databasePath string) (*OperationLock, error) {
	return acquireOperationLock(ctx, databasePath, false)
}

func acquireOperationLock(ctx context.Context, databasePath string, exclusive bool) (*OperationLock, error) {
	path, err := lockPath(databasePath)
	if err != nil {
		return nil, err
	}
	file, err := openOperationLockFile(path)
	if err != nil {
		return nil, fmt.Errorf("open database operation lock: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return nil, errors.New("secure database operation lock")
	}
	if err := ctx.Err(); err != nil {
		file.Close()
		return nil, err
	}
	err = tryAdvisoryLock(file, exclusive)
	if err == nil {
		return &OperationLock{file: file}, nil
	}
	file.Close()
	if isAdvisoryLockBusy(err) {
		return nil, ErrDatabaseInUse
	}
	return nil, errors.New("acquire database operation lock")
}

func (l *OperationLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := unlockAdvisory(l.file)
	closeErr := l.file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (l *OperationLock) Downgrade() error {
	if l == nil || l.file == nil {
		return errors.New("database operation lock is closed")
	}
	if err := downgradeAdvisoryLock(l.file); err != nil {
		return errors.New("downgrade database operation lock")
	}
	return nil
}

func lockPath(databasePath string) (string, error) {
	absolute, err := filepath.Abs(filepath.Clean(databasePath))
	if err != nil || absolute == "." {
		return "", errors.New("database path is invalid")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return "", errors.New("database lock parent is invalid")
	}
	return filepath.Join(parent, filepath.Base(absolute)) + ".operation.lock", nil
}
