package core

import (
	"fmt"
	"reflect"

	"github.com/google/uuid"
)

// IDGenerator returns the primary key of a record about to be created.
type IDGenerator func() (any, error)

// AsksForID reports whether the person creating a record has to type its ID.
func (r *Resource) AsksForID() bool {
	return r.IDFieldType != nil && r.IDFieldType.Kind() == reflect.String &&
		r.IDGenerator == nil && !r.DatabaseID
}

// AssignID gives a new record its primary key when the application, rather than
// the database, is the one to choose it. A key that is already set is kept.
func (r *Resource) AssignID(item any) error {
	if r.IDField == "" || r.DatabaseID {
		return nil
	}
	field := reflect.ValueOf(item).Elem().FieldByName(r.IDField)
	if !field.IsValid() || !field.IsZero() {
		return nil
	}

	generate := r.IDGenerator
	if generate == nil {
		if field.Type() != reflect.TypeFor[uuid.UUID]() {
			return nil
		}
		generate = func() (any, error) { return uuid.NewRandom() }
	}

	id, err := generate()
	if err != nil {
		return fmt.Errorf("generating %s ID: %w", r.Name, err)
	}
	if err := SetID(field, id); err != nil {
		return fmt.Errorf("generating %s ID: %w", r.Name, err)
	}
	return nil
}

// SetID puts a primary key into a struct field. A key of another kind, or a
// number that the field cannot hold, is refused and the field is not changed.
func SetID(field reflect.Value, id any) error {
	value := reflect.ValueOf(id)
	if !value.IsValid() || !fitsID(value.Type(), field.Type()) {
		return fmt.Errorf("got %T, want %s", id, field.Type())
	}
	converted := value.Convert(field.Type())
	// Go converts numbers that do not fit by silently changing them
	if (value.CanInt() || value.CanUint()) &&
		(!converted.Convert(value.Type()).Equal(value) || isNegative(converted) != isNegative(value)) {
		return fmt.Errorf("%d does not fit %s", id, field.Type())
	}
	field.Set(converted)
	return nil
}

func isNegative(number reflect.Value) bool {
	return number.CanInt() && number.Int() < 0
}

// fitsID allows a generator to return the plain form of a named type, such as
// a string for an ID declared as `type UserID string`, or any integer for an
// integer ID. Go would also convert an integer to a string, as a character.
func fitsID(got, want reflect.Type) bool {
	isInteger := func(t reflect.Type) bool { return t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64 }
	return got.AssignableTo(want) ||
		(got.ConvertibleTo(want) && (got.Kind() == want.Kind() || (isInteger(got) && isInteger(want))))
}
