package ui

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/preslavrachev/backoffice/core"
)

// inputTimeLayout is how a datetime-local input reads and writes a time, in
// UTC. Browsers blank an input that holds more than milliseconds.
const inputTimeLayout = "2006-01-02T15:04:05.999"

var timeType = reflect.TypeFor[time.Time]()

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

// recordState is the form for editing item, or a new one for creating.
func recordState(resource *core.Resource, item any, isEdit bool) formState {
	if !isEdit {
		return newRecordState(resource)
	}
	return newFormState(resource, item)
}

// newRecordState is the form for a new record, which opens with the fields'
// defaults. A submitted form never gets them, as they were not submitted.
func newRecordState(resource *core.Resource) formState {
	state := newFormState(resource, nil)
	for _, field := range resource.Fields {
		if field.DefaultVal != nil {
			state.Values[field.Name] = defaultText(field)
		}
	}
	return state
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

// defaultText is a field's default as its input shows it. A JSON field may be
// given its default as JSON text, which is kept as written.
func defaultText(field core.FieldInfo) string {
	if text, isText := field.DefaultVal.(string); isText && field.IsJSON {
		var pretty bytes.Buffer
		if json.Indent(&pretty, []byte(text), "", "  ") != nil {
			return text
		}
		return pretty.String()
	}
	return formValue(reflect.ValueOf(field.DefaultVal), field.IsJSON)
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
	case core.IsNullable(value.Type()):
		return nullableText(value.Interface())
	case value.Type() == timeType:
		return timeText(value.Interface().(time.Time))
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

// showsStoredTime reports whether a submitted time is the stored one as an
// input shows it. The input holds only milliseconds, so saving it would
// cut off the rest of a time that nobody changed.
func showsStoredTime(submitted, storedRecord reflect.Value, name string) bool {
	if !storedRecord.IsValid() {
		return false
	}
	submittedTime, isTime := core.NullableValue(submitted.Interface()).(time.Time)
	storedTime, wasTime := core.NullableValue(storedRecord.FieldByName(name).Interface()).(time.Time)
	return isTime && wasTime && submittedTime.Equal(storedTime.UTC().Truncate(time.Millisecond))
}

// nullableText is the text of an input for a wrapper such as sql.NullString.
func nullableText(wrapper any) string {
	switch inner := core.NullableValue(wrapper).(type) {
	case nil:
		return ""
	case time.Time:
		return timeText(inner)
	default:
		return fmt.Sprint(inner)
	}
}

func timeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(inputTimeLayout)
}

// readForm builds a record from a submitted form. It also lists the fields it
// set, so that an update leaves every other field as it is. recordID is empty
// on create. stored is the record being edited, or nil.
func readForm(r *http.Request, resource *core.Resource, recordID string, stored any) (any, []string, formState) {
	item := newInstance(resource.ModelType)
	record := reflect.ValueOf(item).Elem()
	storedRecord := reflect.Indirect(reflect.ValueOf(stored))
	state := newFormState(resource, nil)
	state.ID = recordID

	var set []string
	for _, field := range resource.Fields {
		target := record.FieldByName(field.Name)
		if field.PrimaryKey || !target.IsValid() || !target.CanSet() {
			continue
		}

		// A read-only field shows what is stored, whatever was submitted
		if field.ReadOnly {
			if storedRecord.IsValid() {
				state.Values[field.Name] = formValue(storedRecord.FieldByName(field.Name), field.IsJSON)
			}
			continue
		}

		// A field left out of an edit stays as it is
		submitted := r.PostForm[field.Name]
		sent := len(submitted) > 0
		if !sent && state.IsEdit() {
			continue
		}

		// A ticked checkbox sends its value ahead of the hidden "false" behind it
		var text string
		if sent {
			text = submitted[0]
			state.Values[field.Name] = text
		}
		if field.Required && target.Kind() != reflect.Bool && strings.TrimSpace(text) == "" {
			state.Errors[field.Name] = "This field is required"
			continue
		}
		if !sent {
			continue
		}

		err := parseFieldValue(target, text, field.IsJSON)
		if errors.Is(err, errNotEditable) {
			continue
		}
		if err != nil {
			state.Errors[field.Name] = err.Error()
			continue
		}
		if showsStoredTime(target, storedRecord, field.Name) {
			// The field is not written, but Update, which adapters without
			// UpdateFields fall back to, writes what the record holds
			target.Set(storedRecord.FieldByName(field.Name))
			continue
		}
		set = append(set, field.Name)
	}

	if !state.IsEdit() && resource.AsksForID() {
		readRecordID(r.PostForm, resource, record, &state)
	}

	return item, set, state
}

// readRecordID takes the ID a new record is given from the form.
func readRecordID(form url.Values, resource *core.Resource, record reflect.Value, state *formState) {
	id := form.Get(resource.IDField)
	state.Values[resource.IDField] = id
	// These cannot be told apart from the panel's own addresses
	if slices.Contains([]string{"", ".", "..", "new"}, id) {
		state.Errors[resource.IDField] = `Enter an ID other than ".", ".." or "new"`
		return
	}
	record.FieldByName(resource.IDField).SetString(id)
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
	case target.Type() == timeType:
		return parseTime(target, text)
	case core.IsNullable(target.Type()):
		return parseNullable(target, text)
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

// parseTime sets a time from a datetime-local input. A time cannot be emptied,
// so an empty input leaves it as it is.
func parseTime(target reflect.Value, text string) error {
	if text == "" {
		return errNotEditable
	}
	parsed, err := parseInputTime(text)
	if err != nil {
		return err
	}
	target.Set(reflect.ValueOf(parsed))
	return nil
}

func parseInputTime(text string) (time.Time, error) {
	for _, layout := range []string{inputTimeLayout, "2006-01-02T15:04"} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.New("Enter a date and time")
}

// parseNullable sets a wrapper such as sql.NullString from an input. An empty
// input stores NULL.
func parseNullable(target reflect.Value, text string) error {
	scanner := target.Addr().Interface().(sql.Scanner)
	if text == "" {
		return scanner.Scan(nil)
	}

	var input any = text
	if holdsTime(target.Type()) {
		parsed, err := parseInputTime(text)
		if err != nil {
			return err
		}
		input = parsed
	}
	if err := scanner.Scan(input); err != nil {
		return errors.New("Enter a value that fits this field")
	}
	return nil
}

// holdsTime reports whether a wrapper keeps a time, by asking a blank one to
// take a time and give it back.
func holdsTime(wrapper reflect.Type) bool {
	blank := reflect.New(wrapper)
	if blank.Interface().(sql.Scanner).Scan(time.Time{}) != nil {
		return false
	}
	value, err := blank.Elem().Interface().(driver.Valuer).Value()
	_, isTime := value.(time.Time)
	return err == nil && isTime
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
