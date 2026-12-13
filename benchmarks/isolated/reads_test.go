package isolated

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/goforj/orm/dashboard"
)

// monitor mirrors the generated model's navigation slots for a fair allocation comparison.
type monitor struct {
	ID         int64
	Name       string
	Enabled    bool
	LastStatus string
	OwnerID    *int64
	Checks     []check
	Notes      []note `gorm:"-"`
}

// check links the second level by its actual foreign key.
type check struct {
	ID, MonitorID int64
	Status        string
	Monitor       *monitor `gorm:"-"`
	Notes         []note   `gorm:"foreignKey:OwnerID"`
}

// note keeps unused navigation pointers without asking GORM to infer inverse relations.
type note struct {
	ID, OwnerID     int64
	OwnerKind, Body string
	Check           *check   `gorm:"-"`
	Monitor         *monitor `gorm:"-"`
}

// operation includes the same result check in each timed iteration.
type operation func() error

// read builds the operation once so benchmark dispatch does not scale with row count.
func (c clients) read(api string, n, width, depth int) operation {
	switch api {
	case "native":
		return func() error {
			q := dashboard.Monitor{}.Query(c.native)
			switch depth {
			case 2:
				q = q.WithChecks()
			case 3:
				q = q.WithChecks(dashboard.Check{}.WithNotes())
			}
			rows, err := q.All(c.ctx)
			if err != nil {
				return err
			}
			if len(rows) != n {
				return errors.New("wrong native result size")
			}
			for i := range rows {
				m := &rows[i]
				if !valid(i, m.ID, m.Name, m.Enabled, m.LastStatus, m.OwnerID, len(m.Checks), width) {
					return errors.New("invalid native monitor")
				}
				for j := range m.Checks {
					ch := &m.Checks[j]
					if !validCheck(m.ID, j, ch.ID, ch.MonitorID, ch.Status, len(ch.Notes), width, depth) {
						return errors.New("invalid native child")
					}
					for k, n := range ch.Notes {
						if n.OwnerID != ch.ID || n.ID != (ch.ID-1)*int64(width)+int64(k+1) || n.OwnerKind != "check" || n.Body != "ready" {
							return errors.New("invalid note")
						}
					}
				}
			}
			return nil
		}
	case "gorm", "sql":
		return func() error {
			var rows []monitor
			var err error
			if api == "gorm" {
				q := c.g
				switch depth {
				case 2:
					q = q.Preload("Checks")
				case 3:
					q = q.Preload("Checks.Notes", "owner_kind = ?", "check")
				}
				err = q.Find(&rows).Error
			} else {
				rows, err = c.raw(depth)
			}
			if err != nil {
				return err
			}
			if len(rows) != n {
				return errors.New("wrong result size")
			}
			for i := range rows {
				m := &rows[i]
				if !valid(i, m.ID, m.Name, m.Enabled, m.LastStatus, m.OwnerID, len(m.Checks), width) {
					return errors.New("invalid monitor")
				}
				for j := range m.Checks {
					ch := &m.Checks[j]
					if !validCheck(m.ID, j, ch.ID, ch.MonitorID, ch.Status, len(ch.Notes), width, depth) {
						return errors.New("invalid child")
					}
					for k, n := range ch.Notes {
						if n.OwnerID != ch.ID || n.ID != (ch.ID-1)*int64(width)+int64(k+1) || n.OwnerKind != "check" || n.Body != "ready" {
							return errors.New("invalid note")
						}
					}
				}
			}
			return nil
		}
	default:
		panic(api)
	}
}

// valid verifies scalar hydration and expected fanout.
func valid(i int, id int64, name string, enabled bool, status string, owner *int64, children, width int) bool {
	return id == int64(i+1) && name == "api" && enabled && status == "up" && owner == nil && children == width
}

// validCheck detects misplaced children even when aggregate row counts match.
func validCheck(parent int64, j int, id, fk int64, status string, count, width, depth int) bool {
	if fk != parent || id != (parent-1)*int64(width)+int64(j+1) || status != "ok" {
		return false
	}
	return depth == 2 && count == 0 || depth == 3 && count == width
}

