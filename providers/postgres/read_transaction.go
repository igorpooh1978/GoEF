package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"github.com/igorpooh1978/GoEF/provider"
	"github.com/igorpooh1978/GoEF/provider/sqladapter"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (c pgxCommands) Read(ctx context.Context, _ provider.Descriptor, command provider.Command, bindings provider.Bindings, consume func(provider.Rows) error) (error, error) {
	err, state := sqladapter.ReadTransaction(ctx, sqladapter.Config{ID: providerID, Classify: classify},
		func(ctx context.Context, query string, args ...any) (sqladapter.DriverRows, error) {
			rows, err := c.native.Query(ctx, query, args...)
			if err != nil {
				return nil, c.commandError(err)
			}
			return &nativeRows{Rows: rows, targets: make([]any, len(rows.FieldDescriptions()))}, nil
		}, command, bindings, consume)
	if !errors.Is(state, sql.ErrTxDone) && c.native.Conn().IsClosed() {
		state = driver.ErrBadConn
	}
	return err, state
}

type nativeRows struct {
	pgx.Rows
	targets []any
}

func (r *nativeRows) Columns() ([]string, error) {
	fields := r.FieldDescriptions()
	result := make([]string, len(fields))
	for i, field := range fields {
		result[i] = field.Name
		switch field.DataTypeOID {
		case pgtype.UUIDOID:
			r.targets[i] = new(pgtype.UUID)
		case pgtype.JSONOID, pgtype.JSONBOID:
			r.targets[i] = new([]byte)
		}
	}
	return result, nil
}

func (r *nativeRows) NextResultSet() bool { return false }

func (r *nativeRows) Close() error {
	r.Rows.Close()
	return r.Err()
}

func (r *nativeRows) Scan(dest ...any) error {
	for i, target := range r.targets {
		switch target.(type) {
		case nil, *any:
			r.targets[i] = dest[i]
		}
	}
	if err := r.Rows.Scan(r.targets...); err != nil {
		return err
	}
	for i, target := range r.targets {
		cell := dest[i].(*any)
		switch value := target.(type) {
		case *pgtype.UUID:
			*cell = nil
			if value.Valid {
				*cell = value.Bytes
			}
		case *[]byte:
			*cell = nil
			if *value != nil {
				*cell = *value
			}
		case *any:
			switch n := (*value).(type) {
			case int16:
				*cell = int64(n)
			case int32:
				*cell = int64(n)
			}
		}
	}
	return nil
}
