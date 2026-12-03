package queryable

import (
	"reflect"
	"slices"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/provider"
)

// SelectCompiler translates a validated relational read to the provider's SQL.
// Parameters appear in filter order, followed by a bound limit when present.
// For a single-result terminal, AtMostTwo requests a two-row bound when there
// is no limit parameter. The compiler never receives argument values.
type SelectCompiler interface {
	Descriptor() provider.Descriptor
	CompileSelect(SelectRead) (string, error)
}

// SelectFeatures identifies optional operations accepted by a SelectCompiler.
type SelectFeatures uint8

const (
	FeatureLeftJoin SelectFeatures = 1 << iota
	FeatureCoalesce
	FeatureComparison
	FeatureUUIDPagination
)

// SelectFeatureCompiler opts into additional relational operations. GoEF
// rejects a query before compilation if a requested feature is unavailable.
type SelectFeatureCompiler interface {
	SelectCompiler
	SelectFeatures() SelectFeatures
}

// SelectRead is the provider-neutral relational plan for a detached projection.
type SelectRead struct {
	AtMostTwo   bool
	Tables      []string
	Joins       []JoinRead
	Filters     []ColumnRead
	Comparisons []Comparison // One per filter. A nil slice denotes equality.
	Order       []OrderRead
	Projection  []ColumnRead
	Fallbacks   map[int]ColumnRead // COALESCE fallback by zero-based projection index.
	Limit       bool               // A final integer parameter caps the result.
}

// ColumnRead is a mapped column positioned within SelectRead.Tables.
type ColumnRead struct {
	Table int
	ReadColumn
}

// JoinRead compares Left and Right for equality. Right introduces the next table.
type JoinRead struct {
	Left, Right ColumnRead
	Outer       bool
}

// OrderRead is a resolved column and sort direction.
type OrderRead struct {
	Column        ColumnRead
	Desc          bool
	CanonicalUUID bool
}

// Selection is a deferred, reusable detached query and its bound parameters.
// It does not own a connection or a transaction. The zero value is invalid.
type Selection[Result any] struct {
	dialect    provider.Descriptor
	command    provider.Command
	singleSQL  string
	args       provider.Bindings
	singleArgs provider.Bindings
	decode     func([]provider.Value, *Result) bool
}

// Select validates a server-side query and creates its typed result projection.
// Result must be a struct with a direct exported field of the same Go type for
// each projection, taking SQL nullability into account. Unprojected fields
// retain their zero value.
func Select[Result any](compiler SelectCompiler, q Query, projection ...Projection) (Selection[Result], error) {
	var selection Selection[Result]
	result := reflect.TypeFor[Result]()
	if isNil(compiler) || q.from == nil || q.from.entity.TableName == "" || result.Kind() != reflect.Struct || len(projection) == 0 {
		return selection, goeferr.NewQueryTranslation()
	}
	dialect := compiler.Descriptor()
	if !dialect.Compatible() {
		return selection, goeferr.NewUnsupportedFeature()
	}

	read, sources, ok := resolveJoins(q)
	if !ok {
		return selection, goeferr.NewQueryTranslation()
	}
	var command provider.Command
	args := make(provider.Bindings, 0, len(q.predicates))
	predicates := q.predicates
	if q.page != nil {
		key, _, ok := resolveColumn(sources, q.page.key)
		if !ok || key.Kind != provider.KindUUID || key.Nullable || q.page.limit < 0 {
			return selection, goeferr.NewQueryTranslation()
		}
		if q.page.after != nil {
			cursor := comparison(q.page.key, reflect.ValueOf(*q.page.after), CompareUUIDAfter)
			predicates = append(slices.Clone(predicates), cursor)
		}
	}
	for _, predicate := range predicates {
		column, _, ok := resolveColumn(sources, predicate.field)
		if !ok || !predicate.value.IsValid() || !filterSupports(column.Kind, predicate.op) {
			return selection, goeferr.NewQueryTranslation()
		}
		read.Filters = append(read.Filters, column)
		read.Comparisons = append(read.Comparisons, predicate.op)
		command.Slots = append(command.Slots, provider.Slot{Kind: column.Kind})
		args = append(args, argument(predicate.value, column.Kind))
	}
	singleArgs := args
	if q.page != nil {
		read.Limit = true
		command.Slots = append(command.Slots, provider.Slot{Kind: provider.KindInteger})
		args = append(args, provider.Integer(q.page.limit))
		singleArgs = args
		if q.page.limit > 2 {
			singleArgs = slices.Clone(args)
			singleArgs[len(singleArgs)-1] = provider.Integer(2)
		}
	}
	for _, order := range q.order {
		column, _, ok := resolveColumn(sources, order.field)
		if !ok || !comparableColumn(column) {
			return selection, goeferr.NewQueryTranslation()
		}
		read.Order = append(read.Order, OrderRead{Column: column, Desc: order.desc, CanonicalUUID: order.canonicalUUID})
	}

	fields := make([]mappedField, 0, len(projection))
	seen := make(map[int]bool, len(projection))
	for i, item := range projection {
		column, field, ok := resolveColumn(sources, item.field)
		target, exists := result.FieldByName(item.target)
		if !ok || !exists || !target.IsExported() || target.Anonymous || len(target.Index) != 1 || seen[target.Index[0]] {
			return selection, goeferr.NewQueryTranslation()
		}
		if item.fallback != nil {
			fallback, other, ok := resolveColumn(sources, *item.fallback)
			if !ok || fallback.Kind != column.Kind || other.scalar() != field.scalar() || !comparableColumn(column) {
				return selection, goeferr.NewQueryTranslation()
			}
			if read.Fallbacks == nil {
				read.Fallbacks = make(map[int]ColumnRead)
			}
			read.Fallbacks[i] = fallback
			column.Nullable = column.Nullable && fallback.Nullable
		}
		projectionType := field.scalar()
		if column.Nullable {
			projectionType = reflect.PointerTo(projectionType)
		}
		if target.Type != projectionType {
			return selection, goeferr.NewQueryTranslation()
		}
		field.typ = projectionType
		field.index = target.Index[0]
		seen[field.index] = true
		read.Projection = append(read.Projection, column)
		command.Columns = append(command.Columns, column.Column)
		fields = append(fields, field)
	}

	if required := read.requiredFeatures(); required != 0 {
		extended, ok := compiler.(SelectFeatureCompiler)
		if !ok || extended.SelectFeatures()&required != required {
			return selection, goeferr.NewUnsupportedFeature()
		}
	}

	sql, err := compiler.CompileSelect(read)
	if err != nil || sql == "" {
		return selection, goeferr.NewQueryTranslation()
	}
	command.SQL = sql
	read.AtMostTwo = true
	singleSQL, err := compiler.CompileSelect(read)
	if err != nil || singleSQL == "" {
		return selection, goeferr.NewQueryTranslation()
	}
	return Selection[Result]{dialect, command, singleSQL, args, singleArgs, func(cells []provider.Value, dest *Result) bool {
		target := reflect.ValueOf(dest).Elem()
		for i, field := range fields {
			if !field.store(target.Field(field.index), cells[i]) {
				return false
			}
		}
		return true
	}}, nil
}

