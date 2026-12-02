package culinaryintel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/culinary"
	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/culinaryintel/parse"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/httpx"
	"mise.tt/api/internal/platform/qty"
)

// Assessment is the deterministic part of an evaluation.
type Assessment struct {
	AsOf         string              `json:"as_of"`
	Hypothetical bool                `json:"hypothetical"`
	RecipeName   string              `json:"recipe_name"`
	Analysis     parse.Analysis      `json:"analysis"`
	Findings     FindingCounts       `json:"findings"`
	Costing      *costing.Result     `json:"costing,omitempty"`
	Reliability  *Reliability        `json:"price_reliability,omitempty"`
	Commercial   *costing.Commercial `json:"commercial,omitempty"`
	Categories   []costing.Fit       `json:"categories,omitempty"`
	Suggestions  []Suggestion        `json:"suggestions,omitempty"`
	PolicyNote   string              `json:"policy_note,omitempty"`
	Missing      []string            `json:"missing_information"`
	// Withheld lists the sections removed for the caller's access.
	Withheld []string `json:"withheld,omitempty"`
}

// FindingCounts counts open findings by severity.
type FindingCounts struct {
	Blocker int `json:"blocker"`
	Warning int `json:"warning"`
	Info    int `json:"info"`
}

// Suggestion is a cost-saving opportunity. It is never applied: a chef and
// (for any ingredient change) a nutritionist review it first.
type Suggestion struct {
	Kind                 string   `json:"kind"` // alternative_supplier, bulk_pack, waste, portion, packaging, substitution, seasonal
	Ingredient           string   `json:"ingredient,omitempty"`
	Proposal             string   `json:"proposal"`
	SavingPerBatchMinor  *int64   `json:"estimated_saving_per_batch_minor"`
	SupplierAvailability string   `json:"supplier_availability,omitempty"`
	CulinaryImplications string   `json:"culinary_implications,omitempty"`
	AllergenChanges      []string `json:"allergen_changes,omitempty"`
	RequiredReviews      []string `json:"required_reviews"`
}

// filter removes what the caller may not see.
func (a *Assessment) filter(acc Access) *Assessment {
	out := *a
	if !acc.Costing {
		if out.Costing != nil || out.Reliability != nil || len(out.Suggestions) > 0 {
			out.Withheld = append(out.Withheld, "costing", "price_sources", "suggestions")
		}
		out.Costing, out.Reliability, out.Suggestions = nil, nil, nil
	}
	if !acc.Commercial {
		if out.Commercial != nil || len(out.Categories) > 0 {
			out.Withheld = append(out.Withheld, "commercial", "categories")
		}
		out.Commercial, out.Categories, out.PolicyNote = nil, nil, ""
	}
	return &out
}

// versionRecipe reads a stored version as the rules see a recipe.
func versionRecipe(v *culinary.Version, name string) parse.Recipe {
	r := parse.Recipe{Title: name, TitleRef: "version", Ingredients: []parse.Ingredient{}, Steps: []parse.Step{}}
	for i, l := range v.Lines {
		qv := l.Quantity
		in := parse.Ingredient{Ref: fmt.Sprintf("line %d", i+1), Raw: l.Quantity.String() + " " + l.Unit + " " + l.IngredientName,
			Quantity: &qv, Unit: l.Unit, UnitText: l.Unit, Name: l.IngredientName, Preparation: l.Preparation, Note: l.Note, Optional: l.Optional}
		r.Ingredients = append(r.Ingredients, in)
	}
	for _, c := range v.Components {
		qv := c.Quantity
		r.Ingredients = append(r.Ingredients, parse.Ingredient{Ref: "component", Raw: c.SubRecipeName, Name: c.SubRecipeName, Quantity: &qv,
			Unit: c.Unit, UnitText: c.Unit, SubRecipe: c.SubRecipeName})
	}
	for i, st := range append(append([]string{}, v.PreparationSteps...), v.AssemblySteps...) {
		r.Steps = append(r.Steps, parse.Step{Ref: fmt.Sprintf("step %d", i+1), Text: st})
	}
	if v.YieldStated {
		y := v.YieldServings
		r.YieldServings = &y
	}
	if v.YieldQuantity != nil && v.YieldUnit != nil {
		yq := qty.MustParse(*v.YieldQuantity)
		r.YieldQuantity, r.YieldUnit = &yq, *v.YieldUnit
	}
	r.PrepMinutes = v.KitchenPrepMinutes
	r.CookMinutes = v.CustomerCookMinutes
	return r
}

