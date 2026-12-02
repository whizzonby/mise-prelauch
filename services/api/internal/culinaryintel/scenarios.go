package culinaryintel

import (
	"context"
	"encoding/json"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/httpx"
)

// SimulationInput is one simulator request: a recipe or a kit, a policy and
// hypothetical assumptions.
type SimulationInput struct {
	RecipeID  string     `json:"recipe_id"`
	KitID     string     `json:"kit_id"`
	PolicyID  string     `json:"policy_id"`
	Overrides *Overrides `json:"overrides"`
	// Save with this name (optional).
	Name string `json:"name"`
}

// SimulationSide is the baseline or the scenario.
type SimulationSide struct {
	Hypothetical       bool                `json:"hypothetical"`
	BatchMinor         *int64              `json:"batch_minor,omitempty"`
	PerServingMinor    *int64              `json:"per_serving_minor"`
	Complete           bool                `json:"complete"`
	Costing            *costing.Result     `json:"costing,omitempty"`
	Kit                *KitCosting         `json:"kit,omitempty"`
	Commercial         *costing.Commercial `json:"commercial"`
}

// Simulation compares recorded data (baseline) with the assumptions.
type Simulation struct {
	ID         string          `json:"id,omitempty"`
	Name       string          `json:"name,omitempty"`
	Subject    string          `json:"subject"`
	PolicyName string          `json:"policy_name"`
	PolicyNote string          `json:"policy_note"`
	Overrides  *Overrides      `json:"overrides"`
	Baseline   SimulationSide  `json:"baseline"`
	Scenario   SimulationSide  `json:"scenario"`
	Changes    map[string]*int64 `json:"changes"`
	Note       string          `json:"note"`
	CreatedAt  *time.Time      `json:"created_at,omitempty"`
}

