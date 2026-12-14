# Development Guide

## Development Philosophy

**HTML-first approach**: Use semantic HTML as the foundation
- Standard HTML forms, links, and elements for core functionality
- HTMX for asynchronous enhancements (delete operations, form submissions)
- Alpine.js only when absolutely necessary (state management, complex interactions)
- Prefer vanilla JavaScript over Alpine.js when possible
- **Simplest solution first** - avoid over-engineering with unnecessary JavaScript

## Development Workflow

**Prerequisites**: Go 1.24+, templ CLI (for development)

```bash
# For development (if modifying templ files):
templ generate  # Regenerates *_templ.go files from *.templ files

# Run the demo with Go workspace support
go run examples/sql-example/main.go

# With authentication
go run examples/sql-example/main.go -auth=basic

# With SQL debug logging (helpful for checking app state)
DEBUG=true go run examples/sql-example/main.go

# Admin Panel: http://localhost:8080/admin/
```

### Tests

```bash
go test ./...                       # core, SQL adapter (SQLite), UI

# PostgreSQL tests live in their own module so core stays free of a Postgres driver.
# They skip unless a DSN is set; each run uses a temporary schema and drops it.
BACKOFFICE_POSTGRES_DSN="postgres://localhost/backoffice_test?sslmode=disable" go test ./pgtest/
```

## Contributing

**Contributors need**: Go 1.24+, [templ CLI](https://templ.guide/)
**End users need**: Just Go - templates are pre-compiled

Modify `.templ` files → run `templ generate` → commit both `.templ` and `*_templ.go`

## Project Structure

```
backoffice/
├── go.work                     # Go workspace configuration
├── go.mod                      # Core library dependencies
├── core/                       # Core library
│   ├── admin.go               # Main BackOffice struct and configuration
│   ├── resource.go            # Resource interface and metadata
│   ├── field.go               # Field information and validation
│   ├── action.go              # Custom action definitions
│   └── adapter.go             # Base adapter interface
├── adapters/                   # Data source adapters
│   └── sql/                   # Pure sql.DB adapter
│       ├── adapter.go         # Pure database/sql implementation
│       ├── dialect.go         # SQLite/MySQL vs PostgreSQL syntax
│       ├── links.go           # Many-to-many queries
│       └── adapter_test.go    # Comprehensive test suite
├── ui/                         # Templ UI components
│   ├── handlers.go            # HTTP handlers for CRUD operations
│   ├── layout.templ           # Base layout component
│   ├── list.templ             # Resource list view
│   ├── form.templ             # Create/edit form
│   ├── detail.templ           # Resource detail view
│   ├── sidepane.templ         # Side panel forms
│   └── *_templ.go            # Generated Go code
├── middleware/auth/           # Authentication middleware
├── config/                    # Configuration utilities
├── pgtest/                    # PostgreSQL integration tests (own module)
└── examples/sql-example/      # Working demo with isolated dependencies
    ├── go.mod                 # Can use convenience libraries (sqlx)
    └── main.go                # Demo with pure sql.DB adapter
```

## Tech Stack

**Backend**: Go 1.24+, net/http or any HTTP router (Gin, Echo, Chi), templ
**Frontend**: Tailwind CSS, HTMX, minimal Alpine.js
**Build**: Go modules with adapter architecture, pre-compiled templ components
