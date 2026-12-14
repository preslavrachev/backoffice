package ui

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

const mountPoint = "/backoffice"

var addressPattern = regexp.MustCompile(`(href|action|hx-get|hx-post|hx-delete)="(/[^"]*)"`)

// TestEveryAddressFollowsTheMountPoint checks that a panel mounted elsewhere
// than /admin only links to itself, and that its links lead somewhere.
func TestEveryAddressFollowsTheMountPoint(t *testing.T) {
	//GIVEN: a panel mounted at /backoffice.
	panel := newMounted(t, auth.WithNoAuth())

	pages := []string{
		"/", "/Post", "/Post?limit=1", "/Post/new", "/Post/1", "/Post/1/edit",
		"/api/Post/new", "/api/Post/1/edit", "/api/Post/1/links/Labels",
		"/api/Post/1/action?action_id=invite", "/pages/tools",
	}

	for _, path := range pages {
		//WHEN: a page is opened and its GET addresses are followed.
		response := panel.get(t, mountPoint+path)
		if response.status != http.StatusOK {
			t.Fatalf("got status %d for %q", response.status, path)
		}
		addresses := addressPattern.FindAllStringSubmatch(response.body, -1)

		//THEN: every address is inside the mount point and exists.
		for _, address := range addresses {
			target := html.UnescapeString(address[2])
			if target != mountPoint && !strings.HasPrefix(target, mountPoint+"/") {
				t.Errorf("%q links outside the panel: %s", path, target)
				continue
			}
			// The fixture's unsupported actions fail to open on purpose
			broken := strings.HasSuffix(target, "action_id=embed") || strings.HasSuffix(target, "action_id=schedule")
			if (address[1] == "href" || address[1] == "hx-get") && !broken {
				if status := panel.get(t, target).status; status >= http.StatusBadRequest {
					t.Errorf("%q links to %s, which answers %d", path, target, status)
				}
			}
		}
	}
}

// TestSavingStaysInsideTheMountPoint checks that redirects after creating,
// editing and deleting point into the panel.
func TestSavingStaysInsideTheMountPoint(t *testing.T) {
	//GIVEN: a panel mounted at /backoffice.
	panel := newMounted(t, auth.WithNoAuth())

	//WHEN: a post is created, edited and deleted.
	created := panel.submit(t, "/Post", url.Values{"Title": {"Third"}})
	edited := panel.submit(t, "/Post/1/edit", url.Values{"_method": {"PUT"}, "Title": {"Changed"}})
	deleted := panel.submit(t, "/Post/1", url.Values{"_method": {"DELETE"}})

	//THEN: each redirect stays in the panel.
	got := []string{created.location, edited.location, deleted.location}
	want := []string{mountPoint + "/Post", mountPoint + "/Post/1", mountPoint + "/Post?success=delete&resource=Post"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got redirects %q", got)
	}
}

// TestLoginWorksAwayFromAdmin checks that signing in and out of a panel
// mounted elsewhere never leaves it.
func TestLoginWorksAwayFromAdmin(t *testing.T) {
	//GIVEN: a panel with a login, mounted at /backoffice.
	panel := newMounted(t, testLogin())

	//WHEN: a visitor asks for a list and is sent to sign in.
	turnedAway := panel.fresh(t).get(t, mountPoint+"/Post")
	visitor := panel.fresh(t)
	form := visitor.get(t, mountPoint+"/login")

	//THEN: the login page is part of the panel.
	if turnedAway.location != mountPoint+"/login?return="+mountPoint+"/Post" || form.status != http.StatusOK {
		t.Fatalf("got redirect %q and login status %d", turnedAway.location, form.status)
	}

	//WHEN: they sign in and out again.
	token := fieldToken(t, form.body)
	signedIn := visitor.send(t, http.MethodPost, mountPoint+"/login", url.Values{
		CSRFFieldName: {token}, "username": {"ada"}, "password": {"secret"},
	}, "")
	home := visitor.get(t, mountPoint+"/")
	signedOut := visitor.send(t, http.MethodPost, mountPoint+"/logout", nil, headerToken(t, home.body))

	//THEN: both lead back into the panel.
	if signedIn.location != mountPoint || signedOut.location != mountPoint {
		t.Fatalf("got redirects %q and %q", signedIn.location, signedOut.location)
	}
	if !strings.Contains(home.body, `action="`+mountPoint+`/logout"`) {
		t.Fatal("logout form points elsewhere")
	}
}

