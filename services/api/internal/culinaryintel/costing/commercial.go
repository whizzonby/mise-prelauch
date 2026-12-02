package costing

import (
	"fmt"
	"math/big"
)

// Policy is a commercial pricing policy. A nil figure is "not configured":
// the cost it stands for is reported as missing, never as zero.
type Policy struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	TestScenario bool  `json:"is_test_scenario"`
	// excluded, included or undecided.
	VATTreatment           string `json:"vat_treatment"`
	VATBps                 *int64 `json:"vat_bps"`
	TargetFoodCostBps      *int64 `json:"target_food_cost_bps"`
	TargetFoodPackagingBps *int64 `json:"target_food_packaging_bps"`
	MinContributionBps     *int64 `json:"min_contribution_bps"`
	MinContributionMinor   *int64 `json:"min_contribution_minor"`
	TargetPriceMinor       *int64 `json:"target_price_minor"`
	MaxIngredientCostMinor *int64 `json:"max_ingredient_cost_minor"`
	// Per portion.
	PackagingMinor          *int64 `json:"packaging_minor"`
	LabourMinor             *int64 `json:"labour_minor"`
	ConsumablesMinor        *int64 `json:"consumables_minor"`
	OtherDirectMinor        *int64 `json:"other_direct_minor"`
	DeliveryAllocationMinor *int64 `json:"delivery_allocation_minor"`
	PaymentFeeBps           *int64 `json:"payment_fee_bps"`
	PaymentFeeFixedMinor    *int64 `json:"payment_fee_fixed_minor"`
	WasteAllowanceBps       *int64 `json:"waste_allowance_bps"`
	RetailDiscountBps       *int64 `json:"retail_discount_bps"`
	PriceRoundingMinor      *int64 `json:"price_rounding_minor"`
}

// CostPolicy is the ingredient-cost part of the policy.
func (p Policy) CostPolicy() CostPolicy {
	return CostPolicy{WasteAllowanceBps: p.WasteAllowanceBps, RetailDiscountBps: p.RetailDiscountBps}
}

// Component is one cost in (or missing from) the contribution scope.
type Component struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	AmountMinor *int64 `json:"amount_minor"`
	// included, missing, not_applicable, excluded_from_scope
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
	amount *big.Rat
}

// PriceRecommendation is a selling price derived from one target.
type PriceRecommendation struct {
	Basis        string `json:"basis"`
	Label        string `json:"label"`
	ExactMinor   *int64 `json:"exact_minor"`
	RoundedMinor *int64 `json:"rounded_minor"`
	Note         string `json:"note"`
}

// CommercialInput is one portion to price.
type CommercialInput struct {
	// Food cost of one portion (exact), from Cost or a kit. nil = unknown.
	FoodCost *big.Rat
	// Production consumables per portion from the recipe (wood chips),
	// added to any policy consumables.
	RecipeConsumables *big.Rat
	// The selling price to evaluate; nil = use the recommendation.
	SellingPriceMinor *int64
	// Packaging or delivery set by a meal kit override the policy's.
	KitPackagingMinor  *int64
	KitDeliveryMinor   *int64
	KitRecipeCardMinor *int64
	Policy             Policy
	// Hypothetical marks a simulator run.
	Hypothetical bool
}

// Commercial is the price and contribution of one portion.
type Commercial struct {
	Currency        string                `json:"currency"`
	Hypothetical    bool                  `json:"hypothetical"`
	PolicyName      string                `json:"policy_name"`
	PolicyStatus    string                `json:"policy_status"`
	TestScenario    bool                  `json:"is_test_scenario"`
	FoodCostMinor   *int64                `json:"food_cost_minor"`
	Recommendations []PriceRecommendation `json:"recommendations"`
	// The price evaluated and where it came from (given, target_price, or a
	// recommendation basis).
	SellingPriceMinor  *int64 `json:"selling_price_minor"`
	SellingPriceSource string `json:"selling_price_source"`
	// Net sales = the selling price without VAT (the revenue denominator).
	NetSalesMinor *int64      `json:"net_sales_minor"`
	Components    []Component `json:"components"`
	// Food and packaging as shares of net sales.
	FoodCostBps          *int64 `json:"food_cost_bps"`
	FoodPackagingCostBps *int64 `json:"food_packaging_cost_bps"`
	DirectVariableMinor  *int64 `json:"direct_variable_minor"`
	ContributionMinor    *int64 `json:"contribution_minor"`
	ContributionBps      *int64 `json:"contribution_bps"`
	// Contribution leaves out missing costs, so it is overstated by an
	// unknown amount when coverage is incomplete.
	CoverageComplete     bool     `json:"coverage_complete"`
	ContributionIsCeiling bool    `json:"contribution_is_upper_bound"`
	Missing              []string `json:"missing"`
	GrossMarginMinor     *int64   `json:"estimated_gross_margin_minor"`
	GrossMarginNote      string   `json:"estimated_gross_margin_note"`
	OperatingResultNote  string   `json:"operating_result_note"`
	Checks               []Check  `json:"checks"`
	Definitions          []string `json:"definitions"`
}

