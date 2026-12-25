#!/bin/sh
set -eu
cd "$(dirname "$0")"
generate_work=$(mktemp -d /tmp/orm-extended-generate.XXXXXX)
trap 'rm -rf "$generate_work"' EXIT HUP INT TERM
export GOWORK=off
if [ -z "${SQLC:-}" ]; then
 GOBIN="$generate_work" go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1
 SQLC="$generate_work/sqlc"
fi
if [ -z "${ORMGEN:-}" ]; then
 GOBIN="$generate_work" go install goforj.dev/orm/cmd/ormgen@v0.6.1
 ORMGEN="$generate_work/ormgen"
fi
if [ "$("$SQLC" version)" != "v1.31.1" ]; then
 echo 'sqlc v1.31.1 is required' >&2
 exit 1
fi
mkdir "$generate_work/bin"
ln -s "$SQLC" "$generate_work/bin/sqlc"
export PATH="$generate_work/bin:$PATH"
export ORM_DATABASE="$generate_work/schema.sqlite"
sqlite3 "$ORM_DATABASE" < schema.sql
"$SQLC" generate
"$ORMGEN" sync -native -driver sqlite -dir namedsql
"$ORMGEN" sync -native -driver sqlite -dir namedsql -check
