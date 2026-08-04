package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WithinTx executes fn in a short transaction. The callback must not call an
// external provider or retain the transaction after returning.
func (d *Database) WithinTx(ctx context.Context, fn func(*sql.Tx) error) error {
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			last = err
		} else {
			err = completeTransaction(tx, func() error { return fn(tx) })
			if err == nil {
				return nil
			}
			last = err
		}
		if !strings.Contains(strings.ToLower(last.Error()), "database is locked") || attempt == 4 {
			return fmt.Errorf("SQLite transaction operation: %w", last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 10 * time.Millisecond):
		}
	}
	return fmt.Errorf("SQLite transaction operation: %w", last)
}

// withinImmediate obtains SQLite's write reservation before fn performs any
// reads, making read-modify-write credential transitions single-winner.
func (d *Database) withinImmediate(ctx context.Context, fn func(*sql.Conn) error) (err error) {
	connection, err := d.db.Conn(ctx)
	if err != nil {
		return errors.New("lease SQLite transaction connection")
	}
	defer connection.Close()
	if _, err := connection.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin immediate SQLite transaction: %w", err)
	}
	settled := false
	defer func() {
		if !settled {
			_, _ = connection.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if err := fn(connection); err != nil {
		return fmt.Errorf("SQLite immediate transaction operation: %w", err)
	}
	if _, err := connection.ExecContext(ctx, "COMMIT"); err != nil {
		// A failed COMMIT can leave the transaction open server-side; clear
		// it with a best-effort ROLLBACK before the connection returns to the
		// pool. If the COMMIT actually took effect the rollback is a no-op and
		// its error is intentionally ignored.
		_, _ = connection.ExecContext(context.Background(), "ROLLBACK")
		settled = true
		return fmt.Errorf("commit immediate SQLite transaction: %w", err)
	}
	settled = true
	return nil
}

type transactionCompleter interface {
	Commit() error
	Rollback() error
}

func completeTransaction(transaction transactionCompleter, operation func() error) (err error) {
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		err = operation()
	}()
	if recovered != nil {
		_ = transaction.Rollback()
		panic(recovered)
	}
	if err != nil {
		if rollbackErr := transaction.Rollback(); rollbackErr != nil {
			return fmt.Errorf("SQLite transaction operation and rollback: %w", errors.Join(err, rollbackErr))
		}
		return fmt.Errorf("SQLite transaction operation: %w", err)
	}
	if err := transaction.Commit(); err != nil {
		// Commit-uncertainty contract: the COMMIT outcome is unknown, so the
		// original commit error is the reported cause. Still attempt a
		// best-effort rollback to release a server-side transaction a failed
		// COMMIT may have left open; ErrTxDone (transaction already ended)
		// means the rollback is a no-op and is safe to ignore.
		_ = transaction.Rollback()
		return fmt.Errorf("commit SQLite transaction: %w", err)
	}
	return nil
}
