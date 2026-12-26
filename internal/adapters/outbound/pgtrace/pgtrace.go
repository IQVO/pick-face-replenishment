// Package pgtrace opens the instrumented pgx pools of this service: one span
// per query (never the bound values), pool statistics, and no Postgres error
// text on a span, because a server message or a client encode error can quote
// the value it refused.
package pgtrace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Open opens a pool over config with the redacting tracer and its statistics
// gauges. telemetry.Setup must have run.
func Open(ctx context.Context, config *pgxpool.Config) (*pgxpool.Pool, error) {
	config.ConnConfig.Tracer = tracer{otelpgx.NewTracer()}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	if err := otelpgx.RecordStats(pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: record pool stats: %w", err)
	}
	return pool, nil
}

// redact keeps what names a failure (the SQLSTATE, a sentinel) and drops its
// text.
func redact(err error) error {
	var pgErr *pgconn.PgError
	switch {
	case err == nil, errors.Is(err, sql.ErrNoRows):
		return err
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.As(err, &pgErr):
		return &pgconn.PgError{Severity: pgErr.Severity, Code: pgErr.Code, Message: "postgres error"}
	default:
		return fmt.Errorf("postgres operation failed (%T)", err)
	}
}

// tracer is otelpgx with every error redacted before it reaches a span.
type tracer struct{ *otelpgx.Tracer }

func (t tracer) TraceQueryEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryEndData) {
	d.Err = redact(d.Err)
	t.Tracer.TraceQueryEnd(ctx, c, d)
}

func (t tracer) TraceCopyFromEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceCopyFromEndData) {
	d.Err = redact(d.Err)
	t.Tracer.TraceCopyFromEnd(ctx, c, d)
}

func (t tracer) TraceBatchQuery(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchQueryData) {
	d.Err = redact(d.Err)
	t.Tracer.TraceBatchQuery(ctx, c, d)
}

func (t tracer) TraceBatchEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchEndData) {
	d.Err = redact(d.Err)
	t.Tracer.TraceBatchEnd(ctx, c, d)
}

func (t tracer) TracePrepareEnd(ctx context.Context, c *pgx.Conn, d pgx.TracePrepareEndData) {
	d.Err = redact(d.Err)
	t.Tracer.TracePrepareEnd(ctx, c, d)
}

func (t tracer) TraceConnectEnd(ctx context.Context, d pgx.TraceConnectEndData) {
	d.Err = redact(d.Err)
	t.Tracer.TraceConnectEnd(ctx, d)
}

func (t tracer) TraceAcquireEnd(ctx context.Context, p *pgxpool.Pool, d pgxpool.TraceAcquireEndData) {
	d.Err = redact(d.Err)
	t.Tracer.TraceAcquireEnd(ctx, p, d)
}
