package orm

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

// TestOwnerIndex preserves pivot order and multiplicity across sparse and shared targets.
func TestOwnerIndex(t *testing.T) {
	type link struct{ owner, target int }
	for _, tc := range []struct {
		name          string
		size, targets int
	}{
		{"empty", 0, 1}, {"zero", 1, 1}, {"sparse", 7, 100}, {"distinct", 1500, 1500}, {"shared", 1500, 5}, {"popular", 1500, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links := make([]link, tc.size)
			want := make(map[int][]int)
			counts := make(map[int]int)
			for i := range links {
				links[i] = link{owner: i % 300, target: i % tc.targets}
				want[links[i].target] = append(want[links[i].target], links[i].owner)
				counts[links[i].owner]++
			}
			got, n, err := indexLinks(links, func(l *link) (int, error) { return l.owner, nil }, func(l *link) (int, error) { return l.target, nil })
			if err != nil || !reflect.DeepEqual(n, counts) || len(got.last) != len(want) {
				t.Fatal(n, err)
			}
			for key, owners := range want {
				if actual := slices.Collect(got.forKey(key)); !slices.Equal(actual, owners) {
					t.Fatalf("target %d: got %v, want %v", key, actual, owners)
				}
			}
			if actual := slices.Collect(got.forKey(-1)); len(actual) != 0 {
				t.Fatal(actual)
			}
			for key := range want {
				visited := 0
				for range got.forKey(key) {
					visited++
					break
				}
				if visited != 1 {
					t.Fatal(visited)
				}
			}
		})
	}
}

// TestOwnerIndexGrowth preserves order after node growth and supports early exit in both representations.
func TestOwnerIndexGrowth(t *testing.T) {
	owners := ownerIndex[string, int]{last: make(map[int]int)}
	streamed := ownerIndex[string, int]{streamed: make(map[int][]string)}
	for i := range 2048 {
		owner := string(rune('a' + i%26))
		owners.add(i%7, owner)
		streamed.streamed[i%7] = append(streamed.streamed[i%7], owner)
	}
	for target := range 7 {
		var want []string
		for i := target; i < 2048; i += 7 {
			want = append(want, string(rune('a'+i%26)))
		}
		for _, index := range []ownerIndex[string, int]{owners, streamed} {
			if got := slices.Collect(index.forKey(target)); !slices.Equal(got, want) {
				t.Fatalf("target %d: got %v, want %v", target, got, want)
			}
			visited := 0
			for range index.forKey(target) {
				visited++
				break
			}
			if visited != 1 {
				t.Fatal(visited)
			}
		}
	}
	var empty ownerIndex[int, int]
	if got := slices.Collect(empty.forKey(0)); len(got) != 0 {
		t.Fatal(got)
	}
}

// TestIndexLinksDecoderOrder preserves target-before-owner decoding and stops at the first failure.
func TestIndexLinksDecoderOrder(t *testing.T) {
	failure := errors.New("invalid key")
	for _, failAt := range []int{1, 2, 3, 4, 5, 6} {
		calls := 0
		var order []string
		decode := func(kind string) func(*int) (int, error) {
			return func(row *int) (int, error) {
				calls++
				order = append(order, kind)
				if calls == failAt {
					return 0, failure
				}
				return *row, nil
			}
		}
		owners, counts, err := indexLinks([]int{0, 1, 2}, decode("owner"), decode("target"))
		if !errors.Is(err, failure) || calls != failAt || owners.last != nil || owners.links != nil || counts != nil {
			t.Fatal(owners, counts, calls, err)
		}
		for i, kind := range order {
			want := "target"
			if i%2 == 1 {
				want = "owner"
			}
			if kind != want {
				t.Fatal(order)
			}
		}
	}
}
