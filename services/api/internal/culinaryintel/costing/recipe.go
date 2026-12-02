// Package costing is the authoritative, deterministic cost and price
// arithmetic for recipes, meal kits and subscription plans. Everything is
// exact (math/big.Rat); money leaves this package as integer minor units
// (cents), rounded once, half away from zero, per reported figure. Missing
// data is reported as missing (nil and a status), never as zero. No language
// model does any of this arithmetic.
package costing

import (
	"errors"
	"fmt"
	"math/big"

	"mise.tt/api/internal/platform/qty"
)

// Price is a resolved price for one ingredient: AmountMinor buys PerQuantity
// of Unit.
type Price struct {
	// contract, quotation, price_list, receipt, market_estimate, reference,
	// or hypothetical (a simulator override).
	Source      string `json:"source"`
	Ref         string `json:"ref,omitempty"`
	Supplier    string `json:"supplier,omitempty"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	PerQuantity qty.Q  `json:"per_quantity"`
	Unit        string `json:"unit"`
	// Dates as YYYY-MM-DD.
	EffectiveFrom string `json:"effective_from,omitempty"`
	ExpiresOn     string `json:"expires_on,omitempty"`
	Verified      bool   `json:"verified"`
	Expired       bool   `json:"expired"`
	// The amount is already net of purchasing discounts.
	DiscountIncluded bool `json:"discount_included"`
	// A shelf (retail) price; only these may take a policy retail discount.
	Retail     bool     `json:"retail"`
	Warnings   []string `json:"warnings,omitempty"`
	Hypothetic bool     `json:"hypothetical,omitempty"`
}

// Converter converts an ingredient quantity between units. It must never
// turn volume into mass without an ingredient-specific rule.
type Converter interface {
	Convert(key string, amount qty.Q, from, to string) (qty.Q, bool, error)
}

// ErrNoConversion is returned by converters for unrelated units.
var ErrNoConversion = errors.New("costing: no conversion between these units")

// Line is one ingredient (or consumable) line of a batch.
type Line struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// Net quantity as used; nil = not given.
	Quantity *qty.Q `json:"quantity"`
	Unit     string `json:"unit"`
	// Usable share after trimming or cooking loss, percent (e.g. 85). nil =
	// no measured loss.
	YieldPercent *qty.Q `json:"yield_percent,omitempty"`
	Optional     bool   `json:"optional,omitempty"`
	// ingredient or consumable (a production consumable such as wood chips).
	Kind  string `json:"kind"`
	Price *Price `json:"price"`
}

// SubUse is a sub-recipe used by a batch.
type SubUse struct {
	Name     string  `json:"name"`
	Quantity qty.Q   `json:"quantity"`
	Unit     string  `json:"unit"` // the sub-recipe's yield unit (convertible), batch, or portion
	Sub      *Result `json:"-"`
}

// Policy is the part of a pricing policy that affects ingredient cost.
type CostPolicy struct {
	// Cost uplift for lines without a measured yield, basis points.
	WasteAllowanceBps *int64 `json:"waste_allowance_bps"`
	// Discount on retail market estimates only, basis points.
	RetailDiscountBps *int64 `json:"retail_discount_bps"`
	// Simulator only: a hypothetical discount on every price.
	HypotheticalDiscountBps *int64 `json:"hypothetical_discount_bps,omitempty"`
}

// Input is one batch to cost.
type Input struct {
	Name          string `json:"name"`
	YieldServings *int   `json:"yield_servings"`
	// Batch yield as a quantity (sub-recipes).
	YieldQuantity *qty.Q     `json:"yield_quantity,omitempty"`
	YieldUnit     string     `json:"yield_unit,omitempty"`
	Lines         []Line     `json:"lines"`
	Subs          []SubUse   `json:"subs"`
	Policy        CostPolicy `json:"policy"`
	// Prices dated after AsOf, or expired by it, are flagged.
	AsOf string `json:"as_of"`
	// Simulator only: scales every quantity (a portion-size change).
	QuantityFactor *qty.Q `json:"quantity_factor,omitempty"`
}

// LineResult is a costed line.
type LineResult struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	// ok, no_quantity, no_price, unconvertible, no_sub_yield, sub_incomplete
	Status           string   `json:"status"`
	NetQuantity      *string  `json:"net_quantity"`
	PurchaseQuantity *string  `json:"purchase_quantity"`
	Unit             string   `json:"unit"`
	PriceQuantity    *string  `json:"price_quantity"`
	PriceUnit        string   `json:"price_unit,omitempty"`
	Approximate      bool     `json:"approximate"`
	Price            *Price   `json:"price,omitempty"`
	CostMinor        *int64   `json:"cost_minor"`
	Factors          []string `json:"factors"`
	Note             string   `json:"note,omitempty"`
	cost             *big.Rat
}

// Result is a costed batch.
type Result struct {
	Name          string       `json:"name"`
	Currency      string       `json:"currency"`
	Lines         []LineResult `json:"lines"`
	Subs          []LineResult `json:"sub_recipes"`
	YieldServings *int         `json:"yield_servings"`
	// Batch totals over the lines that could be costed.
	IngredientsMinor int64 `json:"ingredients_minor"`
	ConsumablesMinor int64 `json:"consumables_minor"`
	BatchMinor       int64 `json:"batch_minor"`
	// nil when the yield is unknown.
	PerServingMinor            *int64   `json:"per_serving_minor"`
	PerServingIngredientsMinor *int64   `json:"per_serving_ingredients_minor"`
	Complete                   bool     `json:"complete"`
	Gaps                       []string `json:"gaps"`
	// Largest cost drivers first.
	Drivers []Driver `json:"drivers"`

	batch, ingredients, consumables *big.Rat
	yieldQty                        *qty.Q
	yieldUnit                       string
}

// Driver is a line's share of the batch cost.
type Driver struct {
	Name      string `json:"name"`
	CostMinor int64  `json:"cost_minor"`
	ShareBps  int64  `json:"share_bps"`
}

// Batch is the exact batch cost (for parents and plan costing).
func (r *Result) Batch() *big.Rat { return new(big.Rat).Set(r.batch) }

// PerServing is the exact cost per serving, or nil.
func (r *Result) PerServing() *big.Rat {
	if r.YieldServings == nil || *r.YieldServings <= 0 {
		return nil
	}
	return new(big.Rat).Quo(r.batch, big.NewRat(int64(*r.YieldServings), 1))
}

// PerServingIngredients is ingredient cost per serving (no consumables), or nil.
func (r *Result) PerServingIngredients() *big.Rat {
	if r.YieldServings == nil || *r.YieldServings <= 0 {
		return nil
	}
	return new(big.Rat).Quo(r.ingredients, big.NewRat(int64(*r.YieldServings), 1))
}

func q(v qty.Q) *big.Rat { return v.Rat() }

// Minor rounds an exact amount of minor units, half away from zero.
func Minor(r *big.Rat) int64 {
	if r == nil {
		return 0
	}
	n := new(big.Int).Set(r.Num())
	d := r.Denom()
	neg := n.Sign() < 0
	n.Abs(n)
	n.Mul(n, big.NewInt(2))
	n.Add(n, d)
	d2 := new(big.Int).Mul(d, big.NewInt(2))
	n.Quo(n, d2)
	if neg {
		n.Neg(n)
	}
	return n.Int64()
}

func minorPtr(r *big.Rat) *int64 {
	if r == nil {
		return nil
	}
	v := Minor(r)
	return &v
}

func bps(v int64) *big.Rat { return big.NewRat(v, 10_000) }

func str(v qty.Q) *string { s := v.String(); return &s }

func ratStr(r *big.Rat) *string { s := qty.FromRat(r).String(); return &s }

// Cost costs one batch.
func Cost(in Input, conv Converter) *Result {
	res := &Result{Name: in.Name, Currency: "TTD", Lines: []LineResult{}, Subs: []LineResult{}, Complete: true, Gaps: []string{},
		YieldServings: in.YieldServings, batch: new(big.Rat), ingredients: new(big.Rat), consumables: new(big.Rat),
		yieldQty: in.YieldQuantity, yieldUnit: in.YieldUnit, Drivers: []Driver{}}
	gap := func(s string) {
		res.Complete = false
		res.Gaps = append(res.Gaps, s)
	}
	for _, l := range in.Lines {
		lr := LineResult{Key: l.Key, Name: l.Name, Kind: l.Kind, Unit: l.Unit, Factors: []string{}}
		if lr.Kind == "" {
			lr.Kind = "ingredient"
		}
		switch {
		case l.Quantity == nil:
			lr.Status = "no_quantity"
			gap(l.Name + ": no quantity.")
		case l.Price == nil:
			lr.NetQuantity = str(*l.Quantity)
			lr.Status = "no_price"
			gap(l.Name + ": no price on record.")
		default:
			lr.NetQuantity = str(*l.Quantity)
			purchase := q(*l.Quantity)
			if in.QuantityFactor != nil {
				purchase.Mul(purchase, q(*in.QuantityFactor))
				lr.Factors = append(lr.Factors, "portion_factor "+in.QuantityFactor.String())
			}
			if l.YieldPercent != nil && l.YieldPercent.Sign() > 0 {
				// Buy more than is used: net ÷ usable share.
				purchase.Quo(purchase, new(big.Rat).Quo(q(*l.YieldPercent), big.NewRat(100, 1)))
				lr.Factors = append(lr.Factors, "trim_yield "+l.YieldPercent.String()+"%")
			}
			lr.PurchaseQuantity = ratStr(purchase)
			pq := qty.FromRat(purchase)
			converted, approx, err := pq, false, error(nil)
			if l.Unit != l.Price.Unit {
				converted, approx, err = conv.Convert(l.Key, pq, l.Unit, l.Price.Unit)
			}
			if err != nil {
				lr.Status = "unconvertible"
				lr.Price = l.Price
				lr.Note = fmt.Sprintf("No conversion from %s to %s (the price unit) for this ingredient.", l.Unit, l.Price.Unit)
				gap(l.Name + ": " + lr.Note)
				break
			}
			lr.PriceQuantity, lr.PriceUnit, lr.Approximate, lr.Price = str(converted), l.Price.Unit, approx, l.Price
			cost := new(big.Rat).Mul(q(converted), big.NewRat(l.Price.AmountMinor, 1))
			cost.Quo(cost, q(l.Price.PerQuantity))
			if l.Price.Retail && !l.Price.DiscountIncluded && in.Policy.RetailDiscountBps != nil && *in.Policy.RetailDiscountBps > 0 {
				cost.Mul(cost, new(big.Rat).Sub(big.NewRat(1, 1), bps(*in.Policy.RetailDiscountBps)))
				lr.Factors = append(lr.Factors, fmt.Sprintf("retail_discount %s%%", pct(*in.Policy.RetailDiscountBps)))
			} else if l.Price.DiscountIncluded && in.Policy.RetailDiscountBps != nil && *in.Policy.RetailDiscountBps > 0 {
				lr.Factors = append(lr.Factors, "discount_already_included")
			}
			if d := in.Policy.HypotheticalDiscountBps; d != nil && *d > 0 {
				cost.Mul(cost, new(big.Rat).Sub(big.NewRat(1, 1), bps(*d)))
				lr.Factors = append(lr.Factors, fmt.Sprintf("hypothetical_discount %s%%", pct(*d)))
			}
			if l.YieldPercent == nil && in.Policy.WasteAllowanceBps != nil && *in.Policy.WasteAllowanceBps > 0 {
				cost.Mul(cost, new(big.Rat).Add(big.NewRat(1, 1), bps(*in.Policy.WasteAllowanceBps)))
				lr.Factors = append(lr.Factors, fmt.Sprintf("waste_allowance %s%%", pct(*in.Policy.WasteAllowanceBps)))
			}
			if l.Price.Expired {
				lr.Note = "The price has expired; it is used with a warning."
			}
			lr.Status = "ok"
			lr.cost = cost
			lr.CostMinor = minorPtr(cost)
			if lr.Kind == "consumable" {
				res.consumables.Add(res.consumables, cost)
			} else {
				res.ingredients.Add(res.ingredients, cost)
			}
		}
		res.Lines = append(res.Lines, lr)
	}
	for _, s := range in.Subs {
		lr := LineResult{Key: "sub:" + s.Name, Name: s.Name, Kind: "sub_recipe", Unit: s.Unit, NetQuantity: str(s.Quantity), Factors: []string{"sub_recipe_cost_includes_its_own_factors"}}
		share, err := subShare(s, conv)
		switch {
		case s.Sub == nil:
			lr.Status = "no_price"
			gap(s.Name + ": the sub-recipe has not been costed.")
		case err != nil:
			lr.Status = "no_sub_yield"
			lr.Note = err.Error()
			gap(s.Name + ": " + err.Error())
		default:
			if in.QuantityFactor != nil {
				share.Mul(share, q(*in.QuantityFactor))
			}
			cost := new(big.Rat).Mul(share, s.Sub.batch)
			lr.cost, lr.CostMinor, lr.Status = cost, minorPtr(cost), "ok"
			lr.PriceQuantity = ratStr(share)
			lr.PriceUnit = "batch"
			if !s.Sub.Complete {
				lr.Status = "sub_incomplete"
				gap(s.Name + ": the sub-recipe's own cost is incomplete.")
			}
			res.ingredients.Add(res.ingredients, cost)
		}
		res.Subs = append(res.Subs, lr)
	}
	res.batch.Add(res.ingredients, res.consumables)
	res.IngredientsMinor, res.ConsumablesMinor, res.BatchMinor = Minor(res.ingredients), Minor(res.consumables), Minor(res.batch)
	if in.YieldServings == nil || *in.YieldServings <= 0 {
		gap("The number of servings is not stated, so there is no cost per serving.")
	} else {
		res.PerServingMinor = minorPtr(res.PerServing())
		res.PerServingIngredientsMinor = minorPtr(res.PerServingIngredients())
	}
	// Drivers.
	all := append(append([]LineResult{}, res.Lines...), res.Subs...)
	for _, l := range all {
		if l.cost == nil || res.batch.Sign() == 0 {
			continue
		}
		share := new(big.Rat).Quo(l.cost, res.batch)
		share.Mul(share, big.NewRat(10_000, 1))
		res.Drivers = append(res.Drivers, Driver{Name: l.Name, CostMinor: Minor(l.cost), ShareBps: Minor(share)})
	}
	sortDrivers(res.Drivers)
	return res
}

// subShare is the share of one sub-recipe batch the use represents.
func subShare(s SubUse, conv Converter) (*big.Rat, error) {
	switch s.Unit {
	case "batch":
		return q(s.Quantity), nil
	case "portion":
		if s.Sub == nil || s.Sub.YieldServings == nil || *s.Sub.YieldServings <= 0 {
			return nil, errors.New("the sub-recipe's servings are not stated")
		}
		return new(big.Rat).Quo(q(s.Quantity), big.NewRat(int64(*s.Sub.YieldServings), 1)), nil
	}
	if s.Sub == nil || s.Sub.yieldQty == nil {
		return nil, errors.New("the sub-recipe's batch yield is not stated, so the share used cannot be worked out")
	}
	amount, _, err := conv.Convert("sub:"+s.Name, s.Quantity, s.Unit, s.Sub.yieldUnit)
	if err != nil {
		return nil, fmt.Errorf("the sub-recipe yields %s %s and is used in %s; these do not convert without a density for it", s.Sub.yieldQty.String(), s.Sub.yieldUnit, s.Unit)
	}
	return new(big.Rat).Quo(q(amount), q(*s.Sub.yieldQty)), nil
}

func pct(b int64) string { return new(big.Rat).SetFrac64(b, 100).FloatString(2) }

func sortDrivers(d []Driver) {
	for i := 1; i < len(d); i++ {
		for j := i; j > 0 && d[j].CostMinor > d[j-1].CostMinor; j-- {
			d[j], d[j-1] = d[j-1], d[j]
		}
	}
}
