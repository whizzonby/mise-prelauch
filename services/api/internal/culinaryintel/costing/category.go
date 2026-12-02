package costing

import (
	"fmt"
	"math/big"
	"slices"
	"strings"
)

// Criteria are a subscription category's requirements (stored as JSON on
// commercial_category_criteria). Every field is optional; an unset field is
// not evaluated.
type Criteria struct {
	MaxFoodCostPerPortionMinor *int64   `json:"max_food_cost_per_portion_minor,omitempty"`
	MaxSellingPriceMinor       *int64   `json:"max_selling_price_minor,omitempty"`
	MinContributionBps         *int64   `json:"min_contribution_bps,omitempty"`
	PortionFactorBps           *int64   `json:"portion_factor_bps,omitempty"`
	RequiredDiet               []string `json:"required_diet,omitempty"`
	ExcludedAllergens          []string `json:"excluded_allergens,omitempty"`
	RequiresVerifiedNutrition  bool     `json:"requires_verified_nutrition,omitempty"`
	MinProteinG                *int64   `json:"min_protein_g,omitempty"`
	MaxKitchenPrepMinutes      *int64   `json:"max_kitchen_prep_minutes,omitempty"`
	MaxIngredientLines         *int64   `json:"max_ingredient_lines,omitempty"`
	MinBatchServings           *int64   `json:"min_batch_servings,omitempty"`
	RequiresPricedIngredients  bool     `json:"requires_priced_ingredients,omitempty"`
	RequiresAvailableSupply    bool     `json:"requires_available_supply,omitempty"`
	PackagingRequirement       string   `json:"packaging_requirement,omitempty"`
	DeliveryRequirement        string   `json:"delivery_requirement,omitempty"`
}

// Subject is what is known about a recipe or kit for categorisation.
type Subject struct {
	FoodCostPerPortionMinor *int64
	SellingPriceMinor       *int64
	ContributionBps         *int64
	ContributionIsCeiling   bool
	// diet key → yes / no / unverified (parse.Analysis), plus "declared"
	// tags approved on the version.
	Diet              map[string]string
	DeclaredDiet      []string
	PotentialAllergens []string
	DeclaredAllergens  []string
	NutritionVerified bool
	ProteinG          *float64
	KitchenPrepMinutes *int64
	IngredientLines   int64
	YieldServings     *int64
	UnpricedLines     []string
	UnavailableSupply []string
	OpenBlockers      int64
}

// Reason is one criterion's outcome.
type Reason struct {
	Criterion string `json:"criterion"`
	// pass, fail, conditional, unknown
	Outcome string `json:"outcome"`
	Detail  string `json:"detail"`
}

// Fit is a category result.
type Fit struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	// eligible, conditional, ineligible, insufficient_data
	Status  string   `json:"status"`
	Reasons []Reason `json:"reasons"`
	Summary string   `json:"summary"`
	// CriteriaStatus is the configuration's status (approved, draft, test).
	CriteriaStatus string `json:"criteria_status"`
}

