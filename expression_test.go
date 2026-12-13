package orm

import (
	"reflect"
	"strings"
	"testing"
)

// TestScalarExpressions verifies safe expressions retain placeholder numbering across clauses.
func TestScalarExpressions(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"id", "name", "other"}}
	for _, dialect := range []Dialect{SQLite, Postgres, MySQL} {
		d := DB{cfg: &Config{Dialect: dialect}}
		q := m.Query(d).Where("id > ?", 2).Where("LOWER(TRIM(name)) = LOWER(?)", " A ").WhereColumn("id", "<>", "other").OrderBy("LOWER(TRIM(name)) DESC NULLS LAST,id")
		sql, args, err := q.selectSQL(t.Context(), d, "*", false)
		if q.err != nil || err != nil || !reflect.DeepEqual(args, []any{2, " A "}) {
			t.Fatal(sql, args, q.err, err)
		}
		quote, param := "\"", "?"
		if dialect == MySQL {
			quote = "`"
		}
		if dialect == Postgres {
			param = "$2"
		}
		scalar := "LOWER(TRIM(" + quote + "name" + quote + "))"
		if !strings.Contains(sql, scalar+" = LOWER("+param+")") || !strings.Contains(sql, quote+"id"+quote+" <> "+quote+"other"+quote) {
			t.Fatal(sql)
		}
		expected := scalar + " DESC NULLS LAST," + quote + "id" + quote
		if dialect == MySQL {
			expected = scalar + " IS NULL," + scalar + " DESC," + quote + "id" + quote
		}
		if !strings.HasSuffix(sql, " ORDER BY "+expected) {
			t.Fatal(sql)
		}
	}
}

// TestExpressionSets covers normalized lists, ranges, null tests and argument ownership.
func TestExpressionSets(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"name"}}
	d := DB{cfg: &Config{Dialect: Postgres}}
	for _, tc := range []struct {
		expr  string
		args  []any
		want  string
		count int
	}{
		{"TRIM(name) IN ?", []any{[]string{"a", "b"}}, `TRIM("name") IN ($1,$2)`, 2},
		{"TRIM(name) NOT IN ?", []any{[]string{}}, "", 0},
		{"TRIM(name) IN ?", []any{[]string{}}, "1=0", 0},
		{"TRIM(name) BETWEEN ? AND ?", []any{"a", "z"}, `TRIM("name") BETWEEN $1 AND $2`, 2},
		{"UPPER(name) IS NULL", nil, `UPPER("name") IS NULL`, 0},
		{"UPPER(name) IS NOT NULL", nil, `UPPER("name") IS NOT NULL`, 0},
	} {
		q := m.Query(d).Where(tc.expr, tc.args...)
		sql, args, err := q.selectSQL(t.Context(), d, "*", false)
		if q.err != nil || err != nil || !strings.Contains(sql, tc.want) || len(args) != tc.count {
			t.Fatal(tc.expr, sql, args, q.err, err)
		}
	}
	data := []byte("a")
	q := m.Query(d).Where("TRIM(name) = ?", data)
	data[0] = 'z'
	_, args, err := q.selectSQL(t.Context(), d, "*", false)
	if err != nil || string(args[0].([]byte)) != "a" {
		t.Fatal(args, err)
	}
}

// TestExpressionValidation rejects raw fragments and malformed argument counts before execution.
func TestExpressionValidation(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"id", "name"}}
	d := DB{cfg: &Config{Dialect: SQLite}}
	q := m.Query(d)
	for _, tc := range []struct {
		expr string
		args []any
	}{
		{"LOWER(absent) = ?", []any{1}}, {"NOW(name) = ?", []any{1}},
		{"TRIM(name);DELETE = ?", []any{1}}, {"name = id", nil}, {"LOWER(name) = name", nil},
		{"TRIM(name) IS NULL", []any{1}}, {"TRIM(name) IN ?", nil},
		{"TRIM(name) BETWEEN ? AND ?", []any{1}}, {"TRIM(name) = LOWER(?)", nil},
		{"TRIM(name) = LOWER(?) OR 1=1", []any{1}},
		{strings.Repeat("TRIM(", 9) + "name" + strings.Repeat(")", 9) + " = ?", []any{1}},
	} {
		if q.Where(tc.expr, tc.args...).err == nil {
			t.Fatal(tc.expr)
		}
	}
	for _, order := range []string{"name;DELETE", "LOWER(absent)", "name NULLS MIDDLE", "name DESC,", "RANDOM()", "name COLLATE x", "name\nDESC"} {
		if q.OrderBy(order).err == nil {
			t.Fatal(order)
		}
	}
	if q.OrderByDesc("name DESC").err == nil {
		t.Fatal("ambiguous direction")
	}
	for _, operands := range [][3]string{{"absent", "=", "id"}, {"id", "OR", "name"}, {"id", "=", "1"}, {"id", "=", "id"}, {"LOWER(name)", "<=", "LOWER(name)"}} {
		if q.WhereColumn(operands[0], operands[1], operands[2]).err == nil {
			t.Fatal(operands)
		}
	}
	if (Query[int]{}).OrderBy("id").err == nil || (Query[int]{}).WhereColumn("id", "=", "id").err == nil {
		t.Fatal("missing mapping accepted")
	}
	if _, _, err := q.Where("TRIM(name) IN ?", make([]string, 1000)).selectSQL(t.Context(), d, "*", false); err == nil {
		t.Fatal("parameter budget ignored")
	}
}

// TestExpressionOrdering verifies null positioning, immutable branches and cursor rejection.
func TestExpressionOrdering(t *testing.T) {
	m := Model[int]{Name: "records", Columns: []string{"id", "name"}}
	for _, dialect := range []Dialect{SQLite, MySQL, Postgres} {
		d := DB{cfg: &Config{Dialect: dialect}}
		root := m.Query(d).OrderBy("id")
		for _, suffix := range []string{"", "ASC", "DESC", "NULLS FIRST", "NULLS LAST", "ASC NULLS FIRST", "DESC NULLS FIRST", "ASC NULLS LAST", "DESC NULLS LAST"} {
			q := root.OrderBy("TRIM(name) " + suffix)
			var b strings.Builder
			q.writeOrder(&b, d)
			if q.err != nil || strings.HasSuffix(b.String(), ",") || root.order != "id" {
				t.Fatal(q.err, b.String(), root.order)
			}
		}
		q := root.OrderByDesc("name NULLS FIRST")
		if q.order != "id,name DESC NULLS FIRST" {
			t.Fatal(q.order)
		}
		for _, order := range []string{"TRIM(name)", "name NULLS LAST", "name ASC"} {
			q := m.Query(d).OrderBy(order).Limit(2)
			if q.cursorPage(nil).err == nil {
				t.Fatal("initial cursor accepted", order)
			}
			if err := q.Batches(t.Context(), 2, func([]int) error { return nil }); err == nil {
				t.Fatal("batch cursor accepted", order)
			}
		}
	}
}
