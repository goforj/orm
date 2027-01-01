// Command uptime lists enabled monitors that have failed a check.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"

	"example.com/app/dashboard"
	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// main reports errors after the pool closes.
func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// run enables foreign keys on every SQLite connection.
func run(ctx context.Context) error {
	dsn := os.Getenv("ORM_DATABASE") + "?_pragma=foreign_keys(1)"
	pool, err := sql.Open(sqlite.DriverName, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})

	// readme:begin failed_monitors
	q := db.Query[dashboard.Monitor]()
	m := dashboard.Monitors()
	c := dashboard.Checks()

	down := dashboard.Monitor{}.
		WithChecks().
		Filter(c.Status.Eq("down"))

	rows, err := q.
		Filter(m.Enabled.Eq(true)).
		WhereHas(down).
		Sort(m.Name.Asc()).
		All(ctx)
	// readme:end failed_monitors
	if err != nil {
		return err
	}
	for _, row := range rows {
		fmt.Println(row.Name)
	}
	return nil
}
