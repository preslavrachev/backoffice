package pgtest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type Topic struct {
	ID   uuid.UUID `db:"id"`
	Name string    `db:"name"`
}

// TestPostgresFollowsJoinTables checks that records keyed by uuid can be
// listed, searched, attached and detached on Postgres.
func TestPostgresFollowsJoinTables(t *testing.T) {
	//GIVEN: two topics, neither linked to the owner yet.
	db := openSchema(t)
	owner, golang, rust := uuid.New(), uuid.New(), uuid.New()
	if _, err := db.Exec(`
		CREATE TABLE topics (id uuid PRIMARY KEY, name text NOT NULL);
		CREATE TABLE owner_topics (owner_id uuid, topic_id uuid, PRIMARY KEY (owner_id, topic_id));
	`); err != nil {
		t.Fatalf("creating tables: %v", err)
	}
	if _, err := db.Exec("INSERT INTO topics VALUES ($1, 'Golang'), ($2, 'Rust')", golang, rust); err != nil {
		t.Fatalf("seeding: %v", err)
	}
	adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Topic{})
	topics, _ := admin.GetResource("Topic")
	link := core.Link{
		Related: topics,
		Join:    core.Join{Table: "owner_topics", OwnerColumn: "owner_id", RelatedColumn: "topic_id"},
		OwnerID: owner,
	}
	ctx := context.Background()
	names := func(items []any, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("reading topics: %v", err)
		}
		var result string
		for _, item := range items {
			result += item.(*Topic).Name + ";"
		}
		return result
	}
	lookup := core.Lookup{Term: "GO", Fields: []string{"Name"}, Limit: 5}

	//WHEN: one is found by search and attached twice.
	found := names(adapter.Attachable(ctx, link, lookup))
	for range 2 {
		if err := adapter.Attach(ctx, link, golang); err != nil {
			t.Fatalf("attaching: %v", err)
		}
	}

	//THEN: it is linked once and no longer offered.
	var rows int
	if err := db.QueryRow("SELECT COUNT(*) FROM owner_topics").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("got %d links (%v)", rows, err)
	}
	if linked, offered := names(adapter.Related(ctx, link)), names(adapter.Attachable(ctx, link, lookup)); found != "Golang;" || linked != "Golang;" || offered != "" {
		t.Fatalf("got found %q, linked %q, offered %q", found, linked, offered)
	}

	//WHEN: it is detached.
	if err := adapter.Detach(ctx, link, golang); err != nil {
		t.Fatalf("detaching: %v", err)
	}

	//THEN: nothing is linked and the topic remains.
	remaining := names(adapter.Attachable(ctx, link, core.Lookup{Fields: []string{"Name"}, Limit: 5}))
	if linked := names(adapter.Related(ctx, link)); linked != "" || remaining != "Golang;Rust;" {
		t.Fatalf("got linked %q and remaining %q", linked, remaining)
	}
}
