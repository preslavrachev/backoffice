package ui

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type Post struct {
	ID    uint   `db:"id"`
	Title string `db:"title"`
}

type Label struct {
	Code string `db:"code,primary"`
	Name string `db:"name"`
}

const labelsPath = "/admin/api/Post/1/links/Labels"

// TestDetailPageLoadsEachRelation checks that the record's page asks for the
// relation panel, and that the panel lists only what is linked.
func TestDetailPageLoadsEachRelation(t *testing.T) {
	//GIVEN: a post with one of two labels.
	panel := newLinks(t)

	//WHEN: its page and then the panel are opened.
	detail := panel.get(t, "/admin/Post/1").body
	relation := panel.get(t, labelsPath).body

	//THEN: the label is linked and the other one is only offered.
	if !strings.Contains(detail, `hx-get="`+labelsPath+`"`) {
		t.Fatal("detail page does not load the relation")
	}
	linked, offered, _ := strings.Cut(relation, `data-pw="links-search"`)
	if !strings.Contains(linked, "Urgent") || strings.Contains(linked, "Later") {
		t.Fatalf("got linked part %s", linked)
	}
	if !strings.Contains(offered, "Later") || strings.Contains(offered, "Urgent") {
		t.Fatalf("got picker %s", offered)
	}
}

// TestAttachLinksOnce checks that attaching a record adds one link, however
// often it is repeated.
func TestAttachLinksOnce(t *testing.T) {
	//GIVEN: a post with one label.
	panel := newLinks(t)

	//WHEN: another label is attached twice.
	first := panel.send(t, http.MethodPost, labelsPath, url.Values{"related_id": {"later"}}, panel.token)
	second := panel.send(t, http.MethodPost, labelsPath, url.Values{"related_id": {"later"}}, panel.token)

	//THEN: there is one link for it.
	if first.status != http.StatusOK || second.status != http.StatusOK {
		t.Fatalf("got statuses %d and %d", first.status, second.status)
	}
	if got := panel.links(t); got != "1:later,1:urgent,2:urgent" {
		t.Fatalf("got links %s", got)
	}
}

// TestAttachNeedsAnExistingRecord checks that no link to nothing is created.
func TestAttachNeedsAnExistingRecord(t *testing.T) {
	cases := map[string]struct{ path, related string }{
		"unknown label": {labelsPath, "missing"},
		"unknown post":  {"/admin/api/Post/9/links/Labels", "later"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a post with one label.
			panel := newLinks(t)

			//WHEN: the attach names a record that is not there.
			response := panel.send(t, http.MethodPost, tc.path, url.Values{"related_id": {tc.related}}, panel.token)

			//THEN: it is refused and no link is added.
			if response.status != http.StatusNotFound || panel.links(t) != "1:urgent,2:urgent" {
				t.Fatalf("got status %d and links %s", response.status, panel.links(t))
			}
		})
	}
}

// TestDetachRemovesOnlyTheLink checks that detaching keeps the record and its
// links to others.
func TestDetachRemovesOnlyTheLink(t *testing.T) {
	//GIVEN: two posts sharing a label.
	panel := newLinks(t)

	//WHEN: the label is detached from the first post.
	response := panel.send(t, http.MethodDelete, labelsPath+"/urgent", nil, panel.token)

	//THEN: only that link is gone.
	if response.status != http.StatusOK || panel.links(t) != "2:urgent" {
		t.Fatalf("got status %d and links %s", response.status, panel.links(t))
	}
	var labels int
	if err := panel.db.QueryRow("SELECT COUNT(*) FROM labels WHERE code = 'urgent'").Scan(&labels); err != nil || labels != 1 {
		t.Fatalf("label is gone (error %v)", err)
	}
}

