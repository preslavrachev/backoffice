BackOffice is a data-agnostic Go library providing a Django Admin-style CRUD admin panel for Go applications.

## Core Features

- **Minimal Dependencies**: Core library uses minimal external dependencies (templ, strcase, godotenv)
- **Pure sql.DB Support**: Built-in SQL adapter using standard `database/sql`
- **Universal Database Support**: SQLite and MySQL by default, PostgreSQL via `sqladapter.WithDialect(sqladapter.Postgres)`
- **Selective Resource Registration**: Only explicitly registered structs appear in admin panel
- **Smart Resource Naming**: Auto-generated display names with intelligent pluralization
- **Full CRUD Operations**: Create, read, update, delete with form validation and pagination
- **Custom Actions**: Define custom operations (activate, export, bulk update, etc.) on resources
- **Many-to-One Relationships**: Auto-detected with multiple display patterns (compact, badge, hierarchical)
- **Many-to-Many Relationships**: Through a join table, with attach/detach on the detail page
- **Typed Primary Keys and JSON Fields**: Generated UUIDs, custom ID generators, string keys, json/jsonb columns
- **Actions With Input and Custom Pages**: Typed input forms for actions; host handlers rendered inside the admin layout
- **Write Limits and Hooks**: Read-only, no-create, no-delete per resource; a before-save hook
- **Security**: CSRF protection on every state-changing request, escaped output, local-only login redirects
- **Derived Fields**: Dynamic fields calculated at runtime with configurable sorting
- **Fluent API**: Easy resource registration with method chaining
- **Authentication Middleware**: Pluggable auth system (basic auth, no auth, custom)
- **Professional UI**: Tailwind CSS styling with HTMX interactions
- **Go Workspace Support**: Dependency isolation allowing examples to use convenience libraries

## Quick Reference

**Installation**: `go get github.com/preslavrachev/backoffice`

**Basic usage**:
```go
db, _ := sql.Open("sqlite3", "admin.db")
adapter := sqladapter.New(db)
admin := core.New(adapter, auth.WithNoAuth())
admin.RegisterResource(&User{})
http.Handle("/admin/", ui.Handler(admin, "/admin"))
```

**Run demo**: `go run examples/sql-example/main.go`
**With debug**: `DEBUG=true go run examples/sql-example/main.go`

## Documentation

- [Architecture](docs/architecture.md) - Design patterns, adapter interface, build strategy
- [Configuration](docs/configuration.md) - Resource registration, fields, relationships, actions
- [Development](docs/development.md) - Contributing, project structure, templ workflow

## Current Status

**Implemented:**
- Core CRUD operations with pagination, sorting, validation
- Many-to-one relationships with multiple display patterns
- Custom actions on resources, including actions with typed input
- Many-to-many relationships through a join table
- PostgreSQL dialect, generated/typed primary keys, JSON fields
- Custom pages, read-only/no-create/no-delete limits, before-save hook
- CSRF protection, mountable under any base path
- Smart column mapping (db/gorm/json tag support)
- Authentication middleware (basic auth, session management)
- SQL debug logging (enable with `DEBUG=true`)
- Derived fields with custom sorting
- Professional UI with HTMX interactions
- Comprehensive test suite

**Not Yet Implemented:**
- File uploads
- Role-based access control (RBAC)
- OTP authentication (stub exists but not functional)

## Database Field Guidelines

**Column Mapping Priority**: Explicit override > `db:` tag > `gorm:` tag > `json:` tag > snake_case fallback

**Nullable timestamps**: Use `sql.NullTime` instead of `*time.Time` to avoid relationship detection issues

**Relationships**: Mark relationship fields with `db:"-"` to exclude from column mapping

See [Configuration docs](docs/configuration.md) for detailed examples.

## Tech Stack

**Backend**: Go 1.24+, net/http (or any router), templ
**Frontend**: Tailwind CSS, HTMX
**Database**: Pure `database/sql` (no ORM required)

## Development

**For contributors**: Go 1.24+, [templ CLI](https://templ.guide/)
**For users**: Just Go - templates are pre-compiled

See [Development docs](docs/development.md) for complete guide.
