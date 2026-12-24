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
		f, f.Compress(nil), f.Encrypt(absent), f.Encrypt(p, p), f.Compress(p, p),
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

// TestStorageOwnership checks that retries, NULLs and empty payloads preserve caller state.
func TestStorageOwnership(t *testing.T) {
	f := FieldStorage{Binary: true}.Compress(byteProvider{}).Encrypt(byteProvider{})
	var result *[]byte
	dest := storageTarget{f, &result}
	for _, input := range [][]byte{nil, {}, {1, 2}} {
		original := bytes.Clone(input)
		v, err := f.encode(&input)
		if err != nil || !bytes.Equal(input, original) {
			t.Fatal("mutated input", err)
		}
		if err := dest.Scan(v); err != nil {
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
		if err := (storageTarget{rule, &out}).Scan("data"); !errors.Is(err, failure) || out != "unchanged" {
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
		{storageTarget{FieldStorage{}, &s}, "!"},
		{storageTarget{f, &s}, nil},
		{storageTarget{f, new(int)}, "data"},
		{storageTarget{f, &s}, struct{}{}},
	} {
		if err := tc.target.Scan(tc.value); err == nil {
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
