package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"reflect"
	"strings"
	"testing"
)

// TestCapturedArguments ensures query reuse cannot change a caller's slice or binary values.
func TestCapturedArguments(t *testing.T) {
	db := DB{cfg: &Config{Dialect: Postgres}}
	model := Model[int]{Columns: []string{"id"}}
	b := []byte("abc")
	args := []any{b}
	q := model.Query(db)
	direct := q.Where("id = ?", args...)
	if &args[0].([]byte)[0] != &b[0] {
		t.Fatal("caller slice mutated")
	}
	set := q.Where("id IN ?", [][]byte{b})
	b[0] = 'X'
	args[0] = nil
	for _, source := range []Query[int]{direct, set} {
		for _, item := range []Query[int]{source, source.Where("id <> ?", 1), source} {
			var sql strings.Builder
			values, err := writeWhere(t.Context(), item.db, &sql, item.filters, nil)
			if err != nil || !reflect.DeepEqual(values[0], []byte("abc")) || len(values) != len(item.filters) {
				t.Fatal(values, err)
			}
		}
	}
}

// hookedChild represents a record whose callback may retain a pointer into the scan buffer.
type hookedChild struct{ parent *int }

// AfterFind marks rows that must be copied before attachment.
func (*hookedChild) AfterFind(context.Context, DB) error { return nil }

// TestHookedAttachment keeps nullable and hook-owned children out of the fast path.
func TestHookedAttachment(t *testing.T) {
	id := 1
	rows := []hookedChild{{&id}, {nil}}
	spans := make(map[int]childSpan)
	grouped := groupRelated(rows, func(c *hookedChild) *int { return c.parent }, spans)
	if len(grouped) != 1 || &grouped[0] == &rows[0] || spans[id] != (childSpan{0, 1}) {
		t.Fatal(grouped, spans)
	}
}

// TestNamedBuffers preserves a named slice's type and nil state while callers reuse its backing array.
func TestNamedBuffers(t *testing.T) {
	type payload []byte
	input := payload("abc")
	args := cloneArgs([]any{input, payload(nil), payload{}, nil})
	input[0] = 'z'
	if !reflect.DeepEqual(args, []any{payload("abc"), payload(nil), payload{}, nil}) {
		t.Fatal(args)
	}
}

// TestKeyListValidation checks hand-written bindings and combined parameter counts before execution.
func TestKeyListValidation(t *testing.T) {
	type pair [2]int
	type query struct{ Bound[int, pair, query] }
	db := DB{cfg: &Config{Dialect: SQLite}}
	model := Model[int]{Name: "pairs", Columns: []string{"a", "b"}, Keys: []string{"a", "b"}}
	bind := func(parts func(pair) []any) query {
		return Bind(db, &model, parts, func(b Bound[int, pair, query]) query { return query{b} })
	}
	ids := []pair{{1, 2}}
	if bind(nil).WhereIDs(ids).err == nil {
		t.Fatal("missing key adapter")
	}
	if bind(func(pair) []any { return []any{1} }).WhereIDs(ids).err == nil {
		t.Fatal("partial key")
	}
	q := bind(func(k pair) []any { return []any{k[0], k[1]} })
	if q.WhereIDs(make([]pair, 500)).err == nil {
		t.Fatal("exceeded dialect budget")
	}
	full := q.Where("a > ?", 0).WhereIDs(make([]pair, 499))
	if _, n, err := full.Inspect(t.Context()); err != nil || n != 999 {
		t.Fatal(n, err)
	}
	if _, _, err := q.Where("a BETWEEN ? AND ?", 0, 2).WhereIDs(make([]pair, 499)).Inspect(t.Context()); err == nil {
		t.Fatal("ignored preceding placeholders")
	}
	model.Keys[1] = "missing"
	if q.WhereIDs(ids).err == nil {
		t.Fatal("unmapped key column")
	}
	model.Keys[1], model.Columns[1] = "bad name", "bad name"
	if _, _, err := q.WhereIDs(ids).Inspect(t.Context()); err == nil {
		t.Fatal("invalid mapped identifier")
	}
}

