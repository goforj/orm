package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite/gorm"
	"gorm.io/gorm"
)

// TestStorageDeclarations checks schema resolution across files and repeat generation.
func TestStorageDeclarations(t *testing.T) {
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
	if _, err = pool.Exec(`CREATE TABLE devices(
        id INTEGER PRIMARY KEY,
        notes TEXT,
        metadata TEXT,
        body BLOB,
        label TEXT,
        version INTEGER,
        PARENT_ID TEXT REFERENCES parents(id),
        config JSON,
        data TEXT,
        payload BLOB
    )`); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "device.go"), []byte(`package domain
// Device stores one test row.
//
//orm:columns
type Device struct {
    ID int64
    Notes *string
    Metadata string
    Body []byte
    Label string
    Version int64
    ParentID string
    Config string
    Data []byte
    Payload string
}
func (Device) TableName() string{return "devices"}
`), 0600); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "storage.go"), []byte(`package domain
import store "goforj.dev/orm"
var custom store.Encryption
var wire store.Codec
func(m Device) Fields(f store.Fields){`+body+"}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`
    f.Field(m.Metadata).JSON()
    f.Field(m.Notes).Compress()
    f.Field(m.Body).Compress().Encrypt()
    f.Field(m.Label).Encrypt(custom)
    f.Field(m.Config).JSON()
    f.Field(m.Data).Codec(wire).Compress().Encrypt()
`)
	read := func() []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "queries_gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := syncModels(db, dir); err != nil {
		t.Fatal(err)
	}
	code := read()
	for _, want := range []string{
		".WithStorage((*Device).Fields)",
		"orm.FieldStorage{}.JSON()",
		"orm.FieldStorage{}.Codec(wire).Compress().Encrypt()",
		"orm.FieldStorage{}.Compress()",
		"orm.FieldStorage{Text: true}.JSON()",
		"orm.FieldStorage{Binary: true}.Compress().Encrypt()",
		"orm.FieldStorage{}.Encrypt(custom)",
	} {
		if !strings.Contains(string(code), want) {
			t.Fatalf("missing %s in %s", want, code)
		}
	}
	if err := syncModels(db, dir); err != nil || !bytes.Equal(code, read()) {
		t.Fatal("unstable storage mapping", err)
	}
	for _, bad := range []string{
		"",
		"f.Field(m.Notes)",
		"f.Field(m.ID).Encrypt()",
		"f.Field(m.Version).Compress()",
		"f.Field(m.ParentID).Encrypt()",
		"f.Field(m.Config).Encrypt()",
		"f.Field(m.Data).Compress()",
		"f.Field(m.Payload).Encrypt()",
		"f.Field(m.Unknown).Encrypt()",
		"f.Field(m.Config).JSON().Encrypt()",
		"f.Field(m.Config).Codec(wire)",
		"f.Field(m.Body).Codec()",
		"f.Field(m.Body).Codec(nil)",
		"f.Field(m.Body).JSON(wire)",
		"f.Field(m.Body).JSON().Codec(wire)",
		"f.Field(m.Body).Codec(wire).JSON()",
		"f.Field(m.Body).JSON().JSON()",
		"f.Field(m.Body).Compress().JSON()",
		"f.Field(m.Body).Encrypt().Codec(wire)",
		"f.Field(m.Notes).Encrypt().Compress()",
		"f.Field(m.Notes).Encrypt().Encrypt()",
		"f.Field(m.Notes).Compress().Compress()",
		"f.Field(m.Label).Encrypt(nil)",
		"f.Field(m.Label).Encrypt(get())",
		"f.Field(m.Label).Encrypt(custom,custom)",
		"f.Field(m.Body).Encrypt();f.Field(m.Body).Compress()",
		"f.Field(other.Notes).Encrypt()",
		"f.Field(&m.Label).Encrypt()",
		"if true {f.Field(m.Label).Encrypt()}",
		"f.Field(m.Label).Other()",
		"other.Field(m.Notes).Encrypt()",
	} {
		write(bad)
		if err := syncModels(db, dir); err == nil || !strings.Contains(err.Error(), "storage.go") || !bytes.Equal(code, read()) {
			t.Fatalf("bad declaration %q: %v", bad, err)
		}
	}
}

// TestStorageColumnCompatibility checks that the physical column preserves encoded values.
func TestStorageColumnCompatibility(t *testing.T) {
	for _, tc := range []struct {
		dialect, sqlType, goType, reference string
		valid                               bool
	}{
		{"postgres", "TEXT", "string", "BODY", true},
		{"postgres", "TEXT", "string", "body", false},
		{"mysql", "VARCHAR", "string", "BODY", false},
		{"postgres", "BYTEA", "*[]byte", "", true},
		{"mysql", "VARBINARY", "[]byte", "", true},
		{"mysql", "BINARY", "[]byte", "", false},
		{"postgres", "CHAR", "string", "", false},
		{"postgres", "JSONB", "string", "", false},
		{"postgres", "UUID", "string", "", false},
	} {
		m := model{Name: "Document", SQL: "documents", Fields: []field{
			{Name: "Body", SQL: "body", Type: tc.goType, Kind: "scalar", columnType: tc.sqlType},
		}}
		if tc.reference != "" {
			m.referenceColumns = []string{tc.reference}
		}
		rule := storageRule{model: m.Name, field: "Body", chain: ".Encrypt()"}
		err := applyStorage([]model{m}, []storageRule{rule}, tc.dialect)
		if (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
