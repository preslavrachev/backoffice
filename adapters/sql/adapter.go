package sql

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/preslavrachev/backoffice/core"

	"github.com/iancoleman/strcase"
)

// Adapter implements the core.Adapter interface using pure sql.DB
type Adapter struct {
	db      *sql.DB
	logger  *SQLLogger
	dialect Dialect
}

// New creates a new SQL adapter
func New(db *sql.DB, opts ...Option) *Adapter {
	return NewWithDebug(db, false, opts...)
}

// NewWithDebug creates a new SQL adapter with debug logging enabled
func NewWithDebug(db *sql.DB, debugEnabled bool, opts ...Option) *Adapter {
	adapter := &Adapter{
		db:     db,
		logger: NewSQLLogger(debugEnabled),
	}
	for _, opt := range opts {
		opt(adapter)
	}
	return adapter
}

// SetDebugEnabled enables or disables SQL debug logging
func (a *Adapter) SetDebugEnabled(enabled bool) {
	a.logger.SetEnabled(enabled)
}

// loggedQueryContext wraps QueryContext with logging
func (a *Adapter) loggedQueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	start := time.Now()
	rows, err := a.db.QueryContext(ctx, query, args...)
	duration := time.Since(start)

	if err != nil {
		a.logger.LogError(query, args, duration, err)
		return nil, err
	}

	// We'll log the row count after scanning in the calling function
	return rows, nil
}

// loggedExecContext wraps ExecContext with logging
func (a *Adapter) loggedExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return a.loggedExecOn(ctx, a.db, query, args...)
}

// loggedExecOn runs a statement on the database or on a transaction.
func (a *Adapter) loggedExecOn(ctx context.Context, conn interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, query string, args ...any) (sql.Result, error) {
	start := time.Now()
	result, err := conn.ExecContext(ctx, query, args...)
	duration := time.Since(start)

	if err != nil {
		a.logger.LogError(query, args, duration, err)
		return nil, err
	}

	a.logger.LogExec(query, args, duration, result)
	return result, nil
}

// getTableName extracts table name from resource or derives it from model type
func (a *Adapter) getTableName(resource *core.Resource) string {
	if resource.TableName != "" {
		return resource.TableName
	}

	// Convert struct name to snake_case table name
	modelType := resource.ModelType
	if modelType.Kind() == reflect.Pointer {
		modelType = modelType.Elem()
	}

	return strcase.ToSnake(modelType.Name()) + "s"
}

// scanRowIntoStruct scans a sql.Rows into a struct using reflection
func (a *Adapter) scanRowIntoStruct(rows *sql.Rows, resource *core.Resource, dest any) error {
	columns, err := rows.Columns()
	if err != nil {
		return err
	}

	destValue := reflect.ValueOf(dest).Elem()

	// Map column names to struct fields, the same way they are written
	fieldMap := make(map[string]modelColumn)
	for _, column := range modelColumns(resource) {
		fieldMap[column.name] = column
	}
	// Also accept the snake_case name, where nothing else claims it
	for _, column := range modelColumns(resource) {
		snake := strcase.ToSnake(column.field.Name)
		if _, taken := fieldMap[snake]; !taken && column.field.Tag.Get("db") == "" {
			fieldMap[snake] = column
		}
	}

	// Set up scan destinations
	valuePtrs := make([]any, len(columns))
	for i, name := range columns {
		valuePtrs[i] = new(any) // Unknown columns are scanned and discarded
		column, exists := fieldMap[name]
		if !exists {
			continue
		}
		field, err := destValue.FieldByIndexErr(column.field.Index)
		if err != nil {
			continue
		}
		if core.IsJSONType(column.field.Type) {
			valuePtrs[i] = &jsonColumn{field}
		} else {
			valuePtrs[i] = field.Addr().Interface()
		}
	}

	return rows.Scan(valuePtrs...)
}

