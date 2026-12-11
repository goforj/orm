package benchmarks

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// bindSQL renders positional parameters for this benchmark's fixed SQL templates.
func bindSQL(query string, postgres bool) string {
	if !postgres {
		return query
	}
	var n int
	var out strings.Builder
	for _, r := range query {
		if r == '?' {
			n++
			out.WriteByte('$')
			out.WriteString(strconv.Itoa(n))
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// sqlClient keeps static SQL outside the timed loop and scans the same projections as both model APIs.
func sqlClient(ctx context.Context, db *gorm.DB) client {
	tx := db.Statement.ConnPool.(*sql.Tx)
	bind := func(q string) string { return bindSQL(q, db.Dialector.Name() == "postgres") }
	const fields = "id,name,enabled,last_status,owner_id"
	const insert = "INSERT INTO monitors(name,enabled,last_status,owner_id) VALUES "
	oneInsert := bind(insert + "(?,?,?,?) RETURNING id")
	bulkInsert := bind(insert + strings.TrimSuffix(strings.Repeat("(?,?,?,?),", batchSize), ",") + " RETURNING id")
	update := bind("UPDATE monitors SET last_status=? WHERE id BETWEEN ? AND ?")
	byID := bind("SELECT " + fields + " FROM monitors WHERE id=? ORDER BY id LIMIT 1")
	page := bind("SELECT " + fields + " FROM monitors ORDER BY id LIMIT ?")
	children := bind("SELECT id,monitor_id,status FROM checks WHERE monitor_id IN (" + strings.TrimSuffix(strings.Repeat("?,", batchSize), ",") + ") ORDER BY id")
	return client{
		insert: func() (int64, error) {
			var id int64
			err := tx.QueryRowContext(ctx, oneInsert, "new", true, "ready", nil).Scan(&id)
			return id, err
		},
		bulkInsert: func() (int64, error) {
			args := make([]any, 0, batchSize*4)
			var records [batchSize]monitor
			for i := range records {
				records[i] = monitor{Name: "new", Enabled: true, LastStatus: "ready"}
				m := &records[i]
				args = append(args, m.Name, m.Enabled, m.LastStatus, m.OwnerID)
			}
			rows, err := tx.QueryContext(ctx, bulkInsert, args...)
			if err != nil {
				return 0, err
			}
			defer rows.Close()
			i := 0
			for rows.Next() {
				if i >= len(records) {
					return 0, fmt.Errorf("too many returned IDs")
				}
				if err := rows.Scan(&records[i].ID); err != nil {
					return 0, err
				}
				i++
			}
			if err := rows.Err(); err != nil {
				return 0, err
			}
			if i != len(records) {
				return 0, fmt.Errorf("received %d IDs", i)
			}
			return records[i-1].ID, nil
		},
		update: func(size int, status string) (int64, error) {
			r, err := tx.ExecContext(ctx, update, status, 1, size)
			if err != nil {
				return 0, err
			}
			return r.RowsAffected()
		},
		byID: func() (int64, error) {
			var m monitor
			err := tx.QueryRowContext(ctx, byID, 1).Scan(&m.ID, &m.Name, &m.Enabled, &m.LastStatus, &m.OwnerID)
			return m.ID, err
		},
		page: func(load bool) (int64, error) {
			rows, err := tx.QueryContext(ctx, page, batchSize)
			if err != nil {
				return 0, err
			}
			var monitors []monitor
			for rows.Next() {
				var m monitor
				if err := rows.Scan(&m.ID, &m.Name, &m.Enabled, &m.LastStatus, &m.OwnerID); err != nil {
					rows.Close()
					return 0, err
				}
				monitors = append(monitors, m)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return 0, err
			}
			if load {
				if err := loadChecks(ctx, tx, children, monitors); err != nil {
					return 0, err
				}
			}
			count := len(monitors)
			for _, m := range monitors {
				count += len(m.Checks)
			}
			return int64(count), nil
		},
	}
}

// loadChecks attaches children to the parents actually returned by the first query.
func loadChecks(ctx context.Context, tx *sql.Tx, query string, parents []monitor) error {
	ids := make([]any, len(parents))
	byID := make(map[int64]*monitor, len(parents))
	for i := range parents {
		ids[i] = parents[i].ID
		byID[parents[i].ID] = &parents[i]
	}
	rows, err := tx.QueryContext(ctx, query, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c check
		if err := rows.Scan(&c.ID, &c.MonitorID, &c.Status); err != nil {
			return err
		}
		parent := byID[c.MonitorID]
		if parent == nil {
			return fmt.Errorf("unexpected monitor %d", c.MonitorID)
		}
		parent.Checks = append(parent.Checks, c)
	}
	return rows.Err()
}
