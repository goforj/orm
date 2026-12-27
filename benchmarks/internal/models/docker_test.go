package models

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestContainerLifecycle requires one worker for all engines and serial servers.
func TestContainerLifecycle(t *testing.T) {
	var calls []string
	cmd := func(ctx context.Context, args ...string) (string, error) {
		switch args[0] {
		case "run":
			if args[4] == "none" {
				calls = append(calls, strings.Join(args, " "))
				return "worker", nil
			}
			if args[4] != "container:worker" {
				t.Fatal(args)
			}
			for db, engine := range engines {
				if engine.image != "" && slices.Contains(args, engine.image) {
					setup := args[len(args)-2]
					for i := range clients {
						want := fmt.Sprintf("CREATE SCHEMA models%d;", i)
						if db != "postgres" {
							want = fmt.Sprintf("CREATE DATABASE models%d; GRANT ALL ON models%d.* TO 'models'@'%%';", i, i)
						}
						if !strings.Contains(setup, want) {
							t.Fatalf("%s missing %q in %s", db, want, setup)
						}
					}
					calls = append(calls, "start "+db)
					return db, nil
				}
			}
			t.Fatal("unknown server", args)
		case "exec":
			if args[1] != "-e" {
				calls = append(calls, "probe "+args[1])
				if args[1] == "postgres" {
					return "on\non", nil
				}
				return "1", nil
			}
			calls = append(calls, strings.Join(args, " "))
		case "stop":
			calls = append(calls, "stop "+args[len(args)-1])
		}
		return "", nil
	}
	var s snapshot
	err := measure(t.Context(), cmd, "image", s.targets(), func(_ target, exec execute) error {
		if _, err := exec("models", "version"); err != nil {
			return err
		}
		_, err := exec("models", "trace", "orm")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"run --rm -d --network none image sleep infinity"}
	for _, db := range []string{"postgres", "mysql", "mariadb", "sqlite"} {
		if db != "sqlite" {
			want = append(want, "start "+db, "probe "+db)
		}
		prefix := "exec -e MODEL_ENGINE=" + db + " worker models "
		want = append(want, prefix+"version", prefix+"trace orm")
		if db != "sqlite" {
			want = append(want, "stop "+db)
		}
	}
	want = append(want, "stop worker")
	if !slices.Equal(calls, want) {
		t.Fatalf("got %v, want %v", calls, want)
	}
}

// TestContainerFailure preserves the measurement error even when cleanup also fails.
func TestContainerFailure(t *testing.T) {
	for _, failure := range []string{"start", "empty", "probe", "durability", "server", "collect", "cancel", "cancel-start", "cleanup"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var stopped []string
			failed := errors.New("failed")
			cmd := func(ctx context.Context, args ...string) (string, error) {
				if ctx.Err() != nil {
					t.Fatal("canceled cleanup")
				}
				switch args[0] {
				case "run":
					if args[4] == "none" {
						if failure == "start" {
							return "", failed
						}
						if failure == "empty" {
							return "", nil
						}
						if failure == "cancel-start" {
							cancel()
						}
						return "worker", nil
					}
					if failure == "server" {
						return "", failed
					}
					return "server", nil
				case "exec":
					if failure == "probe" {
						return "", failed
					}
					if failure == "durability" {
						return "on\noff", nil
					}
					return "on\non", nil
				case "stop":
					id := args[len(args)-1]
					stopped = append(stopped, id)
					if failure == "cleanup" && id == "server" {
						return "", failed
					}
				}
				return "", nil
			}
			err := measure(ctx, cmd, "image", new(snapshot).targets(), func(_ target, _ execute) error {
				if failure == "cancel" {
					cancel()
					return ctx.Err()
				}
				return fmt.Errorf("sample error")
			})
			if err == nil {
				t.Fatal("failure accepted")
			}
			if failure == "cleanup" && (!errors.Is(err, failed) || !strings.Contains(err.Error(), "sample error")) {
				t.Fatal(err)
			}
			want := []string{"server", "worker"}
			switch failure {
			case "start", "empty":
				want = nil
			case "server", "cancel-start":
				want = want[1:]
			}
			if !slices.Equal(stopped, want) {
				t.Fatal(stopped)
			}
		})
	}
}
