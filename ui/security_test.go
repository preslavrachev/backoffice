package ui

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

// TestPagesCarryATokenThatIsAccepted checks that saving, deleting and running
// actions work when started from the panel's own pages.
func TestPagesCarryATokenThatIsAccepted(t *testing.T) {
	//GIVEN: a panel with one note.
	panel := newPanel(t, auth.WithNoAuth())

	requests := []struct {
		name, page, method, path string
		form                     url.Values
		inHeader                 bool
		wantStatus               int
	}{
		{"create form", "/admin/Note/new", "POST", "/admin/Note", url.Values{"Title": {"second"}}, false, http.StatusSeeOther},
		{"edit form", "/admin/Note/1/edit", "POST", "/admin/Note/1/edit", url.Values{"_method": {"PUT"}, "Title": {"renamed"}}, false, http.StatusSeeOther},
		{"side pane create", "/admin/Note", "POST", "/admin/api/Note", url.Values{"Title": {"third"}}, true, http.StatusOK},
		{"side pane update", "/admin/Note", "POST", "/admin/api/Note/1", url.Values{"Title": {"again"}}, true, http.StatusOK},
		{"action", "/admin/Note/1", "POST", "/admin/api/Note/1/action", url.Values{"action_id": {"publish"}}, true, http.StatusOK},
		{"list delete", "/admin/Note", "DELETE", "/admin/api/Note/2", nil, true, http.StatusOK},
		{"detail delete", "/admin/Note/1", "POST", "/admin/Note/1", url.Values{"_method": {"DELETE"}}, false, http.StatusSeeOther},
	}

	for _, request := range requests {
		t.Run(request.name, func(t *testing.T) {
			//WHEN: the request is sent with the token found on its page.
			page := panel.get(t, request.page)
			form, header := request.form, ""
			if request.inHeader {
				header = headerToken(t, page.body)
			} else {
				form.Set(CSRFFieldName, fieldToken(t, page.body))
			}
			response := panel.send(t, request.method, request.path, form, header)

			//THEN: it is carried out.
			if response.status != request.wantStatus {
				t.Fatalf("got status %d, want %d", response.status, request.wantStatus)
			}
		})
	}
}

// TestChangesWithoutTheTokenAreRefused checks that another website cannot
// change anything by making the visitor's browser send a request.
func TestChangesWithoutTheTokenAreRefused(t *testing.T) {
	//GIVEN: a panel with one note, visited by a browser or not yet.
	panel := newPanel(t, auth.WithNoAuth())
	stranger := newBrowser(t, panel.url)
	panel.get(t, "/admin/Note")

	requests := []struct {
		name, method, path string
		form               url.Values
	}{
		{"create", "POST", "/admin/Note", url.Values{"Title": {"forged"}}},
		{"side pane create", "POST", "/admin/api/Note", url.Values{"Title": {"forged"}}},
		{"update", "POST", "/admin/Note/1/edit", url.Values{"_method": {"PUT"}, "Title": {"forged"}}},
		{"side pane update", "POST", "/admin/api/Note/1", url.Values{"Title": {"forged"}}},
		{"delete", "POST", "/admin/Note/1", url.Values{"_method": {"DELETE"}}},
		{"list delete", "DELETE", "/admin/api/Note/1", nil},
		{"action", "POST", "/admin/api/Note/1/action", url.Values{"action_id": {"publish"}}},
	}
	senders := map[string]struct {
		*browser
		token string
	}{
		"no cookie, no token": {stranger.fresh(t), ""},
		"wrong token":         {panel.browser, "guessed"},
	}

	for senderName, sender := range senders {
		for _, request := range requests {
			t.Run(senderName+"/"+request.name, func(t *testing.T) {
				//WHEN: the request is sent without the right token.
				response := sender.send(t, request.method, request.path, request.form, sender.token)

				//THEN: it is refused and the note is left as it was.
				if response.status != http.StatusForbidden {
					t.Fatalf("got status %d, want 403", response.status)
				}
				if got := panel.titles(t); got != "first" || panel.actionRuns != 0 {
					t.Fatalf("got notes %q and %d action runs, want %q and none", got, panel.actionRuns, "first")
				}
			})
		}
	}
}

