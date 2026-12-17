package existing

import (
	"database/sql"
	"os"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// TestExistingRoundTrip exercises scanner values, generated keys, nullable links and pointer graphs.
func TestExistingRoundTrip(t *testing.T) {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_EXISTING_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	ctx := t.Context()
	assigned := Assigned{Key: 42, Name: "assigned"}
	if err := assigned.Query(db).Insert(ctx, &assigned); err != nil {
		t.Fatal(err)
	}
	if got, err := assigned.Query(db).ByID(ctx, 42); err != nil || got.Key != 42 {
		t.Fatal(got, err)
	}
	owner := Owner{}
	if err := owner.Query(db).Insert(ctx, &owner); err != nil || owner.Id == 0 {
		t.Fatal(owner, err)
	}
	row := Record{OwnerId: sql.NullInt64{Int64: owner.Id, Valid: true}, Code: "custom", OwnerName: "joined"}
	if err := row.Query(db).Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	cols := row.Columns()
	if n, err := row.Query(db).Filter(cols.Code.Trim().Like(Code("cust%"))).Update(ctx, cols.Label.Set(sql.NullString{String: "typed", Valid: true})); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if got, err := row.Query(db).ByID(ctx, row.Id); err != nil || got.Label.String != "typed" || got.OwnerName != "" {
		t.Fatal(got, err)
	}
	if _, err := row.Query(db).Filter(cols.Id.Eq(row.Id)).Update(ctx, cols.Label.Set(sql.NullString{})); err != nil {
		t.Fatal(err)
	}
	absent := Record{Code: "absent"}
	if err := absent.Query(db).Insert(ctx, &absent); err != nil {
		t.Fatal(err)
	}
	audit, err := orm.InsertRelated(ctx, owner.Query(db), owner.Id, owner.WithAudits(), Audit{})
	if err != nil || audit.OwnerId != int32(owner.Id) {
		t.Fatal("narrower foreign key write", audit, err)
	}
	tag := Tag{}
	if err := tag.Query(db).Insert(ctx, &tag); err != nil {
		t.Fatal(err)
	}
	assignment := Assignment{OwnerId: int(owner.Id), TagId: int(tag.Id)}
	if err := assignment.Query(db).Insert(ctx, &assignment); err != nil {
		t.Fatal(err)
	}
	got, err := owner.Query(db).WithRecords().WithAudits().WithTags().ByID(ctx, owner.Id)
	if err != nil || len(got.Records) != 1 || len(got.Audits) != 1 || len(got.Tags) != 1 {
		t.Fatal(got, err)
	}
	if got.Records[0].Code != "custom" || got.Records[0].Label.Valid || got.Tags[0].Id != tag.Id {
		t.Fatal(got)
	}
	loaded, err := row.Query(db).WithCreator().ByID(ctx, row.Id)
	if err != nil || loaded.Creator == nil || loaded.Creator.Id != owner.Id {
		t.Fatal(loaded, err)
	}
	missing, err := absent.Query(db).WithCreator().ByID(ctx, absent.Id)
	if err != nil || missing.Creator != nil || missing.OwnerId.Valid {
		t.Fatal(missing, err)
	}
}
