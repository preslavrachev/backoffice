package core

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/google/uuid"
)

type documentID string

type document struct {
	ID documentID
}

// TestParseIDKeepsNamedStringTypes checks that an ID from an address has the
// type the app declared for it.
func TestParseIDKeepsNamedStringTypes(t *testing.T) {
	//GIVEN: a resource keyed by a named string type.
	resource := &Resource{Name: "document", IDFieldType: reflect.TypeFor[documentID]()}

	//WHEN: an ID is parsed.
	got, err := resource.ParseID("doc-1")

	//THEN: it has that type.
	if err != nil || got != documentID("doc-1") {
		t.Fatalf("got %#v and error %v", got, err)
	}
}

// TestAssignIDUsesTheGenerator checks that an app's own generator chooses the
// key of a new record.
func TestAssignIDUsesTheGenerator(t *testing.T) {
	//GIVEN: a resource whose generator returns plain text.
	resource := &Resource{Name: "document", IDField: "ID", IDGenerator: func() (any, error) { return "doc-1", nil }}
	item := &document{}

	//WHEN: a new record is given an ID.
	err := resource.AssignID(item)

	//THEN: it has the generated one.
	if err != nil || item.ID != "doc-1" {
		t.Fatalf("got ID %q and error %v", item.ID, err)
	}
}

// TestAssignIDRejectsNumbersThatDoNotFit checks that a generated number is
// refused rather than stored as a different one.
func TestAssignIDRejectsNumbersThatDoNotFit(t *testing.T) {
	cases := map[string]struct {
		item      any
		generated any
	}{
		"too big for uint8":    {&struct{ ID uint8 }{}, 257},
		"too big for int8":     {&struct{ ID int8 }{}, uint(128)},
		"negative for uint":    {&struct{ ID uint }{}, -1},
		"too big for an int64": {&struct{ ID int64 }{}, uint64(1 << 63)},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a generator whose number the key cannot hold.
			resource := &Resource{Name: "item", IDField: "ID", IDGenerator: func() (any, error) { return tc.generated, nil }}

			//WHEN: a new record is given an ID.
			err := resource.AssignID(tc.item)

			//THEN: it is refused and the key stays empty.
			if err == nil || !reflect.ValueOf(tc.item).Elem().Field(0).IsZero() {
				t.Fatalf("got %+v and error %v", tc.item, err)
			}
		})
	}
}

// TestAssignIDRejectsTheWrongKind checks that a generator returning something
// unsuitable is reported instead of silently converted.
func TestAssignIDRejectsTheWrongKind(t *testing.T) {
	for _, generated := range []any{42, nil, uuid.Nil} {
		t.Run(fmt.Sprintf("%T", generated), func(t *testing.T) {
			//GIVEN: a text key and a generator returning something else.
			resource := &Resource{Name: "document", IDField: "ID", IDGenerator: func() (any, error) { return generated, nil }}
			item := &document{}

			//WHEN: a new record is given an ID.
			err := resource.AssignID(item)

			//THEN: an error says so and no ID is set.
			if err == nil || item.ID != "" {
				t.Fatalf("got ID %q and no error", item.ID)
			}
		})
	}
}
