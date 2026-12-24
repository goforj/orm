package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jinzhu/inflection"
)

// foreignKey describes the child column and parent key used by a relationship.
type foreignKey struct {
	ConstraintID                     int64
	Column                           string
	Target                           string
	TargetColumn                     string
	Required                         bool
	UniqueKey                        bool
	kindField, kindColumn, kindValue string
	inverseDeclared                  bool
	collection, inverse              string // Explicit navigation names supplied by the model.
}

// foreignKeys reads the active database catalog, including unique indexes on a single child column.
func foreignKeys(db *catalog, table string) ([]foreignKey, error) {
	var rows []foreignKey
	var query string
	switch db.dialect {
	case "sqlite":
		query = `SELECT f.id AS constraint_id, f."from" AS "column", f."table" AS target,
			coalesce(f."to",'') AS target_column, (c."notnull" OR c.pk > 0) AS required,
			((c.pk > 0 AND (SELECT count(*) FROM pragma_table_info(?1) WHERE pk>0)=1) OR EXISTS (
			 SELECT 1 FROM pragma_index_list(?1) i WHERE i."unique" AND NOT i.partial
			 AND (SELECT count(*) FROM pragma_index_info(i.name))=1
			 AND EXISTS (SELECT 1 FROM pragma_index_info(i.name) j WHERE j.name=c.name)
			)) AS unique_key
			FROM pragma_foreign_key_list(?1) f JOIN pragma_table_info(?1) c ON c.name=f."from"
			ORDER BY f."from", f.seq`
	case "mysql":
		query = `SELECT DENSE_RANK() OVER (ORDER BY k.constraint_name) AS constraint_id,
			k.column_name AS 'column', k.referenced_table_name AS target,
			k.referenced_column_name AS target_column, c.is_nullable = 'NO' AS required,
			EXISTS (SELECT 1 FROM information_schema.statistics i
			 WHERE i.table_schema=k.table_schema AND i.table_name=k.table_name AND i.non_unique=0
			 GROUP BY i.index_name HAVING COUNT(*)=1 AND MAX(i.column_name)=k.column_name) AS unique_key
			FROM information_schema.key_column_usage k JOIN information_schema.columns c
			ON c.table_schema=k.table_schema AND c.table_name=k.table_name AND c.column_name=k.column_name
			WHERE k.table_schema=DATABASE() AND k.table_name=? AND k.referenced_table_schema=DATABASE()
			ORDER BY k.column_name, k.ordinal_position`
	case "postgres":
		query = `SELECT k.oid AS constraint_id, a.attname AS "column", p.relname AS target,
			b.attname AS target_column, a.attnotnull AS required,
			EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid=k.conrelid AND i.indisunique
			AND i.indisvalid AND i.indpred IS NULL AND i.indnkeyatts=1 AND i.indkey[0]=a.attnum) AS unique_key
			FROM pg_constraint k JOIN pg_class p ON p.oid=k.confrelid
			CROSS JOIN LATERAL unnest(k.conkey,k.confkey) AS u(child,parent)
			JOIN pg_attribute a ON a.attrelid=k.conrelid AND a.attnum=u.child
			JOIN pg_attribute b ON b.attrelid=k.confrelid AND b.attnum=u.parent
			WHERE k.contype='f' AND k.conrelid=to_regclass($1) AND pg_table_is_visible(p.oid)
			ORDER BY a.attname`
	default:
		return nil, fmt.Errorf("unsupported database %s", db.dialect)
	}
	result, err := db.query(query, table)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	for result.Next() {
		var k foreignKey
		if err := result.Scan(&k.ConstraintID, &k.Column, &k.Target, &k.TargetColumn, &k.Required, &k.UniqueKey); err != nil {
			return nil, err
		}
		rows = append(rows, k)
	}
	return rows, result.Err()
}

