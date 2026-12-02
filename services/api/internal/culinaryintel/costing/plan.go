package costing

import (
	"math/big"
	"sort"
)

// MixItem is one meal in a plan's menu mix: its landed food cost per standard
// portion and its share of the meals (weights need not sum to anything).
type MixItem struct {
	Name          string `json:"name"`
	FoodCostMinor int64  `json:"food_cost_minor"`
	Weight        int64  `json:"weight"`
	foodCost      *big.Rat
}

// MixFromExact builds a mix item from an exact cost.
func MixFromExact(name string, cost *big.Rat, weight int64) MixItem {
	return MixItem{Name: name, FoodCostMinor: Minor(cost), Weight: weight, foodCost: new(big.Rat).Set(cost)}
}

func (m MixItem) cost() *big.Rat {
	if m.foodCost != nil {
		return m.foodCost
	}
	return big.NewRat(m.FoodCostMinor, 1)
}

// PlanInput is a subscription plan to cost for one week.
type PlanInput struct {
	Name  string `json:"name"`
	Meals int64  `json:"meals"`
	// Price per meal before the tier discount is applied; or the plan's
	// actual weekly price when WeeklyPriceMinor is set.
	PricePerMealMinor *int64 `json:"price_per_meal_minor"`
	WeeklyPriceMinor  *int64 `json:"weekly_price_minor"`
	// Delivery fee charged to the customer per week.
	DeliveryFeeMinor int64 `json:"delivery_fee_minor"`
	Drops            int64 `json:"drops"`
	// Per drop; nil = unknown.
	DeliveryCostPerDropMinor *int64 `json:"delivery_cost_per_drop_minor"`
	BoxCostPerDropMinor      *int64 `json:"box_cost_per_drop_minor"`
	PackagingPerMealMinor    *int64 `json:"packaging_per_meal_minor"`
	// Portion factor applied to food cost (1 = standard; 0.6 child portion).
	FoodCostFactorBps int64     `json:"food_cost_factor_bps"`
	Mix               []MixItem `json:"mix"`
	Policy            Policy    `json:"-"`
}

// PlanWeek is the commercial result of one week.
type PlanWeek struct {
	Scenario         string `json:"scenario"` // mix, low, high
	MealRevenueMinor int64  `json:"meal_revenue_minor"`
	DeliveryFeeMinor int64  `json:"delivery_fee_minor"`
	// Net sales: meal revenue plus delivery fees, excluding VAT.
	NetSalesMinor      int64  `json:"net_sales_minor"`
	FoodMinor          int64  `json:"food_minor"`
	PackagingMinor     *int64 `json:"packaging_minor"`
	DeliveryMinor      *int64 `json:"delivery_minor"`
	BoxMinor           *int64 `json:"box_minor"`
	PaymentFeesMinor   *int64 `json:"payment_fees_minor"`
	ContributionMinor  int64  `json:"contribution_minor"`
	ContributionBps    *int64 `json:"contribution_bps"`
	FoodPackagingOfMealRevenueBps *int64 `json:"food_packaging_of_meal_revenue_bps"`
}

// PlanResult is a plan's weekly economics and billing-cycle estimates.
type PlanResult struct {
	Name             string     `json:"name"`
	Meals            int64      `json:"meals"`
	PricePerMealMinor int64     `json:"price_per_meal_minor"`
	WeeklyPriceMinor int64      `json:"weekly_price_minor"`
	Weeks            []PlanWeek `json:"weeks"`
	// Weekly billing: a month holds four or five billing weeks.
	FourWeekMonthMinor int64    `json:"four_billing_week_month_minor"`
	FiveWeekMonthMinor int64    `json:"five_billing_week_month_minor"`
	Missing            []string `json:"missing"`
	ContributionIsCeiling bool  `json:"contribution_is_upper_bound"`
	Notes              []string `json:"notes"`
}

