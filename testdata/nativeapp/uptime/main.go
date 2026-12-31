// Command uptime lists enabled monitors in a local SQLite database.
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

// run opens the same database that ormgen read.
func run(ctx context.Context) error {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_DATABASE"))
	if err != nil {
		return err
	}
	defer pool.Close()

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	monitors := db.Query[dashboard.Monitor]()
	m := dashboard.Monitors()
	rows, err := monitors.
		Filter(m.Enabled.Eq(true)).
		Sort(m.Name.Asc()).
		All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		fmt.Println(row.Name)
	}
	return nil
}
