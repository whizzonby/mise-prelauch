package intelligence

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"mise.tt/api/internal/analytics"
	"mise.tt/api/internal/culinaryintel"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/intelligence/ai"
	"mise.tt/api/internal/platform/httpx"
	"mise.tt/api/internal/platform/qty"
)

// Sprint 10.1: culinary commercial tools (read-only). Each needs
// intelligence_culinary.read plus the permission of the data it reads.
// Figures come from stored deterministic evaluations or the costing engine;
// what-if tools are labelled hypothetical and change nothing.

func init() {
	Tools = append(Tools,
		Tool{Name: "get_recipe_cost_breakdown", Title: "Recipe cost breakdown", Domain: DomainCulinary,
			Requires:    []identity.Permission{identity.PermRecipeCostingRead},
			Description: "A recipe's latest evaluated cost: each ingredient line with its price source, batch cost, cost per serving, completeness and missing information.",
			Args:        []string{"recipe"}, Required: []string{"recipe"}, run: recipeCostTool},
		Tool{Name: "get_meal_kit_cost", Title: "Meal kit cost", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeCommercialRead},
			Description: "A meal kit's food cost per portion by component (shared sub-recipes counted once), with packaging, recipe card, delivery and contribution under the approved policy.",
			Args:        []string{"kit"}, Required: []string{"kit"}, run: kitCostTool},
		Tool{Name: "get_recipe_cost_drivers", Title: "Recipe cost drivers", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeCostingRead},
			Description: "The ingredients that drive a recipe's cost (share of batch cost), price reliability, and cost-saving suggestions (never applied automatically).",
			Args:        []string{"recipe"}, Required: []string{"recipe"}, run: driversTool},
		Tool{Name: "get_recipe_validation_findings", Title: "Recipe validation findings", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeIntelRead},
			Description: "Open validation findings for a recipe (deterministic and AI), with severity and the chef's responses.",
			Args:        []string{"recipe"}, Required: []string{"recipe"}, run: findingsTool},
		Tool{Name: "get_subscription_category_fit", Title: "Subscription category fit", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeCommercialRead},
			Description: "Eligible / conditional / ineligible / insufficient-data results per subscription category, with reasons, for one recipe or for every evaluated recipe in one category.",
			Args:        []string{"recipe", "category"}, run: categoryFitTool},
		Tool{Name: "compare_recipe_costs", Title: "Compare recipe costs", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeCostingRead},
			Description: "Evaluated recipes side by side: cost per serving, completeness, estimated selling price and contribution (when you may see commercial figures).",
			Args:        []string{"recipes"}, run: compareTool},
		Tool{Name: "run_recipe_pricing_scenario", Title: "Recipe pricing scenario", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeCommercialRead},
			Description: "Hypothetical: recalculates a recipe with an ingredient's price changed by a percentage and/or a selling price, against recorded data. Nothing is saved or changed.",
			Args:        []string{"recipe", "ingredient", "percent", "price_minor"}, Required: []string{"recipe"}, run: recipeScenarioTool},
		Tool{Name: "get_supplier_price_impact", Title: "Supplier price impact", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeCostingRead},
			Description: "Which recipes an ingredient's price affects. With a percentage: hypothetical cost per serving before and after for each recipe. Without: recorded price changes and the ingredients with the largest cost share.",
			Args:        []string{"ingredient", "percent"}, run: priceImpactTool},
		Tool{Name: "get_subscription_contribution", Title: "Subscription contribution", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeCommercialRead},
			Description: "A plan's weekly contribution for the evaluated menu mix (low, mix and high scenarios), with four- and five-week months. Missing costs are listed, not zeroed.",
			Args:        []string{"plan"}, Required: []string{"plan"}, run: planContributionTool},
		Tool{Name: "get_pending_recipe_reviews", Title: "Pending recipe reviews", Domain: DomainCulinary, Requires: []identity.Permission{identity.PermRecipeIntelRead},
			Description: "Recipes waiting for review: open blocking findings (candidates to return to the chef for clarification), pending evaluations and responded findings.",
			run: pendingTool},
	)
}

func cul(b *Toolbox) (*culinaryintel.Service, error) {
	if b.CulinaryIntel == nil {
		return nil, httpx.NewError(503, "unavailable", "Culinary intelligence is not available in this process.")
	}
	return b.CulinaryIntel, nil
}

func i64f(v *int64) *float64 {
	if v == nil {
		return nil
	}
	f := float64(*v)
	return &f
}