type sourcePosition struct {
	index int
	outer bool
}

func resolveJoins(q Query) (SelectRead, map[*relation]sourcePosition, bool) {
	read := SelectRead{Tables: []string{q.from.entity.TableName}}
	sources := map[*relation]sourcePosition{q.from: {}}
	for _, join := range q.joins {
		left, _, ok := resolveColumn(sources, join.left)
		_, exists := sources[join.right.relation]
		if !ok || exists || join.right.relation == nil || join.right.relation.entity.TableName == "" {
			return SelectRead{}, nil, false
		}
		sources[join.right.relation] = sourcePosition{index: len(read.Tables), outer: join.outer}
		right, _, ok := resolveColumn(sources, join.right)
		if !ok || !comparableColumn(left) || left.Kind != right.Kind {
			return SelectRead{}, nil, false
		}
		read.Tables = append(read.Tables, join.right.relation.entity.TableName)
		read.Joins = append(read.Joins, JoinRead{Left: left, Right: right, Outer: join.outer})
	}
	return read, sources, true
}

func resolveColumn(sources map[*relation]sourcePosition, ref fieldRef) (ColumnRead, mappedField, bool) {
	position, exists := sources[ref.relation]
	if !exists {
		return ColumnRead{}, mappedField{}, false
	}
	field, ok := ref.resolve()
	column := field.readColumn()
	column.Nullable = column.Nullable || position.outer
	return ColumnRead{Table: position.index, ReadColumn: column}, field, ok
}

func comparableColumn(column ColumnRead) bool { return column.Kind != provider.KindJSON }

func (r SelectRead) requiredFeatures() SelectFeatures {
	var features SelectFeatures
	for _, join := range r.Joins {
		if join.Outer {
			features |= FeatureLeftJoin
		}
	}
	if len(r.Fallbacks) != 0 {
		features |= FeatureCoalesce
	}
	for _, op := range r.Comparisons {
		if op == CompareLess || op == CompareNotEqual {
			features |= FeatureComparison
		}
	}
	if r.Limit {
		features |= FeatureUUIDPagination
	}
	return features
}

func filterSupports(kind provider.Kind, op Comparison) bool {
	switch op {
	case CompareEqual, CompareNotEqual:
		return kind != provider.KindJSON
	case CompareLess:
		return kind == provider.KindInteger || kind == provider.KindFloat || kind == provider.KindText || kind == provider.KindTimestamp
	case CompareUUIDAfter:
		return kind == provider.KindUUID
	default:
		return false
	}
}
