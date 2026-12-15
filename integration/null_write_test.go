package integration_test

import (
	"database/sql"
	"database/sql/driver"
	"testing"

	"goforj.dev/orm"
)

// nullableWriteCode panics if a missing model field reaches the encoder.
type nullableWriteCode string

// Value ensures nonnil model values retain their database representation.
func (code *nullableWriteCode) Value() (driver.Value, error) {
	return "encoded-" + string(*code), nil
}

// nullableWriteRow exercises the same bindings emitted for optional scalar fields.
type nullableWriteRow struct {
	ID   int64
	Name string
	Code *nullableWriteCode
}

// nullableWriteChange lends its arguments to repeated writes.
type nullableWriteChange []any

// Assignments exposes reused arguments so normalization cannot silently mutate them.
func (change nullableWriteChange) Assignments(*nullableWriteRow) ([]string, []any) {
	return []string{"code"}, change
}

// TestNullableModelWrites covers absent, empty, and present pointer-only encoders.
func TestNullableModelWrites(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			for _, operation := range []string{"insert", "insert many", "batch", "save new", "save existing", "selected", "change", "upsert"} {
				t.Run(operation, func(t *testing.T) {
					checkNullableWrite(t, dialect, operation)
				})
			}
		})
	}
}

// checkNullableWrite seeds an existing value for updates so a skipped NULL write cannot pass.
func checkNullableWrite(t *testing.T, dialect orm.Dialect, operation string) {
	t.Helper()
	pool := poolFor(t, dialect)
	key := generatedKey(dialect)
	if _, err := pool.Exec("CREATE TEMPORARY TABLE encoded_rows (id " + key + ", name VARCHAR(40) NOT NULL UNIQUE, code VARCHAR(40))"); err != nil {
		t.Fatal(err)
	}
	model := orm.Model[nullableWriteRow]{
		Name: "encoded_rows", Columns: []string{"id", "name", "code"},
		ID: func(row *nullableWriteRow) *int64 { return &row.ID },
		Bind: func(row *nullableWriteRow, args []any) {
			args[0], args[1], args[2] = &row.ID, &row.Name, &row.Code
		},
		Values: func(row *nullableWriteRow, args []any) {
			args[0], args[1] = row.Name, row.Code
		},
	}
	q := model.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
	code := orm.BindNullableColumn[nullableWriteRow, nullableWriteCode](&model, 2)
	rows := []nullableWriteRow{{Name: "absent"}, {Name: "empty", Code: new(nullableWriteCode(""))}, {Name: "present", Code: new(nullableWriteCode("west"))}}
	ctx := t.Context()
	switch operation {
	case "save existing", "selected", "change", "upsert":
		if _, err := pool.Exec("INSERT INTO encoded_rows (id,name,code) VALUES (1,'absent','old'),(2,'empty','old'),(3,'present','old')"); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	switch operation {
	case "insert many":
		err = q.InsertMany(ctx, rows)
	case "batch":
		err = q.InsertManyWithoutIDs(ctx, rows)
	case "upsert":
		name := orm.BindColumn[nullableWriteRow, string](&model, 1)
		err = q.OnConflict(name).Replace(code).Upsert(ctx, rows)
	default:
		for i := range rows {
			row := &rows[i]
			id := int64(i + 1)
			one := q.Where("id = ?", id)
			switch operation {
			case "insert":
				err = q.Insert(ctx, row)
			case "save existing":
				row.ID = id
				fallthrough
			case "save new":
				err = q.Save(ctx, row)
			case "selected":
				_, err = one.Select(code).Update(ctx, *row)
			case "change":
				change := nullableWriteChange{row.Code}
				for range 2 {
					if _, err = one.Update(ctx, change); err != nil {
						t.Fatal(err)
					}
					if got, ok := change[0].(*nullableWriteCode); !ok || got != row.Code {
						t.Fatal("change arguments mutated")
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	assertNullableWrites(t, pool)
}

// assertNullableWrites checks stored data independently of the application's scanner.
func assertNullableWrites(t *testing.T, pool *sql.DB) {
	t.Helper()
	rows, err := pool.QueryContext(t.Context(), "SELECT name, code FROM encoded_rows ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, tc := range []struct {
		name string
		want sql.NullString
	}{{"absent", sql.NullString{}}, {"empty", sql.NullString{String: "encoded-", Valid: true}}, {"present", sql.NullString{String: "encoded-west", Valid: true}}} {
		var name string
		var got sql.NullString
		if !rows.Next() {
			t.Fatal("missing", tc.name, rows.Err())
		}
		if err := rows.Scan(&name, &got); err != nil || name != tc.name || got != tc.want {
			t.Fatalf("%s: got %s %+v, want %+v: %v", tc.name, name, got, tc.want, err)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected extra row or error", rows.Err())
	}
}