// Classify evaluates one category. A recipe is never classified on cost
// alone: criteria with no non-cost requirement give insufficient_data.
func Classify(key, label, criteriaStatus string, c Criteria, s Subject) Fit {
	f := Fit{Key: key, Label: label, Reasons: []Reason{}, CriteriaStatus: criteriaStatus}
	add := func(crit, outcome, detail string) { f.Reasons = append(f.Reasons, Reason{crit, outcome, detail}) }
	nonCost := 0
	cost := s.FoodCostPerPortionMinor
	if cost != nil && c.PortionFactorBps != nil {
		v := Minor(mulBps(*cost, *c.PortionFactorBps))
		cost = &v
	}
	if c.MaxFoodCostPerPortionMinor != nil {
		switch {
		case cost == nil:
			add("food_cost", "unknown", "Cost per portion is not available (incomplete costing or no yield).")
		case *cost <= *c.MaxFoodCostPerPortionMinor:
			add("food_cost", "pass", fmt.Sprintf("Food cost %s per portion is within %s.", money(*cost), money(*c.MaxFoodCostPerPortionMinor)))
		default:
			add("food_cost", "fail", fmt.Sprintf("Food cost %s per portion is above the %s limit.", money(*cost), money(*c.MaxFoodCostPerPortionMinor)))
		}
	}
	if c.MaxSellingPriceMinor != nil {
		switch {
		case s.SellingPriceMinor == nil:
			add("selling_price", "unknown", "No selling price is available.")
		case *s.SellingPriceMinor <= *c.MaxSellingPriceMinor:
			add("selling_price", "pass", fmt.Sprintf("Estimated price %s is within %s.", money(*s.SellingPriceMinor), money(*c.MaxSellingPriceMinor)))
		default:
			add("selling_price", "fail", fmt.Sprintf("Estimated price %s is above the %s ceiling.", money(*s.SellingPriceMinor), money(*c.MaxSellingPriceMinor)))
		}
	}
	if c.MinContributionBps != nil {
		switch {
		case s.ContributionBps == nil:
			add("contribution", "unknown", "Contribution is not available.")
		case *s.ContributionBps < *c.MinContributionBps:
			add("contribution", "fail", fmt.Sprintf("Contribution %s%% is below %s%%.", pct(*s.ContributionBps), pct(*c.MinContributionBps)))
		case s.ContributionIsCeiling:
			add("contribution", "conditional", fmt.Sprintf("Contribution %s%% meets %s%% before costs that are not configured yet.", pct(*s.ContributionBps), pct(*c.MinContributionBps)))
		default:
			add("contribution", "pass", fmt.Sprintf("Contribution %s%% meets %s%%.", pct(*s.ContributionBps), pct(*c.MinContributionBps)))
		}
	}
	for _, d := range c.RequiredDiet {
		nonCost++
		switch {
		case slices.Contains(s.DeclaredDiet, d):
			add("diet:"+d, "pass", "Approved as "+d+" on the recipe version.")
		case s.Diet[d] == "no":
			add("diet:"+d, "fail", "Not "+d+" as written.")
		case s.Diet[d] == "yes" || s.Diet[d] == "unverified":
			add("diet:"+d, "conditional", "Ingredients suggest it could be "+d+"; needs nutrition approval of the claim.")
		default:
			add("diet:"+d, "unknown", "Dietary suitability is not known.")
		}
	}
	for _, a := range c.ExcludedAllergens {
		nonCost++
		switch {
		case slices.Contains(s.DeclaredAllergens, a) || slices.Contains(s.PotentialAllergens, a):
			add("allergen:"+a, "fail", "Contains or may contain "+a+".")
		default:
			// Absence of a keyword is never "free from".
			add("allergen:"+a, "conditional", "No "+a+" found in the wording; a free-from claim needs nutrition approval and supplier specifications.")
		}
	}
	if c.RequiresVerifiedNutrition {
		nonCost++
		if s.NutritionVerified {
			add("nutrition", "pass", "Nutrition is verified.")
		} else {
			add("nutrition", "conditional", "Nutrition must be verified by a nutritionist before this category.")
		}
	}
	if c.MinProteinG != nil {
		nonCost++
		switch {
		case s.ProteinG == nil || !s.NutritionVerified:
			add("protein", "unknown", "Verified protein per portion is not available.")
		case *s.ProteinG >= float64(*c.MinProteinG):
			add("protein", "pass", fmt.Sprintf("%.1f g protein per portion.", *s.ProteinG))
		default:
			add("protein", "fail", fmt.Sprintf("%.1f g protein per portion, below %d g.", *s.ProteinG, *c.MinProteinG))
		}
	}
	if c.MaxKitchenPrepMinutes != nil {
		nonCost++
		switch {
		case s.KitchenPrepMinutes == nil:
			add("complexity_time", "unknown", "Kitchen preparation time is not stated.")
		case *s.KitchenPrepMinutes <= *c.MaxKitchenPrepMinutes:
			add("complexity_time", "pass", fmt.Sprintf("%d minutes of kitchen preparation.", *s.KitchenPrepMinutes))
		default:
			add("complexity_time", "fail", fmt.Sprintf("%d minutes of kitchen preparation, above %d.", *s.KitchenPrepMinutes, *c.MaxKitchenPrepMinutes))
		}
	}
	if c.MaxIngredientLines != nil {
		nonCost++
		if s.IngredientLines <= *c.MaxIngredientLines {
			add("complexity_lines", "pass", fmt.Sprintf("%d ingredient lines.", s.IngredientLines))
		} else {
			add("complexity_lines", "fail", fmt.Sprintf("%d ingredient lines, above %d.", s.IngredientLines, *c.MaxIngredientLines))
		}
	}
	if c.MinBatchServings != nil {
		nonCost++
		switch {
		case s.YieldServings == nil:
			add("batch_scalability", "unknown", "The batch yield is not stated.")
		case *s.YieldServings >= *c.MinBatchServings:
			add("batch_scalability", "pass", fmt.Sprintf("Batches of %d servings.", *s.YieldServings))
		default:
			add("batch_scalability", "conditional", fmt.Sprintf("Batches of %d servings; production must scale it to at least %d.", *s.YieldServings, *c.MinBatchServings))
		}
	}
	if c.RequiresPricedIngredients {
		nonCost++
		if len(s.UnpricedLines) == 0 {
			add("ingredient_prices", "pass", "Every ingredient has a price on record.")
		} else {
			add("ingredient_prices", "unknown", "No price for: "+strings.Join(s.UnpricedLines, ", ")+".")
		}
	}
	if c.RequiresAvailableSupply {
		nonCost++
		if len(s.UnavailableSupply) == 0 {
			add("availability", "pass", "No ingredient is marked unavailable or seasonal by its suppliers.")
		} else {
			add("availability", "conditional", "Limited, seasonal or unavailable: "+strings.Join(s.UnavailableSupply, ", ")+".")
		}
	}
	if c.PackagingRequirement != "" {
		nonCost++
		add("packaging", "conditional", "Packaging requirement to confirm: "+c.PackagingRequirement)
	}
	if c.DeliveryRequirement != "" {
		nonCost++
		add("delivery", "conditional", "Delivery requirement to confirm: "+c.DeliveryRequirement)
	}
	if s.OpenBlockers > 0 {
		add("validation", "conditional", fmt.Sprintf("%d blocking validation finding(s) are open.", s.OpenBlockers))
	}
	counts := map[string]int{}
	for _, r := range f.Reasons {
		counts[r.Outcome]++
	}
	switch {
	case nonCost == 0:
		f.Status = "insufficient_data"
		f.Summary = "These criteria test cost only; a category is never decided on ingredient cost alone. Add dietary, allergen, portion or production criteria."
	case counts["fail"] > 0:
		f.Status = "ineligible"
		f.Summary = fmt.Sprintf("%d requirement(s) not met.", counts["fail"])
	case counts["unknown"] > 0:
		f.Status = "insufficient_data"
		f.Summary = fmt.Sprintf("%d requirement(s) cannot be checked with the data available.", counts["unknown"])
	case counts["conditional"] > 0:
		f.Status = "conditional"
		f.Summary = fmt.Sprintf("Suitable if %d condition(s) are confirmed.", counts["conditional"])
	default:
		f.Status = "eligible"
		f.Summary = "Every requirement is met."
	}
	return f
}

func mulBps(v, b int64) *big.Rat { return big.NewRat(v*b, 10_000) }
