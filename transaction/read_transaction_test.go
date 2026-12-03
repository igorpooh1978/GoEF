package transaction_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/provider"
	"github.com/igorpooh1978/GoEF/transaction"
)

var postgresReadDialect = provider.Descriptor{ID: "postgres", Major: provider.SPIMajor}

type nativeReadProbe struct {
	beginProbe
	read func(context.Context, func(provider.Rows) error) (error, error)
}

func (p *nativeReadProbe) Read(ctx context.Context, _ provider.Descriptor, _ provider.Command, _ provider.Bindings, consume func(provider.Rows) error) (error, error) {
	return p.read(ctx, consume)
}

func noConsume(provider.Rows) error { return nil }

func TestOwnedReadUsesOperationGate(t *testing.T) {
	probe := &nativeReadProbe{}
	probe.read = func(_ context.Context, consume func(provider.Rows) error) (error, error) { return consume(nil), nil }
	tx, err := transaction.BeginNative(t.Context(), transaction.DialectPostgreSQL,
		func(context.Context) (transaction.NativeTransaction, error) { return probe, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Close(); err != nil {
			t.Error(err)
		}
	}()

	wrong := provider.Descriptor{ID: "sqlite", Major: provider.SPIMajor}
	if err := tx.ReadTransaction(t.Context(), wrong, provider.Command{}, nil, noConsume); !errors.Is(err, goeferr.ErrUnsupportedFeature) {
		t.Fatalf("mismatched transaction dialect returned %v", err)
	}
	if err := tx.ReadTransaction(t.Context(), postgresReadDialect, provider.Command{}, nil, nil); !errors.Is(err, goeferr.ErrInvalidState) {
		t.Fatalf("nil consumer returned %v", err)
	}
	critical := func(provider.Rows) error {
		if err := tx.Rollback(); !errors.Is(err, goeferr.ErrContextBusy) {
			t.Fatalf("completion during read returned %v", err)
		}
		return nil
	}
	if err := tx.ReadTransaction(t.Context(), postgresReadDialect, provider.Command{}, nil, critical); err != nil {
		t.Fatal(err)
	}

	probe.read = func(context.Context, func(provider.Rows) error) (error, error) {
		return goeferr.ErrConnectionUnavailable, driver.ErrBadConn
	}
	if err := tx.ReadTransaction(t.Context(), postgresReadDialect, provider.Command{}, nil, noConsume); !errors.Is(err, goeferr.ErrConnectionUnavailable) {
		t.Fatalf("unavailable connection returned %v", err)
	}
	if tx.State() != transaction.StateFailed || !probe.discarded || probe.rollback == nil {
		t.Fatal("broken connection did not terminate and discard the owned transaction")
	}
}

func TestOwnedReadPreservesLifetimeDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lifetime, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		probe := &nativeReadProbe{read: func(ctx context.Context, _ func(provider.Rows) error) (error, error) {
			<-ctx.Done()
			return ctx.Err(), nil
		}}
		tx, err := transaction.BeginNative(lifetime, transaction.DialectPostgreSQL,
			func(context.Context) (transaction.NativeTransaction, error) { return probe, nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.ReadTransaction(t.Context(), postgresReadDialect, provider.Command{}, nil, noConsume); !errors.Is(err, context.DeadlineExceeded) ||
			!errors.Is(err, goeferr.ErrDeadlineExceeded) {
			t.Fatalf("lifetime deadline returned %v", err)
		}
		if err := tx.Close(); err != nil || tx.State() != transaction.StateRolledBack {
			t.Fatalf("deadline cleanup ended in %v, %v", tx.State(), err)
		}
	})
}

func TestParticipantReadDetachesOnNativeCompletion(t *testing.T) {
	probe := &nativeReadProbe{read: func(context.Context, func(provider.Rows) error) (error, error) {
		return goeferr.ErrUnknownDriver, sql.ErrTxDone
	}}
	external, err := transaction.NewExternalCommands(transaction.DialectPostgreSQL, probe)
	if err != nil {
		t.Fatal(err)
	}
	participant, err := external.Enlist()
	if err != nil {
		t.Fatal(err)
	}
	if err := participant.ReadTransaction(t.Context(), postgresReadDialect, provider.Command{}, nil, noConsume); !errors.Is(err, goeferr.ErrInvalidState) {
		t.Fatalf("ended native transaction returned %v", err)
	}
	if _, err := external.Enlist(); !errors.Is(err, goeferr.ErrInvalidState) {
		t.Fatalf("ended native transaction was still available: %v", err)
	}
	if probe.rollback != nil || probe.release != nil {
		t.Fatal("closing the read interfered with native ownership")
	}

	if other, err := transaction.NewExternalWithDialect(transaction.DialectPostgreSQL, nil); other != nil || !errors.Is(err, goeferr.ErrInvalidState) {
		t.Fatalf("nil database/sql transaction returned %v, %v", other, err)
	}
}
