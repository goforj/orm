package orm

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestScalarExpressions checks placeholder numbering and dialect-specific null ordering.
func TestScalarExpressions(t *testing.T) {
	type record struct {
		ID, Other int64
		Name      string
	}
	m := Model[record]{Name: "records", Columns: []string{"id", "name", "other"}}
	id := BindColumn[record, int64](&m, 0)
	name := BindTextColumn[record, string](&m, 1).Trim().Lower()
	other := BindColumn[record, int64](&m, 2)
	for _, dialect := range []Dialect{SQLite, Postgres, MySQL} {
		d := DB{cfg: &Config{Dialect: dialect}}
		q := m.Query(d).Filter(id.Gt(2)).Filter(name.Matches(" A ")).Filter(id.Compare(NE, other)).Sort(name.Desc().NullsLast(), id.Asc())
		text, args, err := selectSQL(t.Context(), q, d, "*", false)
		if q.err != nil || err != nil || !reflect.DeepEqual(args, []any{int64(2), " A "}) {
			t.Fatal(text, args, q.err, err)
		}
		quote, param := "\"", "?"
		if dialect == MySQL {
			quote = "`"
		}
		if dialect == Postgres {
			param = "$2"
		}
		scalar := "LOWER(TRIM(" + quote + "name" + quote + "))"
		if !strings.Contains(text, scalar+" = LOWER(TRIM("+param+"))") || !strings.Contains(text, quote+"id"+quote+" <> "+quote+"other"+quote) {
			t.Fatal(text)
		}
		expected := scalar + " DESC NULLS LAST," + quote + "id" + quote
		if dialect == MySQL {
			expected = scalar + " IS NULL," + scalar + " DESC," + quote + "id" + quote
		}
		if !strings.HasSuffix(text, " ORDER BY "+expected) {
			t.Fatal(text)
		}
	}
}

// TestExpressionSets checks lists, ranges and nulls with ordinary and normalized fields.
func TestExpressionSets(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"name"}}
	d := DB{cfg: &Config{Dialect: Postgres}}
	name := BindTextColumn[int, string](&m, 0)
	for _, tc := range []struct {
		c     Condition[int]
		want  string
		count int
	}{
		{name.Trim().In("a", "b"), `TRIM("name") IN ($1,$2)`, 2},
		{name.Trim().NotIn(), "", 0},
		{name.Trim().In(), "1=0", 0},
		{name.Trim().Between("a", "z"), `TRIM("name") BETWEEN $1 AND $2`, 2},
		{name.Upper().IsNull(), `UPPER("name") IS NULL`, 0},
		{name.Upper().IsNotNull(), `UPPER("name") IS NOT NULL`, 0},
		{name.In(), "1=0", 0},
		{name.NotIn(), "", 0},
		{name.NotIn("a", "b"), `"name" NOT IN ($1,$2)`, 2},
		{name.In("foo"), `"name" IN ($1)`, 1},
		{name.Ne("a"), `"name" <> $1`, 1},
		{name.Gte("a"), `"name" >= $1`, 1},
		{name.Lte("z"), `"name" <= $1`, 1},
	} {
		q := m.Query(d).Filter(tc.c)
		text, args, err := selectSQL(t.Context(), q, d, "*", false)
		if q.err != nil || err != nil || !strings.Contains(text, tc.want) || len(args) != tc.count {
			t.Fatal(tc.want, text, args, q.err, err)
		}
	}
	data := []byte("a")
	q := m.Query(d).Filter(BindColumn[int, []byte](&m, 0).Eq(data))
	data[0] = 'z'
	_, args, err := selectSQL(t.Context(), q, d, "*", false)
	if err != nil || string(args[0].([]byte)) != "a" {
		t.Fatal(args, err)
	}
}

