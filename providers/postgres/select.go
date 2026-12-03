package postgres

import (
	"github.com/igorpooh1978/GoEF/internal/relsql"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/provider"
)

// Compiler renders GoEF relational reads. Schema is required and identifies the application-controlled schema.
type Compiler struct{ Schema string }

// Descriptor names the execution provider required by compiled reads.
func (Compiler) Descriptor() provider.Descriptor {
	return provider.Descriptor{ID: providerID, Major: provider.SPIMajor}
}

// SelectFeatures reports the optional relational operations this dialect supports.
func (Compiler) SelectFeatures() queryable.SelectFeatures { return relsql.Features }

// CompileSelect translates the validated read into parameterized SQL.
func (c Compiler) CompileSelect(read queryable.SelectRead) (string, error) {
	return (relsql.Compiler{Provider: providerID, Schema: c.Schema}).Compile(read)
}
