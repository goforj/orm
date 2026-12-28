package integration_test

import (
	"bytes"
	"testing"

	"goforj.dev/orm"
)

// TestTypedProjectionBinaryRows preserves binary ownership and storage decoding as result slices grow.
func TestTypedProjectionBinaryRows(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec(`CREATE TEMPORARY TABLE projection_values(id INTEGER PRIMARY KEY, plain BLOB, named BLOB, optional BLOB, encoded TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(`WITH RECURSIVE ids(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM ids WHERE id<513)
		INSERT INTO projection_values SELECT id,
		CASE id%3 WHEN 1 THEN X'0102' WHEN 2 THEN X'' ELSE NULL END,
		CASE id%3 WHEN 1 THEN X'0102' WHEN 2 THEN X'' ELSE NULL END,
		CASE id%3 WHEN 1 THEN X'0102' WHEN 2 THEN X'' ELSE NULL END,
		'"stored"' FROM ids`); err != nil {
		t.Fatal(err)
	}
	model := orm.Model[int]{
		Name: "projection_values", Columns: []string{"id", "plain", "named", "optional", "encoded"},
		Storage: map[string]orm.FieldStorage{"encoded": orm.FieldStorage{}.JSON()},
	}
	type result struct {
		ID       int64
		Plain    []byte
		Named    binaryPayload
		Optional *binaryPayload
		Encoded  string
	}
	q := model.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).OrderBy("id")
	for _, report := range []bool{false, true} {
		var rows []result
		var err error
		if report {
			rows, err = q.Report[result]().All(t.Context())
		} else {
			rows, err = orm.ProjectWith[result](t.Context(), q)
		}
		if err != nil || len(rows) != 513 {
			t.Fatal(len(rows), err)
		}
		for i, row := range rows {
			if row.ID != int64(i+1) || row.Encoded != "stored" {
				t.Fatalf("row %d: %+v", i, row)
			}
			if row.ID%3 == 0 {
				if row.Plain != nil || row.Named != nil || row.Optional != nil {
					t.Fatalf("NULL row %d: %+v", i, row)
				}
				continue
			}
			want := []byte{}
			if row.ID%3 == 1 {
				want = []byte{1, 2}
			}
			if row.Plain == nil || row.Named == nil || row.Optional == nil || *row.Optional == nil ||
				!bytes.Equal(row.Plain, want) || !bytes.Equal(row.Named, want) || !bytes.Equal(*row.Optional, want) {
				t.Fatalf("binary row %d: %+v", i, row)
			}
		}
	}
}
