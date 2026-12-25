package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"goforj.dev/orm"
	"goforj.dev/orm/benchmarks/models/extended/namedsql"
	"goforj.dev/orm/benchmarks/models/extended/sqlcgen"
)

// client binds the four implementations to a single pre-opened pool.
type client struct {
	name      string
	pool      *sql.DB
	db        orm.DB
	generated *sqlcgen.Queries
}

// newClient creates handles without putting connection establishment in measurements.
func newClient(name string, pool *sql.DB) client {
	return client{name, pool, orm.Open(pool, orm.Config{Dialect: orm.SQLite}), sqlcgen.New(pool)}
}

// find returns a complete row and validates it through the caller's checksum.
func (c client) find(ctx context.Context, id int64) (node, error) {
	switch c.name {
	case "orm":
		return mapping.Query(c.db).Filter(idColumn.Eq(id)).First(ctx)
	case "orm_sql":
		n, e := namedsql.Statements{}.Query(c.db).Find(ctx, id)
		return node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status}, e
	case "sqlc":
		n, e := c.generated.Find(ctx, id)
		return node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status}, e
	default:
		var n node
		e := c.pool.QueryRowContext(ctx, "SELECT id,name,parent_id,status FROM nodes WHERE id = ?", id).Scan(&n.ID, &n.Name, &n.ParentID, &n.Status)
		return n, e
	}
}

// batch includes input allocation, SQL construction or JSON encoding and commit in timing.
func (c client) batch(ctx context.Context, op string, size, sequence int) ([]node, error) {
	if op == "update" {
		status := fmt.Sprintf("v%d", sequence%2)
		var n int64
		var e error
		switch c.name {
		case "orm":
			n, e = mapping.Query(c.db).Filter(idColumn.Gte(1), idColumn.Lte(int64(size))).Update(ctx, statusColumn.Set(status))
		case "orm_sql":
			n, e = namedsql.Statements{}.Query(c.db).UpdateBatch(ctx, namedsql.StatementsUpdateBatchParams{Status: status, FromID: 1, ToID: int64(size)})
		case "sqlc":
			n, e = c.generated.UpdateBatch(ctx, sqlcgen.UpdateBatchParams{Status: status, FromID: 1, ToID: int64(size)})
		default:
			var r sql.Result
			r, e = c.pool.ExecContext(ctx, "UPDATE nodes SET status = ? WHERE id BETWEEN ? AND ?", status, 1, size)
			if e == nil {
				n, e = r.RowsAffected()
			}
		}
		if e == nil && n != int64(size) {
			e = fmt.Errorf("updated %d rows, want %d", n, size)
		}
		return nil, e
	}
	rows := make([]node, size)
	for i := range rows {
		name := fmt.Sprintf("batch-%d-%d", sequence, i)
		if op == "upsert" {
			name = fmt.Sprintf("seed-%d", i+1)
		}
		rows[i] = node{Name: name, Status: fmt.Sprintf("v%d", sequence%2)}
	}

	if c.name == "orm" {
		q := mapping.Query(c.db)
		var e error
		switch op {
		case "insert_keys":
			e = q.InsertMany(ctx, rows)
		case "insert_no_keys":
			e = q.InsertManyWithoutIDs(ctx, rows)
		case "upsert":
			e = q.Upsert(ctx, rows, orm.Conflict{Columns: []string{"name"}, Update: []string{"status"}})
		}
		return rows, e
	}
	payload, e := json.Marshal(rows)
	if e != nil {
		return nil, e
	}
	if c.name == "orm_sql" {
		q := namedsql.Statements{}.Query(c.db)
		switch op {
		case "insert_keys":
			var ns []namedsql.StatementsInsertKeys
			ns, e = q.InsertKeys(ctx, string(payload))
			if e == nil && len(ns) != size {
				return nil, fmt.Errorf("returned %d keys, want %d", len(ns), size)
			}
			for i, n := range ns {
				rows[i].ID = n.ID
				rows[i].Name = n.Name
			}
		case "insert_no_keys":
			e = q.InsertNoKeys(ctx, string(payload))
		case "upsert":
			e = q.Upsert(ctx, string(payload))
		}
		return rows, e
	}

	if c.name == "sqlc" {
		switch op {
		case "insert_keys":
			var ns []sqlcgen.InsertKeysRow
			ns, e = c.generated.InsertKeys(ctx, string(payload))
			if e == nil && len(ns) != size {
				return nil, fmt.Errorf("returned %d keys, want %d", len(ns), size)
			}
			for i, n := range ns {
				rows[i].ID = n.ID
				rows[i].Name = n.Name
			}
		case "insert_no_keys":
			e = c.generated.InsertNoKeys(ctx, string(payload))
		case "upsert":
			e = c.generated.Upsert(ctx, string(payload))
		}
		return rows, e
	}
	query := "INSERT INTO nodes(name,parent_id,status) SELECT CAST(json_extract(value,'$.name') AS TEXT),CAST(json_extract(value,'$.parent_id') AS INTEGER),CAST(json_extract(value,'$.status') AS TEXT) FROM json_each(?)"
	if op == "upsert" {
		query += " WHERE true ON CONFLICT(name) DO UPDATE SET status=excluded.status"
	}
	if op != "insert_keys" {
		_, e = c.pool.ExecContext(ctx, query, string(payload))
		return rows, e
	}
	rs, e := c.pool.QueryContext(ctx, query+" RETURNING id,name", string(payload))
	if e != nil {
		return nil, e
	}
	defer rs.Close()
	i := 0
	for rs.Next() {
		if i >= len(rows) {
			return nil, fmt.Errorf("too many returned rows")
		}
		if e = rs.Scan(&rows[i].ID, &rows[i].Name); e != nil {
			return nil, e
		}
		i++
	}
	if i != size {
		return nil, fmt.Errorf("returned %d keys, want %d", i, size)
	}
	return rows, rs.Err()
}

