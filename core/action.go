package core

import (
	"context"
	"errors"
	"fmt"
	"reflect"
)

// CustomAction represents a custom action that can be performed on a resource
type CustomAction struct {
	// ID is the unique identifier for the action (used in URLs)
	ID string `json:"id"`

	// Title is the display name for the action shown in the UI
	Title string `json:"title"`

	// Handler is the function that executes when the action is triggered
	// It receives the context and the ID of the record to act upon
	// Returns an error if the action fails
	Handler func(ctx context.Context, id any) error `json:"-"`

	// Input is set for actions that ask for input first. Their Handler only
	// returns ErrInputRequired.
	Input *ActionInput `json:"-"`
}

// ErrInputRequired is what the Handler of an action with input returns, as it
// has no input to run with.
var ErrInputRequired = errors.New("this action needs input")

// ActionInput is the input an action asks for and what it does with it.
type ActionInput struct {
	Type reflect.Type // the struct the form is generated from
	// Run receives a pointer to a value of Type
	Run func(ctx context.Context, id any, input any) error
}

// Input describes an action that takes a T, a struct whose exported fields
// become the form. If T has a Validate() error method, it is called first.
func Input[T any](handler func(ctx context.Context, id any, input T) error) ActionInput {
	return ActionInput{
		Type: reflect.TypeFor[T](),
		Run: func(ctx context.Context, id any, input any) error {
			return handler(ctx, id, *input.(*T))
		},
	}
}

// Fields lists the inputs of the form, or says which field cannot have one.
func (in ActionInput) Fields() ([]FieldInfo, error) {
	if in.Type.Kind() != reflect.Struct {
		return nil, fmt.Errorf("action input %s is not a struct", in.Type)
	}

	var fields []FieldInfo
	for _, field := range reflect.VisibleFields(in.Type) {
		if field.Anonymous || !field.IsExported() {
			continue
		}
		isJSON := IsJSONType(field.Type)
		// A field behind a nil embedded pointer cannot be set
		_, unreachable := reflect.New(in.Type).Elem().FieldByIndexErr(field.Index)
		if unreachable != nil || (!isJSON && !isScalar(field.Type.Kind())) {
			return nil, fmt.Errorf("action input field %s: %s cannot be entered in a form", field.Name, field.Type)
		}
		fields = append(fields, FieldInfo{
			Name:        field.Name,
			Type:        field.Type.Kind().String(),
			DisplayName: generateDisplayName(field.Name),
			IsJSON:      isJSON,
		})
	}
	return fields, nil
}

func isScalar(kind reflect.Kind) bool {
	return kind == reflect.String || (kind >= reflect.Bool && kind <= reflect.Uint64) ||
		kind == reflect.Float32 || kind == reflect.Float64
}

// ActionBuilder provides a fluent API for configuring custom actions
type ActionBuilder struct {
	action *CustomAction
}

// NewAction creates a new action builder
func NewAction(id, title string, handler func(ctx context.Context, id any) error) *ActionBuilder {
	return &ActionBuilder{
		action: &CustomAction{
			ID:      id,
			Title:   title,
			Handler: handler,
		},
	}
}

// Build returns the built custom action
func (ab *ActionBuilder) Build() CustomAction {
	return *ab.action
}
