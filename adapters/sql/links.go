package sql

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/preslavrachev/backoffice/core"
)

// Related returns the records linked to the owner through the join table.
func (a *Adapter) Related(ctx context.Context, link core.Link) ([]any, error) {
	key := a.primaryKeyColumn(link.Related)
	query := fmt.Sprintf(
		"SELECT * FROM %s WHERE %s IN (%s) ORDER BY %s",
		a.dialect.quoteTable(a.getTableName(link.Related)), key, a.linkedIDs(link.Join), key,
	)
	return a.queryRecords(ctx, link.Related, query, link.OwnerID)
}

// Attachable returns records not yet linked to the owner that match the lookup.
func (a *Adapter) Attachable(ctx context.Context, link core.Link, lookup core.Lookup) ([]any, error) {
	args := []any{link.OwnerID}
	var order, matches []string
	for _, field := range lookup.Fields {
		column, err := a.column(link.Related, field)
		if err != nil {
			return nil, err
		}
		order = append(order, column)
		if lookup.Term != "" {
			args = append(args, "%"+lookup.Term+"%")
			matches = append(matches, a.dialect.containsIgnoringCase(column, a.dialect.placeholder(len(args))))
		}
	}

	key := a.primaryKeyColumn(link.Related)
	where := fmt.Sprintf("%s NOT IN (%s)", key, a.linkedIDs(link.Join))
	if len(matches) > 0 {
		where += " AND (" + strings.Join(matches, " OR ") + ")"
	}

	query := fmt.Sprintf(
		"SELECT * FROM %s WHERE %s ORDER BY %s LIMIT %d",
		a.dialect.quoteTable(a.getTableName(link.Related)), where,
		strings.Join(append(order, key), ", "), lookup.Limit,
	)
	return a.queryRecords(ctx, link.Related, query, args...)
}

// Attach links a record to the owner. Linking it twice keeps a single row.
func (a *Adapter) Attach(ctx context.Context, link core.Link, relatedID any) error {
	table, owner, related := a.joinNames(link.Join)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	exists := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = %s AND %s = %s",
		table, owner, a.dialect.placeholder(1), related, a.dialect.placeholder(2))
	var count int
	start := time.Now()
	if err := tx.QueryRowContext(ctx, exists, link.OwnerID, relatedID).Scan(&count); err != nil {
		a.logger.LogError(exists, []any{link.OwnerID, relatedID}, time.Since(start), err)
		return fmt.Errorf("checking link: %w", err)
	}
	a.logger.LogQuery(exists, []any{link.OwnerID, relatedID}, time.Since(start), 1)
	if count > 0 {
		return nil
	}

	insert := fmt.Sprintf("INSERT INTO %s (%s, %s) VALUES (%s, %s)",
		table, owner, related, a.dialect.placeholder(1), a.dialect.placeholder(2))
	start = time.Now()
	result, err := tx.ExecContext(ctx, insert, link.OwnerID, relatedID)
	if err != nil {
		a.logger.LogError(insert, []any{link.OwnerID, relatedID}, time.Since(start), err)
		return fmt.Errorf("adding link: %w", err)
	}
	a.logger.LogExec(insert, []any{link.OwnerID, relatedID}, time.Since(start), result)

	return tx.Commit()
}

// Detach removes the link only. The linked record stays.
func (a *Adapter) Detach(ctx context.Context, link core.Link, relatedID any) error {
	table, owner, related := a.joinNames(link.Join)
	query := fmt.Sprintf("DELETE FROM %s WHERE %s = %s AND %s = %s",
		table, owner, a.dialect.placeholder(1), related, a.dialect.placeholder(2))
	if _, err := a.loggedExecContext(ctx, query, link.OwnerID, relatedID); err != nil {
		return fmt.Errorf("removing link: %w", err)
	}
	return nil
}

func (a *Adapter) joinNames(join core.Join) (table, owner, related string) {
	return a.dialect.quoteTable(join.Table),
		a.dialect.quoteIdentifier(join.OwnerColumn),
		a.dialect.quoteIdentifier(join.RelatedColumn)
}

// linkedIDs selects the IDs linked to the owner, given as the first argument.
// A NULL would make NOT IN match nothing, so it is left out.
func (a *Adapter) linkedIDs(join core.Join) string {
	table, owner, related := a.joinNames(join)
	return fmt.Sprintf("SELECT %s FROM %s WHERE %s = %s AND %s IS NOT NULL",
		related, table, owner, a.dialect.placeholder(1), related)
}

func (a *Adapter) queryRecords(ctx context.Context, resource *core.Resource, query string, args ...any) ([]any, error) {
	start := time.Now()
	rows, err := a.loggedQueryContext(ctx, query, args...)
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

	a.logger.LogQuery(query, args, time.Since(start), len(items))
	return items, nil
}