// TestLinksWorkWithAwkwardIDs checks that an ID with a slash or space can be
// attached and detached.
func TestLinksWorkWithAwkwardIDs(t *testing.T) {
	//GIVEN: a label whose code would break an address.
	panel := newLinks(t)
	const code = "a b/c?d"
	panel.exec(t, "INSERT INTO labels VALUES ('a b/c?d', 'Odd')")

	//WHEN: it is attached and then detached through the panel's own addresses.
	attached := panel.send(t, http.MethodPost, labelsPath, url.Values{"related_id": {code}}, panel.token)
	detached := panel.send(t, http.MethodDelete, labelsPath+"/"+url.PathEscape(code), nil, panel.token)

	//THEN: both succeed and the link is gone.
	if !strings.Contains(attached.body, `hx-delete="`+labelsPath+"/"+url.PathEscape(code)+`"`) {
		t.Fatalf("panel has no detach address: %s", attached.body)
	}
	if detached.status != http.StatusOK || panel.links(t) != "1:urgent,2:urgent" {
		t.Fatalf("got status %d and links %s", detached.status, panel.links(t))
	}
}

// TestPickerSearchesAndIsCapped checks that the picker finds records by name
// and never lists more than a screenful.
func TestPickerSearchesAndIsCapped(t *testing.T) {
	//GIVEN: many more labels than the picker shows.
	panel := newLinks(t)
	for i := range maxLinkOptions + 5 {
		panel.exec(t, fmt.Sprintf("INSERT INTO labels VALUES ('bulk-%02d', 'Bulk %02d')", i, i))
	}

	//WHEN: the picker is opened without and with a search.
	all := panel.get(t, labelsPath+"/options").body
	found := panel.get(t, labelsPath+"/options?q=lat").body
	none := panel.get(t, labelsPath+"/options?q=urg").body

	//THEN: it is capped, finds matches and skips what is already linked.
	if got := strings.Count(all, `data-pw="links-option"`); got != maxLinkOptions {
		t.Fatalf("got %d options, want %d", got, maxLinkOptions)
	}
	if strings.Count(found, `data-pw="links-option"`) != 1 || !strings.Contains(found, "Later") {
		t.Fatalf("got search result %s", found)
	}
	if strings.Contains(none, `data-pw="links-option"`) {
		t.Fatalf("linked label offered again: %s", none)
	}
}

// TestLinkChangesAreGuarded checks that links cannot be changed without the
// token, or on a read-only resource.
func TestLinkChangesAreGuarded(t *testing.T) {
	cases := map[string]struct {
		readOnly bool
		token    bool
	}{
		"missing token": {readOnly: false, token: false},
		"read-only":     {readOnly: true, token: true},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a post with one label.
			panel := newLinks(t, func(options *linkOptionsForTest) { options.readOnly = tc.readOnly })
			token := ""
			if tc.token {
				token = panel.token
			}

			//WHEN: a label is attached and another detached.
			attached := panel.send(t, http.MethodPost, labelsPath, url.Values{"related_id": {"later"}}, token)
			detached := panel.send(t, http.MethodDelete, labelsPath+"/urgent", nil, token)

			//THEN: both are refused and nothing changes.
			if attached.status != http.StatusForbidden || detached.status != http.StatusForbidden {
				t.Fatalf("got statuses %d and %d", attached.status, detached.status)
			}
			if got := panel.links(t); got != "1:urgent,2:urgent" {
				t.Fatalf("got links %s", got)
			}
		})
	}
}

// TestRelationSaysWhatIsMissing checks that a relation which cannot work
// explains why instead of failing.
func TestRelationSaysWhatIsMissing(t *testing.T) {
	cases := map[string]struct {
		setUp   func(*linkOptionsForTest)
		message string
	}{
		"no join table": {
			func(o *linkOptionsForTest) { o.through = false },
			"set one with Through",
		},
		"unknown resource": {
			func(o *linkOptionsForTest) { o.related = "Badge" },
			"Badge is not a registered resource",
		},
		"adapter without support": {
			func(o *linkOptionsForTest) {
				o.wrap = func(a core.Adapter) core.Adapter { return struct{ core.Adapter }{a} }
			},
			"does not support many-to-many",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a relation missing something.
			panel := newLinks(t, tc.setUp)

			//WHEN: its panel is opened.
			response := panel.get(t, labelsPath)

			//THEN: the panel says what.
			if response.status != http.StatusOK || !strings.Contains(response.body, tc.message) {
				t.Fatalf("got status %d: %s", response.status, response.body)
			}
		})
	}
}

