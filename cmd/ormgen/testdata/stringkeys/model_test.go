package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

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
	if got, err := q.InsertReturning(ctx, devices[0]); err == nil || got.ID != "" {
		t.Fatal("duplicate returned a record", got, err)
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
	returned, err := q.InsertReturning(ctx, row, "units")
	if err != nil || returned.ID == 0 || returned.Units != 7 || returned.Doubled == nil || *returned.Doubled != 14 || row.ID != 0 || row.Units != 99 {
		t.Fatal("returning defaults", returned, row, err)
	}
	explicit, err := q.InsertReturning(ctx, Quota{})
	if err != nil || explicit.ID == 0 || explicit.Units != 0 || explicit.Doubled == nil || *explicit.Doubled != 0 {
		t.Fatal("explicit zero", explicit, err)
	}
	if _, err := q.InsertReturning(ctx, returned); err == nil {
		t.Fatal("accepted generated key")
	}
	if _, err := q.InsertReturning(ctx, row, "doubled"); err == nil {
		t.Fatal("omitted computed column")
	}
	if _, err := q.WhereID(1).InsertReturning(ctx, row); err == nil {
		t.Fatal("ignored filter")
	}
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
	if _, err := q.WhereID(row.ID).Add(ctx, "doubled", 1); err == nil {
		t.Fatal("computed column changed")
	}
	if n, err := q.WhereID(row.ID).Add(ctx, "units", -2); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	read(row.ID, 5)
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

// TestCompoundKeys verifies that records sharing either component remain independent.
func TestCompoundKeys(t *testing.T) {
	db := openCatalog(t)
	ctx := t.Context()
	q := Membership{}.Query(db)
	devices := []Device{{ID: "hub-a", Label: "Hub A"}, {ID: "hub-b", Label: "Hub B"}}
	if err := devices[0].Query(db).InsertMany(ctx, devices); err != nil {
		t.Fatal(err)
	}
	const first = "cf2f5741-837b-4709-8cc3-db2890d91b64"
	const second = "61ced802-78e3-411b-b1cc-dfce43afcaac"
	events := []Event{{ID: first, DeviceID: "hub-a"}, {ID: second, DeviceID: "hub-a"}}
	if err := events[0].Query(db).InsertMany(ctx, events); err != nil {
		t.Fatal(err)
	}
	edge := Membership{DeviceID: "hub-a", EventID: first, Role: "owner"}
	if got, err := q.InsertReturning(ctx, edge); err != nil || got.DeviceID != edge.DeviceID || got.EventID != edge.EventID || got.Role != edge.Role {
		t.Fatal("composite return", got, err)
	}
	rows := []Membership{{DeviceID: "hub-b", EventID: first, Role: "guest"}, {DeviceID: "hub-a", EventID: second, Role: "viewer"}}
	if err := q.InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
	}
	partial := []Membership{{DeviceID: "new", EventID: first, Role: "guest"}, edge}
	if err := q.InsertMany(ctx, partial); err == nil {
		t.Fatal("duplicate membership accepted")
	}
	if n, err := q.Count(ctx); err != nil || n != 3 {
		t.Fatal("batch rollback", n, err)
	}
	key := MembershipKey{DeviceID: "hub-a", EventID: first}
	other := MembershipKey{DeviceID: "hub-b", EventID: first}
	for _, keys := range [][]MembershipKey{nil, {key}, {key, key}, {key, other}} {
		if n, err := q.Where("role = ?", "viewer").WhereIDs(keys).DeleteWhere(ctx); err != nil || n != 0 {
			t.Fatal("escaped role filter", keys, n, err)
		}
	}
	if n, err := q.WhereIDs([]MembershipKey{key, other}).Where("role = ?", "guest").Count(ctx); err != nil || n != 1 {
		t.Fatal("composite filter", n, err)
	}
	if n, err := q.WhereID(other).Where("role = ?", "owner").Count(ctx); err != nil || n != 0 {
		t.Fatal("partial match", n, err)
	}
	r, err := q.ByID(ctx, key)
	if err != nil || r.Role != "owner" {
		t.Fatal(r, err)
	}
	both, err := q.ByIDs(ctx, []MembershipKey{key, other, key, {DeviceID: "missing", EventID: second}})
	if err != nil || len(both) != 2 || both[other].Role != "guest" {
		t.Fatal(both, err)
	}
	r.Role = "admin"
	if err := q.Save(ctx, &r); err != nil {
		t.Fatal(err)
	}
	if err := q.UpdateByID(ctx, key, map[string]any{"event_id": second}); err == nil {
		t.Fatal("primary key update accepted")
	}
	if err := q.UpdateByID(ctx, key, map[string]any{"role": "owner"}); err != nil {
		t.Fatal(err)
	}
	r.Role = "maintainer"
	if err := q.Upsert(ctx, r, orm.Conflict{Columns: []string{"event_id", "device_id"}, Update: []string{"role"}}); err != nil {
		t.Fatal(err)
	}
	winner, err := q.FindOrCreate(ctx, edge, "device_id", "event_id")
	if err != nil || winner.Role != "maintainer" {
		t.Fatal(winner, err)
	}
	var order []MembershipKey
	for page, err := range q.Batches(ctx, 1) {
		if err != nil {
			t.Fatal(err)
		}
		order = append(order, MembershipKey{DeviceID: page[0].DeviceID, EventID: page[0].EventID})
		if len(order) > 3 {
			t.Fatal("cursor repeated", order)
		}
	}
	if !slices.Equal(order, []MembershipKey{{DeviceID: "hub-a", EventID: second}, key, other}) {
		t.Fatal(order)
	}
	device := Device{}
	parent := orm.InversePath[Membership, MembershipKey]("Device", "device_id", "", "", Device.Query,
		func(row *Membership) *DeviceID { return &row.DeviceID }, func(*Membership, *Device) {})
	labels, err := orm.RelatedMax[string](ctx, q, parent, "label")
	if err != nil || len(labels) != 3 || labels[key] != "Hub A" || labels[other] != "Hub B" {
		t.Fatal("composite owners", labels, err)
	}
	linked, err := device.Query(db).WhereHasAtLeast(device.WithLinkedEvents(), 2).All(ctx)
	if err != nil || len(linked) != 1 || linked[0].ID != "hub-a" {
		t.Fatal("composite pivot count", linked, err)
	}
	limited, err := device.Query(db).With(device.WithLinkedEvents().Limit(1)).ByID(ctx, "hub-a")
	if err != nil || len(limited.LinkedEvents) != 1 || limited.LinkedEvents[0].ID != second {
		t.Fatal("composite pivot order", limited, err)
	}
	latest, err := device.Query(db).With(device.WithLinkedEvents().OrderByDesc("event_key").Limit(1)).ByID(ctx, "hub-a")
	if err != nil || len(latest.LinkedEvents) != 1 || latest.LinkedEvents[0].ID != first {
		t.Fatal("target order", latest, err)
	}
	loaded, err := Device{}.Query(db).WithLinkedEvents().ByID(ctx, "hub-a")
	if err != nil || len(loaded.LinkedEvents) != 2 {
		t.Fatal(loaded, err)
	}
	edits := map[MembershipKey]MembershipRoleUpdate{key: {Role: "changed"}, other: {Role: "guest2"}}
	if n, err := orm.UpdateEach(ctx, q, edits); err != nil || n != 2 {
		t.Fatal("compound update", n, err)
	}
	if got, err := q.ByID(ctx, key); err != nil || got.Role != "changed" {
		t.Fatal("compound assignment", got, err)
	}
	if got, err := q.ByID(ctx, other); err != nil || got.Role != "guest2" {
		t.Fatal("compound assignment", got, err)
	}
	if got, err := q.ByID(ctx, MembershipKey{DeviceID: "hub-a", EventID: second}); err != nil || got.Role != "viewer" {
		t.Fatal("partial key", got, err)
	}
	if err := q.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ByID(ctx, key); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	if remaining, err := q.ByID(ctx, other); err != nil || remaining.Role != "guest2" {
		t.Fatal(remaining, err)
	}
}

