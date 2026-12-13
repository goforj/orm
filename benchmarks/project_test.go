package benchmarks

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/goforj/orm/gorm"
)

// BenchmarkProjection measures struct and single-column destinations on the same fixture as BenchmarkScan.
func BenchmarkProjection(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, n := range []int{1, 32, 1000} {
			for _, shape := range []string{"value", "summary", "wide", "model"} {
				b.Run(fmt.Sprintf("db=%s/rows=%d/shape=%s", d.Name(), n, shape), func(b *testing.B) {
					db, c := scanFixture(b, d, n)
					ctx := b.Context()
					read := func() (int, error) {
						q := openWideSamples(db).Limit(n)
						switch shape {
						case "value":
							rows, err := orm.Values[int64](ctx, q, "id")
							return len(rows), err
						case "summary":
							rows, err := orm.Project[sample](ctx, q)
							return len(rows), err
						case "wide":
							rows, err := orm.Project[wideSample](ctx, q)
							return len(rows), err
						default:
							rows, err := q.All(ctx)
							return len(rows), err
						}
					}
					if count, err := read(); err != nil || count != n {
						b.Fatal(count, err)
					}
					c.reads = 0
					b.ReportAllocs()
					for b.Loop() {
						if count, err := read(); err != nil || count != n {
							b.Fatal(count, err)
						}
					}
					if c.reads != b.N {
						b.Fatal("extra projection reads", c.reads)
					}
				})
			}
		}
	}
}

// TestProjectedPages compares projected and mapped destinations across multiple slice growth points.
func TestProjectedPages(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := scanFixture(t, d, 503)
			ctx := t.Context()
			q := openWideSamples(db).Limit(503)
			models, err := q.All(ctx)
			if err != nil || len(models) != 503 {
				t.Fatal(len(models), err)
			}
			projected, err := orm.Project[wideSample](ctx, q)
			if err != nil || !reflect.DeepEqual(models, projected) {
				t.Fatal("wide projection mismatch", err)
			}
			summaries, err := orm.Project[sample](ctx, q)
			if err != nil || len(summaries) != len(models) {
				t.Fatal("summaries", len(summaries), err)
			}
			payloads, err := orm.Values[[]byte](ctx, q, "payload")
			if err != nil || len(payloads) != len(models) || c.reads != 4 {
				t.Fatal("payloads", len(payloads), c.reads, err)
			}
			for i, m := range models {
				want := sample{m.ID, m.Note, m.Payload}
				if !reflect.DeepEqual(summaries[i], want) || !reflect.DeepEqual(payloads[i], m.Payload) {
					t.Fatalf("row %d: got %+v and %v, want %+v", i, summaries[i], payloads[i], want)
				}
			}
		})
	}
}