// TestSigningInAndOutNeedsTheToken checks that nobody can be signed in or out
// behind their back, and that signing out is never done by following a link.
func TestSigningInAndOutNeedsTheToken(t *testing.T) {
	//GIVEN: a password-protected panel.
	panel := newPanel(t, testLogin())
	credentials := url.Values{"username": {"ada"}, "password": {"secret"}}

	//WHEN: someone signs in without the token.
	refused := panel.send(t, "POST", "/admin/login", credentials, "")

	//THEN: it is refused.
	if refused.status != http.StatusForbidden {
		t.Fatalf("got status %d, want 403", refused.status)
	}

	//WHEN: they sign in with the token of the login page.
	loginToken := fieldToken(t, panel.get(t, "/admin/login").body)
	credentials.Set(CSRFFieldName, loginToken)
	signedIn := panel.send(t, "POST", "/admin/login", credentials, "")

	//THEN: they are signed in, and the token from before no longer works.
	if signedIn.status != http.StatusSeeOther {
		t.Fatalf("got status %d, want 303", signedIn.status)
	}
	if stale := panel.send(t, "DELETE", "/admin/api/Note/1", nil, loginToken); stale.status != http.StatusForbidden {
		t.Fatalf("got status %d for the earlier token, want 403", stale.status)
	}

	//WHEN: a link to the logout address is followed.
	followed := panel.get(t, "/admin/logout")

	//THEN: they stay signed in.
	list := panel.get(t, "/admin/Note")
	if followed.status != http.StatusMethodNotAllowed || list.status != http.StatusOK {
		t.Fatalf("got logout status %d and list status %d, want 405 and 200", followed.status, list.status)
	}

	//WHEN: the logout button of a page is pressed.
	signedOut := panel.send(t, "POST", "/admin/logout", url.Values{CSRFFieldName: {fieldToken(t, list.body)}}, "")

	//THEN: the session is over.
	if signedOut.status != http.StatusSeeOther || panel.get(t, "/admin/Note").status != http.StatusSeeOther {
		t.Fatalf("got status %d and still signed in", signedOut.status)
	}
}

// TestLoginKeepsSecretsOutOfTheLogs checks that passwords and session keys are
// never written where someone reading the logs could use them.
func TestLoginKeepsSecretsOutOfTheLogs(t *testing.T) {
	//GIVEN: a password-protected panel whose output is being recorded.
	panel := newPanel(t, testLogin())
	logs := recordLogs(t)
	token := fieldToken(t, panel.get(t, "/admin/login").body)
	signIn := func(password string) {
		panel.send(t, "POST", "/admin/login", url.Values{
			"username": {"ada"}, "password": {password}, CSRFFieldName: {token},
		}, "")
	}

	//WHEN: someone mistypes the password and then signs in.
	signIn("wrong-guess")
	signIn("secret")

	//THEN: the failure is logged by name, without any secret.
	output := logs()
	address, err := url.Parse(panel.url)
	if err != nil {
		t.Fatalf("parsing address: %v", err)
	}
	secrets := []string{"wrong-guess", "secret"}
	for _, cookie := range panel.client.Jar.Cookies(address) {
		secrets = append(secrets, cookie.Value)
	}
	for _, secret := range secrets {
		if strings.Contains(output, secret) {
			t.Fatal("a secret was logged")
		}
	}
	if !strings.Contains(output, "username=ada") {
		t.Fatal("the failed sign-in was not logged")
	}
}

// TestSecureCookiesAreSentOverHTTPSOnly checks the setting for apps behind a
// proxy that handles HTTPS for them, for both cookies the panel sets.
func TestSecureCookiesAreSentOverHTTPSOnly(t *testing.T) {
	//GIVEN: a panel told to use secure cookies.
	authConfig := testLogin()
	authConfig.SecureCookies = true
	handler := Handler(core.New(&mockActionAdapter{}, authConfig), "/admin")

	//WHEN: the login page is opened over plain HTTP.
	opened := httptest.NewRecorder()
	handler.ServeHTTP(opened, httptest.NewRequest(http.MethodGet, "/admin/login", nil))

	//THEN: the token cookie is marked for HTTPS only.
	cookies := opened.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("got cookies %v, want one secure cookie", cookies)
	}

	//WHEN: someone signs in.
	form := url.Values{"username": {"ada"}, "password": {"secret"}, CSRFFieldName: {cookies[0].Value}}
	request := httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookies[0])
	signedIn := httptest.NewRecorder()
	handler.ServeHTTP(signedIn, request)

	//THEN: the session cookie is marked for HTTPS only too.
	cookies = signedIn.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != auth.SessionCookieName || !cookies[0].Secure {
		t.Fatalf("got cookies %v, want one secure session cookie", cookies)
	}
}