// goName preserves Go's common ID initialism when scaffolding SQL column names.
func goName(sql string) string {
	var result string
	for _, part := range strings.Split(sql, "_") {
		if part == "" {
			continue
		}
		if strings.EqualFold(part, "id") {
			result += "ID"
		} else {
			result += strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return result
}

// resolveDeclaredKeys maps newly declared link columns even when the database has no foreign keys.
func resolveDeclaredKeys(db *catalog, m *model) error {
	if len(m.ExplicitKeys) == 0 {
		return nil
	}
	missing := maps.Clone(m.ExplicitKeys)
	mappedSQL := make(map[string]string)
	for _, f := range m.Fields {
		if f.Kind == "scalar" {
			delete(missing, f.Name)
			mappedSQL[f.SQL] = f.Name
		}
	}
	if len(missing) == 0 {
		return nil
	}
	cols, err := db.columns(m.SQL)
	if err != nil {
		return err
	}
	candidates := make(map[string]catalogColumn)
	for _, col := range cols {
		name := goName(col.name)
		if _, needed := missing[name]; !needed {
			continue
		}
		if prev, ok := candidates[name]; ok {
			return m.keyError(name, fmt.Errorf("%s.%s and %s.%s both map to %s; map the intended column on the model", m.SQL, prev.name, m.SQL, col.name, name))
		}
		candidates[name] = col
	}
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		col, ok := candidates[name]
		if !ok {
			return m.keyError(name, fmt.Errorf("no column on %s for declared relationship key %s.%s", m.SQL, m.Name, name))
		}
		want := missing[name]
		if existing, ok := mappedSQL[col.name]; ok {
			return m.keyError(name, fmt.Errorf("%s.%s maps to %s.%s; use that field in the relationship declaration", m.SQL, col.name, m.Name, existing))
		}
		scalar, err := scalarType(col)
		if m.stringKey(want) {
			if err != nil || !textKeyColumn(col) {
				return m.keyError(name, fmt.Errorf("relationship column %s.%s must be text", m.SQL, col.name))
			}
		} else if err != nil || strings.TrimPrefix(scalar, "*") != "int64" {
			return m.keyError(name, fmt.Errorf("relationship column %s.%s must be an integer", m.SQL, col.name))
		}
		if _, storeCall := m.StoreKeyPositions[name]; storeCall && strings.HasPrefix(scalar, "*") {
			want = "*" + strings.TrimPrefix(want, "*")
		}
		if strings.HasPrefix(want, "*") != strings.HasPrefix(scalar, "*") {
			return fmt.Errorf("%s.%s: use orm.Nullable for a nullable relationship column and the column directly for a required one", m.Name, name)
		}
		if err := ownedField(m, field{Name: name, SQL: col.name, Type: want, Kind: "scalar"}); err != nil {
			return m.keyError(name, err)
		}
	}
	return nil
}

// declaredLink ties a model declaration to the mapped parent primary key.
type declaredLink struct {
	parent               *model
	name, key, inverse   string // An empty name requests only the child-to-parent path.
	kindField, kindValue string
	one                  bool
	inverseDeclared      bool
}

// declaredKeys merges model-declared relationships with the catalog by their child column.
func declaredKeys(db *catalog, child *model, declarations []declaredLink, rows []foreignKey) ([]foreignKey, error) {
	if len(declarations) == 0 {
		return rows, nil
	}
	cols, err := db.columns(child.SQL)
	if err != nil {
		return nil, err
	}
	for _, decl := range declarations {
		parent := decl.parent
		owner, role := parent.Name, decl.name
		if role == "" {
			owner, role = child.Name, decl.inverse
		}
		key := decl.key
		column := strings.ToLower(wordBoundary.ReplaceAllString(key, "${1}_${2}"))
		if mapped, ok := child.fieldNamed(key); ok {
			column = mapped.SQL
		} else {
			for _, mapped := range child.Fields {
				if mapped.Kind == "scalar" && mapped.SQL == column {
					return nil, fmt.Errorf("%s.%s: use %s.%s for column %s", owner, role, child.Name, mapped.Name, column)
				}
			}
		}
		idx := slices.IndexFunc(cols, func(c catalogColumn) bool { return c.name == column })
		if idx < 0 {
			return nil, fmt.Errorf("%s.%s needs %s.%s mapped to a column on %s", owner, role, child.Name, key, child.SQL)
		}
		scalar, err := scalarType(cols[idx])
		if parent.stringKey(parent.Key) {
			if err != nil || !textKeyColumn(cols[idx]) {
				return nil, fmt.Errorf("%s.%s: relationship column %s.%s must be text", owner, role, child.SQL, column)
			}
		} else if err != nil || strings.TrimPrefix(scalar, "*") != "int64" {
			return nil, fmt.Errorf("%s.%s: relationship column %s.%s must be an integer", owner, role, child.SQL, column)
		}
		if decl.kindField != "" {
			field, ok := child.fieldNamed(decl.kindField)
			if !ok || field.Kind != "scalar" || field.Type != "string" {
				return nil, fmt.Errorf("%s.%s needs a mapped string field %s.%s", owner, role, child.Name, decl.kindField)
			}
			col := slices.IndexFunc(cols, func(c catalogColumn) bool { return c.name == field.SQL })
			if col < 0 {
				return nil, fmt.Errorf("missing discriminator column %s.%s", child.SQL, field.SQL)
			}
			typ, err := scalarType(cols[col])
			if err != nil || typ != "string" || !textKeyColumn(cols[col]) {
				return nil, fmt.Errorf("%s.%s must be a non-null string column", child.SQL, field.SQL)
			}
			for _, fk := range rows {
				if fk.Column == column && (fk.kindColumn != field.SQL || fk.kindValue == decl.kindValue) {
					return nil, fmt.Errorf("conflicting polymorphic mapping for %s.%s kind %q", child.SQL, column, decl.kindValue)
				}
			}
			rows = append(rows, foreignKey{Column: column, Target: parent.SQL, TargetColumn: parent.KeySQL, Required: !strings.HasPrefix(scalar, "*"), collection: decl.name, inverse: decl.inverse, kindField: field.Name, kindColumn: field.SQL, kindValue: decl.kindValue})
			continue
		}
		matched := false
		for i := range rows {
			fk := &rows[i]
			if fk.Column != column {
				continue
			}
			if matched || fk.Target != parent.SQL || (decl.name != "" && fk.UniqueKey != decl.one) || (fk.inverseDeclared && decl.inverseDeclared) || (fk.collection != "" && decl.name != "") {
				return nil, fmt.Errorf("%s.%s conflicts with the relationship on %s.%s", owner, role, child.SQL, column)
			}
			if decl.name != "" {
				fk.collection = decl.name
			}
			if !fk.inverseDeclared || decl.inverseDeclared {
				fk.inverse = decl.inverse
			}
			fk.inverseDeclared = fk.inverseDeclared || decl.inverseDeclared
			matched = true
		}
		if !matched {
			rows = append(rows, foreignKey{Column: column, Target: parent.SQL, TargetColumn: parent.KeySQL, Required: !strings.HasPrefix(scalar, "*"), collection: decl.name, inverse: decl.inverse, inverseDeclared: decl.inverseDeclared, UniqueKey: decl.one})
		}
	}
	return rows, nil
}

// inferRelationships keeps catalog navigation bidirectional unless the child declares only its parent.
func inferRelationships(db *catalog, models []model, known map[string]string, declarations []modelDeclaration) error {
	tables := map[string]*model{}
	for i := range models {
		tables[models[i].SQL] = &models[i]
	}
	byChild := map[string][]declaredLink{}
	constraints := map[string][]foreignKey{}
	byName := map[string]*model{}
	for i := range models {
		byName[models[i].Name] = &models[i]
	}
	for _, d := range declarations {
		parent := byName[d.parent]
		if parent == nil || byName[d.child] == nil {
			return fmt.Errorf("%s: %s and %s must both be mapped models in this package", d.pos, d.parent, d.child)
		}
		pivot := byName[d.pivot]
		if parent.Keyless || (d.pivot != "" && byName[d.child].Keyless) || (pivot != nil && pivot.Keyless && !pivot.AllowCleanup) {
			return fmt.Errorf("%s: append-only rows cannot identify a relationship owner or pivot", d.pos)
		}
		if len(parent.KeyParts) > 0 || (d.pivot != "" && len(byName[d.child].KeyParts) > 0) {
			return fmt.Errorf("%s: a single relationship key cannot identify a composite target", d.pos)
		}
		if d.pivot != "" {
			continue
		}
		link := declaredLink{parent: parent, name: d.name, key: d.key, inverse: d.inverseName(), one: d.one, inverseDeclared: d.belongsTo, kindField: d.kindField, kindValue: d.kindValue}
		if d.belongsTo {
			link.name, link.inverse = "", d.name
		}
		byChild[d.child] = append(byChild[d.child], link)
	}
	for i := range models {
		child := &models[i]
		rows, err := foreignKeys(db, child.SQL)
		if err != nil {
			return err
		}
		width := map[int64]int{}
		for _, fk := range rows {
			width[fk.ConstraintID]++
		}
		for _, fk := range rows {
			if parent := tables[fk.Target]; parent != nil && (parent.Keyless || len(parent.KeyParts) > 0 || width[fk.ConstraintID] != 1 || (fk.TargetColumn != "" && fk.TargetColumn != parent.KeySQL)) {
				return fmt.Errorf("%s.%s: only single-column foreign keys to the model primary key are supported", child.SQL, fk.Column)
			}
		}
		rows, err = declaredKeys(db, child, byChild[child.Name], rows)
		if err != nil {
			return err
		}
		constraints[child.Name] = rows
		for _, fk := range rows {
			child.referenceColumns = append(child.referenceColumns, fk.Column)
			if fk.kindColumn != "" {
				child.referenceColumns = append(child.referenceColumns, fk.kindColumn)
			}
			parent := tables[fk.Target]
			var key field
			for _, f := range child.Fields {
				if f.Kind == "scalar" && f.SQL == fk.Column {
					key = f
					break
				}
			}

			if parent == nil {
				if known[fk.Target] != "" && key.Name == "" {
					if err := mapExternalKey(db, child, fk.Column); err != nil {
						return err
					}
				}
				continue
			}
			keyType := parent.Key
			if !fk.Required {
				keyType = "*" + keyType
			}
			if key.Name == "" {
				key = field{Name: goName(fk.Column), Type: keyType, SQL: fk.Column, Kind: "scalar"}
				if err := ownedField(child, key); err != nil {
					return err
				}
			}
			if _, declared := child.ExplicitKeys[key.Name]; declared {
				continue
			}
			if key.Type != keyType && !(child.Native && compatibleReference(child, key, parent, fk.Required)) {
				return fmt.Errorf("%s.%s has Go type %s, expected %s", child.Name, key.Name, key.Type, keyType)
			}
			out := inflection.Plural(child.Name)
			kind := "many"
			if fk.UniqueKey {
				out = child.Name
				kind = "one"
			}
			inverse := parent.Name
			if fk.inverse != "" {
				out, inverse = fk.collection, fk.inverse
			}
			link := queryLink{Parent: parent.Name, Child: child.Name, Collection: out, InverseField: inverse, KindField: fk.kindField, KindColumn: fk.kindColumn, KindValue: fk.kindValue, Foreign: key.Name, Column: key.SQL, ParentKey: parent.Key, ChildKey: child.Key, ParentField: parent.KeyName(), ChildField: child.KeyName(), Unique: fk.UniqueKey, Nullable: !fk.Required, ForeignField: key}
			if out != "" {
				if err := ownedField(parent, field{Name: out, Type: child.Name, Kind: kind}); err != nil {
					return err
				}
				p, c := "s."+parent.Name+"s.", "s."+child.Name+"s."
				fkExpr := c + key.Name
				if !fk.Required {
					fkExpr = "orm.Nullable(" + fkExpr + ")"
				}
				var line string
				if fk.UniqueKey {
					line = fmt.Sprintf("orm.HasOne(%s%s, %s%s, %s, %s%s)", p, out, p, parent.KeyName(), fkExpr, c, inverse)
				} else {
					line = fmt.Sprintf("orm.HasMany(%s%s, %s, %s%s)", p, out, fkExpr, c, inverse)
				}
				child.Inferred = append(child.Inferred, line)
				parent.QueryLinks = append(parent.QueryLinks, link)
			}
			if err := ownedField(child, field{Name: inverse, Type: parent.Name, Kind: "one"}); err != nil {
				if fk.kindField != "" {
					return fmt.Errorf("%w (use the fifth MorphMany argument to declare a distinct child inverse field)", err)
				}
				return err
			}
			link.Inverse = true
			child.QueryLinks = append(child.QueryLinks, link)
		}
	}
	for _, d := range declarations {
		if d.pivot == "" {
			continue
		}
		if err := addJoinPath(d, byName, constraints[d.pivot]); err != nil {
			return err
		}
	}
	return nil
}

// addJoinPath resolves the join after catalog inference has supplied its scalar keys.
func addJoinPath(d modelDeclaration, byName map[string]*model, constraints []foreignKey) error {
	parent, child, pivot := byName[d.parent], byName[d.child], byName[d.pivot]
	if pivot == nil {
		return fmt.Errorf("%s: unmapped join model %s", d.pos, d.pivot)
	}
	from, ok := pivot.fieldNamed(d.sourceKey)
	if !ok || from.Kind != "scalar" || (from.Type != parent.Key && !(parent.Native && compatibleReference(pivot, from, parent, true))) {
		return fmt.Errorf("%s: %s.%s must be a mapped %s key", d.pos, d.pivot, d.sourceKey, parent.Key)
	}
	to, ok := pivot.fieldNamed(d.targetKey)
	if !ok || to.Kind != "scalar" || (to.Type != child.Key && !(parent.Native && compatibleReference(pivot, to, child, true))) {
		return fmt.Errorf("%s: %s.%s must be a mapped %s key", d.pos, d.pivot, d.targetKey, child.Key)
	}
	for _, fk := range constraints {
		expected := parent
		switch fk.Column {
		case to.SQL:
			expected = child
		case from.SQL:
		default:
			continue
		}
		if fk.Target != expected.SQL || (fk.TargetColumn != "" && fk.TargetColumn != expected.KeySQL) || fk.kindField != "" {
			return fmt.Errorf("%s: join column %s.%s conflicts with target %s.%s", d.pos, pivot.SQL, fk.Column, expected.SQL, expected.KeySQL)
		}
	}
	if err := ownedField(parent, field{Name: d.name, Type: child.Name, Kind: "many"}); err != nil {
		return err
	}
	pivot.referenceColumns = append(pivot.referenceColumns, from.SQL, to.SQL)
	parent.QueryLinks = append(parent.QueryLinks, queryLink{Parent: parent.Name, Child: child.Name, Collection: d.name, ParentKey: parent.Key, ChildKey: child.Key, ParentField: parent.KeyName(), ChildField: child.KeyName(), ReadOnlyPivot: pivot.keyBase(from.Type) != parent.keyBase(parent.Key) || pivot.keyBase(to.Type) != child.keyBase(child.Key), Pivot: pivot.Name, PivotSQL: pivot.SQL, TargetSQL: child.SQL, TargetKeySQL: child.KeySQL, From: from, To: to})
	return nil
}

// mapExternalKey preserves the local SQL column when its target lives in another package.
func mapExternalKey(db *catalog, child *model, column string) error {
	cols, err := db.columns(child.SQL)
	if err != nil {
		return err
	}
	for _, c := range cols {
		if c.name == column {
			typ, err := scalarType(c)
			if err != nil {
				return fmt.Errorf("%s.%s: %w", child.SQL, column, err)
			}
			return ownedField(child, field{Name: goName(column), Type: typ, SQL: column, Kind: "scalar"})
		}
	}
	return fmt.Errorf("missing foreign key column %s.%s", child.SQL, column)
}

// ownedField checks for ambiguity before accepting a schema-derived field.
func ownedField(m *model, f field) error {
	if m.reserved[f.Name] {
		return fmt.Errorf("inferred field %s.%s conflicts with a method or ignored field, declare a different relationship name", m.Name, f.Name)
	}
	for _, ex := range m.Fields {
		if ex.Name == f.Name {
			if f.Kind != "scalar" && ex.Kind == f.Kind && ex.Type == f.Type && !slices.ContainsFunc(m.QueryLinks, func(l queryLink) bool { return l.Field() == f.Name }) {
				return nil
			}
			return fmt.Errorf("ambiguous %s.%s: declare the relationship and its inverse explicitly", m.Name, f.Name)
		}
	}
	m.Fields = append(m.Fields, f)
	m.Navigations = append(m.Navigations, f)
	return nil
}

// primaryColumns preserves the catalog's key order independently of column naming conventions.
func primaryColumns(db *catalog, table string) ([]string, error) {
	var query string
	switch db.dialect {
	case "sqlite":
		query = "SELECT name FROM pragma_table_info(?) WHERE pk>0 ORDER BY pk"
	case "mysql":
		query = `SELECT column_name FROM information_schema.key_column_usage
			WHERE table_schema=DATABASE() AND table_name=? AND constraint_name='PRIMARY'
			ORDER BY ordinal_position`
	case "postgres":
		query = `SELECT a.attname FROM pg_constraint c CROSS JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS u(n,position)
			JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=u.n
			WHERE c.contype='p' AND c.conrelid=to_regclass($1) ORDER BY u.position`
	default:
		return nil, fmt.Errorf("unsupported database %s", db.dialect)
	}
	keys, err := db.names(query, table)
	if err == nil && db.dialect == "sqlite" && len(keys) > 1 {
		var nullable []string
		nullable, err = db.names(`SELECT name FROM pragma_table_xinfo(?) WHERE pk>0 AND "notnull"=0 ORDER BY pk`, table)
		if err == nil && len(nullable) > 0 {
			return nil, fmt.Errorf("%s: declare composite primary key columns %v NOT NULL so they uniquely identify a row", table, nullable)
		}
	}
	return keys, err
}

// keyError locates a failed schema lookup at the model declaration that requested it.
func (m *model) keyError(name string, err error) error {
	if pos, ok := m.StoreKeyPositions[name]; ok {
		return fmt.Errorf("%s: %w", pos, err)
	}
	return err
}
