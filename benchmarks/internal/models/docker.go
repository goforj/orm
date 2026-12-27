package models

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type engine struct {
	image   string
	version *regexp.Regexp
}

var engines = map[string]engine{
	"postgres": {"postgres:16-alpine@sha256:38fc304aa5b136f221507ef048367b45c83eb46f171b72bb944de128966a79d6", regexp.MustCompile("^16[.][0-9]+$")},
	"mysql":    {"mysql:8.4@sha256:32e5836cf9530d670b55a27114f647c7d6bca27efacb87b47f83b41e7362c378", regexp.MustCompile("^8[.]4[.][0-9]+$")},
	"mariadb":  {"mariadb:11.8@sha256:f9c8e1499321d4fef75cd16828bfa6e64a108710ab50c27a27e27812f22afc24", regexp.MustCompile("^11[.]8[.][0-9]+-MariaDB")},
	"sqlite":   {"", regexp.MustCompile(" [a-f0-9]{64}$")},
}

type command func(context.Context, ...string) (string, error)
type execute func(...string) (string, error)

// docker runs the CLI from the model directory so the image uses the pinned module.
func docker(dir string) command {
	return func(ctx context.Context, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Dir = dir
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("docker %s: %w", args[0], err)
		}
		return strings.TrimSpace(string(out)), nil
	}
}

// withContainer keeps cleanup independent of the measurement deadline and
// unwinds nested workers before their network namespace disappears.
func withContainer(ctx context.Context, cmd command, args []string, work func(string) error) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	// Wait for the container ID even if cancellation arrives during startup.
	start, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	id, err := cmd(start, append([]string{"run", "--rm", "-d", "--network"}, args...)...)
	if err != nil {
		return err
	}
	if id == "" {
		return errors.New("docker run returned no container ID")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		_, stopErr := cmd(cleanup, "stop", "-t", "2", id)
		err = errors.Join(err, stopErr)
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	return work(id)
}

// measure shares a private network with the server and a client container
// across workloads. Every measured sample still runs in a fresh process.
func measure(ctx context.Context, cmd command, image, db string, collect func(execute) error) error {
	worker := func(network string) error {
		args := []string{network, "-e", "MODEL_ENGINE=" + db, image, "sleep", "infinity"}
		return withContainer(ctx, cmd, args, func(id string) error {
			return collect(func(args ...string) (string, error) {
				return cmd(ctx, append([]string{"exec", id}, args...)...)
			})
		})
	}
	if db == "sqlite" {
		return worker("none")
	}
	args := []string{"none", "-e", "POSTGRES_HOST_AUTH_METHOD=trust"}
	probe := `psql -h 127.0.0.1 -U postgres -Atc "SHOW fsync; SHOW synchronous_commit;"`
	want := "on\non"
	if db != "postgres" {
		args = []string{"none", "-e", "MYSQL_DATABASE=models", "-e", "MYSQL_USER=models", "-e", "MYSQL_PASSWORD=models", "-e", "MYSQL_RANDOM_ROOT_PASSWORD=yes"}
		probe = `MYSQL_PWD="$MYSQL_PASSWORD" ` + db + ` -h 127.0.0.1 -umodels -Nse "SELECT @@innodb_flush_log_at_trx_commit"`
		want = "1"
	}
	return withContainer(ctx, cmd, append(args, engines[db].image), func(id string) error {
		settings, err := cmd(ctx, "exec", id, "sh", "-ec", "for i in $(seq 1 60); do "+probe+" 2>/dev/null && exit 0; sleep 1; done; exit 1")
		if err != nil {
			return err
		}
		if settings != want {
			return fmt.Errorf("unexpected %s durability settings %q", db, settings)
		}
		return worker("container:" + id)
	})
}