// TestFrozenPolicy separates the checked tenant key from mutable resolver buffers.
func TestFrozenPolicy(t *testing.T) {
	key := []byte("east")
	db := DB{cfg: &Config{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) {
		return []Constraint{{Column: "tenant", Value: key}}, nil
	}}}
	model := Model[int64]{Columns: []string{"id", "tenant"}, ID: func(id *int64) *int64 { return id }}
	q, err := secureQuery(t.Context(), model.Query(db), db, true)
	if err != nil {
		t.Fatal(err)
	}
	copy(key, "west")
	if err := validateValues(q, []any{key}); err != ErrScope {
		t.Fatal(err)
	}
	if err := validateValues(q, []any{[]byte("east")}); err != nil {
		t.Fatal(err)
	}
	if string(q.filters[0].args[0].([]byte)) != "east" {
		t.Fatal("policy changed")
	}
}

// TestIncompleteBindings rejects missing or null key components before inserting.
func TestIncompleteBindings(t *testing.T) {
	model := Model[int]{Columns: []string{"a", "b"}, Keys: []string{"a", "b"}, InsertColumns: []string{"a", "b"}}
	if err := freezeKeys(model.Query(DB{}), []any{1, []byte(nil)}); err == nil {
		t.Fatal("null component")
	}
	model.InsertColumns = []string{"a"}
	if err := freezeKeys(model.Query(DB{}), []any{1}); err == nil {
		t.Fatal("missing component")
	}
	model.Keys = nil
	model.InsertColumns = []string{"a", "b"}
	model.Bind = func(_ *int, d []any) { d[1] = 1 }
	if err := model.assignRequired(new(int), []Constraint{{Column: "b", Value: 1}}); err == nil {
		t.Fatal("non pointer binding")
	}
	model.Bind = func(_ *int, d []any) { d[1] = new([]byte) }
	if err := model.assignRequired(new(int), []Constraint{{Column: "b", Value: []byte(nil)}}); err != ErrScope {
		t.Fatal(err)
	}
	var p Path[int, int]
	if p.Where("id = ?", 1).child.err == nil || p.OrderBy("id").child.err == nil || p.WhereHas(p).child.err == nil {
		t.Fatal("zero path")
	}
}

// TestReportColumn preserves existing case folding while avoiding allocations on wide ASCII catalogs.
func TestReportColumn(t *testing.T) {
	for _, tc := range []struct {
		name, col string
		match     bool
	}{
		{"LastStatus", "last_status", true},
		{"ID", "_i__d_", true},
		{"Status", "status_code", false},
		{"StatusCode", "status", false},
		{"Status", "state", false},
		{"Key", "k_ey", true},
	} {
		if reportColumn(tc.name, tc.col) != tc.match {
			t.Fatal(tc)
		}
	}
	if n := testing.AllocsPerRun(100, func() {
		if !reportColumn("LastBackupAttempt", "last_backup_attempt") {
			t.Fatal("no match")
		}
	}); n != 0 {
		t.Fatal(n)
	}
}

// storedLabel requires its address to encode the database representation.
type storedLabel string

// Value exposes the difference between a driver value and the plain string.
func (label *storedLabel) Value() (driver.Value, error) {
	return "stored-" + string(*label), nil
}

// TestNullableAssignment preserves pointer-only encoders and bypasses them for SQL NULL.
func TestNullableAssignment(t *testing.T) {
	m := Model[int]{Columns: []string{"label"}}
	c := BindNullableColumn[int, storedLabel](&m, 0)
	got, err := driver.DefaultParameterConverter.ConvertValue(c.Set("west").value)
	if err != nil || got != "stored-west" {
		t.Fatal(got, err)
	}
	if c.SetNull().value != nil {
		t.Fatal("expected a SQL NULL argument")
	}
}

