package sql

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type contact struct {
	ID       uint     `json:"id"`
	FullName string   `json:"displayName"`
	Friend   *contact `json:"friend" db:"-"`
}

// TestRecordsAreReadFromTheColumnsTheyAreWrittenTo checks that a column named
// by a json tag is read back, and that related records are not written.
func TestRecordsAreReadFromTheColumnsTheyAreWrittenTo(t *testing.T) {
	//GIVEN: a table whose column is named after the json tag.
	adapter, resource := newContacts(t)
	ctx := context.Background()
	created := &contact{FullName: "Ada", Friend: &contact{}}

	//WHEN: a contact is created and read again.
	if err := adapter.Create(ctx, resource, created); err != nil {
		t.Fatalf("creating: %v", err)
	}
	item, err := adapter.GetByID(ctx, resource, created.ID)

	//THEN: it has its ID and name.
	if err != nil {
		t.Fatalf("getting: %v", err)
	}
	if got := item.(*contact); got.ID != 1 || got.FullName != "Ada" {
		t.Fatalf("got %+v", got)
	}
}

// TestUpdateFieldsRefusesWhatItCannotWrite checks that the key, related
// records and unknown names are never written.
func TestUpdateFieldsRefusesWhatItCannotWrite(t *testing.T) {
	adapter, resource := newContacts(t)

	for _, field := range []string{"ID", "Friend", "Missing"} {
		t.Run(field, func(t *testing.T) {
			//GIVEN: a contacts table.

			//WHEN: that field is written.
			err := adapter.UpdateFields(context.Background(), resource, uint(1), &contact{}, []string{field})

			//THEN: it is refused.
			if !errors.Is(err, ErrUnknownField) {
				t.Fatalf("got error %v, want ErrUnknownField", err)
			}
		})
	}
}

type draft struct {
	ID   uint           `db:"id"`
	Meta map[string]any `db:"meta"`
}

type token struct {
	ID    string `db:"id"`
	Label string `db:"label"`
}

// TestCreateWithNothingToStoreKeepsDefaults checks that a record with no value
// of its own is still created and learns its ID.
func TestCreateWithNothingToStoreKeepsDefaults(t *testing.T) {
	//GIVEN: a table whose columns all have defaults.
	adapter, resource := newResource(t, &draft{}, `CREATE TABLE drafts (id INTEGER PRIMARY KEY, meta TEXT DEFAULT '{}')`)
	created := &draft{}

	//WHEN: an empty draft is created.
	err := adapter.Create(context.Background(), resource, created)

	//THEN: it has an ID.
	if err != nil || created.ID != 1 {
		t.Fatalf("got ID %d and error %v", created.ID, err)
	}
}

// TestCreateReadsBackKeysFromColumnDefaults checks that a record whose key the
// database makes up knows that key afterwards.
func TestCreateReadsBackKeysFromColumnDefaults(t *testing.T) {
	//GIVEN: a table with a random text key by default.
	adapter, resource := newResource(t, &token{},
		`CREATE TABLE tokens (id TEXT NOT NULL PRIMARY KEY DEFAULT (lower(hex(randomblob(8)))), label TEXT)`)
	resource.DatabaseID = true
	created := &token{Label: "first"}

	//WHEN: a token is created.
	if err := adapter.Create(context.Background(), resource, created); err != nil {
		t.Fatalf("creating: %v", err)
	}

	//THEN: its ID finds it again.
	if _, err := adapter.GetByID(context.Background(), resource, created.ID); created.ID == "" || err != nil {
		t.Fatalf("got ID %q and error %v", created.ID, err)
	}
}

type tiny struct {
	ID    int8   `db:"id"`
	Label string `db:"label"`
}

type counter struct {
	ID    uint   `db:"id"`
	Label string `db:"label"`
}

// TestCreateKeepsNothingWhenTheKeyDoesNotFit checks that a number too large or
// too small for the record's key is reported and the record is not stored.
func TestCreateKeepsNothingWhenTheKeyDoesNotFit(t *testing.T) {
	cases := map[string]struct {
		model    any
		table    string
		existing int
	}{
		"past the largest int8": {&tiny{}, "tinies", 127},
		"negative for uint":     {&counter{}, "counters", -5},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a table whose next number the key cannot hold.
			adapter, resource := newResource(t, tc.model, fmt.Sprintf(
				"CREATE TABLE %[1]s (id INTEGER PRIMARY KEY, label TEXT); INSERT INTO %[1]s (id) VALUES (%[2]d)",
				tc.table, tc.existing))
			resource.TableName = tc.table

			//WHEN: a record is created.
			err := adapter.Create(context.Background(), resource, tc.model)

			//THEN: it fails and only the earlier record remains.
			count, countErr := adapter.Count(context.Background(), resource, nil)
			if err == nil || countErr != nil || count != 1 {
				t.Fatalf("got error %v and %d records (%v)", err, count, countErr)
			}
		})
	}
}

// TestCreateKeepsNothingWithoutAKey checks that no record is left behind when
// the database was meant to choose its key and did not.
func TestCreateKeepsNothingWithoutAKey(t *testing.T) {
	//GIVEN: a table whose key has no default after all.
	adapter, resource := newResource(t, &token{}, `CREATE TABLE tokens (id TEXT PRIMARY KEY, label TEXT)`)
	resource.DatabaseID = true

	//WHEN: a token is created.
	err := adapter.Create(context.Background(), resource, &token{Label: "first"})

	//THEN: it fails and nothing is stored.
	count, countErr := adapter.Count(context.Background(), resource, nil)
	if err == nil || countErr != nil || count != 0 {
		t.Fatalf("got error %v and %d records (%v)", err, count, countErr)
	}
}

func newContacts(t *testing.T) (*Adapter, *core.Resource) {
	t.Helper()
	return newResource(t, &contact{}, `CREATE TABLE contacts (id INTEGER PRIMARY KEY, displayName TEXT NOT NULL)`)
}

func newResource(t *testing.T, model any, schema string) (*Adapter, *core.Resource) {
	t.Helper()
	db, err := setupTestDB()
	if err != nil {
		t.Fatalf("setting up database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("creating table: %v", err)
	}

	adapter := New(db)
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(model)
	name := reflect.TypeOf(model).Elem().Name()
	resource, ok := admin.GetResource(name)
	if !ok {
		t.Fatalf("%s resource is not registered", name)
	}
	return adapter, resource
}
