package orm

import (
	"context"
	"testing"

	"gorm.io/gorm"
)

// TestStoreScopedBindings rejects otherwise type-correct links assembled from independent stores.
func TestStoreScopedBindings(t *testing.T) {
	type row struct{ ID int64 }
	source := Source(func(context.Context) (*gorm.DB, error) { t.Fatal("binding ran SQL"); return nil, nil })
	other := source
	id := func(r *row) *int64 { return &r.ID }
	a := DefineInStore(&source, "parent", "id", id)
	b := DefineInStore(&other, "child", "id", id)
	join := DefineInStore(&other, "links", "id", id)
	many := Collection(a, func(*row, []row) {})
	one := Reference(a, func(*row, *row) {})
	inv := Reference(b, func(*row, *row) {})
	back := Collection(b, func(*row, []row) {})
	for name, declare := range map[string]func(){
		"has many":     func() { HasMany(many, b.Primary(), inv) },
		"has one":      func() { HasOne(one, a.Primary(), b.Primary(), inv) },
		"many to many": func() { ManyToMany(many, join.Primary(), join.Primary(), back) },
		"polymorphic": func() {
			PolymorphicMany(many, b.Primary().Eq(1), b.Primary())
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted a binding from another store")
				}
			}()
			declare()
		})
	}
	// Rejected declarations leave both handles available for valid bindings.
	local := DefineInStore(&source, "child", "id", id)
	parent := Reference(local, func(*row, *row) {})
	HasMany(many, local.Primary(), parent)
	many.RequireMapping("parent.Children")
	parent.RequireMapping("child.Parent")
}

// TestStoreHasManyFallback checks callers that bypass the generator's declaration checks.
func TestStoreHasManyFallback(t *testing.T) {
	type parent struct{ ID int64 }
	type child struct {
		ID       int64
		ParentID int64
	}
	type otherKey int64
	source := Source(func(context.Context) (*gorm.DB, error) { t.Fatal("declaration executed SQL"); return nil, nil })
	foreign := source
	p := DefineInStore(&source, "parents", "id", func(p *parent) *int64 { return &p.ID })
	c := DefineInStore(&source, "children", "id", func(c *child) *int64 { return &c.ID })
	fk := Field(c, "parent_id", func(c *child) *int64 { return &c.ParentID })
	children := Collection(p, func(*parent, []child) {})
	inverse := Reference(c, func(*child, *parent) {})
	wrongType := Field(c, "other_id", func(c *child) *otherKey { return (*otherKey)(&c.ID) })
	reverse := Reference(p, func(*parent, *child) {})
	for _, tc := range []struct {
		name    string
		owner   *Source
		key     ColumnField
		inverse ReferenceField
		message string
	}{
		{"foreign receiver", &foreign, fk, inverse, "orm: collection belongs to another store"},
		{"wrong key type", &source, wrongType, inverse, "orm: incompatible HasMany key"},
		{"wrong inverse", &source, fk, reverse, "orm: incompatible HasMany inverse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if got := recover(); got != tc.message {
					t.Fatalf("got %v, want %s", got, tc.message)
				}
			}()
			BindHasMany(tc.owner, children, tc.key, tc.inverse)
		})
	}
	BindHasMany(&source, children, fk, inverse)
	children.RequireMapping("Parent.Children")
	inverse.RequireMapping("Child.Parent")
}

// TestPreparedModelIsolation verifies query-specific connections, key ownership and mapping extensions.
func TestPreparedModelIsolation(t *testing.T) {
	type row struct{ ID, A, B, C int64 }
	open := PrepareModel(func(db *gorm.DB) Table[row, int64] {
		table := Model(db, "rows", "id", func(r *row) *int64 { return &r.ID })
		Field(table, "a", func(r *row) *int64 { return &r.A })
		Field(table, "b", func(r *row) *int64 { return &r.B })
		return table
	})
	firstDB, secondDB := new(gorm.DB), new(gorm.DB)
	first, second := open(firstDB), open(secondDB)
	for _, binding := range []struct {
		table Table[row, int64]
		db    *gorm.DB
	}{{first, firstDB}, {second, secondDB}} {
		db, err := binding.table.keySource(t.Context())
		if err != nil || db != binding.db || binding.table.Primary().table != binding.table.layout {
			t.Fatalf("incorrect connection or key binding: %v", err)
		}
	}
	Field(first, "extra_first", func(r *row) *int64 { return &r.C })
	Field(second, "extra_second", func(r *row) *int64 { return &r.C })
	if !first.layout.hasColumn("extra_first") || !second.layout.hasColumn("extra_second") || len(open(firstDB).layout.cols) != 3 {
		t.Fatal("extending a query modified another mapping")
	}
}

// TestPrepareQuery checks that a shared mapping never captures a caller's transaction or filters.
func TestPrepareQuery(t *testing.T) {
	type row struct{ ID int64 }
	type query struct{ Query[row, int64, query] }
	builds := 0
	open := PrepareQuery[query](func(db *gorm.DB) Table[row, int64] {
		builds++
		if db != nil {
			t.Fatal("mapping captured a database")
		}
		return Model(db, "rows", "id", func(r *row) *int64 { return &r.ID })
	})
	db, tx := new(gorm.DB), new(gorm.DB)
	first := open(db).WhereID(1).Limit(1)
	second := open(tx)
	if builds != 1 || first.layout.db != db || second.layout.db != tx || first.layout == second.layout {
		t.Fatal("query binding leaked")
	}
	if len(first.predicates) != 1 || first.limit == nil || len(second.predicates) != 0 || second.limit != nil {
		t.Fatal("query filters leaked")
	}
}

// TestMorphKey checks that the discriminator cannot turn a missing ID into a relationship.
func TestMorphKey(t *testing.T) {
	type ownerID string
	id := ownerID("42")
	if MorphKey(&id, "monitor", "monitor") != &id || MorphKey(&id, "check", "monitor") != nil || MorphKey[ownerID](nil, "monitor", "monitor") != nil {
		t.Fatal("unexpected owner key")
	}
}

// TestColumnPolicies checks that read, write and default validation agree on the same mapping.
func TestColumnPolicies(t *testing.T) {
	type row struct {
		ID, Amount, Units, Total int64
		Removed                  DeletedAt
	}
	table := Model(nil, "rows", "id", func(r *row) *int64 { return &r.ID })
	Field(table, "amount", func(r *row) *int64 { return &r.Amount })
	DefaultField(table, "units", func(r *row) *int64 { return &r.Units })
	GeneratedField(table, "total", func(r *row) *int64 { return &r.Total })
	SoftDeleteField(table, "removed", func(r *row) *DeletedAt { return &r.Removed })
	for _, tc := range []struct {
		name                            string
		readable, writable, defaultable bool
	}{
		{"id", true, false, false},
		{"amount", true, true, false},
		{"units", true, true, true},
		{"total", true, false, false},
		{"removed", true, false, false},
		{"absent", false, false, false},
	} {
		if table.layout.hasColumn(tc.name) != tc.readable {
			t.Errorf("read policy for %s", tc.name)
		}
		if err := table.validateColumns(map[string]any{tc.name: 0}); (err == nil) != tc.writable {
			t.Errorf("write policy for %s: %v", tc.name, err)
		}
		if err := table.validateDefaults([]string{tc.name}); (err == nil) != tc.defaultable {
			t.Errorf("default policy for %s: %v", tc.name, err)
		}
	}
	defer func() {
		if got := recover(); got != "orm: duplicate column units" {
			t.Fatalf("duplicate column: %v", got)
		}
	}()
	Field(table, "units", func(r *row) *int64 { return &r.Amount })
}