// Check is a policy threshold test.
type Check struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Result string `json:"result"` // pass, fail, unknown
	Detail string `json:"detail"`
}

func ptrRat(v *int64) *big.Rat {
	if v == nil {
		return nil
	}
	return big.NewRat(*v, 1)
}

func one() *big.Rat { return big.NewRat(1, 1) }

// Round rounds a price to a multiple of unit minor units, half away from zero.
func Round(price *big.Rat, unit int64) int64 {
	if unit <= 1 {
		return Minor(price)
	}
	steps := new(big.Rat).Quo(price, big.NewRat(unit, 1))
	return Minor(steps) * unit
}

// Evaluate prices one portion and computes its contribution.
func Evaluate(in CommercialInput) *Commercial {
	p := in.Policy
	c := &Commercial{Currency: "TTD", Hypothetical: in.Hypothetical, PolicyName: p.Name, PolicyStatus: p.Status, TestScenario: p.TestScenario,
		Recommendations: []PriceRecommendation{}, Components: []Component{}, Missing: []string{}, Checks: []Check{},
		Definitions: []string{
			"Net sales: the selling price excluding VAT. Every percentage on this page uses net sales as its denominator.",
			"Direct variable costs: food, packaging, production consumables, direct labour, payment processing and the delivery allocation, per portion.",
			"Contribution: net sales minus direct variable costs. It is not profit: fixed costs, marketing, platform, CARIRI and other overheads are outside its scope.",
		}}
	c.FoodCostMinor = minorPtr(in.FoodCost)
	packaging := p.PackagingMinor
	if in.KitPackagingMinor != nil {
		packaging = in.KitPackagingMinor
	}
	delivery := p.DeliveryAllocationMinor
	if in.KitDeliveryMinor != nil {
		delivery = in.KitDeliveryMinor
	}
	// ---- price recommendations (cost-plus targets)
	round := int64(1)
	if p.PriceRoundingMinor != nil && *p.PriceRoundingMinor > 0 {
		round = *p.PriceRoundingMinor
	}
	vatFactor := one() // gross = net × vatFactor
	vatKnown := p.VATTreatment == "excluded" || (p.VATBps != nil && p.VATTreatment == "included")
	if p.VATTreatment == "included" && p.VATBps != nil {
		vatFactor = new(big.Rat).Add(one(), bps(*p.VATBps))
	}
	addRec := func(basis, label string, net *big.Rat, note string) {
		if net == nil || net.Sign() <= 0 {
			c.Recommendations = append(c.Recommendations, PriceRecommendation{Basis: basis, Label: label, Note: note})
			return
		}
		gross := new(big.Rat).Mul(net, vatFactor)
		r := Round(gross, round)
		c.Recommendations = append(c.Recommendations, PriceRecommendation{Basis: basis, Label: label, ExactMinor: minorPtr(gross), RoundedMinor: &r, Note: note})
	}
	if in.FoodCost != nil {
		if p.TargetFoodPackagingBps != nil {
			if packaging == nil {
				addRec("target_food_packaging", "Food + packaging target", nil, "Packaging cost is not configured.")
			} else {
				n := new(big.Rat).Add(in.FoodCost, big.NewRat(*packaging, 1))
				addRec("target_food_packaging", fmt.Sprintf("Food + packaging at %s%% of net sales", pct(*p.TargetFoodPackagingBps)),
					n.Quo(n, bps(*p.TargetFoodPackagingBps)), "(food + packaging) ÷ target share")
			}
		}
		if p.TargetFoodCostBps != nil {
			n := new(big.Rat).Quo(in.FoodCost, bps(*p.TargetFoodCostBps))
			addRec("target_food_cost", fmt.Sprintf("Food cost at %s%% of net sales", pct(*p.TargetFoodCostBps)), n, "food ÷ target share")
		}
	}
	// ---- components
	type comp struct {
		key, label string
		v          *big.Rat
		note       string
		required   bool
	}
	var consumables *big.Rat
	if in.RecipeConsumables != nil || p.ConsumablesMinor != nil {
		consumables = new(big.Rat)
		if in.RecipeConsumables != nil {
			consumables.Add(consumables, in.RecipeConsumables)
		}
		if p.ConsumablesMinor != nil {
			consumables.Add(consumables, big.NewRat(*p.ConsumablesMinor, 1))
		}
	}
	fixed := []comp{
		{"food", "Food (ingredients, landed)", in.FoodCost, "", true},
		{"packaging", "Packaging", ptrRat(packaging), "", true},
		{"consumables", "Production consumables", consumables, "", false},
		{"labour", "Direct labour", ptrRat(p.LabourMinor), "", true},
		{"delivery", "Delivery allocation", ptrRat(delivery), "", true},
		{"other_direct", "Other approved direct costs", ptrRat(p.OtherDirectMinor), "", false},
	}
	if in.KitRecipeCardMinor != nil {
		fixed = append(fixed, comp{"recipe_card", "Recipe card", ptrRat(in.KitRecipeCardMinor), "", false})
	}
	costs := new(big.Rat)
	for _, f := range fixed {
		cp := Component{Key: f.key, Label: f.label}
		switch {
		case f.v != nil:
			cp.Status, cp.amount, cp.AmountMinor = "included", f.v, minorPtr(f.v)
			costs.Add(costs, f.v)
		case f.required:
			cp.Status, cp.Note = "missing", "Not configured: left out of the totals, not treated as zero."
			c.Missing = append(c.Missing, f.label)
		default:
			cp.Status = "not_applicable"
		}
		c.Components = append(c.Components, cp)
	}
	feeKnown := p.PaymentFeeBps != nil
	// Contribution-target recommendation: solve net − costs − fees = target.
	if in.FoodCost != nil && feeKnown && vatKnown {
		feeShare := new(big.Rat).Mul(bps(*p.PaymentFeeBps), vatFactor) // fee as a share of net
		fixedFee := new(big.Rat)
		if p.PaymentFeeFixedMinor != nil {
			fixedFee = big.NewRat(*p.PaymentFeeFixedMinor, 1)
		}
		base := new(big.Rat).Add(costs, fixedFee)
		note := "Solved so that contribution meets the target after the costs that are configured."
		if len(c.Missing) > 0 {
			note += " Missing costs are not covered."
		}
		if p.MinContributionBps != nil {
			den := new(big.Rat).Sub(new(big.Rat).Sub(one(), bps(*p.MinContributionBps)), feeShare)
			if den.Sign() > 0 {
				addRec("min_contribution_margin", fmt.Sprintf("Contribution margin of %s%%", pct(*p.MinContributionBps)), new(big.Rat).Quo(base, den), note)
			} else {
				addRec("min_contribution_margin", "Contribution margin target", nil, "The target leaves nothing for costs.")
			}
		}
		if p.MinContributionMinor != nil {
			den := new(big.Rat).Sub(one(), feeShare)
			addRec("min_contribution_amount", fmt.Sprintf("Contribution of %s per portion", money(*p.MinContributionMinor)),
				new(big.Rat).Quo(new(big.Rat).Add(base, big.NewRat(*p.MinContributionMinor, 1)), den), note)
		}
	}
	// ---- the price evaluated
	switch {
	case in.SellingPriceMinor != nil:
		c.SellingPriceMinor, c.SellingPriceSource = in.SellingPriceMinor, "given"
	case p.TargetPriceMinor != nil:
		c.SellingPriceMinor, c.SellingPriceSource = p.TargetPriceMinor, "target_price"
	default:
		for _, r := range c.Recommendations {
			if r.RoundedMinor != nil {
				c.SellingPriceMinor, c.SellingPriceSource = r.RoundedMinor, r.Basis
				break
			}
		}
	}
	if c.SellingPriceMinor == nil {
		c.Missing = append(c.Missing, "Selling price")
		c.finish(p, in)
		return c
	}
	gross := big.NewRat(*c.SellingPriceMinor, 1)
	net := new(big.Rat).Quo(gross, vatFactor)
	if !vatKnown {
		c.Missing = append(c.Missing, "VAT treatment (net sales assume the price excludes VAT)")
	}
	c.NetSalesMinor = minorPtr(net)
	// Payment fees on the gross charge.
	feeComp := Component{Key: "payment_fees", Label: "Payment processing"}
	if feeKnown {
		fee := new(big.Rat).Mul(gross, bps(*p.PaymentFeeBps))
		if p.PaymentFeeFixedMinor != nil {
			fee.Add(fee, big.NewRat(*p.PaymentFeeFixedMinor, 1))
		}
		feeComp.Status, feeComp.amount, feeComp.AmountMinor = "included", fee, minorPtr(fee)
		costs.Add(costs, fee)
	} else {
		feeComp.Status, feeComp.Note = "missing", "Not configured: left out of the totals, not treated as zero."
		c.Missing = append(c.Missing, feeComp.Label)
	}
	c.Components = append(c.Components, feeComp)
	for _, k := range []struct{ key, label string }{{"marketing", "Marketing"}, {"cariri", "CARIRI and certification fees"},
		{"platform", "Platform and software"}, {"overheads", "Fixed overheads"}} {
		c.Components = append(c.Components, Component{Key: k.key, Label: k.label, Status: "excluded_from_scope",
			Note: "Outside contribution by definition; needed for an operating result."})
	}
	if net.Sign() > 0 {
		if in.FoodCost != nil {
			c.FoodCostBps = minorPtr(new(big.Rat).Mul(new(big.Rat).Quo(in.FoodCost, net), big.NewRat(10_000, 1)))
			if packaging != nil {
				fp := new(big.Rat).Add(in.FoodCost, big.NewRat(*packaging, 1))
				c.FoodPackagingCostBps = minorPtr(fp.Mul(fp.Quo(fp, net), big.NewRat(10_000, 1)))
			}
		}
		if in.FoodCost != nil {
			c.DirectVariableMinor = minorPtr(costs)
			contrib := new(big.Rat).Sub(net, costs)
			c.ContributionMinor = minorPtr(contrib)
			c.ContributionBps = minorPtr(new(big.Rat).Mul(new(big.Rat).Quo(contrib, net), big.NewRat(10_000, 1)))
			if p.LabourMinor != nil && packaging != nil {
				gm := new(big.Rat).Sub(net, in.FoodCost)
				gm.Sub(gm, big.NewRat(*packaging, 1))
				gm.Sub(gm, big.NewRat(*p.LabourMinor, 1))
				if consumables != nil {
					gm.Sub(gm, consumables)
				}
				c.GrossMarginMinor = minorPtr(gm)
				c.GrossMarginNote = "Net sales minus food, packaging, consumables and direct labour."
			} else {
				c.GrossMarginNote = "Not available: direct labour or packaging is not configured."
			}
		}
	}
	c.finish(p, in)
	return c
}

