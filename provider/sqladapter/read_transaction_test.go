package sqladapter

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/provider"
)

func TestReadTransactionAdaptsRows(t *testing.T) {
	backend, fixture := newFixture(t, Config{})
	fixture.columnNames = []string{"flag"}
	fixture.sets = [][][]driver.Value{{{true}}}
	command := provider.Command{
		SQL:     "read",
		Slots:   []provider.Slot{{Kind: provider.KindBoolean}},
		Columns: []provider.Column{{Kind: provider.KindBoolean}},
	}
	query := func(ctx context.Context, sql string, args ...any) (DriverRows, error) {
		return backend.DB().QueryContext(ctx, sql, args...)
	}
	consume := func(rows provider.Rows) error {
		cells, err := rows.Next()
		if err != nil || len(cells) != 1 || cells[0] != provider.Boolean(true) {
			t.Fatalf("unexpected rows: %v, %v", cells, err)
		}
		if _, err := rows.Next(); err != io.EOF {
			t.Fatalf("unexpected terminal error: %v", err)
		}
		return nil
	}
	if err, state := ReadTransaction(t.Context(), Config{ID: "sqlite"}, query, command, provider.Bindings{provider.Boolean(true)}, consume); err != nil || state != nil {
		t.Fatalf("read returned %v, %v", err, state)
	}
	if fixture.dispatches != 1 || backend.DB().Stats().InUse != 0 {
		t.Fatal("transaction row bridge did not close the result")
	}
	if err, state := ReadTransaction(t.Context(), Config{ID: "sqlite"}, query, command, nil, consume); !errors.Is(err, goeferr.ErrInvalidState) || state != nil || fixture.dispatches != 1 {
		t.Fatalf("invalid bindings dispatched: %v, %v", err, state)
	}
}

func TestReadTransactionSeparatesLifecycleFromDiagnostics(t *testing.T) {
	for _, test := range []struct {
		native, state error
	}{
		{errors.Join(sql.ErrTxDone, private), sql.ErrTxDone},
		{errors.Join(driver.ErrBadConn, private), driver.ErrBadConn},
		{errors.Join(sql.ErrConnDone, private), driver.ErrBadConn},
	} {
		query := func(context.Context, string, ...any) (DriverRows, error) { return nil, test.native }
		config := Config{ID: "postgres", Classify: func(error) (error, string) { return goeferr.ErrConnectionUnavailable, "" }}
		err, state := ReadTransaction(t.Context(), config, query, provider.Command{SQL: "read"}, nil,
			func(provider.Rows) error { t.Fatal("failed dispatch returned rows"); return nil })
		if !errors.Is(err, goeferr.ErrConnectionUnavailable) || errors.Is(err, private) || state != test.state {
			t.Fatalf("unexpected redacted error/state: %v, %v", err, state)
		}
	}
	if err, state := ReadTransaction(t.Context(), Config{}, nil, provider.Command{}, nil, nil); !errors.Is(err, goeferr.ErrInvalidState) || state != nil {
		t.Fatalf("nil callbacks returned %v, %v", err, state)
	}
}
