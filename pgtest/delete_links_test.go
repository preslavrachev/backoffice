package pgtest

import (
	"context"
	"database/sql"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type Article struct {
	ID    int    `db:"id"`
	Title string `db:"title"`
}

type Tag struct {
	ID   int    `db:"id"`
	Name string `db:"name"`
}

// TestPostgresDeletesARecordThatStillHasLinks checks that deleting a record
// removes its links to related records, and keeps those related records.
func TestPostgresDeletesARecordThatStillHasLinks(t *testing.T) {
	//GIVEN: an article linked to two tags, through a join table whose
	// foreign keys do not cascade.
	db := openSchema(t)
	if _, err := db.Exec(`
		CREATE TABLE articles (id integer PRIMARY KEY, title text NOT NULL);
		CREATE TABLE tags (id integer PRIMARY KEY, name text NOT NULL);
		CREATE TABLE article_tags (
			article_id integer REFERENCES articles (id),
			tag_id integer REFERENCES tags (id),
			PRIMARY KEY (article_id, tag_id));
		INSERT INTO articles VALUES (1, 'First'), (2, 'Second');
		INSERT INTO tags VALUES (1, 'go'), (2, 'sql');
		INSERT INTO article_tags VALUES (1, 1), (1, 2), (2, 1);
	`); err != nil {
		t.Fatalf("preparing tables: %v", err)
	}
	adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Tag{})
	admin.RegisterResource(&Article{}).
		WithManyToManyField("Tags", "Tag", func(r *core.RelationshipBuilder) {
			r.Through("article_tags", "article_id", "tag_id")
		})
	articles, _ := admin.GetResource("Article")

	//WHEN: the first article is deleted.
	err := adapter.Delete(context.Background(), articles, 1)

	//THEN: it succeeds, its links are gone, and the tags and the other
	// article's link remain.
	if err != nil {
		t.Fatalf("deleting: %v", err)
	}
	count := func(table, where string) int {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE " + where).Scan(&n); err != nil {
			t.Fatalf("counting %s: %v", table, err)
		}
		return n
	}
	if got := count("articles", "id = 1"); got != 0 {
		t.Errorf("article still there")
	}
	if got := count("article_tags", "article_id = 1"); got != 0 {
		t.Errorf("got %d links left for the deleted article", got)
	}
	if got := count("article_tags", "article_id = 2"); got != 1 {
		t.Errorf("got %d links for the other article, want 1", got)
	}
	if got := count("tags", "true"); got != 2 {
		t.Errorf("got %d tags, want 2", got)
	}
}

// TestPostgresDeleteKeepsLinksWhenTheRecordCannotGo checks that a delete the
// database refuses leaves the record and all its links as they were.
func TestPostgresDeleteKeepsLinksWhenTheRecordCannotGo(t *testing.T) {
	//GIVEN: an article with two links that is also referenced by a comment
	// whose foreign key does not cascade.
	db := openSchema(t)
	if _, err := db.Exec(`
		CREATE TABLE articles (id integer PRIMARY KEY, title text NOT NULL);
		CREATE TABLE tags (id integer PRIMARY KEY, name text NOT NULL);
		CREATE TABLE article_tags (
			article_id integer REFERENCES articles (id),
			tag_id integer REFERENCES tags (id),
			PRIMARY KEY (article_id, tag_id));
		CREATE TABLE comments (id integer PRIMARY KEY, article_id integer REFERENCES articles (id));
		INSERT INTO articles VALUES (1, 'First');
		INSERT INTO tags VALUES (1, 'go'), (2, 'sql');
		INSERT INTO article_tags VALUES (1, 1), (1, 2);
		INSERT INTO comments VALUES (1, 1);
	`); err != nil {
		t.Fatalf("preparing tables: %v", err)
	}
	adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Tag{})
	admin.RegisterResource(&Article{}).
		WithManyToManyField("Tags", "Tag", func(r *core.RelationshipBuilder) {
			r.Through("article_tags", "article_id", "tag_id")
		})
	articles, _ := admin.GetResource("Article")

	//WHEN: the article is deleted and the database refuses.
	err := adapter.Delete(context.Background(), articles, 1)

	//THEN: the delete fails and the article and both links are still there.
	if err == nil {
		t.Fatal("delete unexpectedly succeeded")
	}
	if got := countRows(t, db, "articles"); got != 1 {
		t.Errorf("got %d articles, want 1", got)
	}
	if got := countRows(t, db, "article_tags"); got != 2 {
		t.Errorf("got %d links, want 2", got)
	}
}

// TestPostgresDeletesARelatedRecordThatDeclaresTheReverseRelation checks that
// a record on the other side of a join table can be deleted when it lists the
// same table with the columns swapped.
func TestPostgresDeletesARelatedRecordThatDeclaresTheReverseRelation(t *testing.T) {
	//GIVEN: a tag linked to two articles, and both resources declaring the
	// relation over the same join table.
	db := openSchema(t)
	if _, err := db.Exec(`
		CREATE TABLE articles (id integer PRIMARY KEY, title text NOT NULL);
		CREATE TABLE tags (id integer PRIMARY KEY, name text NOT NULL);
		CREATE TABLE article_tags (
			article_id integer REFERENCES articles (id),
			tag_id integer REFERENCES tags (id),
			PRIMARY KEY (article_id, tag_id));
		INSERT INTO articles VALUES (1, 'First'), (2, 'Second');
		INSERT INTO tags VALUES (1, 'go'), (2, 'sql');
		INSERT INTO article_tags VALUES (1, 1), (2, 1), (1, 2);
	`); err != nil {
		t.Fatalf("preparing tables: %v", err)
	}
	adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Article{}).
		WithManyToManyField("Tags", "Tag", func(r *core.RelationshipBuilder) {
			r.Through("article_tags", "article_id", "tag_id")
		})
	admin.RegisterResource(&Tag{}).
		WithManyToManyField("Articles", "Article", func(r *core.RelationshipBuilder) {
			r.Through("article_tags", "tag_id", "article_id")
		})
	tags, _ := admin.GetResource("Tag")

	//WHEN: the first tag is deleted.
	err := adapter.Delete(context.Background(), tags, 1)

	//THEN: it succeeds, its links go, and the articles and other links stay.
	if err != nil {
		t.Fatalf("deleting: %v", err)
	}
	if got := countRows(t, db, "tags"); got != 1 {
		t.Errorf("got %d tags, want 1", got)
	}
	if got := countRows(t, db, "article_tags"); got != 1 {
		t.Errorf("got %d links, want 1", got)
	}
	if got := countRows(t, db, "articles"); got != 2 {
		t.Errorf("got %d articles, want 2", got)
	}
}

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("counting %s: %v", table, err)
	}
	return n
}
