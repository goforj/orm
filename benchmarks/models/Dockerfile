FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
RUN apk add --no-cache gcc musl-dev sqlite-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY blog/ ./blog/
COPY ent/ ./ent/
COPY main.go laravel.go bun.go ent.go trace.go turns.go boolean.go ./
RUN go build -mod=readonly -tags libsqlite3 -o /usr/local/bin/models .

WORKDIR /bench
COPY *.sql ./
ENV GOMAXPROCS=1
