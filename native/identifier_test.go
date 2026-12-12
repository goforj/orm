package native

import (
	"regexp"
	"testing"
)

// FuzzIdentifier preserves the original SQL identifier grammar across dialects.
func FuzzIdentifier(f *testing.F) {
	grammar := regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")
	for _, name := range []string{"", "_", "Table_19", "9foo", "a.b", "a b", "name\n", "x'", "naïve", "x\x00y"} {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, name string) {
		valid := grammar.MatchString(name)
		if validIdentifier(name) != valid {
			t.Fatal(name)
		}
		for _, dialect := range []Dialect{Postgres, MySQL, SQLite} {
			d := DB{cfg: &Config{Dialect: dialect}}
			got, err := d.columns([]string{"id", name})
			if !valid {
				if err == nil {
					t.Fatal(name, got)
				}
				continue
			}
			mark := "\""
			if dialect == MySQL {
				mark = "`"
			}
			if err != nil || got != mark+"id"+mark+","+mark+name+mark {
				t.Fatal(name, got, err)
			}
		}
	})
}
