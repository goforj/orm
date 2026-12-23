package integration_test

import (
	"bytes"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"goforj.dev/orm"
)

// TestRawAs checks driver labels, nullable values and cursor ownership inside a transaction.
func TestRawAs(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.MySQL, orm.Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			var log bytes.Buffer
			db := orm.Open(pool, orm.Config{Dialect: dialect, Logger: orm.NewConsoleLogger(&log)})
			ctx := t.Context()
			type Row struct {
				OwnerID *int64
				Label   sql.NullString
				ID      int64
				Local   string `db:"-"`
				private int
			}
			if _, err := pool.Exec("INSERT INTO monitors VALUES (1,'One',true,'up',9),(2,'Two',true,NULL,NULL)"); err != nil {
				t.Fatal(err)
			}
			placeholder := "?"
			if dialect == orm.Postgres {
				placeholder = "$1"
			}
			query := "SELECT id, last_status AS label, owner_id FROM monitors WHERE id >= " + placeholder + " ORDER BY id"
			err := db.Transaction(ctx, func(tx orm.DB) error {
				rows, err := tx.RawAs[Row](ctx, query, 1)
				if err != nil {
					return err
				}
				ownerID := int64(9)
				want := []Row{
					{ID: 1, OwnerID: &ownerID, Label: sql.NullString{String: "up", Valid: true}},
					{ID: 2},
				}
				if !reflect.DeepEqual(rows, want) {
					t.Errorf("unexpected rows %+v", rows)
				}
				empty, err := tx.RawAs[Row](ctx, query, 3)
				if err == nil && (empty == nil || len(empty) != 0) {
					t.Errorf("empty result %+v", empty)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(log.String(), " · rows 2") || !strings.Contains(log.String(), " · rows 0") {
				t.Fatal(log.String())
			}
		})
	}
}

// TestRawAsLayout rejects schema drift before reading the first row.
func TestRawAsLayout(t *testing.T) {
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite})
	ctx := t.Context()
	type Row struct{ UserID int }
	for _, tc := range []struct{ query, reason string }{
		{"SELECT 1 AS user_id,2 AS UserID WHERE false", "ambiguous column"},
		{"SELECT 1 AS user_id,2 AS name WHERE false", "no matching field"},
		{"SELECT 1 AS id WHERE false", "missing column"},
		{"SELECT 1 AS user_id UNION ALL SELECT 'bad'", "Scan error"},
		{"SELECT missing FROM monitors", "missing"},
	} {
		rows, err := db.RawAs[Row](ctx, tc.query)
		if rows != nil || err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s returned %v, %v", tc.query, rows, err)
		}
	}
	if _, err := db.RawAs[struct{ ID, Id int }](ctx, "SELECT 1 AS id"); err == nil || !strings.Contains(err.Error(), "ambiguous column") {
		t.Fatal(err)
	}
	if _, err := db.RawAs[int](ctx, "invalid SQL"); err == nil || !strings.Contains(err.Error(), "requires a struct") {
		t.Fatal(err)
	}
	if _, err := db.Shard("tenant").RawAs[Row](ctx, "invalid SQL"); !errors.Is(err, orm.ErrScope) {
		t.Fatal(err)
	}
}

// TestRawAsBytes verifies that the slice owns its data after the cursor closes.
func TestRawAsBytes(t *testing.T) {
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite})
	type Row struct{ Payload []byte }
	rows, err := db.RawAs[Row](t.Context(), "SELECT x'41' AS payload UNION ALL SELECT x'' UNION ALL SELECT NULL")
	want := []Row{{Payload: []byte("A")}, {Payload: []byte{}}, {}}
	if err != nil || !reflect.DeepEqual(rows, want) {
		t.Fatal(rows, err)
	}
}