// TestExpressionValidation rejects mismatched bindings, invalid selectors and unsafe writes.
func TestExpressionValidation(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"id", "name"}}
	other := m
	d := DB{cfg: &Config{Dialect: SQLite}}
	q := m.Query(d)
	name := BindTextColumn[int, string](&m, 1)
	foreign := BindTextColumn[int, string](&other, 1)
	deep := name
	for range 9 {
		deep = deep.Trim()
	}
	nullable := BindNullableColumn[int, string](&m, 1)
	for _, c := range []Condition[int]{
		{}, BindTextColumn[int, string](&m, -1).Eq("a"), BindTextColumn[int, string](&m, 2).Eq("a"),
		foreign.Eq("a"), deep.Eq("x"), deep.Matches("a"), name.Compare(EQ, name), name.Compare(EQ, nil),
		name.Compare(0, name), name.Compare(EQ, foreign), nullable.Coalesce(foreign).Eq("bad"),
		nullable.Coalesce(nil).Eq("bad"),
	} {
		if q.Filter(c).err == nil {
			t.Fatal("invalid comparison", c)
		}
	}
	if q.Sort(foreign.Asc()).err == nil || q.Sort(deep.Desc()).err == nil {
		t.Fatal("invalid order")
	}
	if _, err := q.Update(t.Context(), foreign.Set("x")); err == nil {
		t.Fatal("foreign change")
	}
	if _, err := q.Filter(name.Trim().NotIn()).Delete(t.Context()); err == nil {
		t.Fatal("empty exclusion authorized delete")
	}
	if _, _, err := selectSQL(t.Context(), q.Filter(name.Trim().In(make([]string, 1000)...)), d, "*", false); err == nil {
		t.Fatal("parameter budget ignored")
	}
	for _, expr := range []string{"LOWER(name) = ?", "TRIM(name);DELETE = ?", "LOWER(name) = LOWER(?)", "NOW(name) = ?", "LOWER(name) IN ?"} {
		if q.Where(expr, "x").err == nil {
			t.Fatal(expr)
		}
	}
	for _, order := range []string{"name;DELETE", "TRIM(name)", "name NULLS LAST", "id,name", "id DESC"} {
		if q.OrderBy(order).err == nil {
			t.Fatal(order)
		}
	}
}

// TestExpressionOrdering rejects cursor scans whose keys cannot be read from the model.
func TestExpressionOrdering(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"id", "name"}}
	name := BindTextColumn[int, string](&m, 1)
	for _, dialect := range []Dialect{SQLite, MySQL, Postgres} {
		d := DB{cfg: &Config{Dialect: dialect}}
		root := m.Query(d).OrderBy("id")
		id := BindColumn[int, int](&m, 0)
		ordered := m.Query(d).Sort(name.Asc().NullsLast(), id.Desc().NullsFirst())
		if page := cursorPage(t.Context(), ordered, nil); page.err != nil || page.order != ordered.order {
			t.Fatal("changed explicit cursor order", page.order, page.err)
		}
		for _, order := range []Ordering[int]{name.Trim().Asc(), name.Lower().Desc().NullsFirst(), name.Upper().Asc().NullsLast()} {
			q := root.Sort(order).Limit(2)
			var b strings.Builder
			writeOrder(&b, d, q.order)
			if q.err != nil || strings.HasSuffix(b.String(), ",") || root.order != "id" {
				t.Fatal(q.err, b.String(), root.order)
			}
			if cursorPage(t.Context(), q, nil).err == nil {
				t.Fatal("initial cursor accepted", order)
			}
			if err := q.Batches(t.Context(), 2, func([]int) error { return nil }); err == nil {
				t.Fatal("batch cursor accepted", order)
			}
		}
	}
}

