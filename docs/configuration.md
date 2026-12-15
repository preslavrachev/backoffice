# Resource Configuration

## Database Dialect

The SQL adapter speaks SQLite by default, which also works for MySQL. For Postgres, say so when creating it:

```go
adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
```

Identifiers are quoted, so on Postgres table and column names are case-sensitive. Filtering and sorting accept only the model's field or column names.

The Postgres tests live in their own module and are skipped unless a server is configured:

```bash
BACKOFFICE_POSTGRES_DSN='postgres://localhost:5432/postgres' go test ./pgtest/
```

## CSRF Protection

`ui.Handler` refuses every POST, PUT, PATCH and DELETE that does not carry its CSRF token. The built-in pages send it for you. Your own forms rendered inside the handler need `@ui.CSRFField()` (or the value of `ui.CSRFToken(ctx)` in the `ui.CSRFHeaderName` header).

With authentication on, the token is derived from the session. Without a session (authentication off, or before signing in) a random token is kept in a cookie (double-submit).

Signing out is a POST as well.

Known limits:

- Without a session, a hostile site on a sibling subdomain can plant the token cookie and forge requests.
- The request's `Origin` header is not checked.
- Behind a proxy that terminates TLS, the cookies are not marked HTTPS-only unless you set `SecureCookies`:

```go
authConfig := auth.WithBasicAuth(users)
authConfig.SecureCookies = true
```

## Trusted HTML

`RenderAsHTML` and `RenderAsRichText` put the stored value into the detail page as raw HTML, like Django's `mark_safe`. That is a trust boundary: **never use them on HTML that users supply.** Such HTML runs as script in the administrator's browser, with the administrator's rights.

## Panel Title

The login page, the header and each page title show "BackOffice Admin" unless you name the panel:

```go
admin := core.New(adapter, auth.WithNoAuth()).WithTitle("Acme Desk")
```

## Resource Registration

Simple struct registration with fluent configuration:

```go
type User struct {
    ID        uint      `json:"id" db:"id"`
    Name      string    `json:"name" db:"name"`
    Email     string    `json:"email" db:"email"`
    CreatedAt time.Time `json:"created_at" db:"created_at"`
    Active    bool      `json:"active" db:"active"`
}

// Register with BackOffice using pure SQL adapter
sqlAdapter := sqladapter.New(db) // db is *sql.DB
admin := core.New(sqlAdapter, auth.WithNoAuth())
admin.RegisterResource(&User{}).
    WithName("Customer").
    WithPluralName("Customers").
    WithDefaultSort("CreatedAt", core.SortDesc)
```

## Resource Naming (Priority Order)

1. **Fluent builder**: `RegisterResource(&User{}).WithName("Customer").WithPluralName("Customers")`
2. **Config properties**: `backoffice.SetResourceConfig("User", backoffice.ResourceConfig{DisplayName: "Customer"})`
3. **Auto-generated**: `BlogPost` -> "Blog Post" / "Blog Posts" with smart pluralization

## Field Configuration

Customize individual fields with validation, display names, and search:

```go
admin.RegisterResource(&User{}).
    WithField("Name", func(f *core.FieldBuilder) {
        f.DisplayName("Full Name").Required(true).Searchable(true)
    }).
    WithField("Email", func(f *core.FieldBuilder) {
        f.DisplayName("Email Address").Required(true).Unique(true)
    })
```

`Default(value)` fills the field when the create form opens, formatted as an existing value would be. A JSON field may be given its default as JSON text. The default is not applied on edit, and the database only gets it when the form is submitted.

## Derived Fields

Add computed fields that don't exist in your database:

```go
admin.RegisterResource(&User{}).
    WithDerivedField("AccountAge", "Account Age", func(user any) string {
        u := user.(*User)
        days := int(time.Since(u.CreatedAt).Hours() / 24)
        return fmt.Sprintf("%d days", days)
    }, func(f *core.FieldBuilder) {
        f.SortBy("CreatedAt", core.SortDesc)
    })
```

## Limiting What Can Be Changed

```go
admin.RegisterResource(&AuditEntry{}).ReadOnly(true) // no create, edit or delete
admin.RegisterResource(&Plan{}).DisableCreate().DisableDelete()
```

