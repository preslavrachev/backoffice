package core

import (
	"database/sql/driver"
	"reflect"
)

// IsNullable reports whether t is a wrapper such as sql.NullString: a struct
// that the database driver can both read and write as one scalar.
func IsNullable(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.Implements(valuerType) && reflect.PointerTo(t).Implements(scannerType)
}

// NullableValue returns what a wrapper such as sql.NullString holds, or nil when it
// holds NULL. Any other value is returned as it is.
func NullableValue(value any) any {
	if value == nil || !IsNullable(reflect.TypeOf(value)) {
		return value
	}
	inner, err := value.(driver.Valuer).Value()
	if err != nil {
		return value
	}
	return inner
}
