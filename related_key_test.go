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

// TestMixedReferenceKeys checks absent, invalid and physically overlapping foreign keys.
func TestMixedReferenceKeys(t *testing.T) {
	type row struct {
		Raw     *string
		Encoded *roundTripKey
	}
	m := Model[row]{Columns: []string{"raw", "encoded"}, Bind: func(r *row, d []any) { d[0], d[1] = &r.Raw, &r.Encoded }}
	rows := []row{{Raw: new("::a"), Encoded: new(roundTripKey(":a"))}, {}}
	read := func(r *row) *roundTripKey { return (*roundTripKey)(r.Raw) }
	key, err := referenceKeys(&m, "raw", rows, read)
	if err != nil || key(&rows[1]) != nil || *key(&rows[0]) != ":a" {
		t.Fatal(err)
	}
	raw := referenceDecoder[row, string](&m, "encoded")
	if got, err := raw(&rows[0]); err != nil || got != "::a" {
		t.Fatal(got, err)
	}
	if _, err := raw(&rows[1]); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	for _, invalid := range []string{"bad", ":error", "!wrong"} {
		rows[0].Raw = &invalid
		if _, err := referenceKeys(&m, "raw", rows, read); !errors.Is(err, ErrScope) {
			t.Fatal(invalid, err)
		}
	}
	if _, err := relationshipKey((*roundTripKey)(nil)); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
}

// TestRelatedValueOwnership exercises predicate reuse after a hook edits its inputs.
func TestRelatedValueOwnership(t *testing.T) {
	type entry struct {
		Label *sql.NullString
		Body  []byte
	}
	m := Model[entry]{Columns: []string{"id", "label", "body"}, Bind: func(r *entry, d []any) { d[1], d[2] = &r.Label, &r.Body }}
	label := &sql.NullString{Valid: true, String: "first"}
	body := []byte("first")
	rules := []Constraint{{"label", label}, {"body", body}}
	var v entry
	if err := m.assignRequired(&v, rules); err != nil {
		t.Fatal(err)
	}
	v.Label.String = "second"
	v.Body[0] = 'z'
	if label.String != "first" || string(body) != "first" {
		t.Fatal(label, string(body))
	}
}

// TestScannedReferenceKeys protects the allocation-free path without bypassing mixed codecs.
func TestScannedReferenceKeys(t *testing.T) {
	type row struct {
		ID     roundTripKey
		Parent *roundTripKey
		Raw    string
	}
	rows := []row{{ID: "first", Parent: new(roundTripKey("parent")), Raw: "::child"}}
	bindings := 0
	m := Model[row]{Columns: []string{"id", "parent", "raw"}, Bind: func(r *row, d []any) {
		bindings++
		d[0], d[1], d[2] = &r.ID, &r.Parent, &r.Raw
	}}
	dest := []any{&rows[0].ID, &rows[0].Parent, &rows[0].Raw}
	id := func(r *row) *roundTripKey { return &r.ID }
	parent := func(r *row) *roundTripKey { return r.Parent }
	for column, get := range map[string]func(*row) *roundTripKey{"id": id, "parent": parent, "missing": id} {
		key, err := scannedReferenceKeys(&m, column, rows, get, dest)
		if err != nil || key(&rows[0]) != get(&rows[0]) || bindings != 0 {
			t.Fatal(column, err, bindings)
		}
	}
	if _, err := scannedReferenceKeys(&m, "id", nil, id, nil); err != nil || bindings != 0 {
		t.Fatal(err, bindings)
	}
	key, err := scannedReferenceKeys(&m, "raw", rows, id, dest)
	if err != nil || *key(&rows[0]) != ":child" {
		t.Fatal(err)
	}
	rows[0].Raw = "invalid"
	if _, err := scannedReferenceKeys(&m, "raw", rows, id, dest); !errors.Is(err, ErrScope) {
		t.Fatalf("invalid stored key returned %v", err)
	}
}
