package core

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

var (
	scannerType = reflect.TypeFor[sql.Scanner]()
	valuerType  = reflect.TypeFor[driver.Valuer]()
)

// IsJSONType reports whether a field of this type is stored as JSON: maps,
// slices and structs that the database driver cannot handle by itself.
func IsJSONType(t reflect.Type) bool {
	if t.Implements(valuerType) || reflect.PointerTo(t).Implements(valuerType) || reflect.PointerTo(t).Implements(scannerType) {
		return false
	}

	switch t.Kind() {
	case reflect.Map:
		return true
	case reflect.Slice:
		// []byte is a binary column, json.RawMessage is the exception
		return t.Elem().Kind() != reflect.Uint8 || t == reflect.TypeFor[json.RawMessage]()
	case reflect.Struct:
		return t != reflect.TypeFor[time.Time]()
	}
	return false
}

// EncodeJSON renders a value without escaping HTML characters, which would
// only obscure the text being edited. A non-empty indent pretty-prints it.
func EncodeJSON(value any, indent string) (string, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", indent)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buffer.String(), "\n"), nil
}

// IsNilValue reports whether a value holds nothing, which is stored as NULL.
func IsNilValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Map, reflect.Pointer, reflect.Interface:
		return v.IsNil()
	case reflect.Slice:
		return v.IsNil() || (v.Type() == reflect.TypeFor[json.RawMessage]() && v.Len() == 0)
	}
	return false
}

// jsonPreview is the one-line form of a JSON field shown in lists.
func jsonPreview(value any, maxLength int) string {
	if IsNilValue(reflect.ValueOf(value)) {
		return ""
	}
	encoded, err := EncodeJSON(value, "")
	if err != nil {
		return "(invalid JSON)"
	}

	runes := []rune(encoded)
	if len(runes) <= maxLength {
		return encoded
	}
	return string(runes[:maxLength]) + "..."
}
