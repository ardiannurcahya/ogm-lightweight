package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// WithinTx executes fn in a short transaction. The callback must not call an
// external provider or retain the transaction after returning.
func (d *Database) WithinTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin SQLite transaction: %w", err)
	}
	return completeTransaction(tx, func() error { return fn(tx) })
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
