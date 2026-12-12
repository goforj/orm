package dberrors

import (
	"errors"
	"fmt"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/goforj/orm/native"
)

type state string

// Error keeps tests independent of the server's message language.
func (s state) Error() string { return "failure" }

// SQLState mirrors the PostgreSQL driver without loading it in a MySQL application.
func (s state) SQLState() string { return string(s) }

type code int

// Error avoids leaking the code through the printable message.
func (c code) Error() string { return "failure" }

// Code mirrors SQLite extended error codes.
func (c code) Code() int { return int(c) }

// TestClassify verifies that the original cause remains available through wrapping.
func TestClassify(t *testing.T) {
	for kind, causes := range map[Kind][]error{
		Duplicate:  {&mysql.MySQLError{Number: 1062}, state("23505"), code(1555), code(2067)},
		ForeignKey: {&mysql.MySQLError{Number: 1451}, &mysql.MySQLError{Number: 1452}, state("23503"), code(787)},
		Locked:     {&mysql.MySQLError{Number: 1205}, &mysql.MySQLError{Number: 3572}, state("55P03"), code(5), code(262)},
		Deadlock:   {&mysql.MySQLError{Number: 1213}, state("40P01")},
		Stale:      {native.ErrConflict},
		Unknown:    {errors.New("duplicate 1062"), code(19), state("22000"), &mysql.MySQLError{}},
	} {
		for _, cause := range causes {
			err := fmt.Errorf("insert: %w", cause)
			if Classify(err) != kind || !errors.Is(err, cause) {
				t.Fatal(kind, cause)
			}
		}
	}
	if Classify(nil) != Unknown {
		t.Fatal("nil error")
	}
}