// Simulate recalculates a recipe or kit with hypothetical assumptions using
// the same engine as every recorded figure. Saving stores the assumptions
// and the result, labelled as a scenario.
func (s *Service) Simulate(ctx context.Context, p *identity.Principal, in SimulationInput) (*Simulation, error) {
	if (in.RecipeID == "") == (in.KitID == "") {
		return nil, fieldErr("recipe_id", "Simulate a recipe or a kit.")
	}
	if in.Overrides == nil {
		in.Overrides = &Overrides{}
	}
	if err := validOverrides(in.Overrides); err != nil {
		return nil, err
	}
	var pol *PolicyRecord
	var err error
	if in.PolicyID != "" {
		if pol, err = s.policy(ctx, s.pool, in.PolicyID); err != nil {
			return nil, fieldErr("policy_id", "Choose a pricing policy.")
		}
	} else if pol, err = s.ProductionPolicy(ctx, s.pool); err != nil {
		return nil, err
	}
	sim := &Simulation{Overrides: in.Overrides, Changes: map[string]*int64{},
		Note: "The scenario column uses your assumptions; the baseline uses recorded prices and settings. Neither changes a recipe, a price or a menu."}
	if pol != nil {
		sim.PolicyName = pol.Name
		if pol.TestScenario {
			sim.PolicyNote = "Test-scenario policy: analysis only."
		} else if pol.Status != "approved" {
			sim.PolicyNote = "Draft policy: not approved."
		}
	} else {
		sim.PolicyNote = "No pricing policy is approved, so prices and contribution need a policy chosen for the simulation."
	}
	var versionID, kitID string
	now := s.Now()
	if in.RecipeID != "" {
		if !uuidRe.MatchString(in.RecipeID) {
			return nil, httpx.ErrNotFound
		}
		if err := s.pool.QueryRow(ctx, `SELECT v.id, r.name FROM recipe_versions v JOIN recipes r ON r.id = v.recipe_id WHERE v.recipe_id = $1 ORDER BY v.number DESC LIMIT 1`,
			in.RecipeID).Scan(&versionID, &sim.Subject); err != nil {
			return nil, notFoundIf(err)
		}
		base, err := s.assess(ctx, s.pool, versionID, pol, nil, now)
		if err != nil {
			return nil, err
		}
		scen, err := s.assess(ctx, s.pool, versionID, pol, in.Overrides, now)
		if err != nil {
			return nil, err
		}
		sim.Baseline = SimulationSide{BatchMinor: &base.res.BatchMinor, PerServingMinor: base.res.PerServingMinor, Complete: base.res.Complete,
			Costing: base.res, Commercial: base.assess.Commercial}
		sim.Scenario = SimulationSide{Hypothetical: true, BatchMinor: &scen.res.BatchMinor, PerServingMinor: scen.res.PerServingMinor, Complete: scen.res.Complete,
			Costing: scen.res, Commercial: scen.assess.Commercial}
	} else {
		kitID = in.KitID
		base, err := s.CostKit(ctx, in.KitID, in.PolicyID, nil, false, "")
		if err != nil {
			return nil, err
		}
		scen, err := s.CostKit(ctx, in.KitID, in.PolicyID, in.Overrides, false, "")
		if err != nil {
			return nil, err
		}
		sim.Subject = base.Kit.Name
		sim.Baseline = SimulationSide{PerServingMinor: base.FoodPerPortion, Complete: base.Complete, Kit: base, Commercial: base.Commercial}
		sim.Scenario = SimulationSide{Hypothetical: true, PerServingMinor: scen.FoodPerPortion, Complete: scen.Complete, Kit: scen, Commercial: scen.Commercial}
	}
	diff := func(key string, a, b *int64) {
		if a != nil && b != nil {
			d := *b - *a
			sim.Changes[key] = &d
		}
	}
	diff("per_serving_minor", sim.Baseline.PerServingMinor, sim.Scenario.PerServingMinor)
	if sim.Baseline.Commercial != nil && sim.Scenario.Commercial != nil {
		diff("selling_price_minor", sim.Baseline.Commercial.SellingPriceMinor, sim.Scenario.Commercial.SellingPriceMinor)
		diff("contribution_minor", sim.Baseline.Commercial.ContributionMinor, sim.Scenario.Commercial.ContributionMinor)
		diff("contribution_bps", sim.Baseline.Commercial.ContributionBps, sim.Scenario.Commercial.ContributionBps)
	}
	if strings.TrimSpace(in.Name) != "" {
		if !p.Can(identity.PermRecipeCommercialManage) {
			return nil, httpx.NewError(403, "forbidden", "Saving scenarios needs recipe_commercial.manage.")
		}
		name := strings.TrimSpace(in.Name)
		if runes(name) > 100 {
			return nil, fieldErr("name", "Up to 100 characters.")
		}
		over, _ := json.Marshal(in.Overrides)
		res, _ := json.Marshal(sim)
		var created time.Time
		if err := s.pool.QueryRow(ctx, `INSERT INTO recipe_pricing_scenarios (name, version_id, kit_id, policy_id, overrides, result, input_hash, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id, created_at`, name, nilIfEmpty(versionID), nilIfEmpty(kitID), policyID(pol), over, res,
			hashJSON([]any{versionID, kitID, policyID(pol), in.Overrides}), p.UserID).Scan(&sim.ID, &created); err != nil {
			return nil, err
		}
		sim.Name, sim.CreatedAt = name, &created
		if err := auditRecord(ctx, s.pool, p.UserID, "pricing_scenario.saved", "pricing_scenario", sim.ID, nil); err != nil {
			return nil, err
		}
	}
	return sim, nil
}

func validOverrides(o *Overrides) error {
	bad := func(field string) error { return fieldErr("overrides."+field, "Out of range.") }
	rng := func(v *int64, lo, hi int64) bool { return v == nil || (*v >= lo && *v <= hi) }
	switch {
	case !rng(o.SupplierDiscountBps, 0, 9000):
		return bad("supplier_discount_bps")
	case o.YieldServings != nil && (*o.YieldServings < 1 || *o.YieldServings > 500):
		return bad("yield_servings")
	case !rng(o.ServingSizeFactorBps, 1000, 50000):
		return bad("serving_size_factor_bps")
	case !rng(o.WasteAllowanceBps, 0, 5000):
		return bad("waste_allowance_bps")
	case !rng(o.SideDishCostMinor, 0, 10_000_000), !rng(o.PackagingMinor, 0, 10_000_000), !rng(o.DeliveryAllocationMinor, 0, 10_000_000),
		!rng(o.LabourMinor, 0, 10_000_000):
		return bad("costs")
	case !rng(o.SellingPriceMinor, 1, 100_000_000):
		return bad("selling_price_minor")
	case !rng(o.TargetContributionBps, -10000, 9999):
		return bad("target_contribution_bps")
	}
	if len(o.IngredientPrices) > 200 {
		return bad("ingredient_prices")
	}
	for k, v := range o.IngredientPrices {
		if !uuidRe.MatchString(k) || v.AmountMinor < 0 || v.AmountMinor > 100_000_000 {
			return bad("ingredient_prices")
		}
	}
	return nil
}

// ScenarioSummary is a saved scenario in a list.
type ScenarioSummary struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Subject   string          `json:"subject"`
	CreatedAt time.Time       `json:"created_at"`
	Result    json.RawMessage `json:"result"`
}

