# Resource Configuration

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
