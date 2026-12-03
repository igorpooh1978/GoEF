package provider

import "context"

// TransactionReader runs a compiled read on an already-owned transaction.
// It invokes consume at most once and closes all rows before returning, while
// holding the transaction's operation gate. Consume must not retain rows or
// start another operation on the same transaction. The transaction owner
// retains responsibility for commit, rollback and error recovery.
type TransactionReader interface {
	ReadTransaction(context.Context, Descriptor, Command, Bindings, func(Rows) error) error
}