// TestTypedMembership rejects mixed mappings or sessions before a predicate can authorize writes.
func TestTypedMembership(t *testing.T) {
	ctx := t.Context()
	d := DB{cfg: &Config{Dialect: Postgres}}
	m := Model[int]{Name: "items", Columns: []string{"id", "name"}}
	other := m
	id := BindColumn[int, int](&m, 0)
	name := BindTextColumn[int, string](&m, 1)
	q := m.Query(d)
	var missing *Query[int]
	for i, c := range []Condition[int]{
		id.InQuery(nil, id),
		id.InQuery(missing, id),
		id.InQuery(q, (*Column[int, int])(nil)),
		id.InQuery(q, BindColumn[int, int](&other, 0)),
		id.InQuery(m.Query(DB{cfg: &Config{Dialect: Postgres}}), id),
		id.InQuery(q.Limit(1), id),
		id.InQuery(q, Column[int, int]{}),
	} {
		if _, err := q.Filter(id.Gt(0), c).Delete(ctx); err == nil {
			t.Fatalf("case %d allowed a write", i)
		}
	}
	if query := q.Filter(name.InQuery(q, name)); query.err != nil {
		t.Fatal(query.err)
	}
	base := q.Filter(id.Gte(1), id.Lte(10))
	branch := base.Filter(name.Trim().Like("A%"), id.InQuery(q.Filter(name.Eq("x")), id))
	text, args, err := selectSQL(ctx, branch, d, "*", false)
	if err != nil || !strings.Contains(text, `TRIM("name") LIKE $3 AND "id" IN (SELECT "id" FROM "items" WHERE "name" = $4)`) || !reflect.DeepEqual(args, []any{1, 10, "A%", "x"}) {
		t.Fatal(text, args, err)
	}
	if len(base.filters) != 2 || len(q.filters) != 0 {
		t.Fatal("changed the reusable query")
	}
	if _, err := q.Filter().Delete(ctx); err == nil {
		t.Fatal("zero conditions authorized deletion")
	}
}

// TestInvalidColumnQuery checks every terminal operation before a missing source reaches the driver.
func TestInvalidColumnQuery(t *testing.T) {
	ctx := t.Context()
	var values ColumnQuery[int, string, string]
	if _, err := values.First(ctx); err != errColumn {
		t.Fatal(err)
	}
	if _, err := values.All(ctx); err != errColumn {
		t.Fatal(err)
	}
	if _, err := values.Distinct(ctx); err != errColumn {
		t.Fatal(err)
	}
	if _, err := values.Count(ctx); err != errColumn {
		t.Fatal(err)
	}
	if _, err := values.CountDistinct(ctx); err != errColumn {
		t.Fatal(err)
	}
	var numbers NumericQuery[int, int, int]
	if _, err := numbers.Sum(ctx); err != errColumn {
		t.Fatal(err)
	}
	if _, err := numbers.Avg(ctx); err != errColumn {
		t.Fatal(err)
	}
	if _, err := values.Min(ctx); err != errColumn {
		t.Fatal(err)
	}
}

// TestTypedSetOwnership reuses a condition after the caller repopulates its input slices.
func TestTypedSetOwnership(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"id", "name", "payload"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	ids := []int64{7, 9}
	names := []string{"api", "worker"}
	buffers := [][]byte{[]byte("old")}
	keep := BindColumn[int, int64](&m, 0).In(ids...)
	skip := BindTextColumn[int, string](&m, 1).Trim().NotIn(names...)
	match := BindColumn[int, []byte](&m, 2).In(buffers...)
	ids[0], names[0], buffers[0][0] = 42, "changed", 'x'
	want := []any{int64(7), int64(9), "api", "worker", []byte("old")}
	for range 2 {
		q := m.Query(db).Filter(keep, skip, match)
		_, args, err := selectSQL(t.Context(), q, db, "*", false)
		if err != nil || !reflect.DeepEqual(args, want) {
			t.Fatal(args, err)
		}
	}
}

