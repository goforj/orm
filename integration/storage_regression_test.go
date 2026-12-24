package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"goforj.dev/orm"
)

// tagList stores an object so skipping the named type's methods is observable.
type tagList []string

// MarshalJSON wraps the list in the application's wire format.
func (tags *tagList) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string][]string{"tags": *tags})
}

// UnmarshalJSON requires the same object shape on every read.
func (tags *tagList) UnmarshalJSON(data []byte) error {
	var doc struct{ Tags []string }
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	*tags = doc.Tags
	return nil
}

// serializedRow combines mutable hook inputs with an exact numeric document.
type serializedRow struct {
	ID     int64
	Meta   map[string][]string
	Tags   tagList
	Amount uint64
	reject bool
}

// Fields mirrors the generated declarations on the test mapping.
func (r serializedRow) Fields(f orm.Fields) {
	f.Field(r.Meta).JSON()
	f.Field(r.Tags).JSON()
	f.Field(r.Amount).JSON()
}

var errRejectRow = errors.New("rejected row")

// BeforeSave exercises three kinds of mutation before returning an error.
func (r *serializedRow) BeforeSave(context.Context, orm.DB) error {
	if r.reject {
		r.Meta["status"][0] = "modified"
		r.Meta["extra"] = []string{"added"}
		r.Tags[0] = "modified"
		return errRejectRow
	}
	return nil
}

// TestSerializedWritePaths checks the physical representation and the caller's retry state.
func TestSerializedWritePaths(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		_, err := pool.Exec("CREATE TEMPORARY TABLE serialized_rows(id " + generatedKey(dialect) + ", meta TEXT, tags TEXT, amount JSON)")
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		m := orm.Model[serializedRow]{
			Name:    "serialized_rows",
			Columns: []string{"id", "meta", "tags", "amount"},
			Storage: map[string]orm.FieldStorage{
				"meta":   orm.FieldStorage{Text: true}.JSON(),
				"tags":   orm.FieldStorage{Text: true}.JSON(),
				"amount": orm.FieldStorage{}.JSON(),
			},
			ID: func(r *serializedRow) *int64 { return &r.ID },
			Bind: func(r *serializedRow, d []any) {
				d[0], d[1], d[2], d[3] = &r.ID, &r.Meta, &r.Tags, &r.Amount
			},
			Values: func(r *serializedRow, d []any) {
				d[0], d[1], d[2] = r.Meta, r.Tags, r.Amount
			},
		}.WithStorage((*serializedRow).Fields)
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		row := serializedRow{
			Meta:   map[string][]string{"status": {"original"}},
			Tags:   tagList{"original"},
			Amount: ^uint64(0),
			reject: true,
		}
		rejected := func(err error) {
			t.Helper()
			if !errors.Is(err, errRejectRow) || len(row.Meta) != 1 || row.Meta["status"][0] != "original" || row.Tags[0] != "original" {
				t.Fatalf("failed hook left caller with %+v: %v", row, err)
			}
		}
		rejected(q.Insert(ctx, &row))
		row.reject = false
		if err := q.Insert(ctx, &row); err != nil {
			t.Fatal(err)
		}
		verify := func() {
			t.Helper()
			var tags, amount string
			if err := pool.QueryRow("SELECT tags, amount FROM serialized_rows").Scan(&tags, &amount); err != nil {
				t.Fatal(err)
			}
			if tags != `{"tags":["original"]}` || strings.TrimSpace(amount) != "18446744073709551615" {
				t.Fatalf("stored tags=%s amount=%s", tags, amount)
			}
			if got, err := q.First(ctx); err != nil || !reflect.DeepEqual(got, row) {
				t.Fatalf("got %+v, want %+v: %v", got, row, err)
			}
		}
		verify()
		amounts, err := orm.Pluck[any](ctx, q, "amount")
		if err != nil || len(amounts) != 1 || amounts[0] != json.Number("18446744073709551615") {
			t.Fatalf("dynamic JSON projection %v: %v", amounts, err)
		}
		row.reject = true
		rejected(q.Save(ctx, &row))
		row.reject = false
		if err := q.Save(ctx, &row); err != nil {
			t.Fatal(err)
		}
		verify()
		if _, err := q.Where("id = ?", row.ID).UpdateColumn(ctx, "tags", []string{"original"}); err != nil {
			t.Fatal(err)
		}
		verify()
		if dialect == orm.SQLite {
			if _, err := q.Where("id = ?", row.ID).UpdateColumn(ctx, "amount", uint64(3456)); err != nil {
				t.Fatal(err)
			}
			var document string
			if err := pool.QueryRow("SELECT json(amount) FROM serialized_rows").Scan(&document); err != nil || document != "3456" {
				t.Fatalf("SQLite interpreted numeric JSON as %q: %v", document, err)
			}
		}
	})
}
