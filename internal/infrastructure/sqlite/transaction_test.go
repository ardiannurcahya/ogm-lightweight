package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestWithinTxCommitsOrRollsBack(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.db.ExecContext(ctx, "CREATE TABLE tx_probe (id INTEGER PRIMARY KEY) STRICT"); err != nil {
		t.Fatalf("create transaction probe: %v", err)
	}
	if err := database.WithinTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO tx_probe(id) VALUES (1)")
		return err
	}); err != nil {
		t.Fatalf("WithinTx(success) error = %v", err)
	}
	wantError := errors.New("operation failed")
	if err := database.WithinTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO tx_probe(id) VALUES (2)"); err != nil {
			return err
		}
		return wantError
	}); !errors.Is(err, wantError) {
		t.Fatalf("WithinTx(failure) error = %v, want wrapped operation error", err)
	}
	var count int
	if err := database.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tx_probe").Scan(&count); err != nil {
		t.Fatalf("query transaction probe: %v", err)
	}
	if count != 1 {
		t.Fatalf("transaction probe count = %d, want 1", count)
	}
}

func TestCompleteTransactionNeverRollsBackAfterCommitAttempt(t *testing.T) {
	wantCommitError := errors.New("uncertain commit")
	tests := []struct {
		name      string
		commitErr error
		wantErr   bool
	}{
		{name: "commit succeeds"},
		{name: "commit returns error", commitErr: wantCommitError, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			transaction := &fakeTransaction{commitErr: test.commitErr}
			err := completeTransaction(transaction, func() error { return nil })
			if (err != nil) != test.wantErr {
				t.Fatalf("completeTransaction() error = %v, wantErr %t", err, test.wantErr)
			}
			if test.commitErr != nil && !errors.Is(err, wantCommitError) {
				t.Fatalf("completeTransaction() error = %v, want wrapped commit cause", err)
			}
			if transaction.commits != 1 || transaction.rollbacks != 0 {
				t.Fatalf("commits = %d, rollbacks = %d, want 1 and 0", transaction.commits, transaction.rollbacks)
			}
		})
	}
}

func TestCompleteTransactionPreservesOperationAndRollbackErrors(t *testing.T) {
	operationError := errors.New("operation failure")
	rollbackError := errors.New("rollback failure")
	transaction := &fakeTransaction{rollbackErr: rollbackError}
	err := completeTransaction(transaction, func() error { return operationError })
	if !errors.Is(err, operationError) || !errors.Is(err, rollbackError) {
		t.Fatalf("completeTransaction() error = %v, want both operation and rollback causes", err)
	}
}

func TestCompleteTransactionRollsBackOperationErrorAndPanic(t *testing.T) {
	wantError := errors.New("operation failed")
	transaction := &fakeTransaction{}
	if err := completeTransaction(transaction, func() error { return wantError }); !errors.Is(err, wantError) {
		t.Fatalf("completeTransaction(error) = %v", err)
	}
	if transaction.commits != 0 || transaction.rollbacks != 1 {
		t.Fatalf("error commits = %d, rollbacks = %d", transaction.commits, transaction.rollbacks)
	}

	transaction = &fakeTransaction{}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("completeTransaction(panic) did not re-panic")
			}
		}()
		_ = completeTransaction(transaction, func() error { panic("probe") })
	}()
	if transaction.commits != 0 || transaction.rollbacks != 1 {
		t.Fatalf("panic commits = %d, rollbacks = %d", transaction.commits, transaction.rollbacks)
	}
}

func TestCompleteTransactionDoesNotRollbackWhenCommitPanics(t *testing.T) {
	transaction := &fakeTransaction{panicOnCommit: true}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("completeTransaction(commit panic) did not panic")
			}
		}()
		_ = completeTransaction(transaction, func() error { return nil })
	}()
	if transaction.commits != 1 || transaction.rollbacks != 0 {
		t.Fatalf("commits = %d, rollbacks = %d, want 1 and 0", transaction.commits, transaction.rollbacks)
	}
}

type fakeTransaction struct {
	commitErr     error
	rollbackErr   error
	panicOnCommit bool
	commits       int
	rollbacks     int
}

func (f *fakeTransaction) Commit() error {
	f.commits++
	if f.panicOnCommit {
		panic("commit probe")
	}
	return f.commitErr
}

func (f *fakeTransaction) Rollback() error {
	f.rollbacks++
	return f.rollbackErr
}