// TestLoginReturnsOnlyToThisSite checks that a crafted sign-in link cannot send
// someone to another website after they sign in.
func TestLoginReturnsOnlyToThisSite(t *testing.T) {
	//GIVEN: a password-protected panel.
	panel := newPanel(t, testLogin())
	token := fieldToken(t, panel.get(t, "/admin/login").body)

	//WHEN: someone signs in with another host as the return address.
	response := panel.send(t, "POST", "/admin/login", url.Values{
		"username": {"ada"}, "password": {"secret"},
		"return": {"//evil.example"}, CSRFFieldName: {token},
	}, "")

	//THEN: they land on the panel instead.
	if response.location != "/admin" {
		t.Fatalf("got redirect to %q, want /admin", response.location)
	}
}

// TestLocalRedirectKeepsPathsOnThisSite checks the return addresses that are
// followed as given.
func TestLocalRedirectKeepsPathsOnThisSite(t *testing.T) {
	for _, target := range []string{"/", "/admin/Note", "/admin/Note?sort=Title&direction=desc"} {
		t.Run(target, func(t *testing.T) {
			//GIVEN: a path on this site.

			//WHEN: it is checked.
			got := localRedirect(target, "/fallback")

			//THEN: it is kept.
			if got != target {
				t.Fatalf("got %q, want %q", got, target)
			}
		})
	}
}

// TestLocalRedirectRefusesOtherAddresses checks the return addresses that could
// lead to another website.
func TestLocalRedirectRefusesOtherAddresses(t *testing.T) {
	targets := []string{
		"", "admin", "https://evil.example", "javascript:alert(1)", "//evil.example",
		`/\evil.example`, `\/evil.example`, `/admin\..\x`, "/\t/evil.example", "/\n/evil.example",
	}
	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			//GIVEN: an address that may leave this site.

			//WHEN: it is checked.
			got := localRedirect(target, "/fallback")

			//THEN: the fallback is used.
			if got != "/fallback" {
				t.Fatalf("got %q, want the fallback", got)
			}
		})
	}
}

// TestRequestTextIsEscapedInPages checks that text from a web address is shown
// as text and never run by the browser.
func TestRequestTextIsEscapedInPages(t *testing.T) {
	//GIVEN: a panel and a piece of markup.
	open := newPanel(t, auth.WithNoAuth())
	protected := newPanel(t, testLogin())
	const markup = `"><script>alert(1)</script>`
	escaped := url.QueryEscape(markup)

	pages := map[string]struct {
		panel *panel
		path  string
	}{
		"unknown sort field": {open, "/admin/Note?sort=" + escaped},
		"unknown resource":   {open, "/admin/api/" + url.PathEscape(`<script>alert(1)`)},
		"return address":     {protected, "/admin/login?return=" + escaped},
	}

	for name, page := range pages {
		t.Run(name, func(t *testing.T) {
			//WHEN: a page is asked for with that markup in its address.
			body := page.panel.get(t, page.path).body

			//THEN: the markup is not part of the page's HTML.
			if strings.Contains(body, "<script>alert(1)") {
				t.Fatal("markup from the address reached the page unescaped")
			}
		})
	}
}

// TestToastTextStaysPlainData checks that a notification built from a web
// address cannot break out of the message it is part of.
func TestToastTextStaysPlainData(t *testing.T) {
	//GIVEN: a resource name containing quotes.
	panel := newPanel(t, auth.WithNoAuth())
	const name = `Note", "type": "error`

	//WHEN: the list reports a deletion under that name.
	response := panel.get(t, "/admin/Note?success=delete&resource="+url.QueryEscape(name))

	//THEN: the whole name is the message.
	var trigger struct {
		ShowToast struct{ Message, Type string }
	}
	if err := json.Unmarshal([]byte(response.trigger), &trigger); err != nil {
		t.Fatalf("parsing HX-Trigger: %v", err)
	}
	if trigger.ShowToast.Message != name+" deleted successfully" || trigger.ShowToast.Type != "success" {
		t.Fatalf("got toast %+v", trigger.ShowToast)
	}
}