type built struct {
	v        *culinary.Version
	name     string
	res      *costing.Result
	run      *costRun
	findings []parse.Finding
	ai       []parse.Finding
	assess   *Assessment
	policy   *PolicyRecord
	hash     string
}

// assess computes everything deterministic for one version.
func (s *Service) assess(ctx context.Context, q db.Querier, versionID string, pol *PolicyRecord, over *Overrides, asOf time.Time) (*built, error) {
	cp := costing.CostPolicy{}
	if pol != nil {
		cp = pol.CostPolicy()
	}
	run, err := s.newRun(ctx, q, asOf, cp, over)
	if err != nil {
		return nil, err
	}
	v, err := run.version(ctx, versionID)
	if err != nil {
		return nil, err
	}
	var name string
	if err := q.QueryRow(ctx, `SELECT name FROM recipes WHERE id = $1`, v.RecipeID).Scan(&name); err != nil {
		return nil, err
	}
	res, err := run.cost(ctx, v, true, 0)
	if err != nil {
		return nil, err
	}
	res.Name = name
	b := &built{v: v, name: name, res: res, run: run, policy: pol}
	a := &Assessment{AsOf: day(asOf), Hypothetical: !over.empty(), RecipeName: name, Missing: []string{}}
	// ---- deterministic findings (the version, plus its import if any)
	rec := versionRecipe(v, name)
	a.Analysis = parse.Analyse(rec)
	fs := parse.Validate(rec, parse.Context{Claims: v.DietaryTags})
	var extraction []byte
	var batchID *string
	err = q.QueryRow(ctx, `SELECT extraction, batch_id::text FROM recipe_import_items WHERE version_id = $1 ORDER BY created_at DESC LIMIT 1`, v.ID).
		Scan(&extraction, &batchID)
	if err == nil {
		var src parse.Recipe
		if json.Unmarshal(extraction, &src) == nil && src.Title != "" {
			others := []parse.Recipe{}
			if batchID != nil {
				rows, err := q.Query(ctx, `SELECT extraction FROM recipe_import_items WHERE batch_id = $1 AND version_id IS DISTINCT FROM $2`, *batchID, v.ID)
				if err != nil {
					return nil, err
				}
				for rows.Next() {
					var raw []byte
					var o parse.Recipe
					if rows.Scan(&raw) == nil && json.Unmarshal(raw, &o) == nil {
						others = append(others, o)
					}
				}
				rows.Close()
			}
			fs = mergeFindings(parse.Validate(src, parse.Context{Others: others, Claims: v.DietaryTags}), fs)
			// The source's own analysis is the richer one (all lines, not
			// only those that reached the draft).
			srcA := parse.Analyse(src)
			for k, v := range srcA.Allergens {
				if _, ok := a.Analysis.Allergens[k]; !ok {
					a.Analysis.Allergens[k] = v
				}
			}
			a.Analysis.Diet = mergeDiet(a.Analysis.Diet, srcA.Diet)
		}
	} else if err != pgx.ErrNoRows {
		return nil, err
	}
	fs = mergeFindings(fs, costingFindings(res, v))
	// ---- commercial
	var com *costing.Commercial
	if pol != nil {
		in := costing.CommercialInput{FoodCost: nil, Policy: pol.Policy, Hypothetical: a.Hypothetical}
		if ps := res.PerServingIngredients(); ps != nil && res.Complete {
			in.FoodCost = ps
		} else if ps != nil {
			in.FoodCost = nil
			a.Missing = append(a.Missing, "Food cost per serving is incomplete, so no selling price is recommended.")
		}
		if res.YieldServings != nil && *res.YieldServings > 0 && res.ConsumablesMinor > 0 {
			in.RecipeConsumables = new(big.Rat).Quo(big.NewRat(res.ConsumablesMinor, 1), big.NewRat(int64(*res.YieldServings), 1))
		}
		if over != nil {
			if over.SideDishCostMinor != nil && in.FoodCost != nil {
				in.FoodCost = new(big.Rat).Add(in.FoodCost, big.NewRat(*over.SideDishCostMinor, 1))
			}
			if over.PackagingMinor != nil {
				in.KitPackagingMinor = over.PackagingMinor
			}
			if over.DeliveryAllocationMinor != nil {
				in.KitDeliveryMinor = over.DeliveryAllocationMinor
			}
			if over.LabourMinor != nil {
				in.Policy.LabourMinor = over.LabourMinor
			}
			if over.TargetContributionBps != nil {
				in.Policy.MinContributionBps = over.TargetContributionBps
			}
			in.SellingPriceMinor = over.SellingPriceMinor
		}
		com = costing.Evaluate(in)
		a.Commercial = com
		if pol.TestScenario {
			a.PolicyNote = "Evaluated with \"" + pol.Name + "\", a test scenario: figures are for analysis only, not an approved pricing policy."
		} else if pol.Status != "approved" {
			a.PolicyNote = "Evaluated with \"" + pol.Name + "\", a draft policy that is not approved."
		}
		for _, c := range com.Checks {
			if c.Result == "fail" {
				fs = append(fs, parse.Finding{Code: "commercial_" + c.Key, Fingerprint: "commercial_" + c.Key, Severity: "warning", Category: "pricing",
					Message: c.Label + ": " + c.Detail})
			}
		}
	} else {
		a.PolicyNote = "No pricing policy is approved, so no selling price or contribution is calculated. Choose a draft or test policy to explore."
		a.Missing = append(a.Missing, "Approved pricing policy")
	}
	// ---- categories
	crits, err := s.CategoryCriteria(ctx, q, false)
	if err != nil {
		return nil, err
	}
	subj := s.subject(ctx, q, v, res, com, a.Analysis, fs)
	for _, c := range crits {
		status := c.Status
		if c.TestScenario {
			status = "test_scenario"
		}
		a.Categories = append(a.Categories, costing.Classify(c.Key, c.Label, status, c.Criteria, subj))
	}
	// ---- suggestions
	a.Suggestions, err = s.suggest(ctx, q, run, v, res, a.Analysis)
	if err != nil {
		return nil, err
	}
	rel := reliability(res)
	a.Reliability, a.Costing = &rel, res
	for _, g := range res.Gaps {
		a.Missing = append(a.Missing, g)
	}
	for _, f := range fs {
		switch f.Severity {
		case "blocker":
			a.Findings.Blocker++
		case "warning":
			a.Findings.Warning++
		default:
			a.Findings.Info++
		}
	}
	b.findings, b.assess = fs, a
	b.hash = hashJSON(map[string]any{"version": v.ID, "updated": v.UpdatedAt, "costing": res, "policy": pol, "over": over, "as_of": day(asOf)})
	return b, nil
}

