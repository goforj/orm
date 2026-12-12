package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestNativeDiscovery verifies declarations choose the native target and never overwrite app code.
func TestNativeDiscovery(t *testing.T) {
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec("CREATE TABLE teams(id INTEGER PRIMARY KEY); CREATE TABLE users(id INTEGER PRIMARY KEY, team_id INTEGER NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "team.go")
	src := []byte(`package domain
import "github.com/goforj/orm/native"
type Team struct {
 ID int64
}
func (Team) TableName() string {return "teams"}
func (Team) Relationships(r native.Relationships) {r.HasMany(User{}.TeamID)}
type User struct {
 ID int64
 TeamID int64
}
func (User) TableName() string {return "users"}
`)
	if err := os.WriteFile(path, src, 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncModels(db, dir); err != nil {
		t.Fatal(err)
	}
	generated := filepath.Join(dir, "queries_gen.go")
	before, err := os.ReadFile(generated)
	if err != nil || !bytes.Contains(before, []byte("native.Bound[Team")) || bytes.Contains(before, []byte("gorm.io/")) {
		t.Fatal(err, string(before))
	}
	if err := runSync(db, dir, false, syncOutput{check: true}); err != nil {
		t.Fatal(err)
	}
	custom := append(src, []byte("func (Team) Query() {}\n")...)
	if err := os.WriteFile(path, custom, 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncModels(db, dir); err == nil {
		t.Fatal("overlapping query method accepted")
	}
	for file, want := range map[string][]byte{generated: before, path: custom} {
		if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, want) {
			t.Fatal(file, err)
		}
	}
}