type Note struct {
	ID    uint   `db:"id"`
	Title string `db:"title"`
}

type panel struct {
	*browser
	db         *sql.DB
	actionRuns int
}

func (p *panel) titles(t *testing.T) string {
	t.Helper()
	var titles string
	if err := p.db.QueryRow("SELECT group_concat(title) FROM notes").Scan(&titles); err != nil {
		t.Fatalf("reading notes: %v", err)
	}
	return titles
}

// browser keeps cookies between requests and does not follow redirects.
type browser struct {
	url    string
	client *http.Client
}

type page struct {
	status                  int
	body, location, trigger string
}

func (b *browser) fresh(t *testing.T) *browser {
	return newBrowser(t, b.url)
}

func (b *browser) get(t *testing.T, path string) page {
	t.Helper()
	return b.send(t, http.MethodGet, path, nil, "")
}

func (b *browser) send(t *testing.T, method, path string, form url.Values, headerToken string) page {
	t.Helper()
	request, err := http.NewRequest(method, b.url+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("building request: %v", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if headerToken != "" {
		request.Header.Set(CSRFHeaderName, headerToken)
	}

	response, err := b.client.Do(request)
	if err != nil {
		t.Fatalf("sending request: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("reading response: %v", err)
	}
	return page{response.StatusCode, string(body), response.Header.Get("Location"), response.Header.Get("HX-Trigger")}
}

func newBrowser(t *testing.T, serverURL string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("creating cookie jar: %v", err)
	}
	return &browser{url: serverURL, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func newPanel(t *testing.T, authConfig auth.AuthConfig) *panel {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT); INSERT INTO notes (title) VALUES ('first')"); err != nil {
		t.Fatalf("creating notes: %v", err)
	}

	result := &panel{db: db}
	admin := core.New(sqladapter.New(db), authConfig)
	admin.RegisterResource(&Note{}).
		WithField("Title", func(f *core.FieldBuilder) {}).
		WithAction("publish", "Publish", func(context.Context, any) error {
			result.actionRuns++
			return nil
		})

	server := httptest.NewServer(Handler(admin, "/admin"))
	t.Cleanup(server.Close)
	result.browser = newBrowser(t, server.URL)
	return result
}

// recordLogs captures standard output and structured logs until the returned
// function is called.
func recordLogs(t *testing.T) func() string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatalf("creating output file: %v", err)
	}
	stdout, logger := os.Stdout, slog.Default()
	os.Stdout = file
	slog.SetDefault(slog.New(slog.NewTextHandler(file, nil)))
	restore := func() {
		os.Stdout = stdout
		slog.SetDefault(logger)
	}
	t.Cleanup(restore)

	return func() string {
		restore()
		output, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatalf("reading output: %v", err)
		}
		return string(output)
	}
}

func testLogin() auth.AuthConfig {
	return auth.WithBasicAuth(map[string]auth.BasicAuthUser{
		"ada": auth.NewBasicAuthUser("ada", "secret", "1", "ada@example.com", nil),
	})
}

var (
	fieldTokenPattern  = regexp.MustCompile(`name="_csrf" value="([0-9a-f]+)"`)
	headerTokenPattern = regexp.MustCompile(`hx-headers="\{&#34;X-CSRF-Token&#34;:&#34;([0-9a-f]+)&#34;\}"`)
)

func fieldToken(t *testing.T, body string) string {
	t.Helper()
	return findToken(t, fieldTokenPattern, body)
}

func headerToken(t *testing.T, body string) string {
	t.Helper()
	return findToken(t, headerTokenPattern, body)
}

func findToken(t *testing.T, pattern *regexp.Regexp, body string) string {
	t.Helper()
	match := pattern.FindStringSubmatch(body)
	if match == nil {
		t.Fatal("page holds no CSRF token")
	}
	return match[1]
}