func mergeDiet(a, b map[string]parse.DietResult) map[string]parse.DietResult {
	out := map[string]parse.DietResult{}
	rank := map[string]int{"yes": 0, "unverified": 1, "no": 2}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		if cur, ok := out[k]; !ok || rank[v.Status] > rank[cur.Status] {
			out[k] = v
		}
	}
	return out
}

func mergeFindings(lists ...[]parse.Finding) []parse.Finding {
	var out []parse.Finding
	seen := map[string]bool{}
	for _, l := range lists {
		for _, f := range l {
			if seen[f.Fingerprint] {
				continue
			}
			seen[f.Fingerprint] = true
			out = append(out, f)
		}
	}
	return out
}

// costingFindings turns costing gaps into findings.
func costingFindings(res *costing.Result, v *culinary.Version) []parse.Finding {
	var out []parse.Finding
	add := func(code, sev, cat, subject, msg string) {
		out = append(out, parse.Finding{Code: code, Fingerprint: code + ":" + strings.ToLower(subject), Severity: sev, Category: cat, Subject: subject, Message: msg})
	}
	for _, l := range res.Lines {
		switch l.Status {
		case "no_price":
			add("missing_price", "warning", "pricing", l.Name, "No usable price is on record for "+l.Name+" (no supplier price, receipt or market estimate). It is left out of the cost, not counted as zero.")
		case "unconvertible":
			add("missing_conversion", "warning", "unit", l.Name, l.Name+": "+l.Note)
		}
		if l.Price != nil && l.Price.Expired {
			add("expired_price", "warning", "pricing", l.Name, "The price used for "+l.Name+" expired on "+l.Price.ExpiresOn+".")
		}
		if l.Price != nil && !l.Price.Verified && !l.Price.Hypothetic && l.Status == "ok" {
			add("unverified_price", "info", "pricing", l.Name, l.Name+" is costed from an unverified "+strings.ReplaceAll(l.Price.Source, "_", " ")+".")
		}
		if l.Approximate {
			add("approximate_conversion", "info", "unit", l.Name, l.Name+" is converted with an average (pieces or a named unit); the cost is approximate.")
		}
	}
	for _, sub := range res.Subs {
		switch sub.Status {
		case "no_sub_yield":
			add("missing_sub_recipe_yield", "blocker", "sub_recipe", sub.Name, sub.Name+": "+sub.Note)
		case "sub_incomplete":
			add("sub_recipe_incomplete", "warning", "sub_recipe", sub.Name, "The cost of the sub-recipe "+sub.Name+" is incomplete.")
		}
	}
	if !v.YieldStated {
		add("yield_not_confirmed", "blocker", "yield", "", "The number of servings was not stated in the submission. It must be confirmed before a cost per serving is calculated.")
	}
	return out
}

