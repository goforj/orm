// Package contract checks developer-facing examples and the evidence behind the capability report.
package contract

import (
	"bytes"
	"encoding/csv"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const root = "../.."

var write = flag.Bool("write", false, "regenerate the capability report")

// sources maps each test, benchmark and example to its actual declaration.
type sources map[string]string

// parse fails on syntax errors so that a broken file cannot hide a declaration.
func parse(t *testing.T, path string) (*token.FileSet, *ast.File) {
	t.Helper()
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	return fs, file
}

// collect limits evidence to tests in the modules run by the repository.
func collect(t *testing.T) sources {
	index := sources{}
	for _, dir := range []string{".", "cmd/ormgen", "integration", "benchmarks", "benchmarks/isolated", "plugins/*"} {
		files, err := filepath.Glob(filepath.Join(root, dir, "*_test.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no tests in %s: %v", dir, err)
		}
		for _, path := range files {
			fs, file := parse(t, path)
			link := strings.TrimPrefix(filepath.ToSlash(path), "../")
			add := func(name string, pos token.Pos) {
				if old := index[name]; old != "" {
					t.Fatalf("ambiguous evidence %s in %s and %s", name, old, path)
				}
				index[name] = fmt.Sprintf("%s#L%d", link, fs.PositionFor(pos, false).Line)
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if ok && fn.Recv == nil && (strings.HasPrefix(fn.Name.Name, "Test") || strings.HasPrefix(fn.Name.Name, "Benchmark")) {
					add(fn.Name.Name, fn.Pos())
				}
			}
			if filepath.Base(path) == "cookbook_test.go" {
				for _, group := range file.Comments {
					for _, comment := range group.List {
						if name, ok := strings.CutPrefix(comment.Text, "// readme:begin "); ok {
							add("example:"+name, comment.Pos())
						}
					}
				}
			}
		}
	}
	return index
}

// render requires evidence for supported behaviors and keeps explicit SQL out of the native count.
func render(rows [][]string, index sources) ([]byte, error) {
	var body, report bytes.Buffer
	seen := map[string]bool{}
	count := map[string]int{}
	section := ""
	for _, row := range rows {
		domain, support, behavior, recipe, test, comparison, bench := row[0], row[1], row[2], row[3], row[4], row[6], row[7]
		if domain == "" || behavior == "" || seen[behavior] || strings.ContainsAny(domain+behavior, "|\n") {
			return nil, fmt.Errorf("missing, duplicate or invalid behavior %q", behavior)
		}
		seen[behavior] = true
		switch support {
		case "native", "partial", "sql":
			if recipe == "" && test == "" {
				return nil, fmt.Errorf("%s needs an example or test", behavior)
			}
		case "excluded", "missing":
			if recipe+test+comparison+bench != "" {
				return nil, fmt.Errorf("%s cannot claim implementation evidence", behavior)
			}
		default:
			return nil, fmt.Errorf("unknown status %q for %s", support, behavior)
		}
		if section != domain {
			section = domain
			fmt.Fprintf(&body, "\n## %s\n\n", domain)
			body.WriteString("| Behavior | Support | Example | Test | GORM comparison | Benchmark |\n| --- | --- | --- | --- | --- | --- |\n")
		}
		fmt.Fprintf(&body, "| %s | %s |", behavior, support)
		for i, name := range []string{recipe, test, comparison, bench} {
			if name == "" {
				body.WriteString(" |")
				continue
			}
			key := []string{"example:", "Test", "Test", "Benchmark"}[i] + name
			target := index[key]
			if target == "" || i == 2 && !strings.HasPrefix(target, "../benchmarks/shapes_test.go#") {
				return nil, fmt.Errorf("%s has invalid evidence %s", behavior, key)
			}
			if i == 0 && seen[key] {
				return nil, fmt.Errorf("duplicate example %s", name)
			}
			seen[key] = true
			fmt.Fprintf(&body, " [%s](%s) |", name, target)
		}
		body.WriteByte('\n')
		count[support]++
		if comparison != "" {
			count["compared"]++
		}
		if bench != "" {
			count["measured"]++
		}
	}
	for key := range index {
		if strings.HasPrefix(key, "example:") && !seen[key] {
			return nil, fmt.Errorf("unclassified %s", key)
		}
	}
	report.WriteString("# ORM capability coverage\n\n")
	report.WriteString("This report lists the behaviors in the [inventory](capabilities.csv). Read the [design rules](../DESIGN.md) and [GORM comparison](gorm-queries.md) before migrating. Run `make coverage` to regenerate it.\n\n")
	fmt.Fprintf(&report, "| Behaviors | Native | Partial | Explicit SQL | Missing | Excluded |\n| ---: | ---: | ---: | ---: | ---: | ---: |\n| %d | %d | %d | %d | %d | %d |\n\n", len(rows), count["native"], count["partial"], count["sql"], count["missing"], count["excluded"])
	fmt.Fprintf(&report, "%d rows link to direct comparisons and %d to benchmarks. Links identify source code. They do not certify a passing run or support on every database. Empty cells indicate no separate evidence of that kind. Each example runs inside a cookbook test.\n", count["compared"], count["measured"])
	report.Write(body.Bytes())
	return report.Bytes(), nil
}

// TestInventory catches deleted evidence even when the guide still mentions a method.
func TestInventory(t *testing.T) {
	file, err := os.Open(root + "/docs/capabilities.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader := csv.NewReader(file)
	reader.FieldsPerRecord = 8
	rows, err := reader.ReadAll()
	if err != nil || len(rows) < 2 || strings.Join(rows[0], ",") != "domain,support,behavior,example,test,gorm,comparison,benchmark" {
		t.Fatalf("invalid capability inventory: %v", err)
	}
	result, err := render(rows[1:], collect(t))
	if err != nil {
		t.Fatal(err)
	}
	const path = root + "/docs/coverage.md"
	if *write {
		if err := os.WriteFile(path, result, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(result, got) {
		t.Fatal("stale capability report, run make coverage")
	}
}

// TestEvidenceFailures prevents a status or link typo from inflating support.
func TestEvidenceFailures(t *testing.T) {
	index := sources{"example:one": "file", "TestLocal": "../integration/local_test.go#L1"}
	for _, tc := range []string{
		"one,native,read,,,,,", "one,unknown,read,one,,,,", "one,missing,read,one,,,,",
		"one,sql,read,one,Lost,,,", "one,native,read,one,,,Local,", "one,native,read,one,,,,Lost",
		"one,native,read,,Local,,,", "one,native,read,one,,,,\none,native,other,one,,,,",
		"one,native,read,one,,,,\none,native,read,,Local,,,",
	} {
		rows, err := csv.NewReader(strings.NewReader(tc)).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := render(rows, index); err == nil {
			t.Errorf("accepted %q", tc)
		}
	}
}
