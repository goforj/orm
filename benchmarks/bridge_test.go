package benchmarks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/goforj/orm/dashboard"
	"github.com/goforj/orm/plugins/gormbridge"
	"gorm.io/gorm"
)

// TestBorrowTransaction ensures a prepared transaction never falls back to another connection.
func TestBorrowTransaction(t *testing.T) {
	for _, dialect := range databaseDialects() {
		for _, prepared := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/prepared=%t", dialect.Name(), prepared), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				g, err := gorm.Open(dialect, &gorm.Config{PrepareStmt: prepared})
				if err != nil {
					t.Fatal(err)
				}
				pool, err := g.DB()
				if err != nil {
					t.Fatal(err)
				}
				defer pool.Close()
				pool.SetMaxOpenConns(1)
				if _, err := pool.ExecContext(ctx, "CREATE TEMPORARY TABLE monitors(id BIGINT PRIMARY KEY,name VARCHAR(40),enabled BOOLEAN,last_status VARCHAR(40),owner_id BIGINT)"); err != nil {
					t.Fatal(err)
				}
				db, err := gormbridge.Borrow(g)
				if err != nil {
					t.Fatal(err)
				}
				tx := g.WithContext(ctx).Begin()
				if tx.Error != nil {
					t.Fatal(tx.Error)
				}
				defer tx.Rollback()
				if err := tx.Exec("INSERT INTO monitors VALUES(1,'first',TRUE,'up',NULL)").Error; err != nil {
					t.Fatal(err)
				}
				shared, err := gormbridge.Borrow(tx)
				if err != nil {
					t.Fatal(err)
				}
				q := dashboard.Monitor{}.Query(shared)
				if got, err := q.ByID(ctx, 1); err != nil || got.Name != "first" {
					t.Fatal(got, err)
				}
				if _, err := q.WhereID(1).UpdateColumn(ctx, "name", "second"); err != nil {
					t.Fatal(err)
				}
				var name string
				if err := tx.Raw("SELECT name FROM monitors WHERE id=1").Row().Scan(&name); err != nil || name != "second" {
					t.Fatal(name, err)
				}
				dead, stop := context.WithCancel(ctx)
				stop()
				if _, err := q.ByID(dead, 1); !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if err := tx.Rollback().Error; err != nil {
					t.Fatal(err)
				}
				if _, err := q.ByID(ctx, 1); !errors.Is(err, sql.ErrTxDone) {
					t.Fatal(err)
				}
				if n, err := (dashboard.Monitor{}).Query(db).Count(ctx); err != nil || n != 0 {
					t.Fatal(n, err)
				}
				for _, invalid := range []*gorm.DB{g.Where("id = ?", 1), g.Unscoped(), g.Table("other"), g.Session(&gorm.Session{DryRun: true})} {
					if _, err := gormbridge.Borrow(invalid); err == nil {
						t.Fatal("dropped GORM state")
					}
				}
				if err := g.Connection(func(session *gorm.DB) error {
					if _, err := gormbridge.Borrow(session); err == nil {
						t.Error("escaped pinned connection")
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
