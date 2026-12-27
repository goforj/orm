// Command bench runs the ORM's isolated, database and supplemental benchmarks.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"goforj.dev/orm/benchmarks/internal/isolated"
	"goforj.dev/orm/benchmarks/internal/models"
	"goforj.dev/orm/benchmarks/internal/supplement"
)

// main leaves Docker cleanup to the runner before reporting a failure.
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run resolves user paths from the ORM root even when invoked with go -C benchmarks.
func run(args []string) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if filepath.Base(root) == "benchmarks" {
		root = filepath.Dir(root)
	}
	if _, err := os.Stat(filepath.Join(root, "benchmarks/models/Dockerfile")); err != nil {
		return errors.New("run bench from the ORM repository root or its benchmarks directory")
	}
	if err := os.Chdir(root); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) > 0 {
		switch args[0] {
		case "isolated":
			return isolated.Run(ctx, root, args[1:])
		case "supplement":
			return supplement.Run(ctx, root, args[1:])
		case "models":
			return models.Run(ctx, root, args[1:])
		}
	}
	return errors.New("usage: bench {isolated|models|supplement} [arguments]")
}