func (c *Commercial) finish(p Policy, in CommercialInput) {
	if in.FoodCost == nil {
		c.Missing = append([]string{"Food cost (incomplete recipe costing)"}, c.Missing...)
	}
	c.CoverageComplete = len(c.Missing) == 0
	c.ContributionIsCeiling = !c.CoverageComplete && c.ContributionMinor != nil
	c.OperatingResultNote = "Not estimated: no approved allocation of fixed costs, marketing and overheads per portion exists."
	check := func(key, label string, ok *bool, detail string) {
		r := "unknown"
		if ok != nil {
			if *ok {
				r = "pass"
			} else {
				r = "fail"
			}
		}
		c.Checks = append(c.Checks, Check{Key: key, Label: label, Result: r, Detail: detail})
	}
	if p.MaxIngredientCostMinor != nil {
		var ok *bool
		d := "Food cost unknown."
		if c.FoodCostMinor != nil {
			v := *c.FoodCostMinor <= *p.MaxIngredientCostMinor
			ok, d = &v, fmt.Sprintf("%s against a maximum of %s.", money(*c.FoodCostMinor), money(*p.MaxIngredientCostMinor))
		}
		check("max_ingredient_cost", "Ingredient cost ceiling", ok, d)
	}
	if p.MinContributionBps != nil {
		var ok *bool
		d := "Contribution unknown."
		if c.ContributionBps != nil {
			v := *c.ContributionBps >= *p.MinContributionBps
			ok, d = &v, fmt.Sprintf("%s%% against a minimum of %s%%.", pct(*c.ContributionBps), pct(*p.MinContributionBps))
			if c.ContributionIsCeiling {
				d += " Some costs are missing, so the real margin is lower."
				if v {
					ok = nil
				}
			}
		}
		check("min_contribution_margin", "Minimum contribution margin", ok, d)
	}
	if p.TargetFoodPackagingBps != nil {
		var ok *bool
		d := "Not available."
		if c.FoodPackagingCostBps != nil {
			v := *c.FoodPackagingCostBps <= *p.TargetFoodPackagingBps
			ok, d = &v, fmt.Sprintf("%s%% of net sales against a target of %s%%.", pct(*c.FoodPackagingCostBps), pct(*p.TargetFoodPackagingBps))
		}
		check("target_food_packaging", "Food + packaging target", ok, d)
	}
}

func money(minor int64) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return fmt.Sprintf("%sTT$%d.%02d", sign, minor/100, minor%100)
}