// subject gathers what categorisation needs.
func (s *Service) subject(ctx context.Context, q db.Querier, v *culinary.Version, res *costing.Result, com *costing.Commercial, an parse.Analysis, fs []parse.Finding) costing.Subject {
	sub := costing.Subject{Diet: map[string]string{}, IngredientLines: int64(len(v.Lines) + len(v.Components)), NutritionVerified: v.Nutrition.Verified}
	if res.Complete && res.PerServingMinor != nil {
		sub.FoodCostPerPortionMinor = res.PerServingIngredientsMinor
	}
	if com != nil {
		sub.SellingPriceMinor, sub.ContributionBps, sub.ContributionIsCeiling = com.SellingPriceMinor, com.ContributionBps, com.ContributionIsCeiling
	}
	for k, d := range an.Diet {
		sub.Diet[k] = d.Status
	}
	if slices.Contains([]string{"approved", "published"}, v.Status) {
		sub.DeclaredDiet = v.DietaryTags
	}
	for k := range an.Allergens {
		sub.PotentialAllergens = append(sub.PotentialAllergens, k)
	}
	sub.DeclaredAllergens = append(append([]string{}, v.Contains...), v.MayContain...)
	sub.DeclaredAllergens = append(sub.DeclaredAllergens, v.IngredientAllergens...)
	if v.Nutrition.ProteinG != nil {
		if f, err := strconv.ParseFloat(*v.Nutrition.ProteinG, 64); err == nil {
			sub.ProteinG = &f
		}
	}
	if v.KitchenPrepMinutes != nil {
		m := int64(*v.KitchenPrepMinutes)
		sub.KitchenPrepMinutes = &m
	}
	if v.YieldStated {
		y := int64(v.YieldServings)
		sub.YieldServings = &y
	}
	for _, l := range res.Lines {
		if l.Status != "ok" {
			sub.UnpricedLines = append(sub.UnpricedLines, l.Name)
		}
	}
	ids := []string{}
	for _, l := range v.Lines {
		ids = append(ids, l.IngredientID)
	}
	if len(ids) > 0 {
		rows, err := q.Query(ctx, `SELECT DISTINCT i.name FROM supplier_products p JOIN ingredients i ON i.id = p.ingredient_id
			WHERE p.ingredient_id = ANY($1::uuid[]) AND p.active AND p.availability IN ('limited', 'seasonal', 'unavailable')
			AND NOT EXISTS (SELECT 1 FROM supplier_products p2 WHERE p2.ingredient_id = p.ingredient_id AND p2.active AND p2.availability = 'available')`, ids)
		if err == nil {
			for rows.Next() {
				var n string
				if rows.Scan(&n) == nil {
					sub.UnavailableSupply = append(sub.UnavailableSupply, n)
				}
			}
			rows.Close()
		}
	}
	for _, f := range fs {
		if f.Severity == "blocker" {
			sub.OpenBlockers++
		}
	}
	return sub
}

