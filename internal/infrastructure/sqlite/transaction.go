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
	committed := false
	defer func() {
		if !committed {
			_, _ = connection.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if err := fn(connection); err != nil {
		return fmt.Errorf("SQLite immediate transaction operation: %w", err)
	}
	if _, err := connection.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit immediate SQLite transaction: %w", err)
	}
	committed = true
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
		return fmt.Errorf("commit SQLite transaction: %w", err)
	}
	return nil
}
