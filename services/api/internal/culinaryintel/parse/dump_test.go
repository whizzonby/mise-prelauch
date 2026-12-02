package parse

import (
	"encoding/json"
	"os"
	"testing"
)

// TestDumpFixture prints the parse and findings of the fixture document
// (DUMP=1 go test -run TestDumpFixture -v) for review and documentation.
func TestDumpFixture(t *testing.T) {
	if os.Getenv("DUMP") == "" {
		t.Skip("set DUMP=1")
	}
	rs := fixtureRecipes(t)
	for _, r := range rs {
		var others []Recipe
		for _, o := range rs {
			if o.Title != r.Title {
				others = append(others, o)
			}
		}
		t.Logf("=== %s (%d lines, %d steps, pieces=%v)", r.Title, len(r.Ingredients), len(r.Steps), r.YieldPieces)
		for _, in := range r.Ingredients {
			b, _ := json.Marshal(in)
			t.Logf("  %s", b)
		}
		for _, f := range Validate(r, Context{Others: others}) {
			t.Logf("  [%s/%s] %s (%s): %s", f.Severity, f.Category, f.Code, f.Subject, f.Message)
		}
	}
}
