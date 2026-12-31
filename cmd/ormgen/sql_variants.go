package main

import (
	"fmt"
	"strings"
)

// sqlVariant retains the placeholder syntax emitted for one migrated database.
type sqlVariant struct {
	dialect, text string
}

// addVariant requires the same argument order and scan destinations across drivers.
func (s *sqlStatement) addVariant(dialect string, v sqlStatement) error {
	if s.Name != v.Name || s.Cmd != v.Cmd || len(s.Params) != len(v.Params) || len(s.Columns) != len(v.Columns) {
		return fmt.Errorf("statement signature differs")
	}
	for i, p := range v.Params {
		if err := p.checkSlot(dialect, i+1); err != nil {
			return err
		}
		if err := s.Params[i].Column.mergeType(p.Column, true); err != nil {
			return fmt.Errorf("parameter %d: %w", i+1, err)
		}
	}
	for i, c := range v.Columns {
		if err := s.Columns[i].mergeType(c, false); err != nil {
			return fmt.Errorf("result %d: %w", i+1, err)
		}
	}
	s.variants = append(s.variants, sqlVariant{dialect, strings.TrimSpace(v.Text)})
	return nil
}

// mergeType uses the signed range shared with SQLite. database/sql reports
// out-of-range unsigned results when scanning into int64 instead of wrapping.
func (c *sqlColumn) mergeType(other sqlColumn, input bool) error {
	if c.Name != other.Name {
		return fmt.Errorf("expected %q, got %q", c.Name, other.Name)
	}
	if c.NotNull != other.NotNull {
		return fmt.Errorf("%s differs in nullability", c.Name)
	}
	if input && (c.timeInput() && other.timeInput() || c.dateInput() && other.dateInput()) {
		return nil
	}
	left, err := c.scalar()
	if err != nil {
		return err
	}
	right, err := other.scalar()
	if err != nil {
		return err
	}
	if left == right {
		return nil
	}
	if (left == "int64" && right == "uint64") || (left == "*int64" && right == "*uint64") {
		return nil
	}
	if (right == "int64" && left == "uint64") || (right == "*int64" && left == "*uint64") {
		*c = other
		return nil
	}
	return fmt.Errorf("%s has incompatible types %s and %s", c.Name, left, right)
}
