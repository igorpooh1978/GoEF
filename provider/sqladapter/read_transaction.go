package sqladapter

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/provider"
)

// DriverRows is the database/sql row contract used by the shared materializer.
// Native adapters may bridge their driver to it without taking a connection lease.
type DriverRows interface {
	Columns() ([]string, error)
	Next() bool
	NextResultSet() bool
	Scan(...any) error
	Err() error
	Close() error
}

// ReadTransaction dispatches and consumes a read on an already-owned connection.
// State reports only a native transaction or connection lifecycle sentinel.
// The returned error contains safe diagnostics and any consumer error.
func ReadTransaction(ctx context.Context, config Config, query func(context.Context, string, ...any) (DriverRows, error), command provider.Command, bindings provider.Bindings, consume func(provider.Rows) error) (err, state error) {
	if query == nil || consume == nil {
		return goeferr.NewInvalidState(), nil
	}
	classify := config.Classify
	config.Classify = func(native error) (error, string) {
		switch {
		case errors.Is(native, driver.ErrBadConn), errors.Is(native, sql.ErrConnDone):
			state = driver.ErrBadConn
		case errors.Is(native, sql.ErrTxDone):
			state = sql.ErrTxDone
		}
		if classify == nil {
			return nil, ""
		}
		return classify(native)
	}
	backend := Backend{config: config}
	l := lease{backend: &backend}
	args, err := backend.bind(ctx, command, bindings, goeferr.PhaseRead)
	if err != nil {
		return err, state
	}
	rows, err := l.openRows(ctx, command.Columns, false, func() (DriverRows, error) {
		return query(ctx, command.SQL, args...)
	})
	if err != nil {
		return err, state
	}
	defer func() { err = errors.Join(err, rows.Close(ctx)) }()
	err = consume(rows)
	return err, state
}
