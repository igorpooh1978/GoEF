package transaction

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/provider"
	"github.com/igorpooh1978/GoEF/provider/sqladapter"
)

// NativeReader is an optional capability on NativeCommands. Implementations
// consume and close rows before returning, report safe errors, and separately
// report sql.ErrTxDone or driver.ErrBadConn when observed.
type NativeReader interface {
	Read(context.Context, provider.Descriptor, provider.Command, provider.Bindings, func(provider.Rows) error) (err, state error)
}

var (
	_ provider.TransactionReader = (*Tx)(nil)
	_ provider.TransactionReader = (*Participant)(nil)
)

// ReadTransaction consumes a typed query on the owned transaction's connection.
// Use BeginWithOptions to identify the dialect of a database/sql transaction.
func (tx *Tx) ReadTransaction(ctx context.Context, dialect provider.Descriptor, command provider.Command, bindings provider.Bindings, consume func(provider.Rows) error) error {
	return tx.withCommand(ctx, func(operation context.Context, owned *ownedTx) error {
		err, state := readTransaction(operation, owned.dialect, owned.native, dialect, command, bindings, consume)
		if commandError(ctx, operation, err) == context.DeadlineExceeded && errors.Is(err, context.Canceled) {
			err = operationError(context.DeadlineExceeded)
		}
		if errors.Is(state, driver.ErrBadConn) {
			return errors.Join(err, owned.rollback(true))
		}
		return err
	})
}

// ReadTransaction consumes a typed query on the caller-owned transaction.
// The participant and other coordinator operations share the same gate.
func (p *Participant) ReadTransaction(ctx context.Context, dialect provider.Descriptor, command provider.Command, bindings provider.Bindings, consume func(provider.Rows) error) error {
	return p.withParticipant(ctx, func(native NativeCommands) error {
		err, state := readTransaction(ctx, p.enlistment.external.shared.readDialect, native, dialect, command, bindings, consume)
		if errors.Is(state, sql.ErrTxDone) {
			return sql.ErrTxDone
		}
		return err
	})
}

func readTransaction(ctx context.Context, actual Dialect, native NativeCommands, dialect provider.Descriptor, command provider.Command, bindings provider.Bindings, consume func(provider.Rows) error) (error, error) {
	if consume == nil {
		return goeferr.NewInvalidState(), nil
	}
	reader, ok := native.(NativeReader)
	if !ok || !dialect.Compatible() || string(actual) != dialect.ID {
		return goeferr.NewUnsupportedFeature(), nil
	}
	return reader.Read(ctx, dialect, command, bindings, consume)
}

func (c sqlCommands) Read(ctx context.Context, dialect provider.Descriptor, command provider.Command, bindings provider.Bindings, consume func(provider.Rows) error) (error, error) {
	config := sqladapter.Config{ID: dialect.ID, IntegerBool: dialect.ID == string(DialectSQLite) || dialect.ID == string(DialectMySQL)}
	return sqladapter.ReadTransaction(ctx, config, func(ctx context.Context, query string, args ...any) (sqladapter.DriverRows, error) {
		return c.QueryContext(ctx, query, args...)
	}, command, bindings, consume)
}
