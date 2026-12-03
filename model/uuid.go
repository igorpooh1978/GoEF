package model

import (
	"database/sql/driver"
	"errors"
	"uuid"
)

var errInvalidUUID = errors.New("model: invalid UUID")

// UUID stores an RFC 9562 identifier in canonical byte order. It supports
// historical UUID versions as well as UUIDv7. Use *UUID for a nullable column.
// The zero UUID is a value distinct from SQL NULL.
type UUID uuid.UUID

// ParseUUID parses the text forms accepted by [uuid.Parse].
func ParseUUID(text string) (UUID, error) {
	var id UUID
	err := id.UnmarshalText([]byte(text))
	return id, err
}

// String returns the lower-case canonical representation.
func (u UUID) String() string { return uuid.UUID(u).String() }

// MarshalText encodes the lower-case canonical representation.
func (u UUID) MarshalText() ([]byte, error) { return uuid.UUID(u).MarshalText() }

// UnmarshalText parses a UUID, preserving the destination on failure.
func (u *UUID) UnmarshalText(text []byte) error {
	if u == nil {
		return errInvalidUUID
	}
	var id uuid.UUID
	if err := id.UnmarshalText(text); err != nil {
		return errInvalidUUID
	}
	*u = UUID(id)
	return nil
}

// Value sends the canonical text to SQL drivers. A typed nil *UUID represents
// SQL NULL through database/sql.
func (u UUID) Value() (driver.Value, error) { return u.String(), nil }

// Scan reads UUID text or canonical [16]byte values from a driver. A NULL
// source is invalid for a required UUID. Scan into **UUID with database/sql
// for a nullable destination.
func (u *UUID) Scan(src any) error {
	if u == nil {
		return errInvalidUUID
	}
	switch value := src.(type) {
	case string:
		return u.UnmarshalText([]byte(value))
	case []byte:
		return u.UnmarshalText(value)
	case [16]byte:
		*u = UUID(value)
		return nil
	default:
		return errInvalidUUID
	}
}
