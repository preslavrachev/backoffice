package sql

import (
	"context"
	"errors"
	"testing"

	"github.com/preslavrachev/backoffice/core"
)

// TestFindRejectsKeysThatAreNotModelFields checks that text taken from a URL
// cannot reach the database as a filter or sort expression.
func TestFindRejectsKeysThatAreNotModelFields(t *testing.T) {
	//GIVEN: a users table and keys that are SQL rather than field names.
	db, err := setupTestDB()
	if err != nil {
		t.Fatalf("setting up database: %v", err)
	}
	defer db.Close()
	adapter := New(db)
	resource := createTestResource()

	queries := map[string]*core.Query{
		"filter": core.NewQuery().WithFilters(map[string]any{"(select/**/1)=1/**/or/**/1": "1"}),
		"sort":   core.NewQuery().WithSort("(select/**/name/**/from/**/test_users)", core.SortAsc),
	}

	for name, query := range queries {
		t.Run(name, func(t *testing.T) {
			//WHEN: records are listed with that key.
			_, err := adapter.Find(context.Background(), resource, query)

			//THEN: the key is refused.
			if !errors.Is(err, ErrUnknownField) {
				t.Fatalf("got error %v, want ErrUnknownField", err)
			}
		})
	}
}

// TestFindAcceptsFieldAndColumnNames checks that a record can be filtered by
// its Go field name as well as by its database column name.
func TestFindAcceptsFieldAndColumnNames(t *testing.T) {
	//GIVEN: a user called Alice.
	db, err := setupTestDB()
	if err != nil {
		t.Fatalf("setting up database: %v", err)
	}
	defer db.Close()
	if err := seedTestData(db); err != nil {
		t.Fatalf("seeding: %v", err)
	}
	adapter := New(db)
	resource := createTestResource()

	for _, key := range []string{"Name", "name"} {
		t.Run(key, func(t *testing.T) {
			//WHEN: users are filtered by that key.
			result, err := adapter.Find(context.Background(), resource, core.NewQuery().WithFilters(map[string]any{key: "Alice"}))

			//THEN: only Alice is found.
			if err != nil {
				t.Fatalf("finding: %v", err)
			}
			if result.TotalCount != 1 {
				t.Fatalf("got %d records, want 1", result.TotalCount)
			}
		})
	}
}
