package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/preslavrachev/backoffice/core"
)

// formState is what a create or edit form shows: the record's values, or what
// was submitted together with what was wrong with it.
type formState struct {
	ID     string // the record's ID as a URL path segment, empty on create
	Values map[string]string
	Errors map[string]string // by field name
	Error  string            // not tied to a single field
}

// IsEdit reports whether the form changes an existing record.
func (s formState) IsEdit() bool {
	return s.ID != ""
}

func (s formState) valid() bool {
	return s.Error == "" && len(s.Errors) == 0
}

// recordID is the record's ID as a URL path segment.
func recordID(resource *core.Resource, item any) string {
	return url.PathEscape(fmt.Sprintf("%v", core.GetFieldValue(item, resource.IDField)))
}

// recordState is the form for editing item, or an empty one for creating.
func recordState(resource *core.Resource, item any, isEdit bool) formState {
	if !isEdit {
		return newFormState(resource, nil)
	}
	return newFormState(resource, item)
}

// newFormState fills a form from a record, or leaves it empty when item is nil.
func newFormState(resource *core.Resource, item any) formState {
	state := formState{Values: map[string]string{}, Errors: map[string]string{}}
	if item == nil {
		return state
	}

	state.ID = recordID(resource, item)
	// Adapters may return the record itself or a pointer to it
	record := reflect.Indirect(reflect.ValueOf(item))
	for _, field := range resource.Fields {
		if value := record.FieldByName(field.Name); value.IsValid() && !field.PrimaryKey {
			state.Values[field.Name] = formValue(value, field.IsJSON)
		}
	}
	return state
}

// formValue is the text of an input that parseFieldValue reads back.
func formValue(value reflect.Value, isJSON bool) string {
	if isJSON {
		if core.IsNilValue(value) {
			return ""
		}
		text, err := core.EncodeJSON(value.Interface(), "  ")
		if err != nil {
			return ""
		}
		return text
	}

	switch {
	case value.Kind() == reflect.String:
		return value.String()
	case value.CanInt():
		return strconv.FormatInt(value.Int(), 10)
	case value.CanUint():
		return strconv.FormatUint(value.Uint(), 10)
	case value.CanFloat():
		return strconv.FormatFloat(value.Float(), 'f', -1, value.Type().Bits())
	}
	return fmt.Sprintf("%v", value.Interface())
}

// readForm builds a record from a submitted form. It also lists the fields it
// set, so that an update leaves every other field as it is. recordID is empty
// on create.
func readForm(r *http.Request, resource *core.Resource, recordID string) (any, []string, formState) {
	item := newInstance(resource.ModelType)
	record := reflect.ValueOf(item).Elem()
	state := newFormState(resource, nil)
	state.ID = recordID

	var set []string
	for _, field := range resource.Fields {
		target := record.FieldByName(field.Name)
		submitted := r.PostForm[field.Name]
		if field.PrimaryKey || !target.IsValid() || !target.CanSet() || len(submitted) == 0 {
			continue
		}

		// A ticked checkbox sends its value ahead of the hidden "false" behind it
		text := submitted[0]
		state.Values[field.Name] = text
		if field.ReadOnly {
			continue
		}
		if field.Required && target.Kind() != reflect.Bool && strings.TrimSpace(text) == "" {
			state.Errors[field.Name] = "This field is required"
			continue
		}

		switch err := parseFieldValue(target, text, field.IsJSON); {
		case errors.Is(err, errNotEditable):
		case err != nil:
			state.Errors[field.Name] = err.Error()
		default:
			set = append(set, field.Name)
		}
	}

	if !state.IsEdit() && resource.AsksForID() {
		id := r.PostForm.Get(resource.IDField)
		state.Values[resource.IDField] = id
		// These cannot be told apart from the panel's own addresses
		if slices.Contains([]string{"", ".", "..", "new"}, id) {
			state.Errors[resource.IDField] = `Enter an ID other than ".", ".." or "new"`
		} else {
			record.FieldByName(resource.IDField).SetString(id)
		}
	}

	return item, set, state
}

// errNotEditable marks field types that a form shows but cannot write.
var errNotEditable = errors.New("field type cannot be edited")

// parseFieldValue sets a struct field from the text of its input. An empty
// input clears the field.
func parseFieldValue(target reflect.Value, text string, isJSON bool) error {
	if isJSON {
		return parseJSON(target, text)
	}

	var err error
	switch {
	case target.Kind() == reflect.String:
		target.SetString(text)
	case target.Kind() == reflect.Bool:
		target.SetBool(text == "true" || text == "on")
	case !target.CanInt() && !target.CanUint() && !target.CanFloat():
		return errNotEditable
	case text == "":
		target.SetZero()
	case target.CanInt():
		var number int64
		number, err = strconv.ParseInt(text, 10, target.Type().Bits())
		target.SetInt(number)
	case target.CanUint():
		var number uint64
		number, err = strconv.ParseUint(text, 10, target.Type().Bits())
		target.SetUint(number)
	default:
		var number float64
		number, err = strconv.ParseFloat(text, target.Type().Bits())
		target.SetFloat(number)
	}

	if err != nil {
		return errors.New("Enter a number that fits this field")
	}
	return nil
}

func parseJSON(target reflect.Value, text string) error {
	target.SetZero()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if !json.Valid([]byte(text)) {
		return errors.New("Enter valid JSON")
	}

	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.UseNumber()
	decoder.DisallowUnknownFields() // A misspelled key would otherwise vanish
	if err := decoder.Decode(target.Addr().Interface()); err != nil {
		return fmt.Errorf("This JSON does not fit the field: %w", err)
	}
	return nil
}
