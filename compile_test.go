package orm_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestTypedCallSites checks that invalid operations fail during compilation.
func TestTypedCallSites(t *testing.T) {
	out, err := exec.Command("go", "build", "./testdata/wrongtypes").CombinedOutput()
	if err == nil {
		t.Fatal("invalid model calls compiled")
	}
	for _, fragment := range []string{"as models.MonitorID", "orm.Predicate", "orm.Relation", "as bool", "as fieldless.MonitorID", "argument to s.Checks.ByIDs", "argument to q.WithChecks", "SetLastStats undefined", "argument to u.SetEnabled", "SetID undefined"} {
		if !strings.Contains(string(out), fragment) {
			t.Fatalf("missing type diagnostic %q:\n%s", fragment, out)
		}
	}
}