// TestInputActionRunsWithTheTypedInput checks that what was typed reaches the
// action as the declared struct, with the record's ID.
func TestInputActionRunsWithTheTypedInput(t *testing.T) {
	//GIVEN: a post with an invite action.
	panel := newMounted(t, auth.WithNoAuth())

	//WHEN: the form is submitted as a browser would.
	response := panel.submit(t, "/api/Post/1/action", url.Values{
		"action_id": {"invite"}, "Address": {"bo@example.com"}, "Copies": {"3"},
		"Urgent": {"true", "false"}, "Extra": {`{"note":"hi"}`},
	})

	//THEN: the action got the values and the pane closes.
	want := invite{Address: "bo@example.com", Copies: 3, Urgent: true, Extra: map[string]string{"note": "hi"}}
	if len(panel.invites) != 1 || fmt.Sprint(panel.invites[0]) != fmt.Sprint(want) || panel.invitedID != uint(1) {
		t.Fatalf("got %+v for ID %#v", panel.invites, panel.invitedID)
	}
	if response.status != http.StatusOK || response.body != "" || !strings.Contains(response.trigger, "success") {
		t.Fatalf("got status %d, body %q, trigger %q", response.status, response.body, response.trigger)
	}
}

// TestInputActionShowsWhatIsWrong checks that bad input comes back in the form
// with an explanation, without running the action.
func TestInputActionShowsWhatIsWrong(t *testing.T) {
	cases := map[string]struct{ address, copies, message string }{
		"validation":   {"nobody", "1", "Enter an email address"},
		"not a number": {"bo@example.com", "many", "Enter a number"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a post with an invite action.
			panel := newMounted(t, auth.WithNoAuth())

			//WHEN: the form is submitted with a mistake.
			response := panel.submit(t, "/api/Post/1/action", url.Values{
				"action_id": {"invite"}, "Address": {tc.address}, "Copies": {tc.copies},
			})

			//THEN: the form returns with the message and the typed values.
			if response.status != http.StatusOK || len(panel.invites) != 0 {
				t.Fatalf("got status %d and %d runs", response.status, len(panel.invites))
			}
			for _, expected := range []string{tc.message, `value="` + tc.address + `"`, `data-pw="action-form"`} {
				if !strings.Contains(response.body, expected) {
					t.Fatalf("form lacks %s", expected)
				}
			}
		})
	}
}

// TestInputActionRefusals checks the ways an input action does not run.
func TestInputActionRefusals(t *testing.T) {
	cases := map[string]struct {
		action string
		token  bool
		status int
	}{
		"missing token":   {"invite", false, http.StatusForbidden},
		"failing handler": {"fail", true, http.StatusInternalServerError},
		"unsupported":     {"schedule", true, http.StatusInternalServerError},
		"nil embedded":    {"embed", true, http.StatusInternalServerError},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a post with several actions.
			panel := newMounted(t, auth.WithNoAuth())
			token := ""
			if tc.token {
				token = panel.token
			}

			//WHEN: one is submitted.
			response := panel.send(t, http.MethodPost, mountPoint+"/api/Post/1/action",
				url.Values{"action_id": {tc.action}, "Address": {"bo@example.com"}}, token)

			//THEN: it is refused and nothing ran.
			if response.status != tc.status || len(panel.invites) != 0 {
				t.Fatalf("got status %d and %d runs", response.status, len(panel.invites))
			}
		})
	}
}