The buttons are hidden and the requests are refused. Custom actions still run.

## Before Save

```go
admin.RegisterResource(&Invoice{}).
	WithBeforeSave(func(ctx context.Context, record any, isNew bool) error {
		invoice := record.(*Invoice)
		if isNew {
			invoice.CreatedAt = time.Now()
		}
		invoice.UpdatedAt = time.Now()
		return nil
	})
```

The hook gets the whole record with the form applied, and what it changes is saved. An error stops the save and is shown in the form. It runs for create and edit forms only, not for actions or direct adapter calls. A custom adapter without `core.FieldUpdater` cannot save a value the hook empties.

## Actions With Input

An action can ask for input first. The fields of a struct become the form:

```go
type SendTo struct {
	Email   string
	Subject string
}

func (s *SendTo) Validate() error { // optional
	if !strings.Contains(s.Email, "@") {
		return errors.New("Enter an email address")
	}
	return nil
}

admin.RegisterResource(&Invoice{}).
	WithInputAction("send", "Send to", core.Input(func(ctx context.Context, id any, input SendTo) error {
		return mailer.Send(ctx, id, input.Email, input.Subject)
	}))
```

Fields may be strings, booleans, numbers, or anything stored as JSON. Other types, such as `time.Time` and pointers, are reported as unsupported. `Validate` errors are shown in the form; errors from the action are shown as a notification and leave the form open.

## Custom Pages

```go
admin.WithPage("tools", "Tools", toolsHandler)
```

The page is served at `{base path}/pages/tools` and everything below it, behind the same authentication and CSRF checks, and is linked in a navigation bar.

- The handler receives the request with its full path.
- Whatever it writes is sent unchanged. To show it inside the panel's layout, render it with `ui.RenderPage`:

```go
func toolsPage(w http.ResponseWriter, r *http.Request) {
	if err := ui.RenderPage(w, r, "Tools", toolsView()); err != nil {
		http.Error(w, "Rendering failed", http.StatusInternalServerError)
	}
}
```

To answer with another status, call `w.WriteHeader` before `ui.RenderPage`.
- The page ID is a single path segment.
- `fetch` and JSON requests from a page need the token in the `ui.CSRFHeaderName` header.
- Forms need `@ui.CSRFField()`, or a hidden `ui.CSRFFieldName` input holding `ui.CSRFToken(r.Context())`. Read them with `r.FormValue`; the body has already been parsed.
- A resource type named `pages` would be hidden by these addresses.

## Mounting Elsewhere

The second argument of `ui.Handler` decides every address the panel uses:

```go
http.Handle("/backoffice/", ui.Handler(admin, "/backoffice"))
```

`Config.BasePath` is not used by the UI. A `LoginRedirect` or `LogoutRedirect` left at `/admin` means the panel's index.

## Many-to-Many

Relations kept in a join table are registered on the side that manages them:

```go
admin.RegisterResource(&Post{}).
	WithManyToManyField("Tags", "Tag", func(r *core.RelationshipBuilder) {
		r.Through("post_tags", "post_id", "tag_id").DisplayField("Name")
	})
```

`Through` takes the join table, the column holding this resource's key and the column holding the related key. It is required. No struct field is needed; if the struct has one, tag it `db:"-"`, or it is stored as JSON.

The detail page lists the related records, with a picker to attach existing ones, a detach button and a link to create a new one. The picker searches the display field and the related resource's searchable fields.

- Detaching deletes the join row only.
- Give the join table a primary key on both columns, so that two people attaching at once cannot add the same link twice.
- Deleting a record removes its own join rows in the same transaction. The related records stay. Rows of another resource that link to the deleted record are not found, so either give those foreign keys `ON DELETE CASCADE`, or declare the reverse `WithManyToManyField` on the related resource over the same `Through` table with the two columns swapped.
- A read-only resource shows its links without attach or detach.
- A custom adapter needs to implement `core.ManyToManyAdapter`.

## Primary Keys

An empty key is chosen by the database, except:

- `uuid.UUID` keys are generated by the app.
- `WithIDGenerator` sets your own generator: `.WithIDGenerator(func() (any, error) { return newKey(), nil })`.
- String keys without a generator are typed in on the create form. Use `WithDatabaseID()` when a column default provides them instead.

