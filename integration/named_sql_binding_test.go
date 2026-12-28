package integration_test

import (
	"testing"

	"goforj.dev/orm"
)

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
