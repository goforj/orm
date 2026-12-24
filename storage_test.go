package orm

import (
	"bytes"
	"errors"
	"testing"
)

// byteProvider deliberately modifies input to check ownership at both driver boundaries.
type byteProvider struct{ err error }

// Compress simulates an in-place provider.
func (p byteProvider) Compress(data []byte) ([]byte, error) {
	if len(data) > 0 {
		data[0]++
	}
	return data, p.err
}

// Decompress restores the original marker in place.
func (p byteProvider) Decompress(data []byte) ([]byte, error) {
	if len(data) > 0 {
		data[0]--
	}
	return data, p.err
}

// Encrypt provides a second observable step for pipeline tests.
func (p byteProvider) Encrypt(data []byte) ([]byte, error) { return p.Compress(data) }

// Decrypt reverses the second test step.
func (p byteProvider) Decrypt(data []byte) ([]byte, error) { return p.Decompress(data) }

// TestStorageValidation prevents malformed overrides from falling back to a default.
func TestStorageValidation(t *testing.T) {
	p := byteProvider{}
	cfg := &Config{Compression: p, Encryption: p}
	var absent *byteProvider
	f := FieldStorage{}
	for _, rule := range []FieldStorage{
		f, FieldStorage{Binary: true, Text: true}.JSON(), f.Compress(nil), f.Encrypt(absent), f.Encrypt(p, p), f.Compress(p, p),
		f.Compress().Compress(), f.Encrypt().Encrypt(), f.Encrypt().Compress(),
	} {
		if _, err := rule.resolve(cfg); err == nil {
			t.Fatalf("accepted %#v", rule)
		}
	}
	for _, rule := range []FieldStorage{f.Compress(), f.Encrypt()} {
		if _, err := rule.resolve(&Config{Encryption: absent, Compression: absent}); err == nil {
			t.Fatal("accepted absent provider")
		}
	}
	for _, col := range []string{"id", "absent", "deleted"} {
		m := Model[int]{Columns: []string{"id", "deleted"}, Deleted: "deleted", Storage: map[string]FieldStorage{col: f.Encrypt()}}
		if err := m.validateStorage(cfg, false); err == nil {
			t.Fatal(col)
		}
	}
}

// scanTestValue simulates a driver scan followed by the unlocked provider calls.
func (s storageTarget) scanTestValue(src any) error {
	if err := s.Scan(src); err != nil {
		return err
	}
	return s.decode()
}

// TestStorageOwnership checks that retries, NULLs and empty payloads preserve caller state.
func TestStorageOwnership(t *testing.T) {
	f := FieldStorage{Binary: true}.Compress(byteProvider{}).Encrypt(byteProvider{})
	var result *[]byte
	dest := storageTarget{storage: f, target: &result}
	for _, input := range [][]byte{nil, {}, {1, 2}} {
		original := bytes.Clone(input)
		v, err := f.encode(&input)
		if err != nil || !bytes.Equal(input, original) {
			t.Fatal("mutated input", err)
		}
		if err := dest.scanTestValue(v); err != nil {
			t.Fatal(err)
		}
		if input == nil {
			if result != nil || v != nil {
				t.Fatal("lost NULL")
			}
		} else if result == nil || *result == nil || !bytes.Equal(input, *result) {
			t.Fatal("lost bytes")
		}
		if len(input) > 0 && v.([]byte)[0] != 3 {
			t.Fatal("mutated driver bytes")
		}
	}
}

// TestStorageErrors verifies errors survive wrapping at each provider boundary.
func TestStorageErrors(t *testing.T) {
	failure := errors.New("provider failure")
	bad := byteProvider{failure}
	f := FieldStorage{Binary: true}
	for _, rule := range []FieldStorage{f.Compress(bad), f.Encrypt(bad)} {
		if _, err := rule.encode("input"); !errors.Is(err, failure) {
			t.Fatal(err)
		}
		out := "unchanged"
		if err := (storageTarget{storage: rule, target: &out}).scanTestValue("data"); !errors.Is(err, failure) || out != "unchanged" {
			t.Fatal(err, out)
		}
	}
	for _, value := range []any{123, struct{}{}} {
		if _, err := f.encode(value); err == nil {
			t.Fatal("invalid source")
		}
	}
	var s string
	for _, tc := range []struct {
		target storageTarget
		value  any
	}{
		{storageTarget{storage: FieldStorage{}, target: &s}, "!"},
		{storageTarget{storage: f, target: &s}, nil},
		{storageTarget{storage: f, target: new(int)}, "data"},
		{storageTarget{storage: f, target: &s}, struct{}{}},
	} {
		if err := tc.target.scanTestValue(tc.value); err == nil {
			t.Fatal("invalid scan")
		}
	}
}

