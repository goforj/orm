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
	const path = "goforj.dev/orm/dashboard"
	tmp := b.TempDir()
	config := filepath.Join(tmp, "imports")
	archive := filepath.Join(tmp, "dashboard.a")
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
		cmd.Dir = root + "/dashboard"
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
