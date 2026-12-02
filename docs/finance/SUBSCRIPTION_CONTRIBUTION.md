# Subscription plan contribution and categories (Sprint 10.1)

Code: `culinaryintel/costing/plan.go`, `category.go`; service `culinaryintel/scenarios.go` (`CostPlan`). UI: `/culinary/intelligence/plans`.

## 1. Plan costing

Input: a plan (meals per week and its current price from `subscription_plan_prices`, or an entered price), a volume discount,
delivery fee charged per week, drops per week, delivery and box cost per drop, packaging per meal, a portion factor, and one to five
**menu mixes** (recipes or kits with weights, each costed by the engine).

For each mix the week is computed three times: the weighted **mix**, the **low** (cheapest meal) and the **high** (dearest meal), so a
plan is never priced as if every meal were the same average meal.

| Figure | Definition |
|---|---|
| Net sales | meals × price per meal + delivery fees charged (excluding VAT) |
| Food | meals × landed food cost × portion factor |
| Packaging, delivery, box | per meal / per drop as entered; missing if not entered |
| Payment fees | policy fee share × net sales + fixed fee; missing without a policy fee |
| Labour | policy labour × meals; missing without it |
| Contribution, margin | net sales − the above; ÷ net sales |
| Food + packaging of meal revenue | the workbook's "COGS %", labelled with its own denominator |

Billing is weekly (`subscription_plans.billing_interval = week`): monthly charges are shown for **four and five billing-week months**.
The workbook's 4.33 is not used as a billing schedule. Missing costs make contribution an upper bound and are listed.

Workbook check (brief §25): with its inputs the engine returns Basic TT$260.54 (50.59%), Standard TT$606.48 (50.12%), Family
TT$1,032.69 (49.18%), Corporate TT$1,454.04 (48.47%), Fitness TT$761.75 (52.53%), School lunch TT$175.40 (45.56%), Dietary needs
TT$601.48 (50.12%) weekly contribution, and the matching COGS percentages: the same figures as the workbook.

## 2. Subscription categories

`commercial_category_criteria` (key, label, optional plan, status draft / approved / archived, test-scenario flag, JSON criteria):
cost per portion (after a portion factor), selling price ceiling, minimum contribution, required diets, excluded allergens, verified
nutrition, minimum protein, kitchen preparation time, ingredient lines (complexity), minimum batch servings (scalability), priced
ingredients, supply availability, packaging and delivery requirements (always "conditional: confirm").

Per recipe or kit and category: **eligible**, **conditional** (met if named conditions are confirmed, for example a nut-free claim
needing nutrition approval), **ineligible** (a requirement fails, with the reason) or **insufficient data**. Criteria that test only
cost give insufficient data: **a recipe is never categorised on ingredient cost alone**. Draft and test-scenario criteria are
evaluated and labelled, but only approved ones count as recommendations and only those can be chosen in a commercial decision.
Several categories can fit one recipe.

Default state: **no criteria are approved**. The demo seeder adds the seven workbook categories (Basic, Standard, Family, Corporate,
Fitness, School lunch, Dietary needs) as test scenarios. Premium Chef, Seasonal or others are added only through configuration.

## 3. Price-change monitoring

`supplier_prices` (via the supply cost they write), receipts, reference costs and approved market estimates emit
`ingredient_price.changed`. The `culinary_intel` consumer queues `culinaryintel.price_changed`, which finds every recipe using the
ingredient directly or through a sub-recipe (latest non-archived version) and every kit containing one, recalculates a new snapshot
(old ones are kept), records a `price_change_assessments` row (once per trigger and subject), and raises an admin alert for
`recipe_costing.read` holders when cost per serving rises by at least `cost_increase_alert_bps` (default 10%) or contribution margin
falls by at least `margin_drop_alert_bps` (default 3 points). The alert names upcoming menus that carry the meal, since every active
plan chooses from those menus. **No customer price is ever changed.**