// Scenarios lists saved scenarios for a recipe or kit (or all).
func (s *Service) Scenarios(ctx context.Context, recipeID, kitID string, ids []string) ([]ScenarioSummary, error) {
	idList := []string{} // never nil: NULL would match nothing
	for _, id := range ids {
		if id = strings.TrimSpace(id); uuidRe.MatchString(id) {
			idList = append(idList, id)
		}
	}
	rows, err := s.pool.Query(ctx, `SELECT sc.id, sc.name, COALESCE(r.name, k.name, ''), sc.created_at, sc.result
		FROM recipe_pricing_scenarios sc
		LEFT JOIN recipe_versions v ON v.id = sc.version_id LEFT JOIN recipes r ON r.id = v.recipe_id LEFT JOIN meal_kits k ON k.id = sc.kit_id
		WHERE ($1 = '' OR v.recipe_id::text = $1) AND ($2 = '' OR sc.kit_id::text = $2) AND (cardinality($3::uuid[]) = 0 OR sc.id = ANY($3::uuid[]))
		ORDER BY sc.created_at DESC LIMIT 100`, recipeID, kitID, idList)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ScenarioSummary])
}

// ---------------------------------------------------------------- plan costing

// MixInput is one meal in a menu mix: a recipe or a kit, and its weight.
type MixInput struct {
	RecipeID string `json:"recipe_id"`
	KitID    string `json:"kit_id"`
	Weight   int64  `json:"weight"`
}

// PlanCostingInput costs a subscription plan with one or more menu mixes.
type PlanCostingInput struct {
	PlanID            string `json:"plan_id"`
	PolicyID          string `json:"policy_id"`
	Meals             int64  `json:"meals"`
	PricePerMealMinor *int64 `json:"price_per_meal_minor"`
	// Volume discount on the price per meal, basis points.
	VolumeDiscountBps        int64        `json:"volume_discount_bps"`
	DeliveryFeeMinor         int64        `json:"delivery_fee_minor"`
	Drops                    int64        `json:"drops"`
	DeliveryCostPerDropMinor *int64       `json:"delivery_cost_per_drop_minor"`
	BoxCostPerDropMinor      *int64       `json:"box_cost_per_drop_minor"`
	PackagingPerMealMinor    *int64       `json:"packaging_per_meal_minor"`
	FoodCostFactorBps        int64        `json:"food_cost_factor_bps"`
	Mixes                    map[string][]MixInput `json:"mixes"`
}

// PlanCosting is the result per mix.
type PlanCosting struct {
	PlanName    string                         `json:"plan_name"`
	BillingNote string                         `json:"billing_note"`
	PriceSource string                         `json:"price_source"`
	Mixes       map[string]*costing.PlanResult `json:"mixes"`
	Excluded    []string                       `json:"excluded"`
	PolicyNote  string                         `json:"policy_note"`
	Assumptions []string                       `json:"assumptions"`
}

