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
			got, spans := groupRelated(input, relationshipChildKey, 2)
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
				grouped, spans := groupRelated(rows, relationshipChildKey, tc.parents)
				if len(grouped) != len(rows) || len(spans) != tc.parents {
					b.Fatal("incomplete grouping")
				}
			}
		})
	}
}
