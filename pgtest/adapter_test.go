// Package pgtest runs the SQL adapter against a real Postgres server. It is a
// module of its own so that the driver stays out of the library's dependencies.
package pgtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
	"github.com/preslavrachev/backoffice/ui"
)

const dsnVariable = "BACKOFFICE_POSTGRES_DSN"

// Account has a column named after a reserved word to exercise quoting.
type Account struct {
	ID     uint   `db:"id"`
	Name   string `db:"name"`
	Order  int    `db:"order"`
	Active bool   `db:"active"`
}

// Ticket holds a uuid column as a plain Go string.
type Ticket struct {
	ID        uint   `db:"id"`
	Reference string `db:"reference"`
}

// TestPostgresStoresRecords checks that a record can be created, read, changed
// and removed on Postgres, even when a column is named after a reserved word.
func TestPostgresStoresRecords(t *testing.T) {
	//GIVEN: an empty accounts table.
	adapter, resource := newAccounts(t)
	ctx := context.Background()

	//WHEN: an account is created and then renamed.
	if err := adapter.Create(ctx, resource, &Account{Name: "Workshop", Order: 3, Active: true}); err != nil {
		t.Fatalf("creating: %v", err)
	}
	if err := adapter.Update(ctx, resource, uint(1), &Account{Name: "Studio"}); err != nil {
		t.Fatalf("updating: %v", err)
	}

	//THEN: it is stored with the new name, and can be deleted.
	item, err := adapter.GetByID(ctx, resource, uint(1))
	if err != nil {
		t.Fatalf("getting: %v", err)
	}
	if got, want := *item.(*Account), (Account{ID: 1, Name: "Studio", Order: 3, Active: true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if err := adapter.Delete(ctx, resource, uint(1)); err != nil {
		t.Fatalf("deleting: %v", err)
	}
	count, err := adapter.Count(ctx, resource, nil)
	if err != nil {
		t.Fatalf("counting: %v", err)
	}
	if count != 0 {
		t.Fatalf("got %d accounts, want 0", count)
	}
}

// TestPostgresFiltersByTextValues checks that filters arriving as text, as they
// do from a web address, match number and yes/no columns.
func TestPostgresFiltersByTextValues(t *testing.T) {
	//GIVEN: three accounts, two of them active with order 2.
	adapter, resource := newAccounts(t,
		Account{Name: "first", Order: 2, Active: true},
		Account{Name: "second", Order: 2, Active: true},
		Account{Name: "third", Order: 5},
	)
	ctx := context.Background()
	filters := map[string]any{"Order": "2", "active": "true"}

	//WHEN: they are filtered and sorted by name, one per page.
	query := core.NewQuery().WithFilters(filters).WithSort("Name", core.SortDesc).WithPagination(1, 1)
	result, err := adapter.Find(ctx, resource, query)
	if err != nil {
		t.Fatalf("finding: %v", err)
	}
	all, err := adapter.GetAll(ctx, resource, filters)
	if err != nil {
		t.Fatalf("getting all: %v", err)
	}

	//THEN: the two matches are counted and the second page holds "first".
	if result.TotalCount != 2 || len(all) != 2 {
		t.Fatalf("got %d counted and %d listed, want 2", result.TotalCount, len(all))
	}
	if len(result.Items) != 1 || result.Items[0].(*Account).Name != "first" {
		t.Fatalf("got page %v, want only %q", result.Items, "first")
	}
}

// TestPostgresSearchIgnoresCase checks that searching finds a record whatever
// capital letters were typed.
func TestPostgresSearchIgnoresCase(t *testing.T) {
	//GIVEN: an account called "Community Workshop".
	adapter, resource := newAccounts(t, Account{Name: "Community Workshop"})

	//WHEN: it is searched for in capitals.
	found, err := adapter.Search(context.Background(), resource, "WORKSHOP")

	//THEN: the account is found.
	if err != nil {
		t.Fatalf("searching: %v", err)
	}
	if len(found) != 1 {
		t.Fatalf("got %d accounts, want 1", len(found))
	}
}

// TestPostgresSearchesNonTextColumns checks that search still works when a
// text field of the app is stored in a database column that is not text.
func TestPostgresSearchesNonTextColumns(t *testing.T) {
	//GIVEN: a ticket whose searchable reference is kept in a uuid column.
	db := openSchema(t)
	if _, err := db.Exec(`
		CREATE TABLE tickets (id serial PRIMARY KEY, reference uuid NOT NULL);
		INSERT INTO tickets (reference) VALUES ('3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b13');
	`); err != nil {
		t.Fatalf("creating table: %v", err)
	}
	adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Ticket{}).
		WithField("Reference", func(f *core.FieldBuilder) { f.Searchable(true) })
	resource, ok := admin.GetResource("Ticket")
	if !ok {
		t.Fatal("ticket resource is not registered")
	}

	//WHEN: part of the reference is searched for in capitals.
	found, err := adapter.Search(context.Background(), resource, "9D4E")

	//THEN: the ticket is found.
	if err != nil {
		t.Fatalf("searching: %v", err)
	}
	if len(found) != 1 {
		t.Fatalf("got %d tickets, want 1", len(found))
	}
}

// TestPostgresAdminPages checks that the list, detail and edit pages of the
// admin panel work on top of Postgres.
func TestPostgresAdminPages(t *testing.T) {
	//GIVEN: an admin panel holding one account.
	adapter, resource := newAccounts(t, Account{Name: "Community Workshop", Order: 7})
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Account{}).
		WithField("Name", func(f *core.FieldBuilder) {}).
		WithField("Order", func(f *core.FieldBuilder) {})
	handler := ui.Handler(admin, "/admin")

	paths := []string{
		"/admin/" + resource.Name + "?sort=Name&direction=desc&Order=7",
		"/admin/" + resource.Name + "/1",
		"/admin/" + resource.Name + "/1/edit",
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			//WHEN: the page is opened.
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))

			//THEN: it shows the account.
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Community Workshop") {
				t.Fatalf("got status %d without the account", response.Code)
			}
		})
	}
}

// newAccounts returns a Postgres adapter over an accounts table in a schema of
// its own, which is dropped when the test ends.
func newAccounts(t *testing.T, accounts ...Account) (*sqladapter.Adapter, *core.Resource) {
	t.Helper()
	db := openSchema(t)

	if _, err := db.Exec(`CREATE TABLE accounts (
		id serial PRIMARY KEY,
		name text NOT NULL,
		"order" integer NOT NULL,
		active boolean NOT NULL
	)`); err != nil {
		t.Fatalf("creating table: %v", err)
	}

	adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Account{}).
		WithField("Name", func(f *core.FieldBuilder) { f.Searchable(true) })
	resource, ok := admin.GetResource("Account")
	if !ok {
		t.Fatal("account resource is not registered")
	}

	for _, account := range accounts {
		if err := adapter.Create(context.Background(), resource, &account); err != nil {
			t.Fatalf("creating account: %v", err)
		}
	}
	return adapter, resource
}

// openSchema connects to the server named by the environment, inside a new
// schema, and skips the test when no server is configured.
func openSchema(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv(dsnVariable)
	if dsn == "" {
		t.Skipf("%s is not set", dsnVariable)
	}

	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parsing %s: %v", dsnVariable, err)
	}
	schema := fmt.Sprintf("backoffice_test_%d", time.Now().UnixNano())
	config.RuntimeParams["search_path"] = schema

	db := stdlib.OpenDB(*config)
	t.Cleanup(func() { db.Close() })

	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatalf("creating schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("dropping schema: %v", err)
		}
	})
	return db
}