// childRows uses one batched child query rather than an N+1 loop.
func (c client) childRows(ctx context.Context, ids []int64) ([]node, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if c.name == "orm_sql" {
		payload, _ := json.Marshal(ids)
		ns, e := namedsql.Statements{}.Query(c.db).Children(ctx, string(payload))
		out := make([]node, len(ns))
		for i, n := range ns {
			out[i] = node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status}
		}
		return out, e
	}

	if c.name == "sqlc" {
		payload, _ := json.Marshal(ids)
		ns, e := c.generated.Children(ctx, string(payload))
		out := make([]node, len(ns))
		for i, n := range ns {
			out[i] = node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status}
		}
		return out, e
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	query := "SELECT id,name,parent_id,status FROM nodes WHERE parent_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ") ORDER BY id"
	rs, e := c.pool.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rs.Close()
	var out []node
	for rs.Next() {
		var n node
		if e = rs.Scan(&n.ID, &n.Name, &n.ParentID, &n.Status); e != nil {
			return nil, e
		}
		out = append(out, n)
	}
	return out, rs.Err()
}

// graph materializes all three levels with one root and batched relationship queries.
func (c client) graph(ctx context.Context, id int64) (node, error) {
	if c.name == "orm" {
		return mapping.Query(c.db).Filter(idColumn.Eq(id)).With(children.With(children)).First(ctx)
	}
	root, e := c.find(ctx, id)
	if e != nil {
		return root, e
	}
	root.Children, e = c.childRows(ctx, []int64{id})
	if e != nil {
		return root, e
	}
	ids := make([]int64, len(root.Children))
	for i, n := range root.Children {
		ids[i] = n.ID
	}
	leaves, e := c.childRows(ctx, ids)
	if e != nil {
		return root, e
	}
	byParent := make(map[int64][]node)
	for _, n := range leaves {
		byParent[n.ParentID] = append(byParent[n.ParentID], n)
	}
	for i := range root.Children {
		root.Children[i].Children = byParent[root.Children[i].ID]
	}
	return root, nil
}

