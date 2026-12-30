package models

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// fingerprint covers every compiled client, the runner, fixtures and build settings.
// Include file names and lengths so a rename or split also invalidates a snapshot.
func fingerprint(root string) (string, error) {
	h := sha256.New()
	for _, dir := range []string{"benchmarks/cmd/bench", "benchmarks/internal/models", "benchmarks/models"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if dir == "benchmarks/models" && filepath.Dir(path) == filepath.Join(root, dir) && d.Name() != "blog" && d.Name() != "ent" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if strings.HasSuffix(name, "_test.go") {
				return nil
			}
			switch filepath.Ext(name) {
			case ".go", ".mod", ".sum", ".sql":
			default:
				if name != "Dockerfile" {
					return nil
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), len(data))
			h.Write(data)
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// revision rejects uncommitted inputs so readers can reproduce the run from Git.
func revision(root string) (string, error) {
	status, err := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=all", "--",
		"benchmarks/cmd/bench", "benchmarks/internal/models", "benchmarks/models/blog", "benchmarks/models/ent",
		":(glob)benchmarks/models/*.go", ":(glob)benchmarks/models/*.sql", "benchmarks/models/Dockerfile", "benchmarks/models/go.mod", "benchmarks/models/go.sum").Output()
	if err != nil {
		return "", err
	}
	if len(status) > 0 {
		return "", fmt.Errorf("commit benchmark inputs before recording results\n%s", status)
	}
	head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	return strings.TrimSpace(string(head)), err
}

// versions reads the same pins Docker uses without consulting a local workspace.
func versions(dir string) (map[string]string, error) {
	dockerfile, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		return nil, err
	}
	match := regexp.MustCompile(`golang:([0-9.]+)`).FindSubmatch(dockerfile)
	if match == nil {
		return nil, fmt.Errorf("missing Go version in Dockerfile")
	}
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	pins := map[string]string{"go": string(match[1])}
	names := map[string]string{
		"goforj.dev/orm":                 "orm",
		"gorm.io/gorm":                   "gorm",
		"go.laravel.com":                 "laravel",
		"github.com/uptrace/bun":         "bun",
		"entgo.io/ent":                   "ent",
		"github.com/jackc/pgx/v5":        "pgx",
		"github.com/go-sql-driver/mysql": "mysql",
		"github.com/mattn/go-sqlite3":    "sqlite3",
		"goforj.dev/sqlite":              "goforjSQLite",
	}
	for line := range strings.SplitSeq(string(mod), "\n") {
		words := strings.Fields(line)
		if len(words) >= 2 && names[words[0]] != "" {
			pins[names[words[0]]] = words[1]
		}
	}
	if len(pins) != len(names)+1 {
		return nil, fmt.Errorf("incomplete model dependency pins")
	}
	return pins, nil
}

// hostCPU records the host processor separately from the container architecture.
func hostCPU() string {
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for line := range strings.SplitSeq(string(b), "\n") {
			key, value, _ := strings.Cut(line, ":")
			if strings.TrimSpace(key) == "model name" {
				return strings.TrimSpace(value)
			}
		}
	}
	if cpu := os.Getenv("PROCESSOR_IDENTIFIER"); cpu != "" {
		return cpu
	}
	return runtime.GOARCH
}