// suggest finds cost-saving opportunities from recorded data only.
func (s *Service) suggest(ctx context.Context, q db.Querier, run *costRun, v *culinary.Version, res *costing.Result, an parse.Analysis) ([]Suggestion, error) {
	out := []Suggestion{}
	lineByKey := map[string]culinary.Line{}
	for _, l := range v.Lines {
		lineByKey[l.IngredientID] = l
	}
	// Cheaper approved supplier prices for the same ingredient.
	for _, l := range res.Lines {
		if l.Status != "ok" || l.Price == nil || l.CostMinor == nil {
			continue
		}
		line := lineByKey[l.Key]
		for _, alt := range run.alternatives[l.Key] {
			if alt.Expired {
				continue
			}
			c := costing.Cost(costing.Input{Lines: []costing.Line{{Key: l.Key, Name: l.Name, Quantity: &line.Quantity, Unit: line.Unit,
				YieldPercent: yieldOf(line), Price: &alt}}, Policy: run.policy}, run.conv)
			if len(c.Lines) == 0 || c.Lines[0].CostMinor == nil {
				continue
			}
			saving := *l.CostMinor - *c.Lines[0].CostMinor
			if saving <= 0 {
				continue
			}
			kind := "alternative_supplier"
			if alt.Supplier == l.Price.Supplier {
				kind = "bulk_pack"
			}
			out = append(out, Suggestion{Kind: kind, Ingredient: l.Name, SavingPerBatchMinor: &saving,
				Proposal: fmt.Sprintf("Buy %s from %s (%s %s per %s %s) instead of %s.", l.Name, alt.Supplier, money(alt.AmountMinor),
					alt.Currency, alt.PerQuantity.String(), alt.Unit, describeSource(l.Price)),
				SupplierAvailability: "Approved supplier with a current " + strings.ReplaceAll(alt.Source, "_", " ") + ".",
				RequiredReviews:      []string{"procurement"}})
		}
	}
	// Trim loss.
	for _, l := range v.Lines {
		if l.YieldPercent != nil {
			if y := qty.MustParse(*l.YieldPercent); y.Cmp(qty.Int(85)) < 0 {
				out = append(out, Suggestion{Kind: "waste", Ingredient: l.IngredientName,
					Proposal:        fmt.Sprintf("Only %s%% of %s is usable; review trimming, buying a prepared cut, or using the trim elsewhere.", y.String(), l.IngredientName),
					RequiredReviews: []string{"chef"}})
			}
		}
	}
	// Portion review on a dominant cost driver.
	if len(res.Drivers) > 0 && res.Drivers[0].ShareBps >= 3500 {
		d := res.Drivers[0]
		out = append(out, Suggestion{Kind: "portion", Ingredient: d.Name,
			Proposal:        fmt.Sprintf("%s is %s%% of the batch cost; review its portion before changing the price.", d.Name, pctStr(d.ShareBps)),
			RequiredReviews: []string{"chef", "nutrition"}})
	}
	// Seasonal or limited supply.
	ids := []string{}
	for _, l := range v.Lines {
		ids = append(ids, l.IngredientID)
	}
	if len(ids) > 0 {
		rows, err := q.Query(ctx, `SELECT DISTINCT i.name, p.availability FROM supplier_products p JOIN ingredients i ON i.id = p.ingredient_id
			WHERE p.ingredient_id = ANY($1::uuid[]) AND p.active AND p.availability IN ('seasonal', 'limited')`, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var n, av string
			if rows.Scan(&n, &av) == nil {
				out = append(out, Suggestion{Kind: "seasonal", Ingredient: n, Proposal: fmt.Sprintf("%s is %s with its suppliers: plan the menu around its season or agree volumes ahead.", n, av),
					RequiredReviews: []string{"procurement", "chef"}})
			}
		}
		rows.Close()
	}
	// Substitutions: cheaper catalogue ingredients of the same category that
	// add no allergen and break no declared diet. Suggestions only.
	subs, err := s.substitutions(ctx, q, run, v, res, an)
	if err != nil {
		return nil, err
	}
	out = append(out, subs...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := int64(0), int64(0)
		if out[i].SavingPerBatchMinor != nil {
			a = *out[i].SavingPerBatchMinor
		}
		if out[j].SavingPerBatchMinor != nil {
			b = *out[j].SavingPerBatchMinor
		}
		return a > b
	})
	return out, nil
}

