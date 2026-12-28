package orm

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"
)

// conflictBindingValue exposes any accidental repeat of conflict-key encoding.
type conflictBindingValue struct {
	calls int
	value driver.Value
	err   error
}

// Value changes successive bindings so a lookup must reuse the frozen first result.
func (v *conflictBindingValue) Value() (driver.Value, error) {
	v.calls++
	if v.err != nil || v.value == nil {
		return v.value, v.err
	}
	return fmt.Sprintf("%s-%d", v.value, v.calls), nil
}

// conflictBindingRow separates generated identity, conflict key and policy values.
type conflictBindingRow struct {
	ID     int64
	Key    any
	Tenant int64
	Status string
}

// conflictBindingModel models the same value callback used by generated queries.
func conflictBindingModel() Model[conflictBindingRow] {
	return Model[conflictBindingRow]{
		Name: "items", Columns: []string{"id", "name", "tenant", "status"},
		ID: func(row *conflictBindingRow) *int64 { return &row.ID },
		Values: func(row *conflictBindingRow, args []any) {
			args[0], args[1], args[2] = row.Key, row.Tenant, row.Status
		},
	}
}

// TestConflictBindingReuse verifies that repeated inputs neither retain bindings nor mutate lookup descriptions.
func TestConflictBindingReuse(t *testing.T) {
	for _, lookup := range []bool{false, true} {
		t.Run(fmt.Sprint(lookup), func(t *testing.T) {
			model := conflictBindingModel()
			q := model.Query(DB{})
			q.rules = []Constraint{{Column: "tenant", Value: int64(7)}}
			args := make([]any, 3)
			for _, name := range []string{"first", "second"} {
				key := &conflictBindingValue{value: name}
				row := conflictBindingRow{Key: key, Tenant: 7, Status: name}
				var match Query[conflictBindingRow]
				var err error
				if lookup {
					match, err = conflictLookup(q, &row, args, []string{"name"})
				} else {
					err = bindConflict(&q, &row, args, []string{"name"}, false)
				}
				if err != nil || key.calls != 1 || args[0] != name+"-1" || args[1] != int64(7) || args[2] != name {
					t.Fatal(args, key.calls, err)
				}
				if len(q.filters) != 0 || q.single.present() {
					t.Fatal("binding mutated reusable query")
				}
				if lookup {
					terms := predicates(match)
					if len(terms) != 1 || terms[0].column != "name" || len(terms[0].args) != 1 || terms[0].args[0] != args[0] {
						t.Fatal(terms)
					}
				}
			}
		})
	}
}

// TestConflictBindingValidation retains generated-key, scope and converter failures on the execution-local query.
func TestConflictBindingValidation(t *testing.T) {
	failure := errors.New("existing query failure")
	for _, tc := range []struct {
		name string
		row  conflictBindingRow
		err  error
	}{
		{name: "generated", row: conflictBindingRow{ID: 1, Key: "name", Tenant: 7}},
		{name: "null", row: conflictBindingRow{Tenant: 7}},
		{name: "valuer", row: conflictBindingRow{Key: &conflictBindingValue{err: failure}, Tenant: 7}},
		{name: "scope", row: conflictBindingRow{Key: "name", Tenant: 8}, err: ErrScope},
		{name: "query", row: conflictBindingRow{Key: "name", Tenant: 7}, err: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := conflictBindingModel()
			q := model.Query(DB{})
			q.rules = []Constraint{{Column: "tenant", Value: int64(7)}}
			if tc.name == "query" {
				q.err = failure
			}
			err := bindConflict(&q, &tc.row, make([]any, 3), []string{"name"}, false)
			if err == nil || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatal(err)
			}
		})
	}
}
