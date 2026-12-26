package orm

import (
	"reflect"
	"testing"
)

// relationshipChild keeps grouping benchmarks independent of database latency.
type relationshipChild struct {
	owner, sequence int
	absent          bool
}

// relationshipChildKey preserves nullable relationship accessors during grouping.
func relationshipChildKey(row *relationshipChild) *int {
	if row.absent {
		return nil
	}
	return &row.owner
}

// TestRelatedGrouping preserves child order, null keys and attachment capacity.
func TestRelatedGrouping(t *testing.T) {
	for _, owners := range [][]int{{}, {1, 1, 2, 2}, {1, 2, 1, 2}, {1, -1, 1, 2, -1, 2}, {-1, -1}} {
		rows := make([]relationshipChild, len(owners))
		want := map[int][]relationshipChild{}
		for i, owner := range owners {
			rows[i] = relationshipChild{owner: owner, sequence: i, absent: owner < 0}
			if owner >= 0 {
				want[owner] = append(want[owner], rows[i])
			}
		}
		for _, spare := range []int{0, len(rows) * 3} {
			input := make([]relationshipChild, len(rows), len(rows)+spare)
			copy(input, rows)
			spans := newChildSpans[int](len(input), 2)
			if len(input) == 0 && spans != nil {
				t.Fatal("unexpected map for empty load")
			}
			got := groupRelated(input, relationshipChildKey, spans)
			if len(spans) != len(want) {
				t.Fatalf("owners %v: spans %v", owners, spans)
			}
			for key, expected := range want {
				span := spans[key]
				attached := got[span.start:span.end:span.end]
				if !reflect.DeepEqual(attached, expected) || cap(attached) != len(attached) {
					t.Fatalf("owners %v: got %v, want %v", owners, attached, expected)
				}
			}
		}
	}
}

// BenchmarkRelatedGrouping measures graph hydration after rows have been scanned.
func BenchmarkRelatedGrouping(b *testing.B) {
	for _, tc := range []struct {
		name              string
		parents, children int
		interleaved       bool
	}{
		{"Empty", 20, 0, false}, {"Single", 1, 20, false}, {"Small", 8, 2, false},
		{"Grouped", 500, 20, false}, {"Interleaved", 500, 20, true}, {"Deep", 32, 2, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			rows := make([]relationshipChild, tc.parents*tc.children)
			for i := range rows {
				owner := i / tc.children
				if tc.interleaved {
					owner = i % tc.parents
				}
				rows[i] = relationshipChild{owner: owner, sequence: i}
			}
			b.ReportAllocs()
			for b.Loop() {
				spans := newChildSpans[int](len(rows), tc.parents)
				grouped := groupRelated(rows, relationshipChildKey, spans)
				if len(grouped) != len(rows) || len(spans) != min(len(rows), tc.parents) {
					b.Fatal("incomplete grouping")
				}
			}
		})
	}
}

// BenchmarkWideRelationshipKeys checks grouping costs for large comparable application keys.
func BenchmarkWideRelationshipKeys(b *testing.B) {
	type key [128]byte
	rows := make([]key, 8)
	for i := range rows {
		rows[i][0] = byte(i)
	}
	b.ReportAllocs()
	for b.Loop() {
		spans := newChildSpans[key](len(rows), len(rows))
		grouped := groupRelated(rows, func(k *key) *key { return k }, spans)
		if len(grouped) != len(rows) || len(spans) != len(rows) {
			b.Fatal("incomplete grouping")
		}
	}
}