func (s *Service) substitutions(ctx context.Context, q db.Querier, run *costRun, v *culinary.Version, res *costing.Result, an parse.Analysis) ([]Suggestion, error) {
	var out []Suggestion
	lineByKey := map[string]culinary.Line{}
	for _, l := range v.Lines {
		lineByKey[l.IngredientID] = l
	}
	present := map[string]bool{}
	for k := range an.Allergens {
		present[k] = true
	}
	for _, a := range v.IngredientAllergens {
		present[a] = true
	}
	checked := 0
	for _, d := range res.Drivers {
		if checked >= 3 {
			break
		}
		var line *costing.LineResult
		for i := range res.Lines {
			if res.Lines[i].Name == d.Name && res.Lines[i].Status == "ok" {
				line = &res.Lines[i]
			}
		}
		if line == nil {
			continue
		}
		checked++
		src := lineByKey[line.Key]
		rows, err := q.Query(ctx, `SELECT c.id, c.name, c.allergens FROM ingredients c JOIN ingredients o ON o.id = $1
			WHERE c.category = o.category AND c.id <> o.id AND c.active AND c.base_unit = o.base_unit ORDER BY c.name LIMIT 8`, line.Key)
		if err != nil {
			return nil, err
		}
		type cand struct {
			id, name  string
			allergens []string
		}
		var cands []cand
		for rows.Next() {
			var c cand
			if rows.Scan(&c.id, &c.name, &c.allergens) == nil {
				cands = append(cands, c)
			}
		}
		rows.Close()
		for _, c := range cands {
			var added []string
			for _, a := range c.allergens {
				if !present[a] {
					added = append(added, a)
				}
			}
			if len(added) > 0 {
				continue // never add an allergen through a cost suggestion
			}
			if breaksDiet(v.DietaryTags, c.name) {
				continue
			}
			p, _, err := s.ResolvePrice(ctx, q, c.id, run.asOf, run.st)
			if err != nil {
				return nil, err
			}
			if p == nil {
				continue
			}
			alt := costing.Cost(costing.Input{Lines: []costing.Line{{Key: c.id, Name: c.name, Quantity: &src.Quantity, Unit: src.Unit, YieldPercent: yieldOf(src), Price: p}},
				Policy: run.policy}, run.conv)
			if len(alt.Lines) == 0 || alt.Lines[0].CostMinor == nil || line.CostMinor == nil {
				continue
			}
			saving := *line.CostMinor - *alt.Lines[0].CostMinor
			if saving <= 0 {
				continue
			}
			out = append(out, Suggestion{Kind: "substitution", Ingredient: line.Name, SavingPerBatchMinor: &saving,
				Proposal:             fmt.Sprintf("Consider %s in place of %s (same category, same quantity).", c.name, line.Name),
				SupplierAvailability: "Priced from " + describeSource(p) + ".",
				CulinaryImplications: "Flavour, texture and cooking behaviour may differ; the chef must test it.",
				AllergenChanges:      []string{},
				RequiredReviews:      []string{"chef", "nutrition"}})
			break
		}
	}
	return out, nil
}

func breaksDiet(tags []string, name string) bool {
	n := strings.ToLower(name)
	animal := []string{"beef", "pork", "chicken", "turkey", "fish", "lamb", "goat", "shrimp", "ham", "bacon", "gelatin"}
	dairy := []string{"milk", "butter", "cheese", "cream", "yogurt"}
	for _, t := range tags {
		switch t {
		case "vegetarian", "vegan", "pescatarian":
			for _, a := range animal {
				if strings.Contains(n, a) && !(t == "pescatarian" && a == "fish") {
					return true
				}
			}
			if t == "vegan" {
				for _, d := range dairy {
					if strings.Contains(n, d) {
						return true
					}
				}
			}
		case "no-pork":
			if strings.Contains(n, "pork") || strings.Contains(n, "ham") || strings.Contains(n, "bacon") {
				return true
			}
		case "no-beef":
			if strings.Contains(n, "beef") {
				return true
			}
		}
	}
	return false
}

