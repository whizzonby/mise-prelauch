package server_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"mise.tt/api/internal/culinary"
	"mise.tt/api/internal/platform/qty"
	"mise.tt/api/internal/production"
)

// Sub-recipes in production: a version that uses a sub-recipe is approved,
// published and planned with the sub-recipe's ingredients scaled to one batch,
// and the sub-recipe's allergens must be declared on the parent.
func TestSubRecipesExpandForProductionAndAllergens(t *testing.T) {
	h := newHarness(t)
	team := newTeam(h)
	ctx := context.Background()
	lemongrass := h.ingredient(team.director, map[string]any{"name": "Lemongrass", "category": "produce", "base_unit": "stalk"})
	peanut := h.ingredient(team.director, map[string]any{"name": "Peanuts, roasted", "category": "legumes", "base_unit": "g", "allergens": []string{"peanuts"}})
	mushroom := h.ingredient(team.director, map[string]any{"name": "Oyster mushrooms", "category": "produce", "base_unit": "g"})

	// The sub-recipe: makes 1 cup of paste.
	res := h.do("POST", "/api/v1/admin/recipes", map[string]any{"name": "Red Curry Paste"}, team.chef)
	h.wantStatus(res, http.StatusCreated)
	paste := res.Data["id"].(string)
	h.wantStatus(h.do("PUT", "/api/v1/admin/recipes/"+paste+"/draft", map[string]any{"yield_servings": 4, "yield_quantity": "1", "yield_unit": "cup",
		"ingredients": []map[string]any{{"ingredient_id": lemongrass, "quantity": "4", "unit": "stalk"}, {"ingredient_id": peanut, "quantity": "100", "unit": "g"}},
		"preparation_steps": []string{"Pound everything to a paste."}, "allergens_contains": []string{"peanuts"}, "nutrition": completeNutrition}, team.chef), http.StatusOK)

	// The parent uses 4 tbsp of it: exactly a quarter of a batch.
	res = h.do("POST", "/api/v1/admin/recipes", map[string]any{"name": "Panang Mushroom Curry"}, team.chef)
	h.wantStatus(res, http.StatusCreated)
	curry := res.Data["id"].(string)
	res = h.do("PUT", "/api/v1/admin/recipes/"+curry+"/draft", map[string]any{"yield_servings": 4,
		"ingredients": []map[string]any{{"ingredient_id": mushroom, "quantity": "900", "unit": "g"}},
		"components":  []map[string]any{{"sub_recipe_id": paste, "quantity": "4", "unit": "tbsp"}},
		"preparation_steps": []string{"Fry the paste, add the mushrooms, braise."}, "nutrition": completeNutrition}, team.chef)
	h.wantStatus(res, http.StatusOK)
	// The paste's peanuts are the curry's: undeclared, they block nutrition sign-off.
	if missing := list(t, res.Data["missing_allergens"]); len(missing) != 1 || missing[0] != "peanuts" {
		t.Fatalf("missing allergens = %v", res.Data["missing_allergens"])
	}
	probs := strings.Join(toStrings(t, res.Data["problems"]), " ")
	if !strings.Contains(probs, "Red Curry Paste: has no approved or published version yet") {
		t.Errorf("problems = %s", probs)
	}
	h.wantStatus(h.do("PUT", "/api/v1/admin/recipes/"+curry+"/draft", map[string]any{"allergens_contains": []string{"peanuts"}}, team.chef), http.StatusOK)

	// The parent is reviewed while the paste is not approved: final approval is refused.
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+curry+"/submit", nil, team.chef), http.StatusOK)
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+curry+"/review", map[string]any{"decision": "approved"}, team.director), http.StatusOK)
	h.wantStatus(h.do("POST", "/api/v1/admin/nutrition/reviews/"+curry+"/approve", nil, team.nutri), http.StatusOK)
	res = h.do("POST", "/api/v1/admin/recipes/"+curry+"/approve", nil, team.director)
	h.wantStatus(res, http.StatusUnprocessableEntity)
	if !strings.Contains(string(res.Raw), "Red Curry Paste") {
		t.Errorf("approve refusal = %s", res.Raw)
	}

	// The paste goes through the workflow and is published for a later week.
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+paste+"/submit", nil, team.chef), http.StatusOK)
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+paste+"/review", map[string]any{"decision": "approved"}, team.director), http.StatusOK)
	h.wantStatus(h.do("POST", "/api/v1/admin/nutrition/reviews/"+paste+"/approve", nil, team.nutri), http.StatusOK)
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+paste+"/approve", nil, team.director), http.StatusOK)
	// Now the curry can be approved.
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+curry+"/approve", nil, team.director), http.StatusOK)

	open := h.com.Menus.Policy.NextOpenWeek(h.com.Service.Now())
	pasteWeek := open.AddDate(0, 0, 7).Format("2006-01-02")
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+paste+"/publish", map[string]any{"effective_from": pasteWeek}, team.director), http.StatusOK)
	var curryVersion string
	if err := h.pool.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 ORDER BY number DESC LIMIT 1`, curry).Scan(&curryVersion); err != nil {
		t.Fatal(err)
	}

	// Expansion for that week: a quarter of each paste line per curry batch.
	week, _ := time.Parse("2006-01-02", pasteWeek)
	bom, err := culinary.ExpandComponents(ctx, h.pool, curryVersion, culinary.SubPick{Week: week})
	if err != nil {
		t.Fatal(err)
	}
	if len(bom) != 2 {
		t.Fatalf("bom = %+v", bom)
	}
	for _, b := range bom {
		if b.Factor.String() != "0.25" || !slices.Equal(b.Via, []string{"Red Curry Paste"}) {
			t.Errorf("%s factor %s via %v", b.IngredientName, b.Factor.String(), b.Via)
		}
	}
	// A week before the paste is published has no version to expand.
	if _, err := culinary.ExpandComponents(ctx, h.pool, curryVersion, culinary.SubPick{Week: week.AddDate(0, 0, -7)}); err == nil {
		t.Error("expansion before the paste's week must fail")
	}

	// Requirements: 8 curry kits of 2 servings from a 4-serving batch = 4 batches,
	// so 1 batch of paste: 4 stalks lemongrass and 100 g peanuts.
	conv, err := culinary.NewConverter(ctx, h.pool)
	if err != nil {
		t.Fatal(err)
	}
	var lines []production.RequirementLine
	for _, b := range bom {
		f := b.Factor
		lines = append(lines, production.RequirementLine{Ref: "item", VersionID: b.VersionID, LineID: b.LineID, IngredientID: b.IngredientID,
			IngredientName: b.IngredientName, Amount: b.Quantity.String(), Unit: b.Unit, BaseUnit: b.BaseUnit, Active: b.Active,
			Kits: qty.Int(8), ServingsPerKit: 2, YieldServings: 4, Factor: &f})
	}
	needs, err := production.AggregateRequirements(ctx, conv, lines)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, n := range needs {
		got[n.IngredientName] = *n.Quantity + " " + n.Unit
	}
	if got["Lemongrass"] != "4 stalk" || got["Peanuts, roasted"] != "100 g" {
		t.Errorf("requirements = %v", got)
	}

	// Publishing the curry for the open week, before the paste's, is refused.
	res = h.do("POST", "/api/v1/admin/recipes/"+curry+"/publish", map[string]any{"effective_from": open.Format("2006-01-02")}, team.director)
	h.wantStatus(res, http.StatusConflict)
	if res.Error.Code != "sub_recipe_not_ready" {
		t.Errorf("early publish code = %s", res.Error.Code)
	}
	h.wantStatus(h.do("POST", "/api/v1/admin/recipes/"+curry+"/publish", map[string]any{"effective_from": pasteWeek}, team.director), http.StatusOK)
}
