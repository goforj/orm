package orm

import (
	"bytes"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Encryption protects field bytes. Implementations must support concurrent calls.
type Encryption interface {
	Encrypt([]byte) ([]byte, error)
	Decrypt([]byte) ([]byte, error)
}

// Compression transforms field bytes before encryption and after decryption.
// Implementations must support concurrent calls and bound decompressed output.
type Compression interface {
	Compress([]byte) ([]byte, error)
	Decompress([]byte) ([]byte, error)
}

// Fields declares storage rules for ormgen. Pass a direct selector on the model receiver.
type Fields interface {
	Field(any) FieldStorage
}

// FieldStorage describes the reversible operations on one mapped column.
// Its zero value has no transformations. Binary selects a BLOB instead of base64 text.
type FieldStorage struct {
	Binary            bool
	compress, encrypt bool
	compression       Compression
	encryption        Encryption
	invalid           bool
}

// Compress uses the connection default or one field-specific implementation.
func (f FieldStorage) Compress(override ...Compression) FieldStorage {
	f.invalid = f.invalid || f.compress || f.encrypt || len(override) > 1
	f.compress = true
	if len(override) == 1 {
		f.compression = override[0]
		f.invalid = f.invalid || missingInput(f.compression)
	}
	return f
}

// Encrypt uses the connection default or one field-specific implementation.
func (f FieldStorage) Encrypt(override ...Encryption) FieldStorage {
	f.invalid = f.invalid || f.encrypt || len(override) > 1
	f.encrypt = true
	if len(override) == 1 {
		f.encryption = override[0]
		f.invalid = f.invalid || missingInput(f.encryption)
	}
	return f
}

// resolve binds connection defaults per operation without mutating shared mappings.
func (f FieldStorage) resolve(config *Config) (FieldStorage, error) {
	if f.invalid || !f.encrypt && !f.compress {
		return f, errors.New("invalid storage declaration")
	}
	f = f.withDefaults(config)
	if f.compress && missingInput(f.compression) {
		return f, errors.New("missing compression")
	}
	if f.encrypt && missingInput(f.encryption) {
		return f, errors.New("missing encryption")
	}
	return f, nil
}

// withDefaults fills provider slots on a copy so sessions can safely share mappings.
func (f FieldStorage) withDefaults(config *Config) FieldStorage {
	if f.compress && f.compression == nil {
		f.compression = config.Compression
	}
	if f.encrypt && f.encryption == nil {
		f.encryption = config.Encryption
	}
	return f
}

// validateStorage rejects invalid configurations before issuing a mapped statement.
func (m *Model[T]) validateStorage(cfg *Config, appendOnly bool) error {
	for name, f := range m.Storage {
		if !slices.Contains(m.Columns, name) || name == m.Deleted || !appendOnly && slices.Contains(m.keys(), name) {
			return fmt.Errorf("orm: invalid storage column %s.%s", m.Name, name)
		}
		if _, err := f.resolve(cfg); err != nil {
			return fmt.Errorf("orm: %s.%s: %w", m.Name, name, err)
		}
	}
	return nil
}

// transformed reports whether SQL would operate on a stored representation.
func (m *Model[T]) transformed(expr string) bool {
	if m == nil || len(m.Storage) == 0 || expr == "" {
		return false
	}
	if _, ok := m.Storage[expr]; ok {
		return true
	}
	if !strings.Contains(expr, "(") {
		return false
	}
	for _, token := range strings.FieldsFunc(expr, func(r rune) bool { return r == '(' || r == ')' || r == ',' }) {
		if _, ok := m.Storage[token]; ok {
			return true
		}
	}
	return false
}

var errStoredExpression = errors.New("orm: encoded columns do not support SQL comparisons, expressions or ordering")

// encode detaches mutable application bytes before invoking either provider.
func (f FieldStorage) encode(value any) (any, error) {
	v, err := driver.DefaultParameterConverter.ConvertValue(value)
	if err != nil {
		return nil, err
	}
	if nullValue(v) {
		return nil, nil
	}
	var data []byte
	switch x := v.(type) {
	case string:
		data = []byte(x)
	case []byte:
		data = bytes.Clone(x)
	default:
		return nil, errors.New("expected text or bytes")
	}
	if f.compress {
		data, err = f.compression.Compress(data)
		if err != nil {
			return nil, fmt.Errorf("compress: %w", err)
		}
	}
	if f.encrypt {
		data, err = f.encryption.Encrypt(data)
		if err != nil {
			return nil, fmt.Errorf("encrypt: %w", err)
		}
	}
	if f.Binary {
		return append([]byte{}, data...), nil
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// encodeInsert runs only after policy validation and leaves the model in its logical form.
func encodeInsert[T any](q Query[T], values []any) error {
	if err := validateValues(q, values); err != nil {
		return err
	}
	if len(q.model.Storage) == 0 {
		return nil
	}
	cols := q.model.insertColumns()
	for name, f := range q.model.Storage {
		if pos := slices.Index(cols, name); pos >= 0 {
			codec, err := f.resolve(q.db.cfg)
			if err != nil {
				return err
			}
			values[pos], err = codec.encode(values[pos])
			if err != nil {
				return fmt.Errorf("orm: %s.%s: %w", q.model.Name, name, err)
			}
		}
	}
	return nil
}

// storageTarget keeps the physical scan independent of the destination's logical type.
type storageTarget struct {
	storage FieldStorage
	target  any
}

// Scan copies borrowed driver memory and restores the logical value before AfterFind.
func (s storageTarget) Scan(src any) error {
	var data binaryValue
	if err := data.Scan(src); err != nil {
		return err
	}
	f := s.storage
	if src != nil {
		var err error
		if !f.Binary {
			data, err = base64.StdEncoding.DecodeString(string(data))
			if err != nil {
				return err
			}
		}
		if f.encrypt {
			data, err = f.encryption.Decrypt(data)
			if err != nil {
				return fmt.Errorf("decrypt: %w", err)
			}
		}
		if f.compress {
			data, err = f.compression.Decompress(data)
			if err != nil {
				return fmt.Errorf("decompress: %w", err)
			}
		}
	}
	switch d := s.target.(type) {
	case *string:
		if src == nil {
			return errors.New("cannot scan NULL into string")
		}
		*d = string(data)
	case **string:
		*d = nil
		if src != nil {
			*d = new(string(data))
		}
	case *[]byte:
		*d = nil
		if src != nil {
			*d = append([]byte{}, data...)
		}
	case **[]byte:
		*d = nil
		if src != nil {
			*d = new(append([]byte{}, data...))
		}
	default:
		return errors.New("encoded destination must be string or []byte, optionally nullable")
	}
	return nil
}

// bindStorage wraps just the selected destinations, in result order.
func (m *Model[T]) bindStorage(cfg *Config, cols []string, dest []any) {
	if len(m.Storage) == 0 {
		return
	}
	for i, col := range cols {
		if f, ok := m.Storage[col]; ok {
			codec := f.withDefaults(cfg)
			dest[i] = storageTarget{codec, dest[i]}
		}
	}
}