type Sticker struct {
	Code    string `db:"code,primary"`
	Caption string `db:"-"`
}

// TestPickerSearchesByIDWithoutASearchableColumn checks that a related record
// with no column to search can still be listed and found by its ID.
func TestPickerSearchesByIDWithoutASearchableColumn(t *testing.T) {
	//GIVEN: stickers whose shown name is not stored.
	panel := newLinks(t, func(o *linkOptionsForTest) { o.related, o.display = "Sticker", "Caption" })
	panel.exec(t, `CREATE TABLE stickers (code TEXT PRIMARY KEY); INSERT INTO stickers VALUES ('star'), ('moon')`)

	//WHEN: the panel is opened and searched.
	opened := panel.get(t, labelsPath)
	found := panel.get(t, labelsPath+"/options?q=sta").body

	//THEN: stickers are offered by their ID.
	if opened.status != http.StatusOK || strings.Count(opened.body, `data-pw="links-option"`) != 2 {
		t.Fatalf("got status %d: %s", opened.status, opened.body)
	}
	if strings.Count(found, `data-pw="links-option"`) != 1 || !strings.Contains(found, "star") {
		t.Fatalf("got search result %s", found)
	}
}

type linkOptionsForTest struct {
	readOnly bool
	through  bool
	related  string
	display  string
	wrap     func(core.Adapter) core.Adapter
}

type linksPanelFixture struct {
	*browser
	db    *sql.DB
	token string
}

func (p *linksPanelFixture) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := p.db.Exec(query); err != nil {
		t.Fatalf("running statement: %v", err)
	}
}

// links lists the join table as post:label pairs.
func (p *linksPanelFixture) links(t *testing.T) string {
	t.Helper()
	var links string
	query := `SELECT group_concat(pair) FROM (SELECT post_id || ':' || label_code AS pair FROM post_labels ORDER BY 1)`
	if err := p.db.QueryRow(query).Scan(&links); err != nil {
		t.Fatalf("reading links: %v", err)
	}
	return links
}

func newLinks(t *testing.T, setUp ...func(*linkOptionsForTest)) *linksPanelFixture {
	t.Helper()
	options := &linkOptionsForTest{through: true, related: "Label", wrap: func(a core.Adapter) core.Adapter { return a }}
	for _, apply := range setUp {
		apply(options)
	}

	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	fixture := &linksPanelFixture{db: db}
	fixture.exec(t, `
		CREATE TABLE posts (id INTEGER PRIMARY KEY, title TEXT NOT NULL);
		CREATE TABLE labels (code TEXT NOT NULL PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE post_labels (post_id INTEGER, label_code TEXT, PRIMARY KEY (post_id, label_code));
		INSERT INTO posts VALUES (1, 'First'), (2, 'Second');
		INSERT INTO labels VALUES ('urgent', 'Urgent'), ('later', 'Later');
		INSERT INTO post_labels VALUES (1, 'urgent'), (2, 'urgent');
	`)

	admin := core.New(options.wrap(sqladapter.New(db)), auth.WithNoAuth())
	posts := admin.RegisterResource(&Post{}).
		WithField("Title", func(*core.FieldBuilder) {}).
		WithManyToManyField("Labels", options.related, func(r *core.RelationshipBuilder) {
			if options.through {
				r.Through("post_labels", "post_id", "label_code")
			}
			if options.display != "" {
				r.DisplayField(options.display)
			}
		})
	if options.readOnly {
		posts.ReadOnly(true)
	}
	admin.RegisterResource(&Label{}).WithField("Name", func(*core.FieldBuilder) {})
	admin.RegisterResource(&Sticker{})

	server := httptest.NewServer(Handler(admin, "/admin"))
	t.Cleanup(server.Close)
	fixture.browser = newBrowser(t, server.URL)
	fixture.token = headerToken(t, fixture.get(t, "/admin/Post").body)
	return fixture
}