// CostPlan costs a plan for each menu mix, never assuming every meal is the
// same average meal: each mix item is a costed recipe or kit.
func (s *Service) CostPlan(ctx context.Context, p *identity.Principal, in PlanCostingInput) (*PlanCosting, error) {
	out := &PlanCosting{Mixes: map[string]*costing.PlanResult{}, Excluded: []string{}, Assumptions: []string{}}
	if len(in.Mixes) == 0 || len(in.Mixes) > 5 {
		return nil, fieldErr("mixes", "Give one to five menu mixes.")
	}
	var pol *PolicyRecord
	var err error
	if in.PolicyID != "" {
		if pol, err = s.policy(ctx, s.pool, in.PolicyID); err != nil {
			return nil, fieldErr("policy_id", "Choose a pricing policy.")
		}
	} else if pol, err = s.ProductionPolicy(ctx, s.pool); err != nil {
		return nil, err
	}
	out.PlanName = "Ad hoc plan"
	out.BillingNote = "Plans bill weekly: monthly figures are four or five billing weeks."
	if in.PlanID != "" {
		if !uuidRe.MatchString(in.PlanID) {
			return nil, httpx.ErrNotFound
		}
		var meals int64
		var price *int64
		var interval string
		if err := s.pool.QueryRow(ctx, `SELECT p.name, p.meals_per_week, p.billing_interval,
			(SELECT pp.amount_minor FROM subscription_plan_prices pp WHERE pp.plan_id = p.id AND pp.effective_from <= now() ORDER BY pp.effective_from DESC LIMIT 1)
			FROM subscription_plans p WHERE p.id = $1`, in.PlanID).Scan(&out.PlanName, &meals, &interval, &price); err != nil {
			return nil, notFoundIf(err)
		}
		out.BillingNote = "This plan bills every " + interval + "; monthly figures are four or five billing cycles."
		if in.Meals == 0 {
			in.Meals = meals
		}
		if in.PricePerMealMinor == nil && price != nil && meals > 0 {
			per := costing.Minor(big.NewRat(*price, meals))
			in.PricePerMealMinor = &per
			out.PriceSource = "The plan's current weekly price ÷ meals per week."
		}
	}
	if in.Meals < 1 || in.Meals > 200 {
		return nil, fieldErr("meals", "Meals per week between 1 and 200.")
	}
	if in.PricePerMealMinor == nil {
		return nil, fieldErr("price_per_meal_minor", "Give the price per meal (the plan has no current price).")
	}
	if out.PriceSource == "" {
		out.PriceSource = "Entered for this costing (hypothetical)."
	}
	if in.Drops < 1 || in.Drops > 7 {
		in.Drops = 1
	}
	if in.FoodCostFactorBps == 0 {
		in.FoodCostFactorBps = 10_000
	}
	price := *in.PricePerMealMinor
	if in.VolumeDiscountBps > 0 {
		price = costing.Minor(new(big.Rat).Mul(big.NewRat(price, 1), big.NewRat(10_000-in.VolumeDiscountBps, 10_000)))
		out.Assumptions = append(out.Assumptions, "Volume discount applied to the price per meal.")
	}
	if in.DeliveryCostPerDropMinor != nil || in.BoxCostPerDropMinor != nil {
		out.Assumptions = append(out.Assumptions, "Delivery and box costs per drop are entered for this costing.")
	}
	cache := map[string]*big.Rat{}
	for name, mix := range in.Mixes {
		var items []costing.MixItem
		for _, m := range mix {
			key := m.RecipeID + m.KitID
			cost, ok := cache[key]
			label := key
			if !ok {
				switch {
				case m.KitID != "":
					k, err := s.CostKit(ctx, m.KitID, in.PolicyID, nil, false, "")
					if err != nil {
						return nil, err
					}
					label = k.Kit.Name
					if k.Complete {
						cost = k.foodExact
					} else {
						out.Excluded = append(out.Excluded, k.Kit.Name+": incomplete kit cost.")
					}
				case m.RecipeID != "":
					if err := s.canSeeRecipe(ctx, p, m.RecipeID); err != nil {
						return nil, err
					}
					var vid string
					if err := s.pool.QueryRow(ctx, `SELECT v.id, r.name FROM recipe_versions v JOIN recipes r ON r.id = v.recipe_id WHERE v.recipe_id = $1 ORDER BY v.number DESC LIMIT 1`,
						m.RecipeID).Scan(&vid, &label); err != nil {
						return nil, notFoundIf(err)
					}
					cp := costing.CostPolicy{}
					if pol != nil {
						cp = pol.CostPolicy()
					}
					run, err := s.newRun(ctx, s.pool, s.Now(), cp, nil)
					if err != nil {
						return nil, err
					}
					v, err := run.version(ctx, vid)
					if err != nil {
						return nil, err
					}
					res, err := run.cost(ctx, v, true, 0)
					if err != nil {
						return nil, err
					}
					if ps := res.PerServingIngredients(); ps != nil && res.Complete {
						cost = ps
					} else {
						out.Excluded = append(out.Excluded, label+": incomplete recipe cost (excluded from the mix).")
					}
				}
				cache[key] = cost
			}
			if cost != nil {
				items = append(items, costing.MixFromExact(label, cost, max(m.Weight, 1)))
			}
		}
		pin := costing.PlanInput{Name: out.PlanName, Meals: in.Meals, PricePerMealMinor: &price, DeliveryFeeMinor: in.DeliveryFeeMinor, Drops: in.Drops,
			DeliveryCostPerDropMinor: in.DeliveryCostPerDropMinor, BoxCostPerDropMinor: in.BoxCostPerDropMinor, PackagingPerMealMinor: in.PackagingPerMealMinor,
			FoodCostFactorBps: in.FoodCostFactorBps, Mix: items}
		if pol != nil {
			pin.Policy = pol.Policy
		}
		out.Mixes[name] = costing.CostPlan(pin)
	}
	if pol == nil {
		out.PolicyNote = "No pricing policy: payment fees and labour are reported as missing."
	} else if pol.TestScenario {
		out.PolicyNote = "Test-scenario policy \"" + pol.Name + "\": analysis only."
	}
	return out, nil
}