func cents(v *int64) string {
	if v == nil {
		return "missing"
	}
	return money(*v)
}

func bpsStr(v *int64) string {
	if v == nil {
		return "missing"
	}
	return fmt.Sprintf("%.2f%%", float64(*v)/100)
}

func latestFor(ctx context.Context, c *culinaryintel.Service, recipe string) (*culinaryintel.RecipeSummary, string, error) {
	id, name, err := c.FindRecipe(ctx, recipe)
	if err != nil {
		return nil, "", argErr("args.recipe", "No recipe matches \""+recipe+"\".")
	}
	all, err := c.Summaries(ctx)
	if err != nil {
		return nil, "", err
	}
	for i := range all {
		if all[i].RecipeID == id {
			return &all[i], name, nil
		}
	}
	return nil, name, nil
}

func recipeCostTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	rs, name, err := latestFor(ctx, c, a.Recipe)
	if err != nil {
		return nil, err
	}
	res := &Result{Title: "Cost of " + name, Evidence: Evidence{Filters: map[string]string{"recipe": name}, Sources: []string{"recipe_evaluations", "recipe_costing_snapshots"}}}
	if rs == nil || rs.Assessment == nil || rs.Assessment.Costing == nil {
		res.Limitations = append(res.Limitations, name+" has no completed evaluation yet.")
		return res, nil
	}
	co := rs.Assessment.Costing
	res.fact("recipe.batch_cost", "Batch cost (lines that could be costed)", f64(co.BatchMinor), "money_minor", "TTD", "Sum of costed lines, after the policy's waste allowance and retail discount where they apply.")
	res.fact("recipe.cost_per_serving", "Cost per serving", i64f(co.PerServingMinor), "money_minor", "TTD", "Batch cost ÷ stated servings; missing when servings are not stated.")
	complete := 0.0
	if co.Complete {
		complete = 1
	}
	res.fact("recipe.cost_complete", "Cost complete (1 yes, 0 no)", &complete, "count", "", "")
	t := analytics.Table{Title: "Ingredient lines", Columns: []string{"Ingredient", "Net quantity", "Unit", "Cost", "Price source", "Status"}}
	for _, l := range co.Lines {
		src := "none"
		if l.Price != nil {
			src = strings.ReplaceAll(l.Price.Source, "_", " ")
			if l.Price.Supplier != "" {
				src += " (" + l.Price.Supplier + ")"
			}
		}
		q := ""
		if l.NetQuantity != nil {
			q = *l.NetQuantity
		}
		t.Rows = append(t.Rows, []string{l.Name, q, l.Unit, cents(l.CostMinor), src, l.Status})
	}
	res.Tables = append(res.Tables, t)
	res.Limitations = append(res.Limitations, co.Gaps...)
	if r := rs.Assessment.Reliability; r != nil {
		res.Notes = append(res.Notes, r.Summary)
	}
	return res, nil
}

func driversTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	rs, name, err := latestFor(ctx, c, a.Recipe)
	if err != nil {
		return nil, err
	}
	res := &Result{Title: "Cost drivers of " + name, Evidence: Evidence{Filters: map[string]string{"recipe": name}, Sources: []string{"recipe_evaluations"}}}
	if rs == nil || rs.Assessment == nil || rs.Assessment.Costing == nil {
		res.Limitations = append(res.Limitations, name+" has no completed evaluation yet.")
		return res, nil
	}
	t := analytics.Table{Title: "Largest cost drivers", Columns: []string{"Ingredient", "Cost", "Share of batch"}}
	for i, d := range rs.Assessment.Costing.Drivers {
		if i >= 8 {
			break
		}
		t.Rows = append(t.Rows, []string{d.Name, money(d.CostMinor), fmt.Sprintf("%.2f%%", float64(d.ShareBps)/100)})
		v, s := float64(d.CostMinor), float64(d.ShareBps)
		res.fact(fmt.Sprintf("driver.%d.cost", i+1), d.Name+" cost", &v, "money_minor", "TTD", "")
		res.fact(fmt.Sprintf("driver.%d.share_bps", i+1), d.Name+" share of batch cost (basis points)", &s, "number", "", "")
	}
	res.Tables = append(res.Tables, t)
	if len(rs.Assessment.Suggestions) > 0 {
		st := analytics.Table{Title: "Cost-saving suggestions (not applied)", Columns: []string{"Kind", "Ingredient", "Proposal", "Saving per batch", "Reviews needed"}}
		for _, s := range rs.Assessment.Suggestions {
			st.Rows = append(st.Rows, []string{s.Kind, s.Ingredient, s.Proposal, cents(s.SavingPerBatchMinor), strings.Join(s.RequiredReviews, ", ")})
		}
		res.Tables = append(res.Tables, st)
	}
	if r := rs.Assessment.Reliability; r != nil {
		res.Notes = append(res.Notes, "Price reliability: "+r.Summary)
	}
	return res, nil
}

func findingsTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	rs, name, err := latestFor(ctx, c, a.Recipe)
	if err != nil {
		return nil, err
	}
	res := &Result{Title: "Findings for " + name, Evidence: Evidence{Filters: map[string]string{"recipe": name}, Sources: []string{"recipe_findings"}}}
	if rs == nil {
		res.Limitations = append(res.Limitations, name+" has no completed evaluation yet.")
		return res, nil
	}
	e, err := c.Evaluation(ctx, principalOf(ctx), rs.EvaluationID)
	if err != nil {
		return nil, err
	}
	t := analytics.Table{Title: "Open findings", Columns: []string{"Severity", "Source", "Category", "Finding", "Status", "Chef's response"}}
	for _, f := range e.Findings {
		if f.Status == "resolved" || f.Status == "dismissed" {
			continue
		}
		t.Rows = append(t.Rows, []string{f.Severity, f.Source, f.Category, f.Message, f.Status, f.ChefResponse})
	}
	res.Tables = append(res.Tables, t)
	bl, wa := float64(rs.OpenBlockers), float64(rs.OpenWarnings)
	res.fact("findings.blockers", "Open blocking findings", &bl, "count", "", "")
	res.fact("findings.warnings", "Open warnings", &wa, "count", "", "")
	return res, nil
}

func normKey(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), " ", "_")
}

func categoryFitTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	all, err := c.Summaries(ctx)
	if err != nil {
		return nil, err
	}
	res := &Result{Evidence: Evidence{Filters: map[string]string{"recipe": a.Recipe, "category": a.Category}, Sources: []string{"recipe_evaluations", "commercial_category_criteria"}}}
	t := analytics.Table{Title: "Category fit", Columns: []string{"Recipe", "Category", "Result", "Criteria", "Why"}}
	var recipeID string
	if a.Recipe != "" {
		if recipeID, _, err = c.FindRecipe(ctx, a.Recipe); err != nil {
			return nil, argErr("args.recipe", "No recipe matches \""+a.Recipe+"\".")
		}
	}
	counts := map[string]float64{}
	for _, rs := range all {
		if recipeID != "" && rs.RecipeID != recipeID {
			continue
		}
		if rs.Assessment == nil {
			continue
		}
		for _, f := range rs.Assessment.Categories {
			if a.Category != "" && normKey(f.Key) != normKey(a.Category) && normKey(f.Label) != normKey(a.Category) {
				continue
			}
			why := f.Summary
			var reasons []string
			for _, r := range f.Reasons {
				if r.Outcome != "pass" {
					reasons = append(reasons, r.Detail)
				}
			}
			if len(reasons) > 0 {
				why += " " + strings.Join(reasons, " ")
			}
			t.Rows = append(t.Rows, []string{rs.Name, f.Label, f.Status, f.CriteriaStatus, why})
			counts[f.Status]++
		}
	}
	for _, st := range []string{"eligible", "conditional", "ineligible", "insufficient_data"} {
		v := counts[st]
		res.fact("category_fit."+st, "Results: "+strings.ReplaceAll(st, "_", " "), &v, "count", "", "")
	}
	if len(t.Rows) == 0 {
		res.Limitations = append(res.Limitations, "No category results: either no category criteria are configured, or no matching recipe has been evaluated.")
	}
	res.Notes = append(res.Notes, "Only categories whose criteria are approved count as recommendations; draft and test-scenario criteria are shown for analysis.")
	res.Tables = append(res.Tables, t)
	return res, nil
}

func compareTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	all, err := c.Summaries(ctx)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, r := range strings.Split(a.Recipes, ",") {
		if r = strings.TrimSpace(r); r != "" {
			if id, _, err := c.FindRecipe(ctx, r); err == nil {
				want[id] = true
			}
		}
	}
	p := principalOf(ctx)
	commercial := p.Can(identity.PermRecipeCommercialRead)
	cols := []string{"Recipe", "Cost per serving", "Complete"}
	if commercial {
		cols = append(cols, "Estimated price", "Contribution", "Contribution margin")
	}
	t := analytics.Table{Title: "Recipes compared", Columns: cols}
	type row struct {
		name    string
		contrib int64
		cells   []string
	}
	var rows []row
	res := &Result{Evidence: Evidence{Sources: []string{"recipe_evaluations"}}}
	for _, rs := range all {
		if len(want) > 0 && !want[rs.RecipeID] || rs.Assessment == nil || rs.Assessment.Costing == nil {
			continue
		}
		co := rs.Assessment.Costing
		cells := []string{rs.Name, cents(co.PerServingMinor), strconv.FormatBool(co.Complete)}
		res.fact("recipe."+rs.Code+".cost_per_serving", rs.Name+" cost per serving", i64f(co.PerServingMinor), "money_minor", "TTD", "")
		ctb := int64(-1 << 62)
		if commercial {
			cm := rs.Assessment.Commercial
			if cm != nil {
				cells = append(cells, cents(cm.SellingPriceMinor), cents(cm.ContributionMinor), bpsStr(cm.ContributionBps))
				res.fact("recipe."+rs.Code+".contribution", rs.Name+" contribution per serving", i64f(cm.ContributionMinor), "money_minor", "TTD", "Before costs not configured.")
				if cm.ContributionBps != nil {
					ctb = *cm.ContributionBps
					v := float64(*cm.ContributionBps) / 10000
					res.fact("recipe."+rs.Code+".contribution_margin", rs.Name+" contribution margin", &v, "ratio", "", "Contribution ÷ net sales.")
				}
			} else {
				cells = append(cells, "missing", "missing", "missing")
			}
		}
		rows = append(rows, row{rs.Name, ctb, cells})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].contrib > rows[j].contrib })
	for _, r := range rows {
		t.Rows = append(t.Rows, r.cells)
	}
	res.Tables = append(res.Tables, t)
	if commercial {
		res.Notes = append(res.Notes, "Sorted by contribution margin, highest first. Contribution is not profit and excludes costs the policy does not configure.")
	}
	return res, nil
}

func percentArg(s string) (*qty.Q, error) {
	if s == "" {
		return nil, nil
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "%")
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	v, err := qty.Parse(s)
	if err != nil || v.Cmp(qty.Int(500)) > 0 {
		return nil, argErr("args.percent", "A percentage between -100 and 500.")
	}
	if neg {
		v = qty.Int(0).Sub(v)
		if v.Cmp(qty.Int(-100)) < 0 {
			return nil, argErr("args.percent", "A percentage between -100 and 500.")
		}
	}
	return &v, nil
}

func recipeScenarioTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	recipeID, name, err := c.FindRecipe(ctx, a.Recipe)
	if err != nil {
		return nil, argErr("args.recipe", "No recipe matches \""+a.Recipe+"\".")
	}
	pct, err := percentArg(a.Percent)
	if err != nil {
		return nil, err
	}
	over := &culinaryintel.Overrides{IngredientPrices: map[string]culinaryintel.PriceOverride{}}
	res := &Result{Title: "Scenario for " + name + " (hypothetical)", Evidence: Evidence{Filters: map[string]string{"recipe": name, "ingredient": a.Ingredient, "percent": a.Percent},
		Sources: []string{"costing engine (recorded prices plus the stated assumptions)"}}}
	if a.Ingredient != "" && pct != nil {
		ings, err := c.IngredientsNamed(ctx, a.Ingredient)
		if err != nil {
			return nil, err
		}
		for id, n := range ings {
			po, err := c.PriceOverrideFor(ctx, id, *pct)
			if err != nil {
				return nil, err
			}
			if po != nil {
				over.IngredientPrices[id] = *po
				res.Notes = append(res.Notes, "Assumed: "+n+" price changed by "+pct.String()+"%.")
			}
		}
	}
	if a.PriceMinor != "" {
		v, err := strconv.ParseInt(a.PriceMinor, 10, 64)
		if err != nil || v <= 0 {
			return nil, argErr("args.price_minor", "A positive price in cents.")
		}
		over.SellingPriceMinor = &v
		res.Notes = append(res.Notes, "Assumed selling price "+money(v)+".")
	}
	base, err := c.Fresh(ctx, recipeID, "", nil)
	if err != nil {
		return nil, err
	}
	scen, err := c.Fresh(ctx, recipeID, "", over)
	if err != nil {
		return nil, err
	}
	addSide := func(prefix, label string, as *culinaryintel.Assessment) {
		if as.Costing != nil {
			res.fact(prefix+".cost_per_serving", label+" cost per serving", i64f(as.Costing.PerServingMinor), "money_minor", "TTD", "")
		}
		if cm := as.Commercial; cm != nil {
			res.fact(prefix+".selling_price", label+" selling price", i64f(cm.SellingPriceMinor), "money_minor", "TTD", "")
			res.fact(prefix+".contribution", label+" contribution per serving", i64f(cm.ContributionMinor), "money_minor", "TTD", "")
			if cm.ContributionBps != nil {
				v := float64(*cm.ContributionBps) / 10000
				res.fact(prefix+".contribution_margin", label+" contribution margin", &v, "ratio", "", "")
			}
		}
	}
	addSide("recorded", "Recorded", base)
	addSide("scenario", "Scenario (hypothetical)", scen)
	if base.Commercial == nil {
		res.Limitations = append(res.Limitations, "No pricing policy is approved, so prices and contribution are not calculated.")
	}
	res.Limitations = append(res.Limitations, "Hypothetical: nothing was saved and no price or recipe changed.")
	return res, nil
}

func priceImpactTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	res := &Result{Evidence: Evidence{Filters: map[string]string{"ingredient": a.Ingredient, "percent": a.Percent}, Sources: []string{"recipe_evaluations", "price_change_assessments"}}}
	pct, err := percentArg(a.Percent)
	if err != nil {
		return nil, err
	}
	all, err := c.Summaries(ctx)
	if err != nil {
		return nil, err
	}
	if a.Ingredient == "" {
		// Which ingredients weigh most across evaluated recipes.
		share := map[string]int64{}
		for _, rs := range all {
			if rs.Assessment == nil || rs.Assessment.Costing == nil {
				continue
			}
			for _, d := range rs.Assessment.Costing.Drivers {
				share[d.Name] += d.CostMinor
			}
		}
		type kv struct {
			k string
			v int64
		}
		var list []kv
		for k, v := range share {
			list = append(list, kv{k, v})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
		t := analytics.Table{Title: "Ingredients by cost across evaluated recipes (one batch each)", Columns: []string{"Ingredient", "Cost across batches"}}
		for i, x := range list {
			if i >= 10 {
				break
			}
			t.Rows = append(t.Rows, []string{x.k, money(x.v)})
			v := float64(x.v)
			res.fact(fmt.Sprintf("ingredient.%d.cost", i+1), x.k+" cost across batches", &v, "money_minor", "TTD", "")
		}
		res.Tables = append(res.Tables, t)
		imp, err := c.PriceImpacts(ctx, false)
		if err != nil {
			return nil, err
		}
		it := analytics.Table{Title: "Recorded price changes", Columns: []string{"Ingredient", "Recipe or kit", "Cost per serving before", "After", "Threshold exceeded"}}
		for i, p := range imp {
			if i >= 15 {
				break
			}
			subject := ""
			if p.RecipeName != nil {
				subject = *p.RecipeName
			} else if p.KitName != nil {
				subject = *p.KitName
			}
			it.Rows = append(it.Rows, []string{p.IngredientName, subject, cents(p.OldPerServingMinor), cents(p.NewPerServingMinor), strconv.FormatBool(p.ThresholdExceeded)})
		}
		res.Tables = append(res.Tables, it)
		return res, nil
	}
	ings, err := c.IngredientsNamed(ctx, a.Ingredient)
	if err != nil {
		return nil, err
	}
	if len(ings) == 0 {
		res.Limitations = append(res.Limitations, "No catalogue ingredient matches \""+a.Ingredient+"\".")
		return res, nil
	}
	names := []string{}
	for _, n := range ings {
		names = append(names, n)
	}
	slices.Sort(names)
	res.Notes = append(res.Notes, "Matched ingredients: "+strings.Join(names, ", ")+".")
	t := analytics.Table{Title: "Recipes using " + a.Ingredient, Columns: []string{"Recipe", "Cost per serving (recorded)", "Hypothetical", "Change"}}
	for _, rs := range all {
		if rs.Assessment == nil || rs.Assessment.Costing == nil {
			continue
		}
		uses := false
		for _, l := range rs.Assessment.Costing.Lines {
			if _, ok := ings[l.Key]; ok {
				uses = true
			}
		}
		if !uses {
			continue
		}
		row := []string{rs.Name, cents(rs.Assessment.Costing.PerServingMinor), "", ""}
		if pct != nil {
			over := &culinaryintel.Overrides{IngredientPrices: map[string]culinaryintel.PriceOverride{}}
			for id := range ings {
				if po, err := c.PriceOverrideFor(ctx, id, *pct); err == nil && po != nil {
					over.IngredientPrices[id] = *po
				}
			}
			scen, err := c.Fresh(ctx, rs.RecipeID, "", over)
			if err != nil {
				return nil, err
			}
			if scen.Costing != nil {
				row[2] = cents(scen.Costing.PerServingMinor)
				if scen.Costing.PerServingMinor != nil && rs.Assessment.Costing.PerServingMinor != nil {
					d := *scen.Costing.PerServingMinor - *rs.Assessment.Costing.PerServingMinor
					row[3] = money(d)
					v := float64(d)
					res.fact("recipe."+rs.Code+".hypothetical_change", rs.Name+": change in cost per serving", &v, "money_minor", "TTD", "Hypothetical.")
				}
				res.fact("recipe."+rs.Code+".hypothetical_cost", rs.Name+": hypothetical cost per serving", i64f(scen.Costing.PerServingMinor), "money_minor", "TTD", "Hypothetical.")
			}
			res.fact("recipe."+rs.Code+".recorded_cost", rs.Name+": recorded cost per serving", i64f(rs.Assessment.Costing.PerServingMinor), "money_minor", "TTD", "")
		}
		t.Rows = append(t.Rows, row)
	}
	res.Tables = append(res.Tables, t)
	if pct != nil {
		res.Limitations = append(res.Limitations, "Hypothetical: a "+pct.String()+"% change applied to the currently resolved prices. Nothing was saved.")
	}
	return res, nil
}

func planContributionTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	var planID string
	if err := b.Pool.QueryRow(ctx, `SELECT id FROM subscription_plans WHERE slug = lower($1) OR lower(name) = lower($1) OR id::text = lower($1) LIMIT 1`, a.Plan).Scan(&planID); err != nil {
		return nil, argErr("args.plan", "No plan matches \""+a.Plan+"\".")
	}
	all, err := c.Summaries(ctx)
	if err != nil {
		return nil, err
	}
	mix := []culinaryintel.MixInput{}
	for _, rs := range all {
		if rs.Assessment != nil && rs.Assessment.Costing != nil && rs.Assessment.Costing.Complete {
			mix = append(mix, culinaryintel.MixInput{RecipeID: rs.RecipeID, Weight: 1})
		}
	}
	res := &Result{Evidence: Evidence{Filters: map[string]string{"plan": a.Plan}, Sources: []string{"subscription_plans", "subscription_plan_prices", "recipe_evaluations"}}}
	if len(mix) == 0 {
		res.Limitations = append(res.Limitations, "No recipe has a complete evaluated cost, so the plan cannot be costed.")
		return res, nil
	}
	pc, err := c.CostPlan(ctx, principalOf(ctx), culinaryintel.PlanCostingInput{PlanID: planID, Mixes: map[string][]culinaryintel.MixInput{"evaluated": mix}})
	if err != nil {
		return nil, err
	}
	pr := pc.Mixes["evaluated"]
	res.Title = pc.PlanName + " contribution"
	t := analytics.Table{Title: "Weekly economics (equal mix of evaluated recipes)", Columns: []string{"Scenario", "Net sales", "Food", "Contribution", "Contribution margin"}}
	for _, w := range pr.Weeks {
		t.Rows = append(t.Rows, []string{w.Scenario, money(w.NetSalesMinor), money(w.FoodMinor), money(w.ContributionMinor), bpsStr(w.ContributionBps)})
		cv := float64(w.ContributionMinor)
		res.fact("plan."+w.Scenario+".contribution", w.Scenario+" weekly contribution", &cv, "money_minor", "TTD", "Before costs listed as missing.")
		ns := float64(w.NetSalesMinor)
		res.fact("plan."+w.Scenario+".net_sales", w.Scenario+" weekly net sales", &ns, "money_minor", "TTD", "")
	}
	res.Tables = append(res.Tables, t)
	four, five := float64(pr.FourWeekMonthMinor), float64(pr.FiveWeekMonthMinor)
	res.fact("plan.four_week_month", "Charges in a four-billing-week month", &four, "money_minor", "TTD", "")
	res.fact("plan.five_week_month", "Charges in a five-billing-week month", &five, "money_minor", "TTD", "")
	for _, m := range pr.Missing {
		res.Limitations = append(res.Limitations, "Missing: "+m+".")
	}
	res.Limitations = append(res.Limitations, pc.Excluded...)
	res.Notes = append(res.Notes, pr.Notes...)
	return res, nil
}