// BenchmarkFieldStorage separates ORM overhead from provider implementation costs.
func BenchmarkFieldStorage(b *testing.B) {
	m := Model[int]{Columns: []string{"id", "body"}, ID: func(x *int) *int64 { return nil }}
	db := DB{cfg: &Config{Dialect: SQLite, Compression: byteProvider{}, Encryption: byteProvider{}}}
	input := any(make([]byte, 256))
	args := make([]any, 1)
	for _, name := range []string{"plain", "combined"} {
		if name == "combined" {
			m.Storage = map[string]FieldStorage{"body": FieldStorage{Binary: true}.Compress().Encrypt()}
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			q := m.Query(db)
			for b.Loop() {
				args[0] = input
				if err := encodeInsert(q, args); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestStorageDeclarationBinding covers both pointer forms and identical logical values.
func TestStorageDeclarationBinding(t *testing.T) {
	type record struct {
		A *string
		B *[]byte
		C string
		D []byte
	}
	text := FieldStorage{}.Encrypt()
	binary := FieldStorage{Binary: true}.Compress()
	m := Model[record]{
		Columns: []string{"a", "b", "c", "d"},
		Bind:    func(r *record, d []any) { d[0], d[1], d[2], d[3] = &r.A, &r.B, &r.C, &r.D },
		Storage: map[string]FieldStorage{"a": text, "b": binary, "c": text, "d": binary},
	}
	current := m.WithStorage(func(r *record, f Fields) {
		f.Field(r.A).Encrypt(byteProvider{})
		f.Field(r.B).Compress()
		f.Field(r.C).Encrypt()
		f.Field(r.D).Compress()
	})
	if !current.storageChecked || current.Storage["a"].encryption == nil || m.Storage["a"].encryption != nil || !current.Storage["b"].Binary {
		t.Fatal("provider binding changed the original mapping or lost the override")
	}
	m.Storage = map[string]FieldStorage{"d": FieldStorage{}.Compress()}
	if m.WithStorage(func(r *record, f Fields) { f.Field(r.D).Compress() }).storageChecked {
		t.Fatal("binary field accepted a stale text mapping")
	}
	m.Storage = map[string]FieldStorage{"c": text}
	for _, declare := range []func(*record, Fields){
		func(r *record, f Fields) { f.Field(r.A).Encrypt() },
		func(r *record, f Fields) { f.Field(r.B).Compress() },
		func(r *record, f Fields) { f.Field(r.C).Encrypt(); f.Field(r.C).Encrypt() },
		func(r *record, f Fields) { f.Field(r.C).Encrypt().Compress() },
		func(r *record, f Fields) { f.Field(r.C).Encrypt(nil) },
		func(r *record, f Fields) {},
	} {
		if m.WithStorage(declare).storageChecked {
			t.Fatal("accepted mismatched storage")
		}
	}
}

// TestStorageNilDestinations checks every supported pointer before provider dispatch.
func TestStorageNilDestinations(t *testing.T) {
	for _, target := range []any{nil, (*string)(nil), (**string)(nil), (*[]byte)(nil), (**[]byte)(nil)} {
		s := storageTarget{storage: FieldStorage{Binary: true}.Encrypt(), target: target}
		if err := s.scanTestValue([]byte("data")); err == nil {
			t.Fatal("accepted nil destination")
		}
	}
}

// TestStorageExpressionLeaves distinguishes SQL function names from actual operands.
func TestStorageExpressionLeaves(t *testing.T) {
	rule := FieldStorage{}.Encrypt()
	m := Model[int]{Storage: map[string]FieldStorage{"UPPER": rule, "secret": rule}}
	for expr, want := range map[string]bool{
		"UPPER":                     true,
		"UPPER(slug)":               false,
		"LOWER(TRIM(secret))":       true,
		"COALESCE(slug,secret)":     true,
		"COALESCE(LOWER(secret),?)": true,
		"COALESCE(slug,?)":          false,
	} {
		if m.transformed(expr) != want {
			t.Errorf("%s: want encoded=%t", expr, want)
		}
	}
}
