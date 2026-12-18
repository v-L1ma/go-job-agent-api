package database

import (
	"context"
	"errors"
	"testing"

	sqlc "job-agent-api/internal/database/queries"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type testBeginner struct{ tx pgx.Tx }

func (d testBeginner) Begin(context.Context) (pgx.Tx, error) { return d.tx, nil }

type testTx struct {
	pgx.Tx
	writes, commits, rollbacks int
	commitErr                  error
}

func (t *testTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	t.writes++
	return pgconn.CommandTag{}, nil
}

func (t *testTx) Commit(context.Context) error {
	t.commits++
	return t.commitErr
}

func (t *testTx) Rollback(context.Context) error {
	if t.commits != 0 || t.rollbacks != 0 {
		return pgx.ErrTxClosed
	}
	t.rollbacks++
	return nil
}

func TestWithTxBindsQueriesAndReturnsTransactionErrors(t *testing.T) {
	callbackErr := errors.New("write failed")
	commitErr := errors.New("commit failed")
	for _, tt := range []struct {
		name                         string
		callbackErr, commitErr, want error
		commits, rollbacks           int
	}{
		{"commits", nil, nil, nil, 1, 0},
		{"rolls back callback error", callbackErr, nil, callbackErr, 0, 1},
		{"propagates commit error", nil, commitErr, commitErr, 1, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tx := &testTx{commitErr: tt.commitErr}
			ctx := context.Background()
			err := WithTx(ctx, testBeginner{tx}, func(q *sqlc.Queries) error {
				if err := q.CreateRole(ctx, sqlc.CreateRoleParams{Name: "test"}); err != nil {
					return err
				}
				return tt.callbackErr
			})
			if !errors.Is(err, tt.want) || tx.writes != 1 || tx.commits != tt.commits || tx.rollbacks != tt.rollbacks {
				t.Fatalf("error=%v writes=%d commits=%d rollbacks=%d", err, tx.writes, tx.commits, tx.rollbacks)
			}
		})
	}
}
