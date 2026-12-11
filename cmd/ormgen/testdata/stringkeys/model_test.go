package catalog

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// openCatalog connects each generated consumer test to the migrated fixture.
func openCatalog(t *testing.T) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector = sqlite.Open(os.Getenv("ORM_KEY_SQLITE"))
	switch os.Getenv("ORM_TEST_DRIVER") {
	case "mysql":
		driver = mysql.Open(os.Getenv("ORM_MYSQL_DSN"))
	case "postgres":
		driver = postgres.Open(os.Getenv("ORM_POSTGRES_DSN"))
	}
	db, err := gorm.Open(driver)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	return db
}

// TestCatalogKeys uses the generated query API for a natural key and a UUID event identifier.
func TestCatalogKeys(t *testing.T) {
	db := openCatalog(t)
	ctx := t.Context()
	q := Device{}.Query(db)
	devices := []Device{{ID: "edge-west", Label: "West"}, {ID: "edge-east", Label: "East"}}
	if err := q.InsertMany(ctx, devices); err != nil {
		t.Fatal(err)
	}
	batch := make([]Device, 130)
	for i := range batch {
		batch[i] = Device{ID: DeviceID(fmt.Sprintf("extra-%d", i)), Label: fmt.Sprintf("Extra %d", i)}
	}
	batch[129] = devices[0]
	if err := q.InsertMany(ctx, batch); err == nil {
		t.Fatal("duplicate accepted")
	}
	if n, err := q.Count(ctx); err != nil || n != 2 {
		t.Fatal("partial batch", n, err)
	}
	if err := q.InsertMany(ctx, []Device{{ID: "valid"}, {}}); err == nil {
		t.Fatal("empty batch key accepted")
	}

	if err := q.Insert(ctx, &Device{}); err == nil {
		t.Fatal("empty key accepted")
	}
	const uuid = "62b603f6-4794-46ce-b12d-654ae5eb3da2"
	event := Event{ID: uuid, DeviceID: devices[0].ID}
	if err := event.Query(db).Insert(ctx, &event); err != nil {
		t.Fatal(err)
	}
	rows, err := q.ByIDs(ctx, []DeviceID{"edge-west", "edge-east"})
	if err != nil || len(rows) != 2 || rows["edge-west"].Label != "West" {
		t.Fatal(rows, err)
	}
	owner, err := q.WithEvents(Event{}.WithDevice()).ByID(ctx, "edge-west")
	if err != nil || len(owner.Events) != 1 || owner.Events[0].ID != uuid || owner.Events[0].Device == nil || owner.Events[0].Device.ID != "edge-west" {
		t.Fatal(owner, err)
	}
	if err := q.Save(ctx, &Device{ID: "missing", Label: "Missing"}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("save missing", err)
	}
	devices[0].Label = "West 2"
	if err := q.Save(ctx, &devices[0]); err != nil {
		t.Fatal(err)
	}
	if err := q.Upsert(ctx, Device{ID: "edge-west", Label: "Renamed"}, orm.Conflict{Columns: []string{"slug"}, Update: []string{"label"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.FindOrCreate(ctx, Device{Label: "No ID"}, "label"); err == nil {
		t.Fatal("missing import key")
	}
	found, err := q.FindOrCreate(ctx, Device{ID: "other", Label: "Renamed"}, "label")
	if err != nil || found.ID != "edge-west" {
		t.Fatal(found, err)
	}
	var ids []DeviceID
	for batch, err := range q.Batches(ctx, 1) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, batch[0].ID)
	}
	if len(ids) != 2 || ids[0] != "edge-east" || ids[1] != "edge-west" {
		t.Fatal(ids)
	}
	if err := event.Query(db).Delete(ctx, uuid); err != nil {
		t.Fatal(err)
	}
}

// TestColumnWrites checks explicit zeros, server defaults and read-only generated columns.
func TestColumnWrites(t *testing.T) {
	ctx := t.Context()
	q := Quota{}.Query(openCatalog(t))
	row := Quota{Units: 99}
	if err := q.InsertWithDefaults(ctx, &row, "units"); err != nil || row.ID == 0 {
		t.Fatal(row, err)
	}
	read := func(id, units int64) {
		t.Helper()
		value, err := orm.Value[int64](ctx, q.Where("id = ?", id), "doubled")
		if err != nil || value != 2*units {
			t.Fatal(value, err)
		}
		record, err := q.ByID(ctx, id)
		if err != nil || record.Units != units {
			t.Fatal(record, err)
		}
	}
	read(row.ID, 7)
	row.Units = 0
	if err := q.Save(ctx, &row); err != nil {
		t.Fatal(err)
	}
	read(row.ID, 0)
	batch := []Quota{{Units: 3}, {Units: 5}}
	if err := q.InsertMany(ctx, batch); err != nil {
		t.Fatal(err)
	}
	for _, r := range batch {
		read(r.ID, r.Units)
	}
	imp := Quota{ID: row.ID, Units: 8}
	if err := q.Upsert(ctx, imp, orm.Conflict{Columns: []string{"id"}, Update: []string{"units"}}); err != nil {
		t.Fatal(err)
	}
	read(row.ID, 8)
	for _, column := range []string{"doubled", "id", "unknown"} {
		if err := q.InsertWithDefaults(ctx, &Quota{}, column); err == nil {
			t.Fatal("invalid default", column)
		}
	}
	if err := q.UpdateByID(ctx, row.ID, map[string]any{"doubled": 1}); err == nil || !strings.Contains(err.Error(), "invalid update column") {
		t.Fatal(err)
	}
	if err := q.Upsert(ctx, imp, orm.Conflict{Columns: []string{"id"}, Update: []string{"doubled"}}); err == nil || !strings.Contains(err.Error(), "conflict column") {
		t.Fatal(err)
	}
	read(row.ID, 8)
}
