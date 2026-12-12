// Package dberrors classifies common database failures without replacing the original error.
package dberrors

import (
	"errors"

	"github.com/go-sql-driver/mysql"
	"github.com/goforj/orm/native"
)

// Kind groups failures by the decision an application needs to make.
type Kind uint8

const (
	// Unknown covers nil and errors without a recognized code.
	Unknown Kind = iota
	// Duplicate identifies a unique or primary key violation.
	Duplicate
	// ForeignKey identifies a missing or referenced parent.
	ForeignKey
	// Locked identifies lock contention, including NOWAIT failures.
	Locked
	// Deadlock identifies a server-selected deadlock victim.
	Deadlock
	// Stale identifies a failed optimistic revision check.
	Stale
)

// Classify examines wrapped errors. It never parses a driver message or retries work.
func Classify(err error) Kind {
	if errors.Is(err, native.ErrConflict) {
		return Stale
	}
	var server *mysql.MySQLError
	var pg interface{ SQLState() string }
	var sqlite interface{ Code() int }
	switch {
	case errors.As(err, &server):
		switch server.Number {
		case 1062:
			return Duplicate
		case 1451, 1452:
			return ForeignKey
		case 1205, 3572:
			return Locked
		case 1213:
			return Deadlock
		}
	case errors.As(err, &pg):
		switch pg.SQLState() {
		case "23505":
			return Duplicate
		case "23503":
			return ForeignKey
		case "55P03":
			return Locked
		case "40P01":
			return Deadlock
		}
	case errors.As(err, &sqlite):
		code := sqlite.Code()
		switch code {
		case 1555, 2067:
			return Duplicate
		case 787:
			return ForeignKey
		}
		if code&255 == 5 || code&255 == 6 {
			return Locked
		}
	}
	return Unknown
}
