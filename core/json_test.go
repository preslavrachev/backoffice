package core

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestIsJSONType checks which Go types are treated as JSON documents, and
// which are left for the database driver to store.
func TestIsJSONType(t *testing.T) {
	types := map[reflect.Type]bool{
		reflect.TypeFor[json.RawMessage]():     true,
		reflect.TypeFor[map[string]any]():      true,
		reflect.TypeFor[[]string]():            true,
		reflect.TypeFor[struct{ A string }]():  true,
		reflect.TypeFor[[]byte]():              false,
		reflect.TypeFor[string]():              false,
		reflect.TypeFor[time.Time]():           false,
		reflect.TypeFor[sql.NullString]():      false,
		reflect.TypeFor[uuid.UUID]():           false,
		reflect.TypeFor[*struct{ A string }](): false,
	}

	for fieldType, want := range types {
		t.Run(fieldType.String(), func(t *testing.T) {
			//GIVEN: a field type.

			//WHEN: it is classified.
			got := IsJSONType(fieldType)

			//THEN: it matches the expected kind.
			if got != want {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}
}
