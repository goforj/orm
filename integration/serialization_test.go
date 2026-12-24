package integration_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/catalog"
)

// TestSerializedFields checks the stored formats independently of the model decoder.
func TestSerializedFields(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		blob, document := "BLOB", "JSON"
		if dialect == orm.Postgres {
			blob, document = "BYTEA", "JSONB"
		}
		if _, err := pool.Exec(`CREATE TEMPORARY TABLE envelopes(
 id ` + generatedKey(dialect) + `,
 slug VARCHAR(64) NOT NULL UNIQUE,
 settings ` + document + ` NOT NULL,
 metadata ` + blob + `,
 labels TEXT,
 backup ` + blob + `
 )`); err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		db := orm.Open(pool, orm.Config{Dialect: dialect, Encryption: markers{}, Compression: markers{}})
		q := db.Query[catalog.Envelope]()
		c := catalog.Envelopes()
		pref := catalog.Preferences{Theme: "dark", Alerts: true}
		row := catalog.Envelope{
			Slug: "one", Settings: pref, Metadata: map[string]string{"lang": "fr"},
			Labels: []string{}, Backup: &pref,
		}
		if err := q.Insert(ctx, &row); err != nil {
			t.Fatal(err)
		}
		var raw, metadata, labels, backup string
		if err := pool.QueryRow("SELECT settings,metadata,labels,backup FROM envelopes").Scan(&raw, &metadata, &labels, &backup); err != nil {
			t.Fatal(err)
		}
		var settings catalog.Preferences
		if err := json.Unmarshal([]byte(raw), &settings); err != nil || settings != pref {
			t.Fatalf("settings %s: %v", raw, err)
		}
		if metadata != `EC{"lang":"fr"}` || labels != "[]" || backup != "C<Preferences><Theme>dark</Theme><Alerts>true</Alerts></Preferences>" {
			t.Fatalf("unexpected storage %q %q %q", metadata, labels, backup)
		}
		verify := func(want catalog.Envelope) {
			t.Helper()
			got, err := q.ByID(ctx, want.ID)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v, want %#v: %v", got, want, err)
			}
		}
		verify(row)
		for _, bad := range []any{"wrong type", nil} {
			if _, err := q.Filter(c.ID.Eq(row.ID)).UpdateColumn(ctx, "settings", bad); err == nil {
				t.Fatal("invalid settings accepted")
			}
		}
		verify(row)
		row.Settings.Theme = "blue"
		row.Metadata = map[string]string{}
		row.Backup = nil
		row.Labels = nil
		if err := q.Save(ctx, &row); err != nil {
			t.Fatal(err)
		}
		verify(row)
		row.Labels = []string{"x", "y"}
		row.Backup = &pref
		labelsInput := []string{"x", "y"}
		metadataInput := map[string]string{"lang": "fr"}
		row.Metadata = map[string]string{"lang": "fr"}
		patch := c.Labels.Set(labelsInput).And(c.Backup.Set(pref), c.Metadata.Set(metadataInput))
		labelsInput[0], metadataInput["lang"] = "changed", "changed"
		if err := q.UpdateOne(ctx, row.ID, patch); err != nil {
			t.Fatal(err)
		}
		verify(row)
		if _, err := q.Filter(c.ID.Eq(row.ID)).Select(c.Metadata).Update(ctx, catalog.Envelope{}); err != nil {
			t.Fatal(err)
		}
		row.Metadata = nil
		verify(row)
		names, err := c.Labels.From(q).All(ctx)
		if err != nil || !reflect.DeepEqual(names, [][]string{row.Labels}) {
			t.Fatalf("labels %v: %v", names, err)
		}
		type details struct {
			Settings catalog.Preferences
			Backup   *catalog.Preferences
		}
		detail, err := q.Report[details]().First(ctx)
		if err != nil || !reflect.DeepEqual(detail, details{row.Settings, row.Backup}) {
			t.Fatalf("report %v: %v", detail, err)
		}
		batch := []catalog.Envelope{{Slug: "two", Labels: []string{"before"}}, {Slug: "three", Metadata: map[string]string{"abc": "xyz"}}}
		if err := q.InsertMany(ctx, batch); err != nil {
			t.Fatal(err)
		}
		for _, item := range batch {
			verify(item)
		}
		if err := q.Upsert(ctx, []catalog.Envelope{{Slug: "two", Labels: row.Labels}}, orm.Conflict{Columns: []string{"slug"}, Update: []string{"labels"}}); err != nil {
			t.Fatal(err)
		}
		batch[0].Labels = row.Labels
		verify(batch[0])
		if _, err := q.Filter(c.Settings.Eq(pref)).All(ctx); err == nil {
			t.Fatal("serialized comparison accepted")
		}
		if _, err := pool.Exec("UPDATE envelopes SET labels='bad' WHERE slug='one'"); err != nil {
			t.Fatal(err)
		}
		if _, err := q.ByID(ctx, row.ID); err == nil {
			t.Fatal("malformed JSON accepted")
		}
	})
}
