package core

import "context"

// Adapter defines the interface for data source adapters
type Adapter interface {
	// Resource operations
	Find(ctx context.Context, resource *Resource, query *Query) (*Result, error)
	GetByID(ctx context.Context, resource *Resource, id any) (any, error)
	Create(ctx context.Context, resource *Resource, data any) error
	Update(ctx context.Context, resource *Resource, id any, data any) error
	Delete(ctx context.Context, resource *Resource, id any) error

	// Metadata operations
	GetSchema(resource *Resource) (*Schema, error)
	ValidateData(resource *Resource, data any) error

	// Legacy operations (deprecated, will be removed)
	GetAll(ctx context.Context, resource *Resource, filters map[string]any) ([]any, error)
	Count(ctx context.Context, resource *Resource, filters map[string]any) (int64, error)
	Search(ctx context.Context, resource *Resource, query string) ([]any, error)
}

// FieldUpdater is implemented by adapters that can write exactly the named
// struct fields, zero values included, which Update skips.
type FieldUpdater interface {
	UpdateFields(ctx context.Context, resource *Resource, id any, data any, fields []string) error
}

// Link is one record's side of a many-to-many relation.
type Link struct {
	Related *Resource
	Join    Join
	OwnerID any
}

// Lookup searches records for a picker.
type Lookup struct {
	Term   string   // empty matches everything
	Fields []string // struct fields to search, and to order by
	Limit  int
}

// ManyToManyAdapter is implemented by adapters that can follow and change
// relations kept in a join table.
type ManyToManyAdapter interface {
	Related(ctx context.Context, link Link) ([]any, error)
	Attachable(ctx context.Context, link Link, lookup Lookup) ([]any, error)
	Attach(ctx context.Context, link Link, relatedID any) error
	Detach(ctx context.Context, link Link, relatedID any) error
}

// Schema represents the structure of a resource
type Schema struct {
	Fields     []FieldInfo    `json:"fields"`
	PrimaryKey string         `json:"primary_key"`
	TableName  string         `json:"table_name"`
	Metadata   map[string]any `json:"metadata"`
}
