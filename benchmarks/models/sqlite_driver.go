package main

import (
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"runtime"

	"github.com/mattn/go-sqlite3"
	"goforj.dev/sqlite"
)

// sqliteDriverName resolves module selections to their database/sql registrations.
func sqliteDriverName(module string) (string, error) {
	switch module {
	case "", "github.com/mattn/go-sqlite3":
		return "sqlite3", nil
	case "goforj.dev/sqlite":
		return sqlite.DriverName, nil
	default:
		return "", fmt.Errorf("unknown MODEL_SQLITE_DRIVER: %q", module)
	}
}

// workerVersion reports the connected SQLite engine while preserving legacy result shapes.
func workerVersion() []string {
	version, _, _ := sqlite3.Version()
	info := []string{version, runtime.GOARCH}
	if engine != "" && engine != "sqlite" {
		return info
	}
	db := must(sql.Open(driverName, dsn))
	defer db.Close()
	if err := db.QueryRow("SELECT sqlite_version()").Scan(&info[0]); err != nil {
		panic(err)
	}
	if os.Getenv("MODEL_SQLITE_DRIVER") != "" {
		info = append(info, reflect.TypeOf(db.Driver()).Elem().PkgPath())
	}
	return info
}
