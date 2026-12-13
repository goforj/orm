// Package gormbridge shares database/sql connections during incremental migrations from GORM.
package gormbridge

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/goforj/orm"
	"gorm.io/gorm"
)

// Borrow shares the active pool or transaction of a plain GORM session.
// The caller owns its lifetime and passes context to each native operation.
// GORM scopes, callbacks, routing and statement settings do not transfer.
// Pass a clean session before applying filters or deferred scopes.
func Borrow(db *gorm.DB) (orm.DB, error) {
	if db.Error != nil {
		return orm.DB{}, db.Error
	}
	s := db.Statement
	if db.DryRun || s.Unscoped || s.Model != nil || s.Table != "" || s.SQL.Len() > 0 || len(s.Clauses)+len(s.Preloads)+len(s.Joins)+len(s.Selects)+len(s.Omits) > 0 {
		return orm.DB{}, errors.New("gormbridge: expected an unfiltered GORM session")
	}
	dialect := orm.Dialect(db.Name())
	switch dialect {
	case orm.SQLite, orm.MySQL, orm.Postgres:
	default:
		return orm.DB{}, fmt.Errorf("gormbridge: unsupported dialect %q", dialect)
	}
	conn := s.ConnPool
	switch p := conn.(type) {
	case *gorm.PreparedStmtDB:
		conn = p.ConnPool
	case *gorm.PreparedStmtTX:
		conn = p.Tx
	}
	cfg := orm.Config{Dialect: dialect}
	switch c := conn.(type) {
	case *sql.DB:
		return orm.Open(c, cfg), nil
	case *sql.Tx:
		pool, err := db.DB()
		if err != nil {
			return orm.DB{}, err
		}
		return orm.Open(pool, cfg).BindTx(c), nil
	default:
		return orm.DB{}, fmt.Errorf("gormbridge: unsupported connection %T", conn)
	}
}