func pendingTool(ctx context.Context, b *Toolbox, _ Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	q, err := c.Queue(ctx, principalOf(ctx), culinaryintel.QueueFilter{Size: 100})
	if err != nil {
		return nil, err
	}
	res := &Result{Evidence: Evidence{Sources: []string{"recipe_versions", "recipe_evaluations", "recipe_findings"}}}
	for _, k := range []string{"pending", "missing_info", "returned", "evaluated"} {
		v := float64(q.Counts[k])
		res.fact("queue."+k, "Recipes: "+strings.ReplaceAll(k, "_", " "), &v, "count", "", "")
	}
	t := analytics.Table{Title: "Candidates to return to the chef (open blocking findings)", Columns: []string{"Recipe", "Chef", "Version status", "Blocking", "Warnings"}}
	for _, it := range q.Items {
		if it.Blockers > 0 {
			t.Rows = append(t.Rows, []string{it.RecipeName, it.ChefName, it.VersionStatus, strconv.Itoa(it.Blockers), strconv.Itoa(it.Warnings)})
		}
	}
	res.Tables = append(res.Tables, t)
	res.Notes = append(res.Notes, "Returning a recipe is a person's decision in the review workspace; this tool only lists candidates.")
	return res, nil
}

func kitCostTool(ctx context.Context, b *Toolbox, a Args) (*Result, error) {
	c, err := cul(b)
	if err != nil {
		return nil, err
	}
	var kitID string
	if err := b.Pool.QueryRow(ctx, `SELECT id FROM meal_kits WHERE (id::text = lower($1) OR lower(name) = lower($1) OR name ILIKE '%' || $1 || '%') AND status <> 'archived'
		ORDER BY (lower(name) = lower($1)) DESC LIMIT 1`, a.Kit).Scan(&kitID); err != nil {
		return nil, argErr("args.kit", "No meal kit matches \""+a.Kit+"\".")
	}
	k, err := c.CostKit(ctx, kitID, "", nil, false, "")
	if err != nil {
		return nil, err
	}
	res := &Result{Title: k.Kit.Name, Evidence: Evidence{Filters: map[string]string{"kit": k.Kit.Name}, Sources: []string{"meal_kits", "recipe costing"}}}
	t := analytics.Table{Title: "Components", Columns: []string{"Role", "Recipe", "Servings", "Cost", "Counted", "Note"}}
	for _, l := range k.Lines {
		t.Rows = append(t.Rows, []string{l.Role, l.RecipeName, l.Servings, cents(l.CostMinor), strconv.FormatBool(l.Counted), l.Note})
	}
	res.Tables = append(res.Tables, t)
	res.fact("kit.food_per_portion", "Food cost per portion", i64f(k.FoodPerPortion), "money_minor", "TTD", "")
	if cm := k.Commercial; cm != nil {
		res.fact("kit.selling_price", "Selling price", i64f(cm.SellingPriceMinor), "money_minor", "TTD", "")
		res.fact("kit.contribution", "Contribution per portion", i64f(cm.ContributionMinor), "money_minor", "TTD", "")
		for _, m := range cm.Missing {
			res.Limitations = append(res.Limitations, "Missing: "+m+".")
		}
	}
	res.Limitations = append(res.Limitations, k.Gaps...)
	return res, nil
}

// ---------------------------------------------------------------- AI review

// CulinaryAI writes the advisory commercial review with the configured
// provider, under the same switch, budget and usage ledger as Ask Mise AI.
type CulinaryAI struct{ A *Assistant }

// Available reports whether AI may be used now.
func (c *CulinaryAI) Available(ctx context.Context) (bool, string) {
	st := c.A.Status(ctx)
	return st.Available, st.Reason
}