func yieldOf(l culinary.Line) *qty.Q {
	if l.YieldPercent == nil {
		return nil
	}
	y := qty.MustParse(*l.YieldPercent)
	return &y
}

func describeSource(p *costing.Price) string {
	if p == nil {
		return "no price"
	}
	s := strings.ReplaceAll(p.Source, "_", " ")
	if p.Supplier != "" {
		s += " from " + p.Supplier
	}
	return fmt.Sprintf("%s (%s per %s %s)", s, money(p.AmountMinor), p.PerQuantity.String(), p.Unit)
}

func money(minor int64) string { return fmt.Sprintf("TT$%d.%02d", minor/100, abs(minor%100)) }

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func pctStr(bps int64) string { return fmt.Sprintf("%d.%02d", bps/100, abs(bps%100)) }

// ---------------------------------------------------------------- evaluations

// EvalOptions controls one evaluation.
type EvalOptions struct {
	// PolicyID: a specific (draft or test) policy; empty = the approved one.
	PolicyID string `json:"policy_id"`
	// Force a new evaluation even if an identical one exists today.
	Force   bool   `json:"force"`
	BatchID string `json:"-"`
}

// Evaluate evaluates the latest version of a recipe (synchronously). The
// same version, content, policy and day give the same evaluation back.
func (s *Service) Evaluate(ctx context.Context, p *identity.Principal, recipeID string, opt EvalOptions) (*Evaluation, error) {
	if !uuidRe.MatchString(recipeID) {
		return nil, httpx.ErrNotFound
	}
	if err := s.canSeeRecipe(ctx, p, recipeID); err != nil {
		return nil, err
	}
	if opt.PolicyID != "" && !p.Can(identity.PermRecipeCommercialManage) {
		return nil, httpx.NewError(403, "forbidden", "Choosing a pricing policy needs recipe_commercial.manage.")
	}
	var vid string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 ORDER BY number DESC LIMIT 1`, recipeID).Scan(&vid); err != nil {
		return nil, notFoundIf(err)
	}
	id, err := s.evaluateVersion(ctx, p.UserID, vid, opt)
	if err != nil {
		return nil, err
	}
	return s.Evaluation(ctx, p, id)
}

func (s *Service) evaluateVersion(ctx context.Context, actor, versionID string, opt EvalOptions) (string, error) {
	now := s.Now()
	var pol *PolicyRecord
	var err error
	if opt.PolicyID != "" {
		if pol, err = s.policy(ctx, s.pool, opt.PolicyID); err != nil {
			return "", fieldErr("policy_id", "Choose a pricing policy.")
		}
		if pol.Status == "archived" {
			return "", fieldErr("policy_id", "That policy is archived.")
		}
	} else if pol, err = s.ProductionPolicy(ctx, s.pool); err != nil {
		return "", err
	}
	var updated time.Time
	var recipeID string
	if err := s.pool.QueryRow(ctx, `SELECT recipe_id, updated_at FROM recipe_versions WHERE id = $1`, versionID).Scan(&recipeID, &updated); err != nil {
		return "", notFoundIf(err)
	}
	policyKey := "none"
	if pol != nil {
		policyKey = pol.ID + "@" + pol.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	key := strings.Join([]string{versionID, updated.UTC().Format(time.RFC3339Nano), policyKey, day(now)}, "|")
	if opt.Force {
		// A random nonce: the service clock may stand still (tests, replays).
		var nonce [16]byte
		_, _ = rand.Read(nonce[:])
		key += "|force|" + hex.EncodeToString(nonce[:])
	}
	key = hashJSON(key)
	var existing string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM recipe_evaluations WHERE idempotency_key = $1 AND status = 'completed'`, key).Scan(&existing); err == nil {
		return existing, nil
	}
	var id string
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO recipe_evaluations (recipe_id, version_id, batch_id, policy_id, idempotency_key, status, requested_by, started_at, attempts)
			VALUES ($1, $2, $3, $4, $5, 'running', $6, now(), 1)
			ON CONFLICT (idempotency_key) DO UPDATE SET status = 'running', started_at = now(), attempts = recipe_evaluations.attempts + 1, error = ''
			RETURNING id`, recipeID, versionID, nilIfEmpty(opt.BatchID), policyID(pol), key, nilIfEmpty(actor)).Scan(&id); err != nil {
			return err
		}
		b, err := s.assess(ctx, tx, versionID, pol, nil, now)
		if err != nil {
			return err
		}
		var snap string
		raw, _ := json.Marshal(b.res)
		var contrib *int64
		if b.assess.Commercial != nil {
			contrib = b.assess.Commercial.ContributionBps
		}
		if err := tx.QueryRow(ctx, `INSERT INTO recipe_costing_snapshots (recipe_id, version_id, policy_id, reason, input_hash, as_of, complete,
			batch_cost_minor, per_serving_minor, contribution_bps, result, created_by)
			VALUES ($1, $2, $3, 'evaluation', $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
			recipeID, versionID, policyID(pol), b.hash, day(now), b.res.Complete, b.res.BatchMinor, b.res.PerServingMinor, contrib, raw, nilIfEmpty(actor)).Scan(&snap); err != nil {
			return err
		}
		if err := s.saveFindings(ctx, tx, recipeID, versionID, id, "deterministic", b.findings); err != nil {
			return err
		}
		det, _ := json.Marshal(b.assess)
		if _, err := tx.Exec(ctx, `UPDATE recipe_evaluations SET snapshot_id = $2, deterministic = $3, status = 'completed', completed_at = now() WHERE id = $1`,
			id, snap, det); err != nil {
			return err
		}
		return auditRecord(ctx, tx, actor, "recipe_evaluation.completed", "recipe_evaluation", id, map[string]any{"version_id": versionID})
	})
	if err != nil {
		_, _ = s.pool.Exec(ctx, `INSERT INTO recipe_evaluations (recipe_id, version_id, batch_id, policy_id, idempotency_key, status, requested_by, error, attempts)
			VALUES ($1, $2, $3, $4, $5, 'failed', $6, $7, 1)
			ON CONFLICT (idempotency_key) DO UPDATE SET status = 'failed', error = EXCLUDED.error, attempts = recipe_evaluations.attempts + 1`,
			recipeID, versionID, nilIfEmpty(opt.BatchID), policyID(pol), key, nilIfEmpty(actor), truncate(err.Error(), 500))
		return "", err
	}
	// The AI review is advisory and runs after the deterministic result is
	// stored, so a provider failure never loses the evaluation.
	s.reviewWithAI(ctx, actor, id)
	return id, nil
}

