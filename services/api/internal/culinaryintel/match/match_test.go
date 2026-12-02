package match

import "testing"

var catalog = []Ingredient{
	{ID: "egg", Name: "Eggplant", Aliases: []string{}},
	{ID: "cum", Name: "Cumin, ground", Aliases: []string{"Ground cumin"}},
	{ID: "cus", Name: "Cumin seed"},
	{ID: "chk", Name: "Chickpeas, canned"},
	{ID: "chd", Name: "Chickpeas, dried"},
	{ID: "oni", Name: "Onion", Aliases: []string{"Yellow onion"}},
	{ID: "cul", Name: "Culantro"},
	{ID: "oys", Name: "Oyster mushrooms"},
}

func TestRegionalAndExactMatches(t *testing.T) {
	for raw, want := range map[string]struct{ id, method, status string }{
		"Eggplant":             {"egg", "exact", "matched"},
		"Baigan":               {"egg", "regional", "matched"},
		"Melongene (baigan)":   {"egg", "regional", "matched"},
		"2 whole Eggplants":    {"", "", ""}, // quantities are not matched here
		"Yellow onion":         {"oni", "alias", "matched"},
		"yellow Onions":        {"oni", "alias", "matched"},
		"Ground Geera Powder":  {"cum", "regional", "matched"},
		"Geera":                {"", "", "needs_confirmation"},
		"Shado beni":           {"cul", "regional", "matched"},
		"Oyster Mushrooms":     {"oys", "exact", "matched"},
	} {
		if want.method == "" && want.status == "" {
			continue
		}
		r := Find(raw, catalog)
		if want.id != "" && r.IngredientID != want.id {
			t.Errorf("%q → %q (%s, %s), want %q", raw, r.IngredientID, r.Method, r.Status, want.id)
		}
		if want.method != "" && r.Method != want.method {
			t.Errorf("%q method %q, want %q", raw, r.Method, want.method)
		}
		if r.Status != want.status {
			t.Errorf("%q status %q, want %q (candidates %v)", raw, r.Status, want.status, r.Candidates)
		}
	}
}

func TestAmbiguousChannaNeedsAPerson(t *testing.T) {
	r := Find("Channa", catalog)
	if r.Status != "needs_confirmation" || len(r.Candidates) < 2 {
		t.Fatalf("channa = %+v", r)
	}
	ids := map[string]bool{}
	for _, c := range r.Candidates {
		ids[c.ID] = true
	}
	if !ids["chk"] || !ids["chd"] {
		t.Errorf("channa candidates %v", r.Candidates)
	}
	if Normalize("Chick Peas") != "chickpea" || Normalize("channa") != "chickpea" {
		t.Errorf("normalize: %q %q", Normalize("Chick Peas"), Normalize("channa"))
	}
}

func TestNoMatchNeverInventsOne(t *testing.T) {
	r := Find("Thai basil leaves", catalog)
	if r.Status != "unmatched" || r.IngredientID != "" {
		t.Errorf("thai basil = %+v", r)
	}
}