// TestCustomPageIsShownInsideThePanel checks that a page using RenderPage gets
// the layout, navigation and CSRF token, and is linked from other pages.
func TestCustomPageIsShownInsideThePanel(t *testing.T) {
	//GIVEN: a panel with a tools page.
	panel := newMounted(t, auth.WithNoAuth())

	//WHEN: the page and a list are opened.
	tools := panel.get(t, mountPoint+"/pages/tools").body
	list := panel.get(t, mountPoint+"/Post").body

	//THEN: the page is wrapped and the list links to it.
	field := `name="_csrf" value="` + panel.token + `"`
	for _, expected := range []string{"<!doctype html>", `data-pw="admin-nav"`, "<h2>Tools</h2>", field} {
		if !strings.Contains(tools, expected) {
			t.Fatalf("page lacks %s", expected)
		}
	}
	if headerToken(t, tools) != panel.token {
		t.Fatal("layout does not send the token with HTMX requests")
	}
	if !strings.Contains(list, `href="`+mountPoint+`/pages/tools"`) {
		t.Fatal("list does not link to the page")
	}
}

// TestCustomPageReceivesForms checks that a host page can read what its form
// sent, and only with the token.
func TestCustomPageReceivesForms(t *testing.T) {
	//GIVEN: a panel with a tools page.
	panel := newMounted(t, auth.WithNoAuth())

	//WHEN: its form is sent with the token in a field, and again without.
	accepted := panel.send(t, http.MethodPost, mountPoint+"/pages/tools",
		url.Values{CSRFFieldName: {panel.token}, "message": {"hello"}}, "")
	refused := panel.send(t, http.MethodPost, mountPoint+"/pages/tools", url.Values{"message": {"forged"}}, "")

	//THEN: only the first one reaches the page.
	if !strings.Contains(accepted.body, "Sent hello") || refused.status != http.StatusForbidden {
		t.Fatalf("got status %d and %d", accepted.status, refused.status)
	}
	if fmt.Sprint(panel.messages) != "[hello]" {
		t.Fatalf("page received %v", panel.messages)
	}
}

// TestCustomPageCookieKeepsTheFormWorking checks that a page setting its own
// cookie does not lose the one a first visitor needs to send the form.
func TestCustomPageCookieKeepsTheFormWorking(t *testing.T) {
	//GIVEN: a first-time visitor on a page that sets a cookie.
	panel := newMounted(t, auth.WithNoAuth())
	visitor := panel.fresh(t)
	form := visitor.get(t, mountPoint+"/pages/tools/cookie")

	//WHEN: they send the page's form.
	response := visitor.send(t, http.MethodPost, mountPoint+"/pages/tools",
		url.Values{CSRFFieldName: {fieldToken(t, form.body)}, "message": {"hello"}}, "")

	//THEN: it reaches the page.
	if response.status != http.StatusOK || fmt.Sprint(panel.messages) != "[hello]" {
		t.Fatalf("got status %d and messages %v", response.status, panel.messages)
	}
}

// TestCustomPageResponsesAreNotTouched checks that what a page writes itself
// arrives as written.
func TestCustomPageResponsesAreNotTouched(t *testing.T) {
	panel := newMounted(t, auth.WithNoAuth())
	cases := map[string]struct {
		status int
		body   string
	}{
		"text":     {http.StatusOK, "<script>alert(1)</script>"},
		"partial":  {http.StatusPartialContent, "<div>"},
		"json":     {http.StatusOK, `{"ok":true}`},
		"redirect": {http.StatusSeeOther, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a page writing its own response.

			//WHEN: it is asked for.
			response := panel.get(t, mountPoint+"/pages/tools/"+name)

			//THEN: it arrives unchanged.
			if response.status != tc.status || response.body != tc.body {
				t.Fatalf("got status %d and body %q", response.status, response.body)
			}
		})
	}
}

// TestCustomPageNeedsLogin checks that host pages are protected like the rest.
func TestCustomPageNeedsLogin(t *testing.T) {
	//GIVEN: a panel with a login.
	panel := newMounted(t, testLogin())

	//WHEN: a visitor opens the tools page.
	response := panel.get(t, mountPoint+"/pages/tools")

	//THEN: they are sent to sign in.
	if response.status != http.StatusSeeOther || !strings.HasPrefix(response.location, mountPoint+"/login") {
		t.Fatalf("got status %d to %q", response.status, response.location)
	}
}

