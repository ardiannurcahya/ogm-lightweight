package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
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

func TestEntitySplitFailureRollsBackAllResolutionWrites(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 23, 1, 0, 0, 0, time.UTC)
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('user', 'rollback@example.test', 'hash', 1, ?); INSERT INTO projects(id, name, created_by, created_at) VALUES ('project', 'rollback', 'user', ?); INSERT INTO entities(project_id, id, type, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at, ontology_type) VALUES ('project', 'source', 'repository', 'repository:source', 'repository:source', 'source', '{}', 'active', ?, ?, 'repository'); INSERT INTO entity_versions(project_id, entity_id, version, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at) VALUES ('project', 'source', 1, 'repository:source', 'repository:source', 'source', '{}', 'active', ?, ?)`, timestamp(now), timestamp(now), timestamp(now), timestamp(now), timestamp(now), timestamp(now)); err != nil {
		t.Fatal(err)
	}
	event := domain.AuditEvent{ProjectID: "project", ActorType: "user", ActorID: "user", Action: "entity.split", TargetType: "entity", TargetID: "source", OccurredAt: now.Add(time.Minute)}
	err := database.ApplyEntityFeedback(ctx, "project", domain.EntityFeedbackRequest{Action: "split", SourceEntityID: "source", Split: &domain.EntitySplitRequest{Type: "repository", CanonicalKey: "repository:separated", DisplayName: "separated", Aliases: []string{"missing-alias"}}}, event)
	if err == nil {
		t.Fatal("ApplyEntityFeedback() error = nil")
	}
	for table, predicate := range map[string]string{
		"entities":                   `id LIKE '%-split'`,
		"entity_resolution_events":   `action = 'split'`,
		"entity_resolution_rewrites": `1 = 1`,
	} {
		var count int
		if err := database.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE project_id = 'project' AND `+predicate).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s retained %d rows after rollback", table, count)
		}
	}
}

// The commit-uncertainty contract is preserved: when COMMIT returns an error
// the transaction outcome is unknown, so the original commit error is the only
// reported cause. CompleteTransaction additionally attempts a best-effort
// rollback so a SQLite transaction left open by the failed COMMIT is released
// before the connection returns to the pool; for a transaction that already
// ended (commit actually took effect), the rollback is a no-op returning
// ErrTxDone, which is safe to ignore.
func TestCompleteTransactionAttemptsBestEffortRollbackAfterCommitError(t *testing.T) {
	wantCommitError := errors.New("uncertain commit")
	tests := []struct {
		name        string
		commitErr   error
		rollbackErr error
		wantErr     bool
	}{
		{name: "commit succeeds"},
		{name: "commit returns error", commitErr: wantCommitError, wantErr: true},
		{name: "commit error with ErrTxDone rollback", commitErr: wantCommitError, rollbackErr: sql.ErrTxDone, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			transaction := &fakeTransaction{commitErr: test.commitErr, rollbackErr: test.rollbackErr}
			err := completeTransaction(transaction, func() error { return nil })
			if (err != nil) != test.wantErr {
				t.Fatalf("completeTransaction() error = %v, wantErr %t", err, test.wantErr)
			}
			if test.commitErr != nil {
				if !errors.Is(err, wantCommitError) {
					t.Fatalf("completeTransaction() error = %v, want wrapped commit cause", err)
				}
				if errors.Is(err, sql.ErrTxDone) {
					t.Fatalf("completeTransaction() error = %v, rollback cause must not be joined", err)
				}
			}
			rollbacks := 0
			if test.commitErr != nil {
				rollbacks = 1
			}
			if transaction.commits != 1 || transaction.rollbacks != rollbacks {
				t.Fatalf("commits = %d, rollbacks = %d, want 1 and %d", transaction.commits, transaction.rollbacks, rollbacks)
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