`WithDatabaseID()` reads the key back with `RETURNING`, so it needs Postgres or SQLite 3.35 or later.

Without `WithDatabaseID()`, the default dialect only reads integer keys back. A record created in code with an empty string or `uuid` key and no generator keeps an empty ID.

On MySQL, `WithDatabaseID()` does not work, and neither does creating a record with no column to fill, because MySQL has no `RETURNING` or `DEFAULT VALUES`.

`".."`, `"."` and `"new"` cannot be used as a typed key. Action handlers receive the key with the type of the struct field, so an `int` key arrives as `int`.

## JSON Fields

Fields typed `json.RawMessage`, a map, a slice (other than `[]byte`) or a struct are stored as JSON, in `json`, `jsonb` or text columns. Types that implement `sql.Scanner` or `driver.Valuer` handle themselves, and `db:"-"` fields are not stored.

- Forms edit them as indented JSON and refuse input that does not fit the Go type.
- An empty input stores `NULL` for maps, slices and `json.RawMessage`.
- A struct only keeps the keys it declares. Saving drops any other key in the column, so use `json.RawMessage` or a map to keep them.
- JSON fields cannot be filtered or sorted.

## What an Edit Saves

The built-in adapter writes exactly the fields the form can edit, so `false`, `0` and `""` are saved. `sql.Null*` fields (`sql.NullString`, `sql.NullTime`, `sql.Null[T]`, or any type that is both a `driver.Valuer` and a `sql.Scanner`) show their value, or nothing when NULL. An empty input stores NULL; anything else stores a value. Times are entered as UTC, to the millisecond (all a browser input can hold); saving a time unchanged keeps its finer digits. A `time.Time` field is set when a time is entered and left as it is when the input is empty. Other field types the form cannot edit (such as pointers) are left as they are.

`Adapter.Update` still skips zero values. A custom adapter needs to implement `core.FieldUpdater` for edits to clear values.

## Relationship Support

Define many-to-one relationships with multiple display patterns:

```go
type User struct {
    ID           uint        `json:"id" db:"id"`
    Name         string      `json:"name" db:"name"`
    DepartmentID *uint       `json:"department_id" db:"department_id"`
    Department   *Department `json:"department,omitempty" db:"-"`
    CreatedAt    time.Time   `json:"created_at" db:"created_at"`
}

admin.RegisterResource(&User{}).
    WithManyToOneField("Department", "Department", func(r *core.RelationshipBuilder) {
        r.DisplayField("Name").CompactDisplay() // or .BadgeDisplay() or .HierarchicalDisplay()
    })
```

## Custom Actions

Add custom actions to resources for bulk operations or specific workflows:

```go
admin.RegisterResource(&User{}).
    WithAction("activate", "Activate User", func(ctx context.Context, id any) error {
        // Custom logic to activate user
        return nil
    }).
    WithAction("send_welcome", "Send Welcome Email", func(ctx context.Context, id any) error {
        // Custom logic to send email
        return nil
    })
```

Actions appear in the UI as buttons on detail pages and can perform any custom operation on a resource.

## Database Field Guidelines

### Smart Column Mapping

BackOffice automatically maps Go struct fields to database columns using a priority system:
- **Priority Order**: Explicit override > `db:` tag > `gorm:` tag > `json:` tag > snake_case fallback
- **GORM Compatibility**: Supports `gorm:"column:name"` tags for seamless migration from GORM projects
- **Legacy Database Support**: Use `WithDBColumnName("custom_column")` for non-standard column names
- **Relationship Exclusion**: `db:"-"` excludes fields from database operations (for relationships)
- **Primary Key Detection**: Uses reflection to find fields with `db:"id"` or ID field patterns

### Nullable Time Fields

Always use `sql.NullTime` instead of `*time.Time` for nullable timestamp fields:
- **Why `sql.NullTime`**: Explicit database semantics, avoids relationship detection issues
- **Avoid `*time.Time`**: Can trigger relationship detection heuristics, less explicit intent
- **Pattern**: Fields ending in "At" (CreatedAt, UpdatedAt, CancelledAt) should use appropriate types
- **Example**: `CancelledAt sql.NullTime \`db:"cancelled_at"\`` instead of `CancelledAt *time.Time`