type invite struct {
	Address string
	Copies  int
	Urgent  bool
	Extra   map[string]string
}

func (i *invite) Validate() error {
	if !strings.Contains(i.Address, "@") {
		return errors.New("Enter an email address")
	}
	return nil
}

// Base is exported so that its fields are promoted when it is embedded.
type Base struct{ Address string }

var toolsForm = templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
	if _, err := io.WriteString(w, `<h2>Tools</h2><form method="post">`); err != nil {
		return err
	}
	if err := CSRFField().Render(ctx, w); err != nil {
		return err
	}
	_, err := io.WriteString(w, "</form>")
	return err
})

type mounted struct {
	*browser
	token     string
	invites   []invite
	invitedID any
	messages  []string
}

func (p *mounted) submit(t *testing.T, path string, form url.Values) page {
	t.Helper()
	return p.send(t, http.MethodPost, mountPoint+path, form, p.token)
}

func newMounted(t *testing.T, authConfig auth.AuthConfig) *mounted {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE posts (id INTEGER PRIMARY KEY, title TEXT NOT NULL);
		CREATE TABLE labels (code TEXT NOT NULL PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE post_labels (post_id INTEGER, label_code TEXT);
		INSERT INTO posts VALUES (1, 'First'), (2, 'Second');
		INSERT INTO labels VALUES ('urgent', 'Urgent'), ('later', 'Later');
		INSERT INTO post_labels VALUES (1, 'urgent');
	`); err != nil {
		t.Fatalf("creating tables: %v", err)
	}

	result := &mounted{}
	admin := core.New(sqladapter.New(db), authConfig)
	admin.RegisterResource(&Post{}).
		WithField("Title", func(*core.FieldBuilder) {}).
		WithManyToManyField("Labels", "Label", func(r *core.RelationshipBuilder) {
			r.Through("post_labels", "post_id", "label_code")
		}).
		WithInputAction("invite", "Invite", core.Input(func(_ context.Context, id any, input invite) error {
			result.invitedID = id
			result.invites = append(result.invites, input)
			return nil
		})).
		WithInputAction("fail", "Fail", core.Input(func(context.Context, any, struct{ Address string }) error {
			return errors.New("mail server is down")
		})).
		WithInputAction("embed", "Embed", core.Input(func(context.Context, any, struct{ *Base }) error {
			return nil
		})).
		WithInputAction("schedule", "Schedule", core.Input(func(context.Context, any, struct{ Later *int }) error {
			return nil
		}))
	admin.RegisterResource(&Label{}).WithField("Name", func(*core.FieldBuilder) {})

	admin.WithPage("tools", "Tools", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, mountPoint+"/pages/tools") {
		case "/text":
			io.WriteString(w, "<script>alert(1)</script>")
		case "/partial":
			w.Header().Set("Content-Range", "bytes 0-4/10")
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, "<div>")
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
		case "/redirect":
			w.Header().Set("Location", mountPoint)
			w.WriteHeader(http.StatusSeeOther)
		case "/cookie":
			http.SetCookie(w, &http.Cookie{Name: "seen", Value: "yes"})
			fallthrough
		default:
			var content templ.Component = toolsForm
			if r.Method == http.MethodPost {
				result.messages = append(result.messages, r.FormValue("message"))
				content = templ.Raw("<p>Sent " + html.EscapeString(r.FormValue("message")) + "</p>")
			}
			if err := RenderPage(w, r, "Tools", content); err != nil {
				t.Errorf("rendering page: %v", err)
			}
		}
	}))

	mux := http.NewServeMux()
	handler := Handler(admin, mountPoint)
	mux.Handle(mountPoint, handler)
	mux.Handle(mountPoint+"/", handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	result.browser = newBrowser(t, server.URL)
	if !authConfig.Enabled {
		result.token = headerToken(t, result.get(t, mountPoint+"/Post").body)
	}
	return result
}