// Review calls the model once with structured output and records usage.
func (c *CulinaryAI) Review(ctx context.Context, actor string, in culinaryintel.ReviewInput) (*culinaryintel.ReviewOutput, *culinaryintel.AIRun, error) {
	s, err := c.A.Settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	data, _ := json.Marshal(in)
	if len(data) > s.MaxInputTokens*3 {
		return nil, nil, fmt.Errorf("the evaluation is too large for the configured input limit")
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.MaxSeconds)*time.Second)
	defer cancel()
	resp, callErr := c.A.Provider.Complete(ctx, ai.Request{Model: c.A.Model, MaxTokens: s.MaxOutputTokens,
		Messages: []ai.Message{{Role: ai.RoleSystem, Content: culinaryintel.ReviewSystemPrompt},
			{Role: ai.RoleUser, Content: "<evaluation_data>\n" + scrub(string(data)) + "\n</evaluation_data>"}},
		Output: &ai.Schema{Name: "culinary_review", Schema: culinaryintel.ReviewSchema()}})
	run := &Run{Kind: "recipe_review", Provider: c.A.Provider.Name(), Model: c.A.Model, PromptVersion: culinaryintel.ReviewPromptVersion,
		Question: "Commercial review: " + in.Recipe.Name, Status: "completed", ToolCalls: []ToolCallRecord{}, Evidence: []Evidence{}, Limitations: []string{},
		DurationMS: int(time.Since(start).Milliseconds())}
	if actor != "" {
		run.UserID = &actor
	}
	var out culinaryintel.ReviewOutput
	if callErr == nil {
		run.ModelCalls, run.InputTokens, run.OutputTokens = 1, resp.Usage.InputTokens, resp.Usage.OutputTokens
		run.Model = resp.Model
		run.CostUSDMicros = cost(s, resp.Usage.InputTokens, resp.Usage.OutputTokens)
		if err := json.Unmarshal([]byte(resp.Content), &out); err != nil {
			callErr = fmt.Errorf("the reply did not match the review structure")
		}
	}
	if callErr != nil {
		run.Status, run.Error = "failed", callErr.Error()
	}
	stored, err := c.A.store(ctx, run)
	meta := &culinaryintel.AIRun{Provider: run.Provider, Model: run.Model, InputTokens: run.InputTokens, OutputTokens: run.OutputTokens}
	if err == nil {
		meta.RunID = stored.ID
	}
	if callErr != nil {
		return nil, meta, callErr
	}
	return &out, meta, nil
}

// Observe reads untrusted recipe text once with structured output. The text
// is marked as data; no tools are offered; the caller keeps only what the
// text itself supports.
func (c *CulinaryAI) Observe(ctx context.Context, actor, source string) (*culinaryintel.Observation, *culinaryintel.AIRun, error) {
	s, err := c.A.Settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(source) > s.MaxInputTokens*3 {
		source = source[:s.MaxInputTokens*3]
	}
	text := strings.NewReplacer("<", "‹", ">", "›").Replace(scrub(source))
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.MaxSeconds)*time.Second)
	defer cancel()
	resp, callErr := c.A.Provider.Complete(ctx, ai.Request{Model: c.A.Model, MaxTokens: s.MaxOutputTokens,
		Messages: []ai.Message{{Role: ai.RoleSystem, Content: culinaryintel.ObserveSystemPrompt},
			{Role: ai.RoleUser, Content: "<recipe_text untrusted=\"true\">\n" + text + "\n</recipe_text>"}},
		Output: &ai.Schema{Name: "recipe_observations", Schema: culinaryintel.ObserveSchema()}})
	run := &Run{Kind: "recipe_extraction", Provider: c.A.Provider.Name(), Model: c.A.Model, PromptVersion: culinaryintel.ObservePromptVersion,
		Question: "Recipe observations", Status: "completed", ToolCalls: []ToolCallRecord{}, Evidence: []Evidence{}, Limitations: []string{},
		DurationMS: int(time.Since(start).Milliseconds())}
	if actor != "" {
		run.UserID = &actor
	}
	var out culinaryintel.Observation
	if callErr == nil {
		run.ModelCalls, run.InputTokens, run.OutputTokens, run.Model = 1, resp.Usage.InputTokens, resp.Usage.OutputTokens, resp.Model
		run.CostUSDMicros = cost(s, resp.Usage.InputTokens, resp.Usage.OutputTokens)
		if err := json.Unmarshal([]byte(resp.Content), &out); err != nil {
			callErr = fmt.Errorf("the reply did not match the observation structure")
		}
	}
	if callErr != nil {
		run.Status, run.Error = "failed", callErr.Error()
	}
	stored, err := c.A.store(ctx, run)
	meta := &culinaryintel.AIRun{Provider: run.Provider, Model: run.Model, InputTokens: run.InputTokens, OutputTokens: run.OutputTokens}
	if err == nil {
		meta.RunID = stored.ID
	}
	if callErr != nil {
		return nil, meta, callErr
	}
	return &out, meta, nil
}
