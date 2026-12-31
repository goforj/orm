package integration_test

import (
	"database/sql"
	"errors"
	"testing"

	"goforj.dev/orm"
)

// requiredLabel lets the test verify that rejected NULLs retain their cause.
type requiredLabel string

// errLabelMissing is returned only if a scanner sees a database NULL.
var errLabelMissing = errors.New("missing label")

// Scan rejects a missing field on a present record.
func (label *requiredLabel) Scan(src any) error {
	if src == nil {
		return errLabelMissing
	}
	*label = requiredLabel(src.(string))
	return nil
}

// TestNamedSQLOptionalScanners separates a missing join from a nullable
// value on a real record, including fields handled by application scanners.
func TestNamedSQLOptionalScanners(t *testing.T) {
	type team struct {
		ID    int64
		Label sql.NullString
		Code  requiredLabel
	}
	type result struct{ Team *team }
	m := orm.Model[team]{
		Name: "teams", Columns: []string{"id", "label", "code"},
		Bind: func(v *team, d []any) { d[0], d[1], d[2] = &v.ID, &v.Label, &v.Code },
	}
	bind := func(row *result, fields *orm.SQLRow) { fields.Optional(&m, &row.Team) }
	stmt := orm.SQLStatement{DB: orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite}), Dialect: orm.SQLite,
		Text: `SELECT NULL,NULL,NULL UNION ALL SELECT 1,NULL,'a' UNION ALL SELECT 2,'','b' UNION ALL SELECT 3,'Blue','c'`}
	rows, err := stmt.Projection(t.Context(), 3, bind)
	if err != nil || len(rows) != 4 || rows[0].Team != nil {
		t.Fatal(rows, err)
	}
	for i, want := range []team{
		{ID: 1, Code: "a"},
		{ID: 2, Label: sql.NullString{Valid: true}, Code: "b"},
		{ID: 3, Label: sql.NullString{Valid: true, String: "Blue"}, Code: "c"},
	} {
		if got := rows[i+1].Team; got == nil || *got != want {
			t.Fatalf("team %d: got %v, want %v", i, got, want)
		}
	}
	stmt.Text += " UNION ALL SELECT 4,'bad',NULL"
	if got, err := stmt.Projection(t.Context(), 3, bind); !errors.Is(err, errLabelMissing) || got != nil {
		t.Fatal("scanner failure returned partial rows or lost its cause", got, err)
	}
	stmt.Text = "SELECT NULL, 'bad', 'c'"
	if got, err := stmt.Projection(t.Context(), 3, bind); err == nil || got != nil {
		t.Fatal("NULL in a required scalar was accepted", got, err)
	}
}

// TestNamedSQLProjectionBindingChanges adapts binary destinations selected after a plain first row.
func TestNamedSQLProjectionBindingChanges(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	stmt := orm.SQLStatement{
		DB: orm.Open(pool, orm.Config{Dialect: orm.SQLite}), Dialect: orm.SQLite,
		Text: "SELECT '' UNION ALL SELECT X''",
	}
	type result struct {
		Text string
		Blob []byte
	}
	calls := 0
	rows, err := stmt.Projection(t.Context(), 1, func(row *result, dest *orm.SQLRow) {
		calls++
		if calls == 1 {
			dest.Field(&row.Text)
		} else {
			dest.Field(&row.Blob)
		}
	})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if rows[1].Blob == nil || len(rows[1].Blob) != 0 {
		t.Fatalf("empty BLOB became NULL: %#v", rows[1].Blob)
	}
}

// TestNamedSQLProjectionStorageChanges decodes storage introduced after a plain first row.
func TestNamedSQLProjectionStorageChanges(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	stmt := orm.SQLStatement{
		DB: orm.Open(pool, orm.Config{Dialect: orm.SQLite}), Dialect: orm.SQLite,
		Text: `SELECT 'plain' UNION ALL SELECT '"decoded"'`,
	}
	type result struct{ Text string }
	mapping := orm.Model[result]{
		Storage: map[string]orm.FieldStorage{"text": orm.FieldStorage{Text: true}.JSON()},
	}
	calls := 0
	rows, err := stmt.Projection(t.Context(), 1, func(row *result, dest *orm.SQLRow) {
		calls++
		if calls == 1 {
			dest.Field(&row.Text)
		} else {
			dest.Stored(&mapping, "text", &row.Text)
		}
	})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if rows[0].Text != "plain" || rows[1].Text != "decoded" {
		t.Fatal("projection skipped storage decoding", rows)
	}
}