func policyID(p *PolicyRecord) *string {
	if p == nil {
		return nil
	}
	return &p.ID
}

func truncate(s string, n int) string {
	if runes(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// saveFindings upserts findings by fingerprint and supersedes open ones that
// no longer apply. Chef responses and reviewer decisions are kept.
func (s *Service) saveFindings(ctx context.Context, tx pgx.Tx, recipeID, versionID, evalID, source string, fs []parse.Finding) error {
	keep := []string{}
	for _, f := range fs {
		detail := map[string]any{}
		for k, v := range f.Detail {
			detail[k] = v
		}
		if len(f.Refs) > 0 {
			detail["refs"] = f.Refs
		}
		if f.Subject != "" {
			detail["subject"] = f.Subject
		}
		raw, _ := json.Marshal(detail)
		fp := truncate(f.Fingerprint, 200)
		keep = append(keep, fp)
		if _, err := tx.Exec(ctx, `INSERT INTO recipe_findings (recipe_id, version_id, evaluation_id, code, fingerprint, severity, source, category, message, detail)
			VALUES ($1, $2, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (version_id, source, fingerprint) DO UPDATE SET evaluation_id = COALESCE(EXCLUDED.evaluation_id, recipe_findings.evaluation_id), severity = EXCLUDED.severity,
			  category = EXCLUDED.category, message = EXCLUDED.message, detail = EXCLUDED.detail, updated_at = now(),
			  status = CASE WHEN recipe_findings.status = 'superseded' THEN 'open' ELSE recipe_findings.status END`,
			recipeID, versionID, evalID, f.Code, fp, f.Severity, source, f.Category, truncate(f.Message, 1000), raw); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE recipe_findings SET status = 'superseded', updated_at = now()
		WHERE version_id = $1 AND source = $2 AND status IN ('open', 'responded') AND NOT (fingerprint = ANY($3::text[]))`, versionID, source, keep)
	return err
}
