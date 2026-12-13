package catalog

import (
	"errors"
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// TestLabels follows both sides of an attributed join with overlapping owner IDs.
func TestLabels(t *testing.T) {
	db := openCatalog(t)
	ctx := t.Context()
	for _, stmt := range []string{
		"INSERT INTO " + (Change{}).TableName() + " VALUES (1,'ticket',1,1),(2,'project',1,1),(3,'project',1,2),(4,'ticket',1,1)",
		"INSERT INTO " + (Project{}).TableName() + " VALUES (1),(2)",
		"INSERT INTO " + (Policy{}).TableName() + " VALUES (7,1)",
		"INSERT INTO " + (Ticket{}).TableName() + " VALUES (1,1),(2,1),(3,2)",
		"INSERT INTO " + (Label{}).TableName() + " VALUES (1,'urgent'),(2,'customer'),(3,'internal')",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	q := Assignment{}.Query(db)
	links := []Assignment{
		{OwnerKind: "project", OwnerID: 1, LabelID: 1, Priority: 9},
		{OwnerKind: "project", OwnerID: 2, LabelID: 3, Priority: 5},
		{OwnerKind: "ticket", OwnerID: 1, LabelID: 1, Priority: 2},
		{OwnerKind: "ticket", OwnerID: 1, LabelID: 2, Priority: 3},
		{OwnerKind: "ticket", OwnerID: 2, LabelID: 1, Priority: 4},
	}
	if err := q.InsertMany(ctx, links); err != nil {
		t.Fatal(err)
	}
	reads := 0
	if err := db.Callback().Row().After("gorm:row").Register("labels:reads", func(*gorm.DB) { reads++ }); err != nil {
		t.Fatal(err)
	}
	assertReads := func(want int) {
		t.Helper()
		if reads != want {
			t.Fatalf("got %d reads, want %d", reads, want)
		}
		reads = 0
	}
	checkEagerPaths(t, db, assertReads)
	checkFlatPaths(t, db, assertReads)
	checkAssignmentKeys(t, db, assertReads)
}

// checkEagerPaths keeps intermediate records available for ordinary field traversal.
func checkEagerPaths(t *testing.T, db *gorm.DB, assertReads func(int)) {
	t.Helper()
	ctx := t.Context()
	project, ticket, assignment := Project{}, Ticket{}, Assignment{}
	byPriority := ticket.WithAssignments(assignment.WithLabel()).OrderByDesc("priority")
	projects, err := project.Query(db).WithTickets(byPriority).WithAssignments(assignment.WithLabel()).All(ctx)
	if err != nil || len(projects) != 2 {
		t.Fatal(projects, err)
	}
	first := projects[0]
	if len(first.Assignments) != 1 || first.Assignments[0].Priority != 9 || first.Assignments[0].Label == nil || first.Assignments[0].Label.Name != "urgent" {
		t.Fatal("project labels", first)
	}
	if len(first.Tickets) != 2 || len(first.Tickets[0].Assignments) != 2 || len(first.Tickets[1].Assignments) != 1 {
		t.Fatal("ticket labels", first.Tickets)
	}
	top := first.Tickets[0].Assignments[0]
	if top.Priority != 3 || top.Label == nil || top.Label.Name != "customer" || first.Tickets[1].Assignments[0].Priority != 4 {
		t.Fatal("pivot order", first.Tickets)
	}
	if len(projects[1].Tickets) != 1 || projects[1].Tickets[0].Assignments == nil || len(projects[1].Tickets[0].Assignments) != 0 {
		t.Fatal("empty branch or lazy read", projects[1])
	}

	assertReads(6)
	tickets, err := ticket.Query(db).WithProject(project.WithPolicy()).All(ctx)
	if err != nil || len(tickets) != 3 {
		t.Fatal(tickets, err)
	}
	for i, row := range tickets {
		if row.Project == nil {
			t.Fatal("missing project", row)
		}
		policy := row.Project.Policy
		if (i < 2 && (policy == nil || policy.ID != 7)) || (i == 2 && policy != nil) {
			t.Fatal("project policy", row)
		}
	}
	assertReads(3)
}

// checkFlatPaths returns only the final models, even if several tickets share a label.
func checkFlatPaths(t *testing.T, db *gorm.DB, assertReads func(int)) {
	t.Helper()
	ctx := t.Context()
	project, ticket, assignment, label, policy := Project{}, Ticket{}, Assignment{}, Label{}, Policy{}
	viaTickets := label.WithAssignments(assignment.WithTicket().Where("project_id = ?", 1))
	labels, err := label.Query(db).WhereHas(viaTickets).All(ctx)
	if err != nil || len(labels) != 2 || labels[0].Name != "urgent" || labels[1].Name != "customer" {
		t.Fatal("labels through tickets", labels, err)
	}
	assertReads(1)
	for _, id := range []int64{1, 3} {
		viaProject := policy.WithProject(project.WithTickets().Where("id = ?", id))
		got, err := policy.Query(db).WhereHas(viaProject).First(ctx)
		assertReads(1)
		if (id == 1 && (err != nil || got.ID != 7)) || (id == 3 && !errors.Is(err, gorm.ErrRecordNotFound)) {
			t.Fatal("policy through project", got, err)
		}
	}
	q := assignment.Query(db)
	rows, err := q.WithProject().WithTicket().All(ctx)
	if err != nil || len(rows) != 5 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if (row.Project != nil) != (row.OwnerKind == "project") || (row.Ticket != nil) != (row.OwnerKind == "ticket") {
			t.Fatal("crossed owner kinds", row)
		}
	}
	assertReads(3)
	high := ticket.WithAssignments(assignment.WithLabel().Where("name = ?", "urgent")).Where("priority >= ?", 4)
	selected, err := ticket.Query(db).WhereHas(high).All(ctx)
	if err != nil || len(selected) != 1 || selected[0].ID != 2 {
		t.Fatal("matched another owner's priority", selected, err)
	}
	assertReads(1)
	counts, err := orm.RelatedCount(ctx, ticket.Query(db), ticket.WithAssignments())
	if err != nil || len(counts) != 3 || counts[1] != 2 || counts[2] != 1 || counts[3] != 0 {
		t.Fatal("assignment counts", counts, err)
	}
	assertReads(1)
}

// checkAssignmentKeys changes and resolves one specific link even when two key components coincide.
func checkAssignmentKeys(t *testing.T, db *gorm.DB, assertReads func(int)) {
	t.Helper()
	ctx := t.Context()
	q := Assignment{}.Query(db)
	key := AssignmentKey{OwnerKind: "ticket", OwnerID: 1, LabelID: 1}
	if n, err := q.WhereID(key).Update(ctx, AssignmentPriorityUpdate{Priority: 0}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	changes, err := Change{}.Query(db).All(ctx)
	if err != nil || len(changes) != 4 {
		t.Fatal(changes, err)
	}
	keys := make([]AssignmentKey, len(changes))
	for i, c := range changes {
		keys[i] = c.AssignmentKey()
	}
	found, err := q.ByIDs(ctx, keys)
	if err != nil || len(found) != 2 {
		t.Fatal(found, err)
	}
	if found[key] == nil || found[key].Priority != 0 || found[keys[1]] == nil || found[keys[1]].Priority != 9 {
		t.Fatal("crossed composite keys", found)
	}
	if found[keys[2]] != nil || found[keys[3]] != found[key] {
		t.Fatal("missing or repeated link", found)
	}
	assertReads(2)

	// Compare the batched lookup to resolving each original foreign key independently.
	for _, c := range changes {
		key := c.AssignmentKey()
		row, err := q.ByID(ctx, key)
		if expected := found[key]; expected == nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatal("missing link", err)
			}
		} else if err != nil || row != *expected {
			t.Fatal("mismatched lookup", row, expected, err)
		}
	}
	assertReads(len(changes))
}