// TestBoundFieldValue distinguishes scanner addresses from stored pointers.
func TestBoundFieldValue(t *testing.T) {
	label := storedLabel("west")
	ptr := &label
	var absent *storedLabel
	for _, tc := range []struct{ dest, want any }{
		{&label, "west"}, {&ptr, "stored-west"}, {&absent, nil},
	} {
		if got, err := boundFieldValue(tc.dest); err != nil || got != tc.want {
			t.Fatal(got, err)
		}
	}
	for _, dest := range []any{nil, (*string)(nil), "west"} {
		if _, err := boundFieldValue(dest); err == nil {
			t.Fatalf("accepted invalid scan destination %T", dest)
		}
	}
}

// TestHavingArgument keeps the aggregate's encoding across nullable report shapes.
func TestHavingArgument(t *testing.T) {
	column := Column[int, storedLabel]{pointer: true}
	label := storedLabel("west")
	for _, v := range []any{label, &label, sql.Null[storedLabel]{V: label, Valid: true}} {
		got, err := driver.DefaultParameterConverter.ConvertValue(column.havingArgument(v))
		if err != nil || got != "stored-west" {
			t.Fatal(got, err)
		}
	}
	for _, v := range []any{(*storedLabel)(nil), sql.Null[storedLabel]{}} {
		if got := column.havingArgument(v); got != nil {
			t.Fatal(got)
		}
	}
	column.pointer = false
	if got := column.havingArgument(&label); got != label {
		t.Fatal(got)
	}
}

// TestNullableArguments preserves named codecs and the validity state of retained SQL inputs.
func TestNullableArguments(t *testing.T) {
	data := binaryCode("old")
	nullable := sql.Null[binaryCode]{V: data, Valid: true}
	id := int64(7)
	optional := sql.Null[*int64]{V: &id, Valid: true}
	name := sql.NullString{String: "first", Valid: true}
	var absent *sql.NullString
	args := cloneArgs([]any{nullable, &nullable, optional, &name, absent, sql.Null[[]byte]{}})
	data[0] = 'x'
	id = 8
	nullable.Valid = false
	name.String = "second"
	want := sql.Null[binaryCode]{V: binaryCode("old"), Valid: true}
	if !reflect.DeepEqual(args, []any{want, &want, sql.Null[*int64]{V: new(int64(7)), Valid: true}, &sql.NullString{String: "first", Valid: true}, absent, sql.Null[[]byte]{}}) {
		t.Fatal(args)
	}
}

// TestHookFieldOwnership covers optional bindings and SQL wrappers without
// treating an unrelated pointer on the record as a mapped scalar.
func TestHookFieldOwnership(t *testing.T) {
	type record struct {
		Data     sql.Null[[]byte]
		Optional *int64
		State    *int64
	}
	row := record{Data: sql.Null[[]byte]{V: []byte("a"), Valid: true}, State: new(int64(1))}
	pending := row
	m := Model[record]{Columns: []string{"data", "optional", "custom"}}
	dest := make([]any, len(m.Columns))
	isolateHookFields(&m, &pending, dest)
	m.Bind = func(r *record, d []any) { d[0], d[1], d[2] = &r.Data, &r.Optional, nil }
	isolateHookFields(&m, &pending, dest)
	pending.Data.V[0] = 'b'
	if string(row.Data.V) != "a" || !pending.Data.Valid || pending.Optional != nil || pending.State != row.State {
		t.Fatal(row, pending)
	}
}

// TestGeneratedComponent refuses to guess which key a database allocated.
func TestGeneratedComponent(t *testing.T) {
	type row struct{ ID int64 }
	m := Model[row]{Columns: []string{"owner", "id", "label"}, Keys: []string{"owner", "id"}, ID: func(r *row) *int64 { return &r.ID }}
	for _, cols := range [][]string{{"label"}, {"owner", "id", "label"}} {
		m.InsertColumns = cols
		if err := validateValues(m.Query(DB{}), make([]any, len(cols))); err == nil || !strings.Contains(err.Error(), "expected one generated key component") {
			t.Fatal(cols, err)
		}
	}
	m.InsertColumns = []string{"owner", "label"}
	if err := validateValues(m.Query(DB{}), []any{nil, "item"}); err == nil {
		t.Fatal("missing owner")
	}
	if err := validateValues(m.Query(DB{}), []any{int64(7), "item"}); err != nil {
		t.Fatal(err)
	}
}