// TestTypedArgumentOwnership checks retained binary and time values without copying arbitrary application state.
func TestTypedArgumentOwnership(t *testing.T) {
	type payload []byte
	type owner int64
	type opaque struct{ ID int64 }
	m := Model[int]{Columns: []string{"value"}}
	binary := BindColumn[int, payload](&m, 0)
	nullable := BindNullableColumn[int, payload](&m, 0)
	pointer := BindColumn[int, *payload](&m, 0)
	data := payload("abc")
	write := binary.Set(data)
	keep := pointer.In(&data, nil)
	match := nullable.In(data, nil)
	data[0] = 'z'
	if !reflect.DeepEqual(write.value, payload("abc")) || !reflect.DeepEqual(keep.args, []any{new(payload("abc")), (*payload)(nil)}) {
		t.Fatal(write.value, keep.args)
	}
	if !reflect.DeepEqual(match.args, []any{payload("abc"), payload(nil)}) {
		t.Fatal(match.args)
	}
	var empty payload
	if got := typedArgument(&empty).(*payload); got == &empty || *got != nil {
		t.Fatal(got)
	}
	at := time.Unix(7, 0)
	id := owner(12)
	when, who := typedArgument(&at), typedArgument(&id)
	at, id = time.Time{}, 0
	if !when.(*time.Time).Equal(time.Unix(7, 0)) || *who.(*owner) != 12 {
		t.Fatal(when, who)
	}
	state := &opaque{ID: 42}
	if typedArgument(state) != state {
		t.Fatal("copied an opaque pointer")
	}
}

// TestCorrelatedConditions limits row membership to plain, identically ordered equalities.
func TestCorrelatedConditions(t *testing.T) {
	d := DB{cfg: &Config{Dialect: Postgres}}
	m := Model[int]{Name: "items", Columns: []string{"id", "name", "data"}}
	id := BindColumn[int, int](&m, 0)
	name := BindTextColumn[int, string](&m, 1)
	data := BindColumn[int, []byte](&m, 2)
	q := m.Query(d)
	left := id.Eq(1).And(name.Eq("one"))
	right := id.Eq(2).And(name.Eq("two"))
	pair := left.Or(right)
	base := q.Filter(id.Gt(0))
	text, args, err := selectSQL(t.Context(), base.Filter(pair, id.Lt(3)), d, "*", false)
	if err != nil || !strings.Contains(text, `"id" > $1 AND ("id","name") IN (($2,$3),($4,$5)) AND "id" < $6`) ||
		!reflect.DeepEqual(args, []any{0, 1, "one", 2, "two", 3}) || len(base.filters) != 1 {
		t.Fatal(text, args, err)
	}
	sub := q.Filter(id.InQuery(q.Filter(name.Eq("first")), id), pair)
	text, args, err = selectSQL(t.Context(), sub, d, "*", false)
	if err != nil || !strings.Contains(text, `"name" = $1) AND ("id","name") IN (($2,$3),($4,$5))`) ||
		!reflect.DeepEqual(args, []any{"first", 1, "one", 2, "two"}) {
		t.Fatal(text, args, err)
	}
	buf := []byte("a")
	triple := left.And(data.Eq(buf)).Or(id.Eq(2).And(name.Eq("two").And(data.Eq(nil))))
	buf[0] = 'b'
	text, args, err = selectSQL(t.Context(), q.Filter(triple), d, "*", false)
	if err != nil || !strings.Contains(text, `("id","name","data") IN (($1,$2,$3),($4,$5,$6))`) ||
		!reflect.DeepEqual(args, []any{1, "one", []byte("a"), 2, "two", []byte(nil)}) {
		t.Fatal(text, args, err)
	}
	for _, test := range []Condition[int]{
		left.Or(id.Eq(2)), left.Or(name.Eq("two").And(id.Eq(2))),
		left.Or(id.Ne(2).And(name.Eq("two"))), left.Or(id.Eq(2).And(name.Lower().Eq("two"))),
		id.Eq(1).And(id.Eq(1)).Or(id.Eq(2).And(id.Eq(2))),
		left.Or(id.Eq(2).And(name.IsNull())), id.Eq(1).Or(id.Eq(2)),
		left.Or(id.Eq(2).And(name.InQuery(q, name))),
	} {
		text, _, err := selectSQL(t.Context(), q.Filter(test), d, "*", false)
		if err != nil || !strings.Contains(text, " OR ") || strings.Contains(text, ") IN (") {
			t.Fatal(text, err)
		}
	}
	other := m
	invalid := right.And(BindColumn[int, int](&other, 0).Eq(3))
	if q.Filter(pair.Or(invalid)).err == nil {
		t.Fatal("accepted a branch from another mapping")
	}
}
