package queryable

import (
	"context"
	"io"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/provider"
)

// List materializes the complete result in SQL order. An empty successful
// result is an empty slice. Any failure returns a nil slice.
func (s Selection[Result]) List(ctx context.Context, backend provider.Backend) ([]Result, error) {
	return s.list(ctx, backend, false)
}

// ListSessionNeutral runs List with explicit permission for physical-session
// reuse. Review the complete read against provider.SessionNeutralQuerier.
func (s Selection[Result]) ListSessionNeutral(ctx context.Context, backend provider.Backend) ([]Result, error) {
	return s.list(ctx, backend, true)
}

func (s Selection[Result]) list(ctx context.Context, backend provider.Backend, sessionNeutral bool) ([]Result, error) {
	var result []Result
	err := s.read(ctx, backend, sessionNeutral, func(rows provider.Rows) error {
		var err error
		result, err = s.readList(rows)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Fetch reads a single result using the same zero/multiple-result policy as Plan.
func (s Selection[Result]) Fetch(ctx context.Context, backend provider.Backend) (Result, bool, error) {
	return s.fetch(ctx, backend, false)
}

// FetchSessionNeutral runs Fetch with explicit permission for physical-session
// reuse. Review the complete read against provider.SessionNeutralQuerier.
func (s Selection[Result]) FetchSessionNeutral(ctx context.Context, backend provider.Backend) (Result, bool, error) {
	return s.fetch(ctx, backend, true)
}

func (s Selection[Result]) fetch(ctx context.Context, backend provider.Backend, sessionNeutral bool) (Result, bool, error) {
	s.command.SQL, s.args = s.singleSQL, s.singleArgs
	return s.single(func(consume func(provider.Rows) error) error {
		return s.read(ctx, backend, sessionNeutral, consume)
	})
}

// ListTx runs List on the supplied transaction, including its uncommitted changes.
func (s Selection[Result]) ListTx(ctx context.Context, tx provider.TransactionReader) ([]Result, error) {
	var result []Result
	err := s.readTx(ctx, tx, func(rows provider.Rows) error {
		var err error
		result, err = s.readList(rows)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// FetchTx runs Fetch on the supplied transaction. The caller owns completion.
func (s Selection[Result]) FetchTx(ctx context.Context, tx provider.TransactionReader) (Result, bool, error) {
	s.command.SQL, s.args = s.singleSQL, s.singleArgs
	return s.single(func(consume func(provider.Rows) error) error {
		return s.readTx(ctx, tx, consume)
	})
}

func (s Selection[Result]) single(read func(func(provider.Rows) error) error) (Result, bool, error) {
	var result Result
	var found bool
	err := read(func(rows provider.Rows) error {
		var err error
		result, found, err = readSingle(rows, s.dialect.ID, len(s.command.Columns), s.decode)
		return err
	})
	if err != nil {
		var zero Result
		return zero, false, err
	}
	return result, found, nil
}

func (s Selection[Result]) read(ctx context.Context, backend provider.Backend, sessionNeutral bool, consume func(provider.Rows) error) error {
	if s.decode == nil {
		return goeferr.NewInvalidState()
	}
	return executeRead(ctx, backend, s.dialect, s.command, s.args, sessionNeutral, consume)
}

func (s Selection[Result]) readTx(ctx context.Context, tx provider.TransactionReader, consume func(provider.Rows) error) error {
	if ctx == nil || isNil(tx) || s.decode == nil {
		return goeferr.NewInvalidState()
	}
	return tx.ReadTransaction(ctx, s.dialect, s.command, s.args, consume)
}

func (s Selection[Result]) readList(rows provider.Rows) ([]Result, error) {
	result := make([]Result, 0)
	for {
		cells, err := rows.Next()
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			return nil, err
		}
		var row Result
		if len(cells) != len(s.command.Columns) || !s.decode(cells, &row) {
			return nil, goeferr.NewProviderFailure(goeferr.ErrMaterialization, s.dialect.ID, goeferr.PhaseMaterialize, "")
		}
		result = append(result, row)
	}
}
