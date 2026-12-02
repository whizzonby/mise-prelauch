package culinaryintel

import (
	"context"
	"errors"
	"time"

	"mise.tt/api/internal/culinary"
	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/culinaryintel/parse"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/qty"
)

// PriceOverride is a hypothetical price for the simulator.
type PriceOverride struct {
	AmountMinor int64  `json:"amount_minor"`
	PerQuantity string `json:"per_quantity"`
	Unit        string `json:"unit"`
}

// Overrides are simulator assumptions. Every one is hypothetical.
type Overrides struct {
	IngredientPrices      map[string]PriceOverride `json:"ingredient_prices,omitempty"`
	SupplierDiscountBps   *int64                   `json:"supplier_discount_bps,omitempty"`
	YieldServings         *int                     `json:"yield_servings,omitempty"`
	ServingSizeFactorBps  *int64                   `json:"serving_size_factor_bps,omitempty"`
	WasteAllowanceBps     *int64                   `json:"waste_allowance_bps,omitempty"`
	SideDishCostMinor     *int64                   `json:"side_dish_cost_minor,omitempty"`
	PackagingMinor        *int64                   `json:"packaging_minor,omitempty"`
	DeliveryAllocationMinor *int64                 `json:"delivery_allocation_minor,omitempty"`
	LabourMinor           *int64                   `json:"labour_minor,omitempty"`
	SellingPriceMinor     *int64                   `json:"selling_price_minor,omitempty"`
	TargetContributionBps *int64                   `json:"target_contribution_bps,omitempty"`
}

func (o *Overrides) empty() bool {
	return o == nil || (len(o.IngredientPrices) == 0 && o.SupplierDiscountBps == nil && o.YieldServings == nil && o.ServingSizeFactorBps == nil &&
		o.WasteAllowanceBps == nil && o.SideDishCostMinor == nil && o.PackagingMinor == nil && o.DeliveryAllocationMinor == nil &&
		o.LabourMinor == nil && o.SellingPriceMinor == nil && o.TargetContributionBps == nil)
}

// costRun costs versions as of one day with one policy, memoising
// sub-recipes so a shared sub-recipe is costed once.
type costRun struct {
	s        *Service
	q        db.Querier
	conv     *converter
	st       *Settings
	asOf     time.Time
	policy   costing.CostPolicy
	over     *Overrides
	memo     map[string]*costing.Result
	versions map[string]*culinary.Version
	// Every supplier price considered, by ingredient (for savings).
	alternatives map[string][]costing.Price
}

func (s *Service) newRun(ctx context.Context, q db.Querier, asOf time.Time, pol costing.CostPolicy, over *Overrides) (*costRun, error) {
	conv, err := s.converter(ctx, q)
	if err != nil {
		return nil, err
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if over != nil {
		if over.WasteAllowanceBps != nil {
			pol.WasteAllowanceBps = over.WasteAllowanceBps
		}
		if over.SupplierDiscountBps != nil {
			pol.HypotheticalDiscountBps = over.SupplierDiscountBps
		}
	}
	return &costRun{s: s, q: q, conv: conv, st: st, asOf: asOf, policy: pol, over: over, memo: map[string]*costing.Result{},
		versions: map[string]*culinary.Version{}, alternatives: map[string][]costing.Price{}}, nil
}

var errDepth = errors.New("culinaryintel: sub-recipes nest too deeply")

// latestVersion of a recipe (any status).
func (r *costRun) latestVersion(ctx context.Context, recipeID string) (*culinary.Version, error) {
	var vid string
	if err := r.q.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 ORDER BY number DESC LIMIT 1`, recipeID).Scan(&vid); err != nil {
		return nil, notFoundIf(err)
	}
	return r.version(ctx, vid)
}

func (r *costRun) version(ctx context.Context, versionID string) (*culinary.Version, error) {
	if v, ok := r.versions[versionID]; ok {
		return v, nil
	}
	v, err := r.s.Culinary.VersionByID(ctx, r.q, versionID)
	if err != nil {
		return nil, err
	}
	r.versions[versionID] = v
	return v, nil
}

// cost costs one version (top is false for sub-recipes: simulator portion
// and yield overrides apply to the dish being simulated only).
func (r *costRun) cost(ctx context.Context, v *culinary.Version, top bool, depth int) (*costing.Result, error) {
	if depth > 5 {
		return nil, errDepth
	}
	if res, ok := r.memo[v.ID]; ok && !top {
		return res, nil
	}
	in := costing.Input{Name: v.RecipeID, Policy: r.policy, AsOf: r.asOf.Format(time.DateOnly)}
	if v.YieldStated {
		y := v.YieldServings
		in.YieldServings = &y
	}
	if v.YieldQuantity != nil && v.YieldUnit != nil {
		yq := qty.MustParse(*v.YieldQuantity)
		in.YieldQuantity, in.YieldUnit = &yq, *v.YieldUnit
	}
	if top && r.over != nil {
		if r.over.YieldServings != nil {
			in.YieldServings = r.over.YieldServings
		}
		if r.over.ServingSizeFactorBps != nil {
			f := qty.Int(*r.over.ServingSizeFactorBps).Div(qty.Int(10_000))
			in.QuantityFactor = &f
		}
	}
	for _, l := range v.Lines {
		line := costing.Line{Key: l.IngredientID, Name: l.IngredientName, Unit: l.Unit, Optional: l.Optional, Kind: "ingredient"}
		qv := l.Quantity
		line.Quantity = &qv
		if l.YieldPercent != nil {
			y := qty.MustParse(*l.YieldPercent)
			line.YieldPercent = &y
		}
		if parse.IsConsumable(l.IngredientName) {
			line.Kind = "consumable"
		}
		if r.over != nil {
			if o, ok := r.over.IngredientPrices[l.IngredientID]; ok {
				per, err := qty.Parse(o.PerQuantity)
				if err == nil && per.Sign() > 0 && o.AmountMinor >= 0 && r.conv.c.Dimension(o.Unit) != "" {
					line.Price = &costing.Price{Source: "hypothetical", AmountMinor: o.AmountMinor, Currency: "TTD", PerQuantity: per, Unit: o.Unit,
						DiscountIncluded: true, Hypothetic: true, Warnings: []string{"Simulator assumption."}}
				}
			}
		}
		if line.Price == nil {
			p, others, err := r.s.ResolvePrice(ctx, r.q, l.IngredientID, r.asOf, r.st)
			if err != nil {
				return nil, err
			}
			line.Price = p
			r.alternatives[l.IngredientID] = others
		}
		in.Lines = append(in.Lines, line)
	}
	for _, c := range v.Components {
		sv, err := r.latestVersion(ctx, c.SubRecipeID)
		if err != nil {
			return nil, err
		}
		sub, err := r.cost(ctx, sv, false, depth+1)
		if err != nil {
			return nil, err
		}
		in.Subs = append(in.Subs, costing.SubUse{Name: c.SubRecipeName, Quantity: c.Quantity, Unit: c.Unit, Sub: sub})
	}
	res := costing.Cost(in, r.conv)
	if !top {
		r.memo[v.ID] = res
	}
	return res, nil
}
