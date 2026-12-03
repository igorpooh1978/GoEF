package queryable

import (
	"reflect"
	"slices"

	"github.com/igorpooh1978/GoEF/linq/expressions"
	"github.com/igorpooh1978/GoEF/model"
)

// Source associates one mapped relation with its Go row type. Construct a
// separate Source for each occurrence of a relation in a query.
type Source[Row any] struct{ relation *relation }

type relation struct {
	entity model.MappedEntity
	row    reflect.Type
}

// Table identifies a relation from Code First metadata for Row.
func Table[Row any](entity model.MappedEntity) Source[Row] {
	entity.Properties = slices.Clone(entity.Properties)
	return Source[Row]{&relation{entity: entity, row: reflect.TypeFor[Row]()}}
}

type fieldRef struct {
	relation *relation
	name     string
	typ      reflect.Type
}

func (f fieldRef) resolve() (mappedField, bool) {
	if f.relation == nil || f.relation.row.Kind() != reflect.Struct {
		return mappedField{}, false
	}
	field, ok := findField(f.relation.row, f.relation.entity, f.name)
	return field, ok && field.typ == f.typ
}

// Column is a typed reference to a mapped field of a specific source.
type Column[Row, Value any] struct{ ref fieldRef }

// Field references a direct exported Go field. Select validates its name,
// type and membership using the mapping attached to source.
func Field[Row, Value any](source Source[Row], name string) Column[Row, Value] {
	return Column[Row, Value]{fieldRef{source.relation, name, reflect.TypeFor[Value]()}}
}

// Predicate is a typed comparison to a bound SQL argument.
type Predicate struct {
	field fieldRef
	value reflect.Value
}

// Equal compares a column to a non-null parameter with SQL equality.
func Equal[Row any, Value expressions.Scalar](column Column[Row, Value], value Value) Predicate {
	return equal(column.ref, reflect.ValueOf(value))
}

// EqualNullable compares a nullable column to a non-null parameter. SQL NULL
// does not match.
func EqualNullable[Row any, Value expressions.Scalar](column Column[Row, *Value], value Value) Predicate {
	return equal(column.ref, reflect.ValueOf(value))
}

func equal(field fieldRef, v reflect.Value) Predicate {
	if v.Kind() == reflect.Slice {
		copy := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(copy, v)
		v = copy
	}
	return Predicate{field, v}
}

// Ordering describes one server-side sort key.
type Ordering struct {
	field fieldRef
	desc  bool
}

// Asc returns an ascending sort key using the provider's SQL semantics.
func Asc[Row, Value any](column Column[Row, Value]) Ordering {
	return Ordering{field: column.ref}
}

// Desc returns a descending sort key using the provider's SQL semantics.
func Desc[Row, Value any](column Column[Row, Value]) Ordering {
	return Ordering{field: column.ref, desc: true}
}

// Projection copies one column into a direct exported field of the result.
type Projection struct {
	field  fieldRef
	target string
}

// Project maps column to a Go result field with the same type.
func Project[Row, Value any](column Column[Row, Value], target string) Projection {
	return Projection{column.ref, target}
}

// Query is an immutable relational query shape. Build it with From.
type Query struct {
	from       *relation
	joins      []join
	predicates []Predicate
	order      []Ordering
}

type join struct{ left, right fieldRef }

// From starts a query over source.
func From[Row any](source Source[Row]) Query {
	return Query{from: source.relation}
}

// Where appends comparisons joined with SQL AND.
func (q Query) Where(predicates ...Predicate) Query {
	q.predicates = slices.Concat(q.predicates, predicates)
	return q
}

// OrderBy appends sort keys in precedence order.
func (q Query) OrderBy(keys ...Ordering) Query {
	q.order = slices.Concat(q.order, keys)
	return q
}

// InnerJoin adds the source of right to q using SQL equality on the two keys.
// Left must refer to a source already in q. Right must identify a new source.
// SQL NULL keys do not match.
func InnerJoin[L, R any, Key comparable](q Query, left Column[L, Key], right Column[R, Key]) Query {
	q.joins = slices.Concat(q.joins, []join{{left.ref, right.ref}})
	return q
}
