package orm

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
)

type shiftedKey struct{ sql.NullInt64 }

// Value simulates a custom mapping that would change the supplied owner.
func (k shiftedKey) Value() (driver.Value, error) { return k.Int64 + 1, nil }

// TestRelatedKeyConversions guards against overflow and ownership changes in custom scanners.
func TestRelatedKeyConversions(t *testing.T) {
	type record struct {
		Small    int8
		Optional *int32
		Owner    sql.NullInt16
		Other    shiftedKey
		Text     string
	}
	m := Model[record]{Columns: []string{"id", "small", "optional", "owner", "other", "text"}, Bind: func(v *record, d []any) {
		d[1], d[2], d[3], d[4], d[5] = &v.Small, &v.Optional, &v.Owner, &v.Other, &v.Text
	}}
	var v record
	rules := []Constraint{{"small", int64(127)}, {"optional", int64(5)}, {"owner", int64(3)}}
	if err := m.assignRequired(&v, rules); err != nil || v.Small != 127 || v.Optional == nil || *v.Optional != 5 || !v.Owner.Valid || v.Owner.Int16 != 3 {
		t.Fatal(v, err)
	}
	if err := m.assignRequired(&v, rules); err != nil {
		t.Fatal(err)
	}
	if err := m.assignRequired(&v, []Constraint{{"owner", int64(4)}}); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	for _, r := range []Constraint{{"small", int64(128)}, {"small", int64(-129)}, {"optional", int64(1 << 32)}, {"owner", int64(1 << 16)}, {"other", int64(3)}, {"text", int64(1)}, {"optional", new(int64)}, {"owner", nil}} {
		if err := m.assignRequired(new(record), []Constraint{r}); !errors.Is(err, ErrScope) {
			t.Fatal(r, err)
		}
	}
}

// TestStringOwnerConversions permits typed owner keys while preserving caller-supplied foreign keys.
func TestStringOwnerConversions(t *testing.T) {
	type ownerID string
	type record struct {
		Required string
		Optional *ownerID
	}
	m := Model[record]{Columns: []string{"id", "owner", "other"}, Bind: func(v *record, d []any) { d[1], d[2] = &v.Required, &v.Optional }}
	var v record
	if err := m.assignRequired(&v, []Constraint{{"owner", ownerID("parent")}, {"other", "parent"}}); err != nil || v.Required != "parent" || v.Optional == nil || *v.Optional != "parent" {
		t.Fatal(v, err)
	}
	if err := m.assignRequired(&v, []Constraint{{"other", "different"}}); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
}
