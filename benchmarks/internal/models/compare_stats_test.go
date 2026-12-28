package models

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// comparisonSummary describes validated paired rounds without assigning a ranking.
func comparisonSummary(rounds [12]map[string]sample, n int, peer string) string {
	var out strings.Builder
	out.WriteString("Medians per operation across 12 paired rounds\n")
	for _, client := range []string{"worktree", "published", "raw", peer} {
		var ns, bytes, allocs [12]float64
		for i, round := range rounds {
			s := round[client]
			ns[i], bytes[i], allocs[i] = float64(s.NS), float64(s.Bytes), float64(s.Allocs)
		}
		fmt.Fprintf(&out, "  %s   %.3f us/op, %.2f B/op, %.3f allocs/op\n", client,
			comparisonMedian(ns)/float64(n)/1000, comparisonMedian(bytes)/float64(n), comparisonMedian(allocs)/float64(n))
	}
	out.WriteString("Paired time changes with exploratory 95% intervals. Positive means slower.\n")
	for _, other := range []string{"published", "raw", peer} {
		change, low, high, faster := comparisonTimeChange(rounds, other)
		fmt.Fprintf(&out, "  worktree vs %s   %+.2f%% [%+.2f%%, %+.2f%%], worktree faster %d/12 pairs\n", other, change, low, high, faster)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// comparisonMedian averages the two central values of twelve unsorted observations.
func comparisonMedian(values [12]float64) float64 {
	slices.Sort(values[:])
	return values[5]/2 + values[6]/2
}

// comparisonTimeChange preserves pairing and transforms log uncertainty back to percent changes.
func comparisonTimeChange(rounds [12]map[string]sample, other string) (change, low, high float64, faster int) {
	var mean, squared float64
	for i, round := range rounds {
		worktree, baseline := round["worktree"].NS, round[other].NS
		if worktree < baseline {
			faster++
		}
		value := math.Log(float64(worktree) / float64(baseline))
		// Log1p preserves small differences near equality.
		relative := (float64(worktree) - float64(baseline)) / float64(baseline)
		if math.Abs(relative) < 0.5 {
			value = math.Log1p(relative)
		}
		delta := value - mean
		mean += delta / float64(i+1)
		squared += delta * (value - mean)
	}
	const critical = 2.200985160082949 // Two-sided 95% Student t interval with 11 degrees of freedom.
	halfWidth := critical * math.Sqrt(squared/11/12)
	return math.Expm1(mean) * 100, math.Expm1(mean-halfWidth) * 100, math.Expm1(mean+halfWidth) * 100, faster
}

// TestComparisonConstantRatios checks direction and zero uncertainty despite changing round costs.
func TestComparisonConstantRatios(t *testing.T) {
	for _, test := range []struct {
		name               string
		worktree, baseline int64
		want               float64
		faster             int
	}{
		{"slower", 125, 100, 25, 0},
		{"faster", 80, 100, -20, 12},
		{"tiny", 1, 1000000000000, -99.9999999999, 12},
		{"equal", 100, 100, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			var rounds [12]map[string]sample
			for i := range rounds {
				factor := int64(i + 1)
				rounds[i] = map[string]sample{"worktree": {NS: test.worktree * factor}, "published": {NS: test.baseline * factor}}
			}
			change, low, high, faster := comparisonTimeChange(rounds, "published")
			for _, got := range []float64{change, low, high} {
				if math.Abs(got-test.want) > 1e-12 {
					t.Errorf("change or bound = %.16g, want %g", got, test.want)
				}
			}
			if faster != test.faster {
				t.Errorf("faster = %d, want %d", faster, test.faster)
			}
		})
	}
}

// TestComparisonUncertainty checks a geometric mean of one with known asymmetric percent bounds.
func TestComparisonUncertainty(t *testing.T) {
	var rounds [12]map[string]sample
	for i := range rounds {
		worktree := int64(50)
		if i%2 == 0 {
			worktree = 200
		}
		rounds[i] = map[string]sample{"worktree": {NS: worktree}, "raw": {NS: 100}}
	}
	change, low, high, faster := comparisonTimeChange(rounds, "raw")
	if math.Abs(change) > 1e-12 || math.Abs(low-(-36.870859899981554)) > 1e-10 || math.Abs(high-58.40545244488571) > 1e-10 || faster != 6 {
		t.Fatalf("change=%g interval=[%g,%g] faster=%d", change, low, high, faster)
	}
}

// TestComparisonNearEquality checks integer timing differences near the validated precision limit.
func TestComparisonNearEquality(t *testing.T) {
	const baseline int64 = 1<<53 - 2
	for _, difference := range []int64{-1, 0, 1} {
		var rounds [12]map[string]sample
		for i := range rounds {
			rounds[i] = map[string]sample{"worktree": {NS: baseline + difference}, "ent": {NS: baseline}}
		}
		change, low, high, faster := comparisonTimeChange(rounds, "ent")
		want := float64(difference) / float64(baseline) * 100
		if math.Abs(change-want) > 1e-28 || low != change || high != change {
			t.Errorf("difference %d: change=%g interval=[%g,%g], want %g", difference, change, low, high, want)
		}
		wantFaster := 0
		if difference < 0 {
			wantFaster = 12
		}
		if faster != wantFaster {
			t.Errorf("difference %d: faster=%d, want %d", difference, faster, wantFaster)
		}
	}
}

// TestComparisonSummary checks even medians, operation normalization, client order and peer labels.
func TestComparisonSummary(t *testing.T) {
	var rounds [12]map[string]sample
	costs := [12]int64{12, 1, 11, 2, 10, 3, 9, 4, 8, 5, 7, 6}
	for i := range rounds {
		cost := costs[i]
		rounds[i] = make(map[string]sample)
		for _, client := range []string{"worktree", "published", "raw", "bun"} {
			rounds[i][client] = sample{NS: cost * 1000, Bytes: cost * 10, Allocs: cost}
		}
	}
	want := "Medians per operation across 12 paired rounds\n" +
		"  worktree   3.250 us/op, 32.50 B/op, 3.250 allocs/op\n" +
		"  published   3.250 us/op, 32.50 B/op, 3.250 allocs/op\n" +
		"  raw   3.250 us/op, 32.50 B/op, 3.250 allocs/op\n" +
		"  bun   3.250 us/op, 32.50 B/op, 3.250 allocs/op\n" +
		"Paired time changes with exploratory 95% intervals. Positive means slower.\n" +
		"  worktree vs published   +0.00% [+0.00%, +0.00%], worktree faster 0/12 pairs\n" +
		"  worktree vs raw   +0.00% [+0.00%, +0.00%], worktree faster 0/12 pairs\n" +
		"  worktree vs bun   +0.00% [+0.00%, +0.00%], worktree faster 0/12 pairs"
	if got := comparisonSummary(rounds, 2, "bun"); got != want {
		t.Fatalf("summary:\n%s\nwant:\n%s", got, want)
	}
	for _, peer := range []string{"gorm", "laravel", "ent"} {
		for i := range rounds {
			rounds[i][peer] = rounds[i]["bun"]
		}
		if got := comparisonSummary(rounds, 2, peer); got != strings.ReplaceAll(want, "bun", peer) {
			t.Errorf("unexpected summary for %s:\n%s", peer, got)
		}
	}
}
