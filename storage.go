package orm

import (
	"bytes"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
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

// Fields records direct model selectors while the generated mapping initializes.
type Fields struct{ probe *fieldProbe }

// fieldProbe identifies one direct selector at a time, including non-comparable values.
type fieldProbe struct {
	count     int
	selected  *FieldRule
	duplicate bool
}

// Field records the one nonzero field on the scratch model.
func (f Fields) Field(value any) *FieldRule {
	rule := new(FieldRule)
	f.probe.count++
	if value != nil && !reflect.ValueOf(value).IsZero() {
		f.probe.duplicate = f.probe.selected != nil
		f.probe.selected = rule
	}
	return rule
}

// FieldRule records the operations requested for a single model field.
type FieldRule struct{ storage FieldStorage }

// Compress applies the connection compressor or the supplied field override.
func (r *FieldRule) Compress(override ...Compression) *FieldRule {
	r.storage = r.storage.Compress(override...)
	return r
}

// Encrypt applies the connection encryption provider or the supplied field override.
func (r *FieldRule) Encrypt(override ...Encryption) *FieldRule {
	r.storage = r.storage.Encrypt(override...)
	return r
}

// WithStorage verifies the generated rules once before sessions share the mapping.
// Marking a single field per pass distinguishes even two structs of the same type.
func (m Model[T]) WithStorage(declare func(*T, Fields)) Model[T] {
	m.storageChecked = false
	var row T
	dest := make([]any, len(m.Columns))
	m.Bind(&row, dest)
	checked := make(map[string]FieldStorage, len(m.Storage))
	for i, name := range m.Columns {
		generated, ok := m.Storage[name]
		if !ok {
			continue
		}
		field := reflect.Indirect(reflect.ValueOf(dest[i]))
		if !markField(field) {
			return m
		}
		var p fieldProbe
		declare(&row, Fields{&p})
		field.SetZero()
		if p.count != len(m.Storage) || p.selected == nil || p.duplicate {
			return m
		}
		live := p.selected.storage
		if live.invalid || live.json != generated.json || (live.codec != nil) != (generated.codec != nil) || live.compress != generated.compress || live.encrypt != generated.encrypt {
			return m
		}
		if !live.serialized() {
			switch dest[i].(type) {
			case *[]byte, **[]byte:
				live.Binary = true
			case *string, **string:
			default:
				return m
			}
			if live.Binary != generated.Binary {
				return m
			}
		}
		live.Binary = generated.Binary
		live.Text = generated.Text
		live.goType = field.Type()
		checked[name] = live
	}
	if len(checked) > 0 && len(checked) == len(m.Storage) {
		m.Storage = checked
		m.storageChecked = true
	}
	return m
}

// markField gives a scratch field a nonzero value without invoking any provider.
func markField(v reflect.Value) bool {
	if !v.CanSet() {
		return false
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Unix(1, 0)))
			return true
		}
		for i := range v.NumField() {
			if markField(v.Field(i)) {
				return true
			}
		}
		return false
	case reflect.Array:
		return v.Len() > 0 && markField(v.Index(0))
	case reflect.Interface:
		if v.NumMethod() != 0 {
			return false
		}
		v.Set(reflect.ValueOf(true))
	default:
		return false
	}
	return true
}

// FieldStorage describes the reversible operations on one mapped column.
// Binary selects binary storage. Text identifies a declared text column
// where SQLite cannot coerce numeric JSON to a lossy floating-point value.
type FieldStorage struct {
	goType            reflect.Type
	json              bool
	codec             Codec
	Binary, Text      bool
	sqliteJSON        bool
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
	if f.invalid || f.Binary && f.Text || !f.encrypt && !f.compress && !f.serialized() {
		return f, errors.New("invalid storage declaration")
	}
	f = f.withDefaults(config)
	f.sqliteJSON = config.Dialect == SQLite && !f.Text && f.plainJSON()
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
	// A function name may itself be the name of an unrelated mapped column.
	if a, b, ok := coalesceColumns(expr); ok {
		_, left := m.Storage[scalarName(a)]
		_, right := m.Storage[scalarName(b)]
		return left || right
	}
	_, encoded := m.Storage[scalarName(expr)]
	return encoded
}

var errStoredExpression = errors.New("orm: encoded columns do not support SQL comparisons, expressions or ordering")

// encode detaches mutable application bytes before invoking either provider.
func (f FieldStorage) encode(value any) (any, error) {
	var data []byte
	var err error
	if f.serialized() {
		data, err = f.marshal(value)
		if err != nil {
			return nil, fmt.Errorf("marshal: %w", err)
		}
		if data == nil {
			return nil, nil
		}
	} else {
		v, err := driver.DefaultParameterConverter.ConvertValue(value)
		if err != nil {
			return nil, err
		}
		if nullValue(v) {
			if f.goType != nil && !nullableValue(f.goType.Kind()) {
				return nil, fmt.Errorf("cannot assign NULL to %s", f.goType)
			}
			return nil, nil
		}

		switch x := v.(type) {
		case string:
			data = []byte(x)
		case []byte:
			data = bytes.Clone(x)
		default:
			return nil, errors.New("expected text or bytes")
		}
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
	if f.plainJSON() {
		// SQLite assigns NUMERIC affinity to JSON columns. Binding numeric
		// documents as bytes preserves the exact JSON token across a round trip.
		if f.sqliteJSON && len(data) > 0 && (data[0] == '-' || data[0] >= '0' && data[0] <= '9') {
			// A numeric BLOB such as "3456" also parses as SQLite JSONB
			// for 456. Leading JSON whitespace disambiguates the text.
			return append([]byte{'\t'}, data...), nil
		}
		return string(data), nil
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// encodeInsert runs only after policy validation and leaves the model in its logical form.
func encodeInsert[T any](q Query[T], values []any) error {
	return q.encodeInsert(values)
}

// encodeInsert checks the same private query that supplied the insert bindings.
func (q *Query[T]) encodeInsert(values []any) error {
	if err := q.validateValues(values); err != nil {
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
	binaryValue
	storage FieldStorage
	target  any
}

// scanMapped runs application providers after database/sql releases its scan lock.
// A panic during decryption must allow deferred cursor cleanup and transaction rollback.
func (c *binaryColumns) scanMapped(rows *statementRows, dest []any) error {
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	if !c.encoded {
		return nil
	}
	for i, slot := range dest {
		if target, ok := slot.(*storageTarget); ok {
			if err := target.decode(); err != nil {
				err = fmt.Errorf("orm: decode column %d: %w", i, err)
				rows.finish(err)
				return err
			}
		}
	}
	return nil
}

// decode restores the logical value from a private copy of the driver bytes.
func (s *storageTarget) decode() error {
	if missingInput(s.target) {
		return errors.New("orm: nil encoded scan destination")
	}
	data := s.binaryValue
	present := data != nil
	f := s.storage
	if present {
		var err error
		if !f.Binary && !f.plainJSON() {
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
	if f.serialized() {
		return f.unmarshal(data, present, s.target)
	}
	switch d := s.target.(type) {
	case *string:
		if !present {
			return errors.New("cannot scan NULL into string")
		}
		*d = string(data)
	case **string:
		*d = nil
		if present {
			*d = new(string(data))
		}
	case *[]byte:
		*d = nil
		if present {
			*d = append([]byte{}, data...)
		}
	case **[]byte:
		*d = nil
		if present {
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
			dest[i] = &storageTarget{storage: codec, target: dest[i]}
		}
	}
}