// CostPlan computes a plan's week for the weighted mix and for its cheapest
// and dearest meals (never one average meal for every subscription).
func CostPlan(in PlanInput) *PlanResult {
	res := &PlanResult{Name: in.Name, Meals: in.Meals, Missing: []string{}, Notes: []string{
		"Contribution % uses net sales (meal revenue plus delivery fees charged, excluding VAT) as its denominator.",
		"Food + packaging % is shown against meal revenue only, as in the cost plan workbook, and is labelled so.",
		"Monthly figures are four or five weekly billing cycles, not an average of 4.33 weeks.",
	}}
	switch {
	case in.WeeklyPriceMinor != nil:
		res.WeeklyPriceMinor = *in.WeeklyPriceMinor
		if in.Meals > 0 {
			res.PricePerMealMinor = Minor(big.NewRat(*in.WeeklyPriceMinor, in.Meals))
		}
	case in.PricePerMealMinor != nil:
		res.PricePerMealMinor = *in.PricePerMealMinor
		res.WeeklyPriceMinor = *in.PricePerMealMinor * in.Meals
	default:
		res.Missing = append(res.Missing, "Plan price")
		return res
	}
	factor := big.NewRat(in.FoodCostFactorBps, 10_000)
	if in.FoodCostFactorBps == 0 {
		factor = one()
	}
	if len(in.Mix) == 0 {
		res.Missing = append(res.Missing, "Menu mix (no costed meals)")
		return res
	}
	mixCost := new(big.Rat)
	weights := new(big.Rat)
	items := append([]MixItem{}, in.Mix...)
	for _, m := range items {
		w := big.NewRat(max(m.Weight, 0), 1)
		mixCost.Add(mixCost, new(big.Rat).Mul(m.cost(), w))
		weights.Add(weights, w)
	}
	if weights.Sign() == 0 {
		res.Missing = append(res.Missing, "Menu mix weights")
		return res
	}
	mixCost.Quo(mixCost, weights)
	sort.Slice(items, func(i, j int) bool { return items[i].cost().Cmp(items[j].cost()) < 0 })
	scenarios := []struct {
		name string
		cost *big.Rat
	}{{"mix", mixCost}, {"low", items[0].cost()}, {"high", items[len(items)-1].cost()}}
	p := in.Policy
	for _, s := range scenarios {
		w := PlanWeek{Scenario: s.name, MealRevenueMinor: res.WeeklyPriceMinor, DeliveryFeeMinor: in.DeliveryFeeMinor}
		net := big.NewRat(res.WeeklyPriceMinor+in.DeliveryFeeMinor, 1)
		w.NetSalesMinor = Minor(net)
		meals := big.NewRat(in.Meals, 1)
		food := new(big.Rat).Mul(new(big.Rat).Mul(s.cost, factor), meals)
		w.FoodMinor = Minor(food)
		costs := new(big.Rat).Set(food)
		fp := new(big.Rat).Set(food)
		missing := func(label string) {
			if s.name == "mix" {
				res.Missing = append(res.Missing, label)
			}
		}
		if in.PackagingPerMealMinor != nil {
			pk := new(big.Rat).Mul(big.NewRat(*in.PackagingPerMealMinor, 1), meals)
			w.PackagingMinor = minorPtr(pk)
			costs.Add(costs, pk)
			fp.Add(fp, pk)
		} else {
			missing("Packaging per meal")
		}
		drops := big.NewRat(in.Drops, 1)
		if in.DeliveryCostPerDropMinor != nil {
			d := new(big.Rat).Mul(big.NewRat(*in.DeliveryCostPerDropMinor, 1), drops)
			w.DeliveryMinor = minorPtr(d)
			costs.Add(costs, d)
		} else {
			missing("Delivery cost per drop")
		}
		if in.BoxCostPerDropMinor != nil {
			b := new(big.Rat).Mul(big.NewRat(*in.BoxCostPerDropMinor, 1), drops)
			w.BoxMinor = minorPtr(b)
			costs.Add(costs, b)
		} else {
			missing("Box, liner and ice packs per drop")
		}
		if p.PaymentFeeBps != nil {
			fee := new(big.Rat).Mul(net, bps(*p.PaymentFeeBps))
			if p.PaymentFeeFixedMinor != nil {
				fee.Add(fee, big.NewRat(*p.PaymentFeeFixedMinor, 1))
			}
			w.PaymentFeesMinor = minorPtr(fee)
			costs.Add(costs, fee)
		} else {
			missing("Payment processing fees")
		}
		if p.LabourMinor == nil {
			missing("Direct labour")
		} else {
			costs.Add(costs, new(big.Rat).Mul(big.NewRat(*p.LabourMinor, 1), meals))
		}
		contrib := new(big.Rat).Sub(net, costs)
		w.ContributionMinor = Minor(contrib)
		if net.Sign() > 0 {
			w.ContributionBps = minorPtr(new(big.Rat).Mul(new(big.Rat).Quo(contrib, net), big.NewRat(10_000, 1)))
		}
		if res.WeeklyPriceMinor > 0 {
			w.FoodPackagingOfMealRevenueBps = minorPtr(new(big.Rat).Mul(new(big.Rat).Quo(fp, big.NewRat(res.WeeklyPriceMinor, 1)), big.NewRat(10_000, 1)))
		}
		res.Weeks = append(res.Weeks, w)
	}
	weekly := res.WeeklyPriceMinor + in.DeliveryFeeMinor
	res.FourWeekMonthMinor, res.FiveWeekMonthMinor = 4*weekly, 5*weekly
	res.ContributionIsCeiling = len(res.Missing) > 0
	return res
}

// TierPrice is the workbook-style price per meal: base × factor × (1 −
// discount), rounded to the rounding unit.
func TierPrice(base *big.Rat, factorBps, discountBps, roundMinor int64) int64 {
	v := new(big.Rat).Mul(base, big.NewRat(factorBps, 10_000))
	v.Mul(v, new(big.Rat).Sub(one(), bps(discountBps)))
	return Round(v, roundMinor)
}
