package models

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestContainerLifecycle verifies private networking, session reuse and nested cleanup.
func TestContainerLifecycle(t *testing.T) {
	for _, db := range []string{"postgres", "mysql", "mariadb", "sqlite"} {
		t.Run(db, func(t *testing.T) {
			var calls []string
			cmd := func(ctx context.Context, args ...string) (string, error) {
				calls = append(calls, strings.Join(args, " "))
				if args[0] == "run" {
					if slices.Contains(args, "MODEL_ENGINE="+db) {
						return "worker", nil
					}
					return "server", nil
				}
				if args[0] == "exec" && args[1] == "server" {
					if db == "postgres" {
						return "on\non", nil
					}
					return "1", nil
				}
				return "", nil
			}
			err := measure(t.Context(), cmd, "image", db, func(exec execute) error {
				if _, err := exec("models", "version"); err != nil {
					return err
				}
				_, err := exec("models", "trace", "orm")
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			network := "container:server"
			if db == "sqlite" {
				network = "none"
			} else {
				if len(calls) != 7 || !strings.HasPrefix(calls[0], "run --rm -d --network none ") || !strings.Contains(calls[0], engines[db].image) || !strings.HasPrefix(calls[1], "exec server ") || calls[6] != "stop -t 2 server" {
					t.Fatal(calls)
				}
				calls = calls[2:6]
			}
			want := []string{"run --rm -d --network " + network + " -e MODEL_ENGINE=" + db + " image sleep infinity", "exec worker models version", "exec worker models trace orm", "stop -t 2 worker"}
			if !slices.Equal(calls, want) {
				t.Fatal(calls)
			}
		})
	}
}

// TestContainerFailure preserves the measurement error even when cleanup also fails.
func TestContainerFailure(t *testing.T) {
	for _, failure := range []string{"start", "empty", "probe", "durability", "worker", "collect", "cancel", "cancel-start", "cleanup"} {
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
						return "server", nil
					}
					if failure == "worker" {
						return "", failed
					}
					return "worker", nil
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
					if failure == "cleanup" && id == "worker" {
						return "", failed
					}
				}
				return "", nil
			}
			err := measure(ctx, cmd, "image", "postgres", func(execute) error {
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
			want := []string{"worker", "server"}
			switch failure {
			case "start", "empty":
				want = nil
			case "probe", "durability", "worker", "cancel-start":
				want = want[1:]
			}
			if !slices.Equal(stopped, want) {
				t.Fatal(stopped)
			}
		})
	}
}
