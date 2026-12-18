package contract

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkCompileDashboard measures the compiler work a generated model package adds to an application.
func BenchmarkCompileDashboard(b *testing.B) {
	benchmarkCompile(b, "goforj.dev/orm/dashboard", "../../dashboard")
}

// BenchmarkCompileConsumer measures how much generated API reaches a field-only caller.
func BenchmarkCompileConsumer(b *testing.B) {
	benchmarkCompile(b, "goforj.dev/orm/benchmarks/contract/testdata/consumer", "testdata/consumer")
}

// benchmarkCompile measures package compilation separately from its dependencies.
func benchmarkCompile(b *testing.B, path, dir string) {
	tmp := b.TempDir()
	config := filepath.Join(tmp, "imports")
	archive := filepath.Join(tmp, "package.a")
	deps, err := exec.Command("go", "list", "-deps", "-export", "-f", "{{if .Export}}packagefile {{.ImportPath}}={{.Export}}{{end}}", path).Output()
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(config, deps, 0600); err != nil {
		b.Fatal(err)
	}
	files, err := exec.Command("go", "list", "-f", `{{join .GoFiles "\n"}}`, path).Output()
	if err != nil {
		b.Fatal(err)
	}
	// Compile directly so a warm build cache cannot turn later iterations into cache hits.
	args := append([]string{"tool", "compile", "-p", path, "-importcfg", config, "-pack", "-o", archive}, strings.Split(strings.TrimSpace(string(files)), "\n")...)
	for b.Loop() {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("%v\n%s", err, out)
		}
	}
	info, err := os.Stat(archive)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(info.Size()), "archive-B")
}

// TestConsumerScalarQueries catches model metadata leaking into scalar projections
// without setting a machine-specific threshold for compiler time or archive size.
func TestConsumerScalarQueries(t *testing.T) {
	control := archiveSymbols(t, "./testdata/scalarqueries")
	consumer := archiveSymbols(t, "./testdata/consumer")
	for _, scalar := range []string{"string", "bool", "int64", "*int64"} {
		method := " T goforj.dev/orm.Query[" + scalar + "]."
		if !strings.Contains(control, method) {
			t.Fatalf("cannot identify %s methods in the control archive with go tool nm", method)
		}
		if strings.Contains(consumer, method) {
			t.Errorf("field-only consumer compiled methods for Query[%s]", scalar)
		}
	}
}

// archiveSymbols inspects the unlinked package before linker dead-code elimination.
func archiveSymbols(t *testing.T, path string) string {
	t.Helper()
	archive, err := exec.Command("go", "list", "-export", "-f", "{{.Export}}", path).Output()
	if err != nil {
		t.Fatalf("list %s: %v", path, err)
	}
	symbols, err := exec.Command("go", "tool", "nm", strings.TrimSpace(string(archive))).Output()
	if err != nil {
		t.Fatalf("inspect %s: %v", path, err)
	}
	return string(symbols)
}
