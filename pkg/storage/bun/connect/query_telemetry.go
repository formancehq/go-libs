package connect

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/extra/bunotel"
)

type redactQueryTelemetryKey struct{}

type redactedQueryHook struct {
	*bunotel.QueryHook
}

func (h redactedQueryHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	return h.QueryHook.BeforeQuery(context.WithValue(ctx, redactQueryTelemetryKey{}, true), event)
}

func (h redactedQueryHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {
	// Keep the original error available to the caller and any other query hooks.
	redacted := *event
	redacted.Err = redactQueryError(event.Err)
	h.QueryHook.AfterQuery(ctx, &redacted)
}

func redactQueryError(err error) error {
	switch err {
	case nil, sql.ErrNoRows, sql.ErrTxDone:
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("database query failed (SQLSTATE %s)", pgErr.Code)
	}
	return errors.New("database query failed")
}
