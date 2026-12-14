package sql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/preslavrachev/backoffice/core"
)

// jsonColumn scans a json column, or JSON kept as text, into a struct field.
type jsonColumn struct {
	field reflect.Value
}

// Scan implements sql.Scanner. NULL leaves the field empty.
func (c *jsonColumn) Scan(source any) error {
	c.field.SetZero()

	var data []byte
	switch value := source.(type) {
	case nil:
		return nil
	case []byte:
		data = value
	case string:
		data = []byte(value)
	default:
		return fmt.Errorf("reading JSON: unsupported column value %T", source)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber() // Large integers would lose precision as float64
	if err := decoder.Decode(c.field.Addr().Interface()); err != nil {
		return fmt.Errorf("reading JSON: %w", err)
	}
	return nil
}

// columnValue turns a struct field into what is sent to the database.
func columnValue(fieldType reflect.Type, field reflect.Value) (any, error) {
	if !core.IsJSONType(fieldType) {
		return field.Interface(), nil
	}
	if core.IsNilValue(field) {
		return nil, nil
	}
	return core.EncodeJSON(field.Interface(), "")
}
