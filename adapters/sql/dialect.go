package sql

import (
	"strconv"
	"strings"
)

// Dialect selects the SQL syntax the adapter generates.
type Dialect int

const (
	// SQLite is the default dialect. Its syntax is also valid for MySQL.
	SQLite Dialect = iota
	Postgres
)

// Option configures an Adapter.
type Option func(*Adapter)

// WithDialect sets the SQL dialect of the database behind the adapter.
func WithDialect(dialect Dialect) Option {
	return func(a *Adapter) {
		a.dialect = dialect
	}
}

// placeholder returns the bind parameter for the argument at the 1-based position.
func (d Dialect) placeholder(position int) string {
	if d == Postgres {
		return "$" + strconv.Itoa(position)
	}
	return "?"
}

func (d Dialect) quoteIdentifier(name string) string {
	quote := "`"
	if d == Postgres {
		quote = `"`
	}
	return quote + strings.ReplaceAll(name, quote, quote+quote) + quote
}

// quoteTable quotes each part of a possibly schema-qualified table name.
func (d Dialect) quoteTable(name string) string {
	parts := strings.Split(name, ".")
	for i, part := range parts {
		parts[i] = d.quoteIdentifier(part)
	}
	return strings.Join(parts, ".")
}

// containsIgnoringCase matches a quoted column against a LIKE pattern. Postgres
// has no ILIKE for types such as uuid or enums, so the column is cast to text.
func (d Dialect) containsIgnoringCase(column, placeholder string) string {
	if d == Postgres {
		return column + "::text ILIKE " + placeholder
	}
	return column + " LIKE " + placeholder
}
