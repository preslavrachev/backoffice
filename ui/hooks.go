package ui

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"

	"github.com/preslavrachev/backoffice/core"
)

// beforeUpdate runs the resource's hook on the stored record with the form
// applied to it. It returns that record, and the fields that need writing: the
// submitted ones and those the hook changed.
func (h *BackOfficeHandler) beforeUpdate(r *http.Request, resource *core.Resource, id any, recordID string) (any, []string, error) {
	item, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the record: %w", err)
	}

	// Adapters may return the record itself or a pointer to it, and may share
	// what it refers to. The hook gets its own copy.
	stored := reflect.Indirect(reflect.ValueOf(item))
	record := reflect.New(stored.Type())
	record.Elem().Set(stored)
	detacher{}.model(record.Elem())

	submitted, fields, _ := readForm(r, resource, recordID, item)
	for _, name := range fields {
		record.Elem().FieldByName(name).Set(reflect.ValueOf(submitted).Elem().FieldByName(name))
	}

	before := reflect.New(stored.Type())
	before.Elem().Set(record.Elem())
	detacher{}.model(before.Elem())

	if err := resource.BeforeSave(r.Context(), record.Interface(), false); err != nil {
		return nil, nil, err
	}

	for _, field := range resource.StoredFields() {
		if field.Name == resource.IDField || slices.Contains(fields, field.Name) {
			continue
		}
		old, oldErr := before.Elem().FieldByIndexErr(field.Index)
		changed, newErr := record.Elem().FieldByIndexErr(field.Index)
		if oldErr == nil && newErr == nil && !reflect.DeepEqual(old.Interface(), changed.Interface()) {
			fields = append(fields, field.Name)
		}
	}
	return record.Interface(), fields, nil
}

// detacher replaces the pointers, maps and slices reachable from a value with
// copies, so that changing them leaves the originals alone. It remembers each
// copy, which keeps cycles from recursing forever.
type detacher map[reference]reflect.Value

type reference struct {
	kind    reflect.Type
	address uintptr
	length  int
}

// model detaches the stored fields of a model. Those tagged db:"-" stay shared.
func (d detacher) model(model reflect.Value) {
	for i := range model.NumField() {
		info, field := model.Type().Field(i), model.Field(i)
		switch {
		case info.Tag.Get("db") == "-":
		case info.Anonymous && field.Kind() == reflect.Struct:
			d.model(field)
		case info.Anonymous && field.Kind() == reflect.Pointer && field.Type().Elem().Kind() == reflect.Struct:
			d.replace(field, d.model)
		default:
			d.value(field)
		}
	}
}

func (d detacher) value(value reflect.Value) {
	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		d.replace(value, d.value)
	case reflect.Interface:
		if value.IsNil() || !value.CanSet() {
			return
		}
		copied := reflect.New(value.Elem().Type()).Elem()
		copied.Set(value.Elem())
		d.value(copied)
		value.Set(copied)
	case reflect.Array:
		for i := range value.Len() {
			d.value(value.Index(i))
		}
	case reflect.Struct:
		for i := range value.NumField() {
			d.value(value.Field(i))
		}
	}
}

// replace swaps a pointer, map or slice for its copy. A pointer's target is
// detached with target.
func (d detacher) replace(value reflect.Value, target func(reflect.Value)) {
	if value.IsNil() || !value.CanSet() {
		return
	}
	key := reference{kind: value.Type(), address: value.Pointer()}
	if value.Kind() == reflect.Slice {
		key.length = value.Len()
	}
	if copied, seen := d[key]; seen {
		value.Set(copied)
		return
	}

	// Each copy is remembered before what it holds is detached
	switch value.Kind() {
	case reflect.Pointer:
		copied := reflect.New(value.Type().Elem())
		d[key] = copied
		copied.Elem().Set(value.Elem())
		target(copied.Elem())
		value.Set(copied)
	case reflect.Map:
		copied := reflect.MakeMapWithSize(value.Type(), value.Len())
		d[key] = copied
		for entries := value.MapRange(); entries.Next(); {
			element := reflect.New(value.Type().Elem()).Elem()
			element.Set(entries.Value())
			d.value(element)
			copied.SetMapIndex(entries.Key(), element)
		}
		value.Set(copied)
	case reflect.Slice:
		copied := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		d[key] = copied
		reflect.Copy(copied, value)
		for i := range copied.Len() {
			d.value(copied.Index(i))
		}
		value.Set(copied)
	}
}
