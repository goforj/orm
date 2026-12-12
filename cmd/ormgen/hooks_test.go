package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestHookWarnings keeps migration advice separate from a machine-readable patch.
func TestHookWarnings(t *testing.T) {
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "app.db")))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("create table devices(id integer primary key)").Error; err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]string{
		"device.go": `package inventory
 import "gorm.io/gorm"
 type Device struct { ID int64 }
 func (Device) TableName()string{return "devices"}
 func (Device) AfterFind(*gorm.DB)error{return nil}
 func (Device) BeforeUpdate(*gorm.DB)bool{return false}
 func (Device) BeforeDelete()error{return nil}
 func (Device) AfterDelete(gorm.DB)error{return nil}
 `,
		"save.go": `package inventory
 import storage "gorm.io/gorm"
 func (*Device) BeforeSave(*storage.DB)error{return nil}
 `,
		"other.go": `package inventory
 import "database/sql"
 func (*Device) AfterSave(*sql.DB)error{return nil}
 `,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var patch, warnings bytes.Buffer
	if err := runSync(testCatalogDB(db), dir, true, syncOutput{patch: &patch, warnings: &warnings}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warnings.String(), "inventory.Device declares or embeds GORM hooks (AfterFind, BeforeSave)") || strings.Contains(patch.String(), "GORM hooks") || patch.Len() == 0 {
		t.Fatal(warnings.String(), patch.String())
	}
}

// TestPromotedHookWarning identifies local embedded methods before rejecting unsupported embedded fields.
func TestPromotedHookWarning(t *testing.T) {
	dir := t.TempDir()
	src := `package inventory
 import "gorm.io/gorm"
 type Device struct { ID int64; *Policy }
 type Policy struct{}
 func (Device) TableName()string{return "devices"}
 func (*Policy) BeforeCreate(*gorm.DB)error{return nil}
 `
	if err := os.WriteFile(filepath.Join(dir, "device.go"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	p, err := readPackage(dir)
	if err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	warnModelHooks(&warnings, p)
	if !strings.Contains(warnings.String(), "inventory.Device declares or embeds GORM hooks (BeforeCreate)") {
		t.Fatal(warnings.String())
	}
}
