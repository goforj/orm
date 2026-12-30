FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
# Match the SQLite release embedded in goforj.dev/sqlite. The runner also checks the source ID.
RUN apk add --no-cache gcc musl-dev 'sqlite-dev~3.54.1'
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY blog/ ./blog/
COPY ent/ ./ent/
COPY main.go laravel.go bun.go ent.go trace.go turns.go boolean.go sqlite_driver.go ./
RUN go build -mod=readonly -tags libsqlite3 -o /usr/local/bin/models .

WORKDIR /bench
COPY *.sql ./
ENV GOMAXPROCS=1