// scan closes each cursor before loading the next level on the same pool.
func (c clients) scan(query string, args []any, bind func(*sql.Rows) error) error {
	rows, err := c.pool.QueryContext(c.ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := bind(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// raw hydrates by foreign key without assuming ordered children or contiguous identities.
func (c clients) raw(depth int) ([]monitor, error) {
	var out []monitor
	var m monitor
	err := c.scan("SELECT * FROM monitors", nil, func(rows *sql.Rows) error {
		if err := rows.Scan(&m.ID, &m.Name, &m.Enabled, &m.LastStatus, &m.OwnerID); err != nil {
			return err
		}
		out = append(out, m)
		return nil
	})
	if err != nil || depth == 1 {
		return out, err
	}
	owners := make(map[int64]*monitor, len(out))
	ids := make([]any, 0, len(out))
	for i := range out {
		owners[out[i].ID] = &out[i]
		ids = append(ids, out[i].ID)
	}
	var ch check
	err = c.scan("SELECT * FROM checks WHERE monitor_id IN ("+marks(len(ids))+")", ids, func(rows *sql.Rows) error {
		if err := rows.Scan(&ch.ID, &ch.MonitorID, &ch.Status); err != nil {
			return err
		}
		m := owners[ch.MonitorID]
		m.Checks = append(m.Checks, ch)
		return nil
	})
	if err != nil || depth == 2 {
		return out, err
	}
	checks := map[int64]*check{}
	ids = append(ids[:0], "check")
	for i := range out {
		for j := range out[i].Checks {
			ch := &out[i].Checks[j]
			checks[ch.ID] = ch
			ids = append(ids, ch.ID)
		}
	}
	var n note
	err = c.scan("SELECT * FROM notes WHERE owner_kind = ? AND owner_id IN ("+marks(len(ids)-1)+")", ids, func(rows *sql.Rows) error {
		if err := rows.Scan(&n.ID, &n.OwnerID, &n.OwnerKind, &n.Body); err != nil {
			return err
		}
		ch := checks[n.OwnerID]
		ch.Notes = append(ch.Notes, n)
		return nil
	})
	return out, err
}

// marks constructs a real parameter list for the raw SQL control.
func marks(n int) string { return strings.Repeat("?,", n-1) + "?" }

// shapes covers flat hydration and increasing fanout at two and three levels.
func shapes(run func(string, int, int, int)) {
	for _, n := range []int{1, 10, 100, 1000, 10000} {
		run(fmt.Sprintf("rows-%d", n), n, 0, 1)
	}
	for _, d := range []int{2, 3} {
		for _, w := range []int{1, 4, 16} {
			run(fmt.Sprintf("graph-%dx%d", d, w), 8, w, d)
		}
	}
}

// order alternates which client runs first so one client does not always follow a large allocation.
func order(apis ...string) []string {
	if os.Getenv("ORM_BENCH_REVERSE") == "1" {
		slices.Reverse(apis)
	}
	return apis
}

// BenchmarkRead includes scanning, allocation and result materialization.
func BenchmarkRead(b *testing.B) {
	shapes(func(name string, n, w, d int) {
		for _, api := range order("sql", "gorm", "native") {
			b.Run(name+"/"+api, func(b *testing.B) {
				c := open(b, dataset(n, w, d))
				measure(b, c.read(api, n, w, d))
			})
		}
	})
}

// measure warms schema caches before timing repeated calls.
func measure(b *testing.B, op operation) {
	if err := op(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := op(); err != nil {
			b.Fatal(err)
		}
	}
}

// TestReads checks every result and guards against a per-owner query regression.
func TestReads(t *testing.T) {
	shapes(func(name string, n, w, d int) {
		for _, api := range order("sql", "gorm", "native") {
			t.Run(name+"/"+api, func(t *testing.T) {
				f := dataset(n, w, d)
				var calls []int
				f.record = func(_ string, args int) { calls = append(calls, args) }
				if err := open(t, f).read(api, n, w, d)(); err != nil {
					t.Fatal(err)
				}
				if len(calls) != d || calls[0] != 0 || d >= 2 && calls[1] != n || d == 3 && calls[2] != n*w+1 {
					t.Fatal(calls)
				}
			})
		}
	})
}