// TestNamedSQLOptionalBinaries keeps staged join fields accessible after binary scanner selection.
func TestNamedSQLOptionalBinaries(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	type attachment struct {
		Plain []byte
		Named binaryPayload
	}
	model := orm.Model[attachment]{
		Name: "attachments", Columns: []string{"plain", "named"},
		Bind: func(row *attachment, dest []any) { dest[0], dest[1] = &row.Plain, &row.Named },
	}
	type result struct {
		Label      string
		Other      string
		Attachment *attachment
	}
	stmt := orm.SQLStatement{DB: orm.Open(pool, orm.Config{Dialect: orm.SQLite}), Dialect: orm.SQLite,
		Text: "SELECT 'plain', 'start' UNION ALL SELECT X'', X'0102' UNION ALL SELECT NULL, NULL UNION ALL SELECT X'03', X''"}
	for _, size := range []int{0, 2, 4} {
		calls := 0
		rows, err := stmt.Projection(t.Context(), size, func(r *result, fields *orm.SQLRow) {
			calls++
			if calls == 1 {
				fields.Field(&r.Label)
				fields.Field(&r.Other)
				return
			}
			fields.Optional(&model, &r.Attachment)
		})
		if err != nil || len(rows) != 4 {
			t.Fatal(rows, err)
		}
		first, last := rows[1].Attachment, rows[3].Attachment
		if rows[0].Label != "plain" || rows[2].Attachment != nil || first == nil || last == nil {
			t.Fatal("incorrect optional membership", rows)
		}
		if first.Plain == nil || len(first.Plain) != 0 || string(first.Named) != "\x01\x02" || string(last.Plain) != "\x03" || last.Named == nil || len(last.Named) != 0 {
			t.Fatal("incorrect optional binary values", first, last)
		}
	}
}

// TestNamedSQLOptionalStorage distinguishes missing joins from stored NULL and empty values.
func TestNamedSQLOptionalStorage(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	type document struct {
		ID    int64
		Body  []byte
		Label *string
	}
	model := orm.Model[document]{
		Name: "documents", Columns: []string{"id", "body", "label"},
		Bind: func(r *document, dest []any) { dest[0], dest[1], dest[2] = &r.ID, &r.Body, &r.Label },
		Storage: map[string]orm.FieldStorage{
			"body":  orm.FieldStorage{Binary: true}.Compress(markers{}),
			"label": orm.FieldStorage{Text: true}.JSON(),
		},
	}
	type result struct{ Document *document }
	bind := func(row *result, fields *orm.SQLRow) { fields.Optional(&model, &row.Document) }
	stmt := orm.SQLStatement{DB: orm.Open(pool, orm.Config{Dialect: orm.SQLite}), Dialect: orm.SQLite,
		Text: `SELECT NULL, NULL, NULL UNION ALL SELECT 1, NULL, NULL
			UNION ALL SELECT 2, X'43', '"empty"' UNION ALL SELECT 3, X'430102', NULL`}
	rows, err := stmt.Projection(t.Context(), 3, bind)
	if err != nil || len(rows) != 4 || rows[0].Document != nil {
		t.Fatal(rows, err)
	}
	null, empty, full := rows[1].Document, rows[2].Document, rows[3].Document
	if null == nil || null.ID != 1 || null.Body != nil || null.Label != nil ||
		empty == nil || empty.ID != 2 || empty.Body == nil || len(empty.Body) != 0 || empty.Label == nil || *empty.Label != "empty" ||
		full == nil || full.ID != 3 || string(full.Body) != "\x01\x02" || full.Label != nil {
		t.Fatal("incorrect optional storage values", null, empty, full)
	}
	for _, bad := range []string{"SELECT 4, X'', NULL", "SELECT 4, X'43', 'bad JSON'"} {
		invalid := stmt
		invalid.Text += " UNION ALL " + bad
		if got, err := invalid.Projection(t.Context(), 3, bind); err == nil || got != nil {
			t.Fatal("partial rows escaped a failed decode", got, err)
		}
	}
}