// Find retrieves records for a resource with comprehensive querying support
func (a *Adapter) Find(ctx context.Context, resource *core.Resource, query *core.Query) (*core.Result, error) {
	if query == nil {
		return nil, fmt.Errorf("query cannot be nil")
	}

	// Apply default sorting if none specified
	query.ApplyDefaultSort(resource)

	tableName := a.dialect.quoteTable(a.getTableName(resource))

	// Build SELECT clause
	selectClause := fmt.Sprintf("SELECT * FROM %s", tableName)

	where, args, err := a.whereClause(resource, query.Filters)
	if err != nil {
		return nil, err
	}

	// Build ORDER BY clause
	var orderClauses []string
	for _, sort := range query.Sort {
		direction := "ASC"
		if sort.Direction == core.SortDesc {
			direction = "DESC"
		}

		// Check if this is a field-level sort request (from UI click)
		// If so, check for field-level sort configuration first
		fieldSort := resource.GetFieldSortConfiguration(sort.Field)
		if fieldSort != nil {
			// Use field-level sort configuration for which columns to sort by,
			// but respect the user's requested direction
			for _, fs := range fieldSort {
				fsDirection := "ASC"
				if direction == "DESC" {
					fsDirection = "DESC"
				}
				columnName, err := a.column(resource, fs.Field)
				if err != nil {
					return nil, fmt.Errorf("sorting records: %w", err)
				}
				orderClauses = append(orderClauses, fmt.Sprintf("%s %s", columnName, fsDirection))
			}
		} else {
			// Check if this field should be sortable (handle derived fields without sort config)
			if resource.IsFieldSortable(sort.Field) {
				// Use default behavior: resolve field name to database column name
				columnName, err := a.column(resource, resource.SortKey(sort.Field))
				if err != nil {
					return nil, fmt.Errorf("sorting records: %w", err)
				}
				orderClauses = append(orderClauses, fmt.Sprintf("%s %s", columnName, direction))
			}
			// If field is not sortable (derived field without config), skip it
		}
	}

	// Construct full query
	queryStr := selectClause + where
	if len(orderClauses) > 0 {
		queryStr += " ORDER BY " + strings.Join(orderClauses, ", ")
	}

	// Count total records (before applying limit/offset)
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM %s", tableName) + where

	var totalCount int64
	start := time.Now()
	err = a.db.QueryRowContext(ctx, countQuery, args...).Scan(&totalCount)
	duration := time.Since(start)
	if err != nil {
		a.logger.LogError(countQuery, args, duration, err)
		return nil, fmt.Errorf("failed to count records: %w", err)
	}
	a.logger.LogQuery(countQuery, args, duration, 1)

	// Apply pagination
	queryStr += fmt.Sprintf(" LIMIT %d OFFSET %d", query.Pagination.Limit, query.Pagination.Offset)

	// Execute query
	start = time.Now()
	rows, err := a.loggedQueryContext(ctx, queryStr, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to execute query: %w", err)
	}
	defer rows.Close()

	// Create slice to hold results
	sliceType := reflect.SliceOf(resource.ModelType)
	results := reflect.New(sliceType).Elem()

	// Scan results
	for rows.Next() {
		// Create new instance of the model type
		item := reflect.New(resource.ModelType.Elem()).Interface()

		if err := a.scanRowIntoStruct(rows, resource, item); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		results = reflect.Append(results, reflect.ValueOf(item))
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	// Log the query with row count
	duration = time.Since(start)
	a.logger.LogQuery(queryStr, args, duration, results.Len())

	// Convert results to []any
	var items []any
	for i := 0; i < results.Len(); i++ {
		items = append(items, results.Index(i).Interface())
	}

	// Calculate if there are more results
	currentResultCount := int64(len(items))
	hasMore := (int64(query.Pagination.Offset) + currentResultCount) < totalCount

	return &core.Result{
		Items:      items,
		TotalCount: totalCount,
		HasMore:    hasMore,
		Query:      *query,
	}, nil
}

// GetAll retrieves all records for a resource with optional filters (legacy method)
func (a *Adapter) GetAll(ctx context.Context, resource *core.Resource, filters map[string]any) ([]any, error) {
	where, args, err := a.whereClause(resource, filters)
	if err != nil {
		return nil, err
	}

	queryStr := fmt.Sprintf("SELECT * FROM %s", a.dialect.quoteTable(a.getTableName(resource))) + where

	start := time.Now()
	rows, err := a.loggedQueryContext(ctx, queryStr, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to execute query: %w", err)
	}
	defer rows.Close()

	var items []any
	for rows.Next() {
		item := reflect.New(resource.ModelType.Elem()).Interface()

		if err := a.scanRowIntoStruct(rows, resource, item); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		items = append(items, item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	// Log the query with row count
	duration := time.Since(start)
	a.logger.LogQuery(queryStr, args, duration, len(items))

	return items, nil
}

// GetByID retrieves a single record by its ID
func (a *Adapter) GetByID(ctx context.Context, resource *core.Resource, id any) (any, error) {
	queryStr := fmt.Sprintf(
		"SELECT * FROM %s WHERE %s = %s",
		a.dialect.quoteTable(a.getTableName(resource)),
		a.primaryKeyColumn(resource),
		a.dialect.placeholder(1),
	)

	result := reflect.New(resource.ModelType.Elem()).Interface()

	start := time.Now()
	rows, err := a.loggedQueryContext(ctx, queryStr, id)
	if err != nil {
		return nil, fmt.Errorf("failed to execute query: %w", err)
	}
	defer rows.Close()

	rowCount := 0
	if !rows.Next() {
		duration := time.Since(start)
		a.logger.LogQuery(queryStr, []any{id}, duration, 0)
		return nil, fmt.Errorf("record with id %v not found", id)
	}
	rowCount = 1

	if err := a.scanRowIntoStruct(rows, resource, result); err != nil {
		return nil, fmt.Errorf("failed to scan row: %w", err)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error reading row: %w", err)
	}

	// Log the query with row count
	duration := time.Since(start)
	a.logger.LogQuery(queryStr, []any{id}, duration, rowCount)

	return result, nil
}

// Create creates a new record. A primary key that is left empty is chosen by
// the database, and written back to data where the database can report it.
func (a *Adapter) Create(ctx context.Context, resource *core.Resource, data any) error {
	if err := resource.AssignID(data); err != nil {
		return err
	}

	dataVal := reflect.ValueOf(data).Elem()
	var databaseID reflect.Value
	var databaseIDColumn string
	var columns []string
	var placeholders []string
	var values []any

	for _, column := range modelColumns(resource) {
		field, err := dataVal.FieldByIndexErr(column.field.Index)
		if err != nil {
			continue
		}
		if column.field.Name == resource.IDField && field.IsZero() {
			databaseID, databaseIDColumn = field, a.dialect.quoteIdentifier(column.name)
			continue
		}
		// An empty JSON value is left out, so that a column default applies
		if core.IsJSONType(column.field.Type) && core.IsNilValue(field) {
			continue
		}

		value, err := columnValue(column.field.Type, field)
		if err != nil {
			return fmt.Errorf("encoding %s: %w", column.field.Name, err)
		}
		values = append(values, value)
		columns = append(columns, a.dialect.quoteIdentifier(column.name))
		placeholders = append(placeholders, a.dialect.placeholder(len(values)))
	}

	row := "DEFAULT VALUES" // Every column is left to its default
	if len(columns) > 0 {
		row = fmt.Sprintf("(%s) VALUES (%s)", strings.Join(columns, ", "), strings.Join(placeholders, ", "))
	}
	queryStr := fmt.Sprintf("INSERT INTO %s %s", a.dialect.quoteTable(a.getTableName(resource)), row)

	var err error
	switch {
	case !databaseID.IsValid():
		_, err = a.loggedExecContext(ctx, queryStr, values...)
	// LastInsertId is only the key when the column is an auto-increment one
	case a.dialect == Postgres || resource.DatabaseID:
		err = a.insertReturning(ctx, queryStr+" RETURNING "+databaseIDColumn, values, databaseID)
	default:
		err = a.insertAutoIncrement(ctx, queryStr, values, databaseID)
	}
	if err != nil {
		return fmt.Errorf("failed to create record: %w", err)
	}

	return nil
}

// insertReturning inserts and reads the chosen key into id. Nothing is kept
// when the key cannot be read. MySQL has no RETURNING.
func (a *Adapter) insertReturning(ctx context.Context, query string, values []any, id reflect.Value) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	start := time.Now()
	if err := tx.QueryRowContext(ctx, query, values...).Scan(id.Addr().Interface()); err != nil {
		a.logger.LogError(query, values, time.Since(start), err)
		return err
	}
	a.logger.LogQuery(query, values, time.Since(start), 1)

	if err := tx.Commit(); err != nil {
		id.SetZero()
		return err
	}
	return nil
}

// insertAutoIncrement inserts and reads an integer key into id. Nothing is kept
// when the key does not fit. Other keys cannot be read back and stay empty.
func (a *Adapter) insertAutoIncrement(ctx context.Context, query string, values []any, id reflect.Value) error {
	if !id.CanInt() && !id.CanUint() {
		_, err := a.loggedExecContext(ctx, query, values...)
		return err
	}

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	start := time.Now()
	result, err := tx.ExecContext(ctx, query, values...)
	if err != nil {
		a.logger.LogError(query, values, time.Since(start), err)
		return err
	}
	a.logger.LogExec(query, values, time.Since(start), result)

	lastID, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if err := core.SetID(id, lastID); err != nil {
		return fmt.Errorf("reading the new key: %w", err)
	}

	if err := tx.Commit(); err != nil {
		id.SetZero()
		return err
	}
	return nil
}

// Update updates an existing record with partial updates
func (a *Adapter) Update(ctx context.Context, resource *core.Resource, id any, data any) error {
	dataVal := reflect.ValueOf(data).Elem()

	// Only include non-zero values (fields that were actually set)
	var columns []modelColumn
	for _, column := range modelColumns(resource) {
		field, err := dataVal.FieldByIndexErr(column.field.Index)
		if err == nil && column.field.Name != resource.IDField && !field.IsZero() {
			columns = append(columns, column)
		}
	}

	return a.update(ctx, resource, id, dataVal, columns)
}

// UpdateFields writes exactly the named struct fields, zero values included.
func (a *Adapter) UpdateFields(ctx context.Context, resource *core.Resource, id any, data any, fields []string) error {
	var columns []modelColumn
	for _, column := range modelColumns(resource) {
		if column.field.Name != resource.IDField && slices.Contains(fields, column.field.Name) {
			columns = append(columns, column)
		}
	}
	if len(columns) != len(fields) {
		return fmt.Errorf("%w among %q", ErrUnknownField, fields)
	}

	return a.update(ctx, resource, id, reflect.ValueOf(data).Elem(), columns)
}

func (a *Adapter) update(ctx context.Context, resource *core.Resource, id any, data reflect.Value, columns []modelColumn) error {
	// Check if record exists first
	if _, err := a.GetByID(ctx, resource, id); err != nil {
		return err
	}
	if len(columns) == 0 {
		return nil
	}

	var setClauses []string
	var values []any
	for _, column := range columns {
		field, err := data.FieldByIndexErr(column.field.Index)
		if err != nil {
			return err
		}
		value, err := columnValue(column.field.Type, field)
		if err != nil {
			return fmt.Errorf("encoding %s: %w", column.field.Name, err)
		}
		values = append(values, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = %s", a.dialect.quoteIdentifier(column.name), a.dialect.placeholder(len(values))))
	}

	// Add ID to values for WHERE clause
	values = append(values, id)

	queryStr := fmt.Sprintf(
		"UPDATE %s SET %s WHERE %s = %s",
		a.dialect.quoteTable(a.getTableName(resource)),
		strings.Join(setClauses, ", "),
		a.primaryKeyColumn(resource),
		a.dialect.placeholder(len(values)),
	)

	if _, err := a.loggedExecContext(ctx, queryStr, values...); err != nil {
		return fmt.Errorf("failed to update record: %w", err)
	}

	return nil
}

// Delete deletes a record by ID. Rows linking it to related records through
// a many-to-many join table go with it, in the same transaction.
func (a *Adapter) Delete(ctx context.Context, resource *core.Resource, id any) error {
	// Check if record exists first
	if _, err := a.GetByID(ctx, resource, id); err != nil {
		return err
	}

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, relation := range resource.ManyToMany {
		join := relation.Through
		if join.Table == "" || join.OwnerColumn == "" {
			continue
		}
		table, owner, _ := a.joinNames(join)
		query := fmt.Sprintf("DELETE FROM %s WHERE %s = %s", table, owner, a.dialect.placeholder(1))
		if _, err := a.loggedExecOn(ctx, tx, query, id); err != nil {
			return fmt.Errorf("failed to remove links: %w", err)
		}
	}

	query := fmt.Sprintf("DELETE FROM %s WHERE %s = %s",
		a.dialect.quoteTable(a.getTableName(resource)), a.primaryKeyColumn(resource), a.dialect.placeholder(1))
	if _, err := a.loggedExecOn(ctx, tx, query, id); err != nil {
		return fmt.Errorf("failed to delete record: %w", err)
	}

	return tx.Commit()
}

// GetSchema returns schema information for the resource
func (a *Adapter) GetSchema(resource *core.Resource) (*core.Schema, error) {
	schema := &core.Schema{
		Fields:     make([]core.FieldInfo, len(resource.Fields)),
		PrimaryKey: resource.PrimaryKey,
		TableName:  a.getTableName(resource),
		Metadata:   make(map[string]any),
	}

	copy(schema.Fields, resource.Fields)

	return schema, nil
}

// ValidateData validates data before operations
func (a *Adapter) ValidateData(resource *core.Resource, data any) error {
	if data == nil {
		return fmt.Errorf("data cannot be nil")
	}

	dataType := reflect.TypeOf(data)
	if dataType != resource.ModelType && dataType.Elem() != resource.ModelType.Elem() {
		return fmt.Errorf("data type mismatch: expected %v, got %v", resource.ModelType, dataType)
	}

	return nil
}

// Count returns the total number of records
func (a *Adapter) Count(ctx context.Context, resource *core.Resource, filters map[string]any) (int64, error) {
	where, args, err := a.whereClause(resource, filters)
	if err != nil {
		return 0, err
	}

	queryStr := fmt.Sprintf("SELECT COUNT(*) FROM %s", a.dialect.quoteTable(a.getTableName(resource))) + where

	var count int64
	start := time.Now()
	err = a.db.QueryRowContext(ctx, queryStr, args...).Scan(&count)
	duration := time.Since(start)
	if err != nil {
		a.logger.LogError(queryStr, args, duration, err)
		return 0, fmt.Errorf("failed to count records: %w", err)
	}
	a.logger.LogQuery(queryStr, args, duration, 1)

	return count, nil
}

// Search performs a basic text search across searchable fields
func (a *Adapter) Search(ctx context.Context, resource *core.Resource, searchQuery string) ([]any, error) {
	tableName := a.dialect.quoteTable(a.getTableName(resource))

	// Build search query for searchable fields
	var conditions []string
	var args []any

	for _, field := range resource.Fields {
		if field.Searchable && field.Type == "string" {
			// Use resource's column name resolution
			columnName := resource.GetColumnName(field.Name)
			args = append(args, "%"+searchQuery+"%")
			conditions = append(conditions, a.dialect.containsIgnoringCase(a.dialect.quoteIdentifier(columnName), a.dialect.placeholder(len(args))))
		}
	}

	if len(conditions) == 0 {
		// If no searchable fields, return empty results
		return []any{}, nil
	}

	// Join conditions with OR
	whereClause := strings.Join(conditions, " OR ")
	queryStr := fmt.Sprintf("SELECT * FROM %s WHERE %s", tableName, whereClause)

	start := time.Now()
	rows, err := a.loggedQueryContext(ctx, queryStr, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to search records: %w", err)
	}
	defer rows.Close()

	var items []any
	for rows.Next() {
		item := reflect.New(resource.ModelType.Elem()).Interface()

		if err := a.scanRowIntoStruct(rows, resource, item); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		items = append(items, item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	// Log the query with row count
	duration := time.Since(start)
	a.logger.LogQuery(queryStr, args, duration, len(items))

	return items, nil
}