// TestSnapshotTypes round-trips the existing wire format, decimal precision, JSON and nullable values.
func TestSnapshotTypes(t *testing.T) {
	db := openCatalog(t)
	ctx := t.Context()
	q := Snapshot{}.Query(db)
	table := (Snapshot{}).TableName()
	const amount = "98765432109876543210.123456789"
	at := time.Date(2025, 3, 4, 5, 6, 7, 123456000, time.UTC)
	if err := db.Exec("INSERT INTO "+table+" (amount,payload,encoded,captured) VALUES (?,?,?,?)", amount, `{"seq":1}`, []byte{3, 'o', 'l', 'd'}, at).Error; err != nil {
		t.Fatal(err)
	}
	legacy, err := q.First(ctx)
	if err != nil || !legacy.IsOriginal() || legacy.Amount != amount || legacy.Encoded.Label != "old" || legacy.Retired != nil || legacy.Extra != nil || !legacy.Captured.Equal(at) {
		t.Fatal(legacy, err)
	}
	change := SnapshotContentUpdate{Encoded: Envelope{Label: "new"}, Payload: `{"seq":2}`}
	if n, err := q.Where("id = ?", legacy.ID).Update(ctx, change); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var raw []byte
	if err := db.Table(table).Where("id = ?", legacy.ID).Select("encoded").Row().Scan(&raw); err != nil || !bytes.Equal(raw, []byte{3, 'n', 'e', 'w'}) {
		t.Fatal(raw, err)
	}
	again, err := q.ByID(ctx, legacy.ID)
	var content struct{ Seq int }
	if err != nil || again.Amount != amount || json.Unmarshal([]byte(again.Payload), &content) != nil || content.Seq != 2 || again.Encoded.Label != "new" {
		t.Fatal(again, err)
	}
	again.ID = 0
	again.Revision = 42
	again.Extra = []byte{}
	again.Retired = &at
	inserted, err := q.InsertReturning(ctx, again, "revision")
	if err != nil || inserted.ID == 0 || !inserted.IsOriginal() || inserted.Encoded.Label != "new" || inserted.Extra == nil || len(inserted.Extra) != 0 || inserted.Retired == nil || !inserted.Retired.Equal(at) {
		t.Fatal("returned codecs", inserted, err)
	}
	again.ID = inserted.ID
	saved, err := q.ByID(ctx, again.ID)
	if err != nil || !saved.IsOriginal() || saved.Extra == nil || len(saved.Extra) != 0 || saved.Retired == nil || !saved.Retired.Equal(at) {
		t.Fatal(saved, err)
	}
	rawValues, err := orm.Values[[]byte](ctx, q.OrderBy("id"), "extra")
	if err != nil || len(rawValues) != 2 || rawValues[0] != nil || rawValues[1] == nil || len(rawValues[1]) != 0 {
		t.Fatal(rawValues, err)
	}
	projected, err := orm.Project[struct{ Extra []byte }](ctx, q.OrderBy("id"))
	if err != nil || len(projected) != 2 || projected[0].Extra != nil || projected[1].Extra == nil {
		t.Fatal(projected, err)
	}
	again.Encoded.Label = strings.Repeat("x", 256)
	if err := q.Save(ctx, &again); err == nil || !strings.Contains(err.Error(), "exceeds 255") {
		t.Fatal("encoding error", err)
	}
	if err := db.Table(table).Where("id = ?", legacy.ID).Update("encoded", []byte{4, 'x'}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := q.ByID(ctx, legacy.ID); err == nil || !strings.Contains(err.Error(), "invalid envelope") {
		t.Fatal("decoding error", err)
	}
}

// TestRetiredDevice verifies visibility across root, historical and nested reads.
func TestRetiredDevice(t *testing.T) {
	db := openCatalog(t)
	ctx := t.Context()
	q := Device{}.Query(db)
	d := Device{ID: "lifecycle", Label: "Lifecycle"}
	const eventID = "00000000-0000-4000-8000-000000000019"
	event := Event{ID: eventID, DeviceID: d.ID}
	if err := q.Insert(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if err := event.Query(db).Insert(ctx, &event); err != nil {
		t.Fatal(err)
	}
	if n, err := q.WhereIDs([]DeviceID{d.ID, d.ID}).DeleteWhere(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := q.Delete(ctx, d.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	if n, err := q.Where("slug = ?", d.ID).Count(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := q.ByID(ctx, d.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	if err := q.Save(ctx, &d); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	if err := q.Upsert(ctx, Device{ID: d.ID, Label: "overwritten"}, orm.Conflict{Columns: []string{"slug"}, Update: []string{"label"}}); err != nil {
		t.Fatal(err)
	}
	batch := []Device{{ID: d.ID, Label: "hidden update"}, {ID: "imported-active", Label: "Imported active"}}
	if err := q.UpsertMany(ctx, batch, orm.Conflict{Columns: []string{"slug"}, Update: []string{"label"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Query(db.Unscoped()).ByID(ctx, d.ID); err != nil || got.Label != d.Label {
		t.Fatal("changed hidden row", got, err)
	}
	if got, err := q.ByID(ctx, batch[1].ID); err != nil || got.Label != batch[1].Label {
		t.Fatal("missing active import", got, err)
	}
	if n, err := q.RestoreWhere(ctx); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if ok, err := event.Query(db).Where("event_key = ?", eventID).WhereHas(event.WithDevice()).Exists(ctx); err != nil || ok {
		t.Fatal("filtered on hidden device", ok, err)
	}
	if ok, err := event.Query(db.Unscoped()).Where("event_key = ?", eventID).WhereHas(event.WithDevice()).Exists(ctx); err != nil || !ok {
		t.Fatal("historical device missing", ok, err)
	}
	for _, historical := range []bool{false, true} {
		source := db
		if historical {
			source = db.Unscoped()
		}
		visible, err := orm.RelatedExists(ctx, event.Query(source), event.WithDevice())
		if ok, present := visible[eventID]; err != nil || !present || ok != historical {
			t.Fatal("device visibility", visible, err)
		}
	}
	hidden, err := event.Query(db).WithDevice().ByID(ctx, eventID)
	if err != nil || hidden.Device != nil {
		t.Fatal(hidden, err)
	}
	visible, err := event.Query(db.Unscoped()).WithDevice().ByID(ctx, eventID)
	if err != nil || visible.Device == nil || visible.Device.Removed == nil || visible.Device.Label != d.Label {
		t.Fatal(visible, err)
	}
	if err := q.Restore(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.Restore(ctx, d.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	current, err := q.ByID(ctx, d.ID)
	if err != nil || current.Removed != nil {
		t.Fatal(current, err)
	}
	if err := q.Delete(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Where("slug = ?", d.ID).RestoreWhere(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := q.Where("slug = ?", d.ID).RestoreWhere(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	abort := errors.New("rollback requested")
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := d.Query(tx).Delete(ctx, d.ID); err != nil {
			return err
		}
		if _, err := d.Query(tx).ByID(ctx, d.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("active transaction visibility: %v", err)
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if _, err := q.ByID(ctx, d.ID); err != nil {
		t.Fatal("rollback lost active record", err)
	}
	if err := event.Query(db).Restore(ctx, eventID); err == nil {
		t.Fatal("restore accepted on physical-delete model")
	}
}

// taggedDevice represents the original GORM query during a repository migration.
type taggedDevice struct {
	ID     DeviceID      `gorm:"column:slug;primaryKey"`
	Events []taggedEvent `gorm:"foreignKey:Owner;references:ID"`
}

// TableName keeps both readers on the migrated application's existing table.
func (taggedDevice) TableName() string { return (Device{}).TableName() }

// taggedEvent maps the original application's nonconventional field and key names.
type taggedEvent struct {
	ID    string   `gorm:"column:event_key;primaryKey"`
	Owner DeviceID `gorm:"column:device_id"`
}

// TableName selects the same event table as the model-first query.
func (taggedEvent) TableName() string { return (Event{}).TableName() }

// TestTaggedRepositoryMigration compares preloads on existing records before switching callers.
func TestTaggedRepositoryMigration(t *testing.T) {
	db := openCatalog(t)
	ctx := t.Context()
	devices := []Device{{ID: "migration-a", Label: "Migration A"}, {ID: "migration-b", Label: "Migration B"}}
	if err := (Device{}).Query(db).InsertMany(ctx, devices); err != nil {
		t.Fatal(err)
	}
	events := []Event{{ID: "00000000-0000-4000-8000-000000000041", DeviceID: devices[0].ID}, {ID: "00000000-0000-4000-8000-000000000042", DeviceID: devices[0].ID}}
	if err := (Event{}).Query(db).InsertMany(ctx, events); err != nil {
		t.Fatal(err)
	}
	ids := []DeviceID{devices[0].ID, devices[1].ID}
	var before []taggedDevice
	if err := db.WithContext(ctx).Where("slug IN ?", ids).Order("slug").
		Preload("Events", func(q *gorm.DB) *gorm.DB { return q.Order("event_key") }).Find(&before).Error; err != nil {
		t.Fatal(err)
	}
	after, err := (Device{}).Query(db).Where("slug IN ?", ids).OrderBy("slug").WithEvents().All(ctx)
	if err != nil || len(before) != 2 || len(after) != 2 || len(before[0].Events) != 2 || len(before[1].Events) != 0 {
		t.Fatal(before, after, err)
	}
	for i, old := range before {
		if after[i].ID != old.ID || len(after[i].Events) != len(old.Events) {
			t.Fatal(old, after[i])
		}
		for j, event := range old.Events {
			replacement := after[i].Events[j]
			if replacement.ID != event.ID || replacement.DeviceID != event.Owner {
				t.Fatal(event, replacement)
			}
		}
	}
}
