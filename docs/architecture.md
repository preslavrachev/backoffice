# Architecture

## Key Design Patterns

- **Minimal-Dependency Core**: Lean approach with only essential dependencies for maximum compatibility
- **Adapter Pattern**: Pluggable data sources with pure `sql.DB` as reference implementation
- **Reflection-Based Discovery**: Automatic field detection and struct mapping without external libs
- **HTML-First UI**: Semantic HTML enhanced with HTMX for smooth async interactions
- **Pre-compiled Templates**: Templ components compiled to Go code for zero runtime dependencies
- **Go Workspace Isolation**: Examples can use convenience libraries while core stays clean
- **Manual Schema Management**: Explicit DDL instead of automatic migrations for production safety

## Implementation Highlights

- **Pure sql.DB Scanning**: Custom reflection-based row scanning without sqlx or similar
- **Prepared Statements**: Efficient query execution with parameter binding
- **Relationship Loading**: Foreign key detection and related data fetching
- **Type Safety**: Compile-time template validation and runtime type checking
- **Database Agnostic**: Works with any database supporting Go's `database/sql`

## Build & Deployment Strategy

### Minimal-Dependency Architecture

**Core Library**: Uses minimal external dependencies for maximum compatibility
- **Essential Dependencies**: `templ` (UI generation), `strcase` (field naming), `godotenv` (config), plus database drivers
- **Pre-compiled Templates**: Templ files compiled to Go code and committed to version control
- **High Compatibility**: Minimal dependency footprint reduces conflicts

### Go Workspace Support

**Development Flexibility**: Examples can use convenience libraries while keeping core clean

```
backoffice/
├── go.work              # Workspace configuration
├── go.mod               # Core (stdlib only)
└── examples/sql-example/
    └── go.mod          # Can use sqlx, etc.
```

**Benefits:**
- **Clean Separation**: Core library maintains minimal dependencies
- **Developer Experience**: Examples can use ergonomic libraries (sqlx, etc.)
- **Production Ready**: Minimal dependencies suitable for enterprise environments
- **Easy Integration**: Small dependency footprint reduces conflicts

**Why This Architecture?**
- Minimal runtime dependencies for core library (templ, strcase, godotenv)
- Faster builds with pre-compiled templates (no generation step for users)
- Standard Go tooling compatibility
- Enterprise-friendly with vetted, minimal dependency chain

## Data Adapter Interface

```go
// Adapter defines the interface for data source adapters
type Adapter interface {
    // Query operations with pagination and sorting
    Find(ctx context.Context, resource *Resource, query *Query) (*Result, error)
    GetByID(ctx context.Context, resource *Resource, id any) (any, error)

    // Mutation operations
    Create(ctx context.Context, resource *Resource, data any) error
    Update(ctx context.Context, resource *Resource, id any, data any) error
    Delete(ctx context.Context, resource *Resource, id any) error

    // Metadata operations
    GetSchema(resource *Resource) (*Schema, error)
    ValidateData(resource *Resource, data any) error

    // Advanced operations
    Count(ctx context.Context, resource *Resource, filters map[string]any) (int64, error)
    Search(ctx context.Context, resource *Resource, query string) ([]any, error)
}

// Query represents pagination, sorting, and filtering parameters
type Query struct {
    Offset     int
    Limit      int
    Sort       string
    SortDir    SortDirection
    Filters    map[string]any
}

// Result represents paginated query results
type Result struct {
    Data       []any
    Total      int64
    HasMore    bool
}
```

### Built-in SQL Adapter

The pure `sql.DB` adapter is fully implemented and supports:
- **Standard Library Based**: Uses Go standard library `database/sql` without ORM dependencies
- **Universal Compatibility**: SQLite and MySQL by default; PostgreSQL via `WithDialect(Postgres)` ($n placeholders, quoted identifiers, ILIKE search)
- **Reflection-Based Scanning**: Type-safe struct mapping without external dependencies
- **Manual Schema Management**: Explicit DDL for production reliability
- **Full CRUD Operations**: Create, read, update, delete with pagination and sorting
- **Relationship Support**: Many-to-one with automatic foreign key detection; many-to-many through a join table
- **Performance Optimized**: Efficient queries with proper indexing and prepared statements

Custom adapters can be implemented by satisfying the `core.Adapter` interface. Two optional interfaces add features when an adapter implements them:

- `core.FieldUpdater` (`UpdateFields`): saves exactly the submitted fields, so a bool can become false and a value can be cleared. Without it, edits fall back to `Update`, which skips zero values.
- `core.ManyToManyAdapter` (`Related`, `Attachable`, `Attach`, `Detach`): enables many-to-many panels.