// project selects only the same two scalar columns for each implementation.
func (c client) project(ctx context.Context, parent int64) ([]projection, error) {
	if c.name == "orm" {
		return orm.ProjectWith[projection](ctx, mapping.Query(c.db).Filter(parentColumn.Eq(parent)).Sort(idColumn.Asc()))
	}
	if c.name == "orm_sql" {
		ns, e := namedsql.Statements{}.Query(c.db).Projection(ctx, parent)
		out := make([]projection, len(ns))
		for i, n := range ns {
			out[i] = projection{n.ID, n.Name}
		}
		return out, e
	}

	if c.name == "sqlc" {
		ns, e := c.generated.Projection(ctx, parent)
		out := make([]projection, len(ns))
		for i, n := range ns {
			out[i] = projection{n.ID, n.Name}
		}
		return out, e
	}
	rs, e := c.pool.QueryContext(ctx, "SELECT id,name FROM nodes WHERE parent_id = ? ORDER BY id", parent)
	if e != nil {
		return nil, e
	}
	defer rs.Close()
	var out []projection
	for rs.Next() {
		var p projection
		if e = rs.Scan(&p.ID, &p.Name); e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rs.Err()
}

// updateOne keeps each mixed-workload write to one atomic autocommitted statement.
func (c client) updateOne(ctx context.Context, id int64, status string) error {
	var count int64
	var e error
	switch c.name {
	case "orm":
		count, e = mapping.Query(c.db).Filter(idColumn.Eq(id)).Update(ctx, statusColumn.Set(status))
	case "orm_sql":
		count, e = namedsql.Statements{}.Query(c.db).UpdateBatch(ctx, namedsql.StatementsUpdateBatchParams{Status: status, FromID: id, ToID: id})
	case "sqlc":
		count, e = c.generated.UpdateBatch(ctx, sqlcgen.UpdateBatchParams{Status: status, FromID: id, ToID: id})
	default:
		var r sql.Result
		r, e = c.pool.ExecContext(ctx, "UPDATE nodes SET status=? WHERE id=?", status, id)
		if e == nil {
			count, e = r.RowsAffected()
		}
	}
	if e == nil && count != 1 {
		return fmt.Errorf("single update affected %d", count)
	}
	return e
}

// many materializes two roots sharing target rows while preserving separate memberships.
func (c client) many(ctx context.Context) ([]node, error) {
	if c.name == "orm" {
		return mapping.Query(c.db).Filter(idColumn.Gte(1002), idColumn.Lte(1003)).Sort(idColumn.Asc()).With(targets).All(ctx)
	}
	var roots []node
	bySource := map[int64][]node{}
	if c.name == "orm_sql" {
		q := namedsql.Statements{}.Query(c.db)
		ns, e := q.Roots(ctx, namedsql.StatementsRootsParams{FromID: 1002, ToID: 1003})
		if e != nil {
			return nil, e
		}
		for _, n := range ns {
			roots = append(roots, node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status})
		}
		ts, e := q.ManyTargets(ctx, namedsql.StatementsManyTargetsParams{FromSourceID: 1002, ToSourceID: 1003})
		if e != nil {
			return nil, e
		}
		for _, n := range ts {
			bySource[n.SourceID] = append(bySource[n.SourceID], node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status})
		}
	} else if c.name == "sqlc" {
		ns, e := c.generated.Roots(ctx, sqlcgen.RootsParams{FromID: 1002, ToID: 1003})
		if e != nil {
			return nil, e
		}
		for _, n := range ns {
			roots = append(roots, node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status})
		}
		ts, e := c.generated.ManyTargets(ctx, sqlcgen.ManyTargetsParams{FromSourceID: 1002, ToSourceID: 1003})
		if e != nil {
			return nil, e
		}
		for _, n := range ts {
			bySource[n.SourceID] = append(bySource[n.SourceID], node{ID: n.ID, Name: n.Name, ParentID: n.ParentID, Status: n.Status})
		}
	} else {
		rs, e := c.pool.QueryContext(ctx, "SELECT id,name,parent_id,status FROM nodes WHERE id BETWEEN ? AND ? ORDER BY id", 1002, 1003)
		if e != nil {
			return nil, e
		}
		for rs.Next() {
			var n node
			if e = rs.Scan(&n.ID, &n.Name, &n.ParentID, &n.Status); e != nil {
				rs.Close()
				return nil, e
			}
			roots = append(roots, n)
		}
		e = rs.Err()
		rs.Close()
		if e != nil {
			return nil, e
		}
		rs, e = c.pool.QueryContext(ctx, "SELECT links.source_id,nodes.id,nodes.name,nodes.parent_id,nodes.status FROM links JOIN nodes ON nodes.id=links.target_id WHERE links.source_id BETWEEN ? AND ? ORDER BY links.source_id,nodes.id", 1002, 1003)
		if e != nil {
			return nil, e
		}
		defer rs.Close()
		for rs.Next() {
			var source int64
			var n node
			if e = rs.Scan(&source, &n.ID, &n.Name, &n.ParentID, &n.Status); e != nil {
				return nil, e
			}
			bySource[source] = append(bySource[source], n)
		}
		if e = rs.Err(); e != nil {
			return nil, e
		}
	}
	for i := range roots {
		roots[i].Targets = bySource[roots[i].ID]
	}
	return roots, nil
}
