package sql

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/preslavrachev/backoffice/core"
)

// ErrUnknownField reports a filter or sort key that matches no field of the model.
var ErrUnknownField = errors.New("unknown field")

// modelColumn is a struct field that is stored in a column of its own.
type modelColumn struct {
	field reflect.StructField
	name  string
}

// modelColumns lists what is read from and written to the database. Fields
// tagged db:"-" and unexported fields are left out.
func modelColumns(resource *core.Resource) []modelColumn {
	var columns []modelColumn
	for _, field := range resource.StoredFields() {
		columns = append(columns, modelColumn{field, resource.GetColumnName(field.Name)})
	}
	return columns
}

// column returns the quoted column for a field or column name. Filter and sort
// keys come from request URLs, so only the model's own fields are accepted.
// JSON columns cannot be compared with text, so they are not accepted either.
func (a *Adapter) column(resource *core.Resource, name string) (string, error) {
	for _, column := range modelColumns(resource) {
		if (name == column.field.Name || name == column.name) && !core.IsJSONType(column.field.Type) {
			return a.dialect.quoteIdentifier(column.name), nil
		}
	}
	return "", fmt.Errorf("%w %q", ErrUnknownField, name)
}

func (a *Adapter) primaryKeyColumn(resource *core.Resource) string {
	primaryKey := resource.PrimaryKey
	if primaryKey == "" {
		primaryKey = "id"
	}
	return a.dialect.quoteIdentifier(resource.GetColumnName(primaryKey))
}

// whereClause builds an equality condition per filter. It returns an empty
// clause when there are no filters.
func (a *Adapter) whereClause(resource *core.Resource, filters map[string]any) (string, []any, error) {
	var conditions []string
	var args []any

	for field, value := range filters {
		column, err := a.column(resource, field)
		if err != nil {
			return "", nil, fmt.Errorf("filtering records: %w", err)
		}
		args = append(args, value)
		conditions = append(conditions, fmt.Sprintf("%s = %s", column, a.dialect.placeholder(len(args))))
	}

	if len(conditions) == 0 {
		return "", nil, nil
	}
	return " WHERE " + strings.Join(conditions, " AND "), args, nil
}
