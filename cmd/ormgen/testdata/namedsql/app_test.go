package native

import (
	"bytes"
	stdcontext "context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	stdslices "slices"
	"strings"
	"testing"
	stdtime "time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// marker records provider order in test fixtures without relying on a cipher.
type marker struct{}

// Compress marks the encoded input.
func (marker) Compress(b []byte) ([]byte, error) { return append([]byte("c:"), b...), nil }

// Decompress checks that the outer marker was removed first.
func (marker) Decompress(b []byte) ([]byte, error) { return unmark(b, "c:") }

// Encrypt marks the compressed input.
func (marker) Encrypt(b []byte) ([]byte, error) { return append([]byte("e:"), b...), nil }

// Decrypt validates the outer marker.
func (marker) Decrypt(b []byte) ([]byte, error) { return unmark(b, "e:") }

// unmark rejects malformed stored values.
func unmark(b []byte, p string) ([]byte, error) {
	data, ok := bytes.CutPrefix(b, []byte(p))
	if !ok {
		return nil, errors.New("missing marker")
	}
	return data, nil
}

// findHookKey isolates per-read assertions from the surrounding fixture.
type findHookKey struct{}

// AfterFind lets the test verify the value a model hook receives after decoding.
func (p *Person) AfterFind(ctx stdcontext.Context, _ orm.DB) error {
	if hook, ok := ctx.Value(findHookKey{}).(func(*Person) error); ok {
		return hook(p)
	}
	return nil
}

// TestStatements checks the same generated methods on every configured database.
func TestStatements(t *testing.T) {
	ctx := t.Context()
	driver := os.Getenv("ORM_TEST_DRIVER")
	dialect := orm.Dialect(driver)
	dsn := os.Getenv("ORM_KEY_SQLITE")
	switch driver {
	case "sqlite":
		driver = sqlite.DriverName
	case "mysql":
		dsn = os.Getenv("ORM_MYSQL_DSN")
	case "postgres":
		driver = "pgx"
		dsn = os.Getenv("ORM_POSTGRES_DSN")
	}
	pool, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := orm.Open(pool, orm.Config{Dialect: dialect, Compression: marker{}, Encryption: marker{}})
	sales := Team{ID: 1, Title: "Sales", Labels: json.RawMessage(`["retail"]`)}
	if err := db.Query[Team]().Insert(ctx, &sales); err != nil {
		t.Fatal(err)
	}
	team := int64(1)
	q := db.Query[Person]()
	for _, person := range []Person{{ID: 1, Name: "Ann", TeamID: &team, Payload: []string{"a"}}, {ID: 2, Name: "Bob", Payload: []string{"b"}}} {
		if err := q.Insert(ctx, &person); err != nil {
			t.Fatal(err)
		}
	}
	checkReadInputs(t, q)
	checkReadHooks(t, q)
	var person Person
	person, err = q.Named("Ann").First(ctx)
	if err != nil || person.ID != 1 || !stdslices.Equal(person.Payload, []string{"a"}) {
		t.Fatal(person, err)
	}
	if _, err := q.Named("Missing").First(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	joined := q.Details()
	first, err := joined.First(ctx)
	if err != nil || first.Person.ID != person.ID || first.Team == nil || first.Team.Title != "Sales" {
		t.Fatal(first, err)
	}
	details, err := joined.All(ctx)
	if err != nil || len(details) != 2 || details[0].Team == nil || details[0].Team.Title != "Sales" || details[1].Team != nil || !stdslices.Equal(details[1].Person.Payload, []string{"b"}) {
		t.Fatal(details, err)
	}
	if details[0].Team.ID != sales.ID || !stdslices.Equal(details[0].Team.Labels, sales.Labels) {
		t.Fatal("embedded JSON was not decoded")
	}
	assigned, err := q.Assigned().First(ctx)
	if err != nil || assigned.Name != "Ann" || assigned.Team.ID != sales.ID || assigned.Team.Title != sales.Title || !stdslices.Equal(assigned.Team.Labels, sales.Labels) {
		t.Fatal(assigned, err)
	}
	teamRow, err := db.Query[Team]().ByID(ctx, sales.ID)
	if err != nil || teamRow.ID != sales.ID || teamRow.Title != sales.Title || !stdslices.Equal(teamRow.Labels, sales.Labels) {
		t.Fatal("embedded scan changed the normal model binding", teamRow, err)
	}
	teams := db.Query[Team]()
	labels := json.RawMessage(`["direct"]`)
	if n, err := teams.ChangeLabels(ctx, labels, sales.ID); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	saved, err := teams.ReadLabels(sales.ID).First(ctx)
	if err != nil || !bytes.Equal(saved.Labels, labels) {
		t.Fatal("stored projection lost its logical JSON type", saved, err)
	}
	peers, err := q.Peers().All(ctx)
	if err != nil || len(peers) != 2 || peers[0].Name != "Ann" || peers[1].ID != 2 {
		t.Fatal(peers, err)
	}
	peer, err := q.PeerNames().First(ctx)
	if err != nil || peer.ID != 1 || peer.PeerName != nil {
		t.Fatal(peer, err)
	}
	report := db.Query[Dashboard]()
	due, err := report.Due(ctx, stdtime.Date(2026, 1, 2, 0, 0, 0, 0, stdtime.UTC))
	if err != nil || len(due) != 1 || due[0].Total != 1 {
		t.Fatal(due, err)
	}
	ranked, err := report.Ranked(ctx)
	if err != nil || len(ranked) != 2 || ranked[0].ID != 2 || ranked[0].Pos != 1 {
		t.Fatal(ranked, err)
	}
	directory, err := report.Directory(ctx)
	if err != nil || len(directory) != 2 || directory[0].Title == nil || *directory[0].Title != "Sales" || directory[1].Title != nil {
		t.Fatal(directory, err)
	}
	if n, err := q.ChangePayload(ctx, []string{"changed"}, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var raw string
	if err := pool.QueryRow("SELECT payload FROM fixture_people WHERE id=1").Scan(&raw); err != nil || raw != base64.StdEncoding.EncodeToString([]byte(`e:c:["changed"]`)) {
		t.Fatal(raw, err)
	}
	discard := errors.New("rollback")
	err = db.Transaction(ctx, func(tx orm.DB) error {
		q := tx.Query[Person]()
		if err := q.Rename(ctx, "temporary", 1); err != nil {
			return err
		}
		if _, err := q.ChangePayload(ctx, []string{"temporary"}, 1); err != nil {
			return err
		}
		row, err := q.ReadPayload(1).First(ctx)
		if err != nil {
			return err
		}
		if !stdslices.Equal(row.Payload, []string{"temporary"}) {
			return errors.New("uncommitted update not visible")
		}
		return discard
	})
	if !errors.Is(err, discard) {
		t.Fatal(err)
	}
	people, err := q.Everyone().All(ctx)
	if err != nil || len(people) != 2 || people[0].Name != "Ann" || !stdslices.Equal(people[0].Payload, []string{"changed"}) || !stdslices.Equal(people[1].Payload, []string{"b"}) {
		t.Fatal(people, err)
	}
	if _, err := q.WhereID(2).ChangePayload(ctx, nil, 1); err == nil {
		t.Fatal("mutation lost filter")
	}
	if _, err := orm.Open(pool, orm.Config{Dialect: dialect}).Query[Person]().Everyone().All(ctx); err == nil {
		t.Fatal("missing providers")
	}
	if _, err := pool.Exec("UPDATE fixture_people SET payload='invalid' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ReadPayload(1).First(ctx); err == nil {
		t.Fatal("expected decode error")
	}
}

// checkReadHooks verifies that handwritten reads keep the model's post-scan guarantees.
func checkReadHooks(t *testing.T, q PersonQuery) {
	t.Helper()
	var found []int64
	ctx := stdcontext.WithValue(t.Context(), findHookKey{}, func(p *Person) error {
		if len(p.Payload) != 1 {
			return errors.New("hook ran before the payload was decoded")
		}
		found = append(found, p.ID)
		return nil
	})
	var people []Person
	people, err := q.Everyone().All(ctx)
	if err != nil || len(people) != 2 || !stdslices.Equal(found, []int64{1, 2}) {
		t.Fatal(people, found, err)
	}
	// Embedded rows use their codecs, but projections do not run record hooks.
	found = nil
	joined, err := q.Details().All(ctx)
	if err != nil || len(joined) != 2 || len(found) != 0 || !stdslices.Equal(joined[0].Person.Payload, []string{"a"}) {
		t.Fatalf("embedded projection: rows=%v, callbacks=%v, err=%v", joined, found, err)
	}
	ctx = stdcontext.WithValue(t.Context(), findHookKey{}, func(p *Person) error {
		p.ID++
		return nil
	})
	if _, err := q.Named("Ann").First(ctx); err == nil || !strings.Contains(err.Error(), "hook changed record identity") {
		t.Fatalf("expected identity protection, got %v", err)
	}
}

// checkReadInputs reuses the caller's variables before either generated read runs.
func checkReadInputs(t *testing.T, q PersonQuery) {
	t.Helper()
	ctx := t.Context()
	id, token, extra := int64(1), []byte("a"), []byte("b")
	byToken := q.ByToken(token, &id)
	verified := q.Verified(PersonVerifiedParams{PersonID: &id, Token: token, Extra: &extra})
	id, token[0], extra[0] = 2, 'x', 'y'
	if rows, err := byToken.All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 1 {
		t.Errorf("positional inputs changed after binding: %v, %v", rows, err)
	}
	if row, err := verified.First(ctx); err != nil || row.ID != 1 {
		t.Errorf("parameter struct changed after binding: %v, %v", row, err)
	}
	if _, err := q.Verified(PersonVerifiedParams{}).First(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("nil inputs: %v", err)
	}
}
