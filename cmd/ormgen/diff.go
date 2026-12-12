package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// writeDiff compares validated snapshots so unrelated working tree edits stay out of the patch.
func writeDiff(root string, plans []change, out io.Writer) error {
	dir, err := os.MkdirTemp("", "ormgen-diff-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	before, after := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, side := range []string{before, after} {
		if err := os.Mkdir(side, 0700); err != nil {
			return err
		}
	}
	for _, c := range plans {
		rel, err := filepath.Rel(root, c.path)
		if err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("ormgen: invalid diff path %q", c.path)
		}
		if c.exists {
			if err := writeSnapshot(before, rel, c.before); err != nil {
				return err
			}
		}
		if c.after != nil {
			if err := writeSnapshot(after, rel, c.after); err != nil {
				return err
			}
		}
	}
	cmd := exec.Command("git", "diff", "--no-index", "--no-prefix", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--", "a", "b")
	cmd.Dir = dir
	// Compare exact source bytes even if a developer enables line-ending conversion.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	patch, err := cmd.Output()
	// Git signals differences with exit code 1, including new and deleted files.
	var status *exec.ExitError
	if err == nil {
		return fmt.Errorf("ormgen: git produced no diff for changed files")
	}
	if !errors.As(err, &status) || status.ExitCode() != 1 || len(patch) == 0 {
		return fmt.Errorf("ormgen: git diff: %w", err)
	}
	_, err = out.Write(patch)
	return err
}

// writeSnapshot preserves package paths so patch headers are relative to the sync root.
func writeSnapshot(side, rel string, data []byte) error {
	path := filepath.Join(side, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}
