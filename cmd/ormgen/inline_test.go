package main

import (
	"bytes"
	"testing"
)

// TestRemoveInlineQueries keeps imports and helpers that the application still uses.
func TestRemoveInlineQueries(t *testing.T) {
	before := "package accounts\n\nimport database \"gorm.io/gorm\"\n\n"
	helper := "// use binds the account helper to a transaction.\nfunc use(db *database.DB) {}\n"
	generated := queryBegin + "\nfunc (User) Query(db *database.DB) orm.Handle { panic(0) }\n" + queryEnd + "\n"
	src := before + "import \"" + compatImport + "\"\n\ntype User struct { ID int64 }\n\n" + generated + "\n" + helper
	want := before + "type User struct { ID int64 }\n\n" + helper
	clean, err := removeInlineQueries("user.go", []byte(src))
	if err != nil || string(clean) != want {
		t.Fatal(string(clean), err)
	}
	again, err := removeInlineQueries("user.go", clean)
	if err != nil || !bytes.Equal(again, clean) {
		t.Fatal(string(again), err)
	}
}

// TestInlineMarkers rejects ambiguous ownership before replacing any model declarations.
func TestInlineMarkers(t *testing.T) {
	for _, src := range []string{
		queryBegin + "\n", queryEnd + "\n", queryBegin + "\n" + queryBegin + "\n" + queryEnd + "\n",
		"type User struct {\n" + queryBegin + "\nID int64\n" + queryEnd + "\n}\n",
	} {
		if _, err := removeInlineQueries("user.go", []byte("package accounts\n"+src)); err == nil {
			t.Fatalf("accepted malformed block %q", src)
		}
	}
	raw := "package accounts\nconst documentation = `\n" + queryBegin + "\n" + queryEnd + "\n`\n"
	got, err := removeInlineQueries("doc.go", []byte(raw))
	if err != nil || string(got) != raw {
		t.Fatal(string(got), err)
	}
}
