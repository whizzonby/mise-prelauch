# Meal-kit pricing and contribution (Sprint 10.1)

Code: `culinaryintel/costing/commercial.go`, `culinaryintel/kits.go`. Pricing policies: `commercial_pricing_policies`.

## 1. Pricing policies

A policy holds the commercial targets and per-portion costs. **Every unset figure is "not configured" and reported as a missing
cost, never zero.**

| Field | Meaning |
|---|---|
| `vat_treatment` (`excluded`, `included`, `undecided`), `vat_bps` | Whether selling prices include VAT. Undecided: net sales assume VAT-exclusive prices and VAT is listed as missing. |
| `target_food_packaging_bps`, `target_food_cost_bps` | Cost-plus targets as shares of net sales. |
| `min_contribution_bps`, `min_contribution_minor` | Contribution targets (price solved after fees). |
| `target_price_minor`, `max_ingredient_cost_minor` | A set price to test; an ingredient-cost ceiling. |
| `packaging_minor`, `labour_minor`, `consumables_minor`, `other_direct_minor`, `delivery_allocation_minor` | Per portion. |
| `payment_fee_bps`, `payment_fee_fixed_minor` | On the gross charge. |
| `waste_allowance_bps`, `retail_discount_bps` | Ingredient-cost policy (see RECIPE_COSTING.md). |
| `price_rounding_minor` | Recommendations rounded to a multiple (nearest, as the workbook does). |

Lifecycle: `draft` → `approved` (one at a time; the previous is archived) → `archived`. Approval needs `recipe_commercial.approve`,
an approval reference, and a person other than the author. **A test scenario can never be approved** (database constraint and
service check). The workbook's assumptions exist only as the test scenario "Cost plan workbook (test scenario)" (demo seeder and
tests). With no approved policy, evaluations cost recipes but recommend no price.

## 2. Price recommendations

| Basis | Formula (net of VAT, then × (1 + VAT) when prices include it) |
|---|---|
| `target_food_packaging` | (food + packaging) ÷ target share |
| `target_food_cost` | food ÷ target share |
| `min_contribution_margin` | (configured direct costs + fixed fee) ÷ (1 − margin − fee share) |
| `min_contribution_amount` | (configured direct costs + fixed fee + amount) ÷ (1 − fee share) |

The evaluated price is the one given (simulator), else the policy's target price, else the first recommendation.

## 3. Contribution

* **Net sales** = selling price excluding VAT. It is the denominator of every percentage.
* **Direct variable costs** = food (landed) + packaging + production consumables + direct labour + delivery allocation + payment
  processing + other approved direct costs, per portion.
* **Contribution** = net sales − direct variable costs; **contribution margin** = contribution ÷ net sales.
* Contribution is **not profit**. Marketing, CARIRI and certification fees, platform and fixed overheads are listed as
  `excluded_from_scope`. **Estimated gross margin** is shown only when labour and packaging are configured. **Operating result** is
  not estimated (no approved fixed-cost allocation exists).
* When a required cost is missing, `coverage_complete=false`, `contribution_is_upper_bound=true`, and the missing costs are listed.

## 4. Meal kits

`meal_kits` + `meal_kit_components` (role main / side / sauce / seasoning / other, recipe, optional version, servings per kit
portion, raw or prepared). Kit packaging, recipe card and delivery allocation override the policy's per-portion figures. A recipe
that another component already contains as a sub-recipe is **not counted again** unless marked `additional_portion`. A prepared
component without configured labour is noted as a missing cost. `GET /culinary-intel/kits/{id}/costing?save=true` stores a snapshot.

## 5. The cost plan workbook (brief §25)

Reproduced exactly from its explicit assumptions (RECIPE_COSTING.md §6). Discrepancies found, reported rather than changed:

1. **Butter.** 2 tbsp is costed as 0.0625 lb in Smoked Fish and 0.125 lb in Pastelles: the Pastelles batch is overstated by
   TT$3.68 (about TT$0.61 per serving).
2. **Two denominators.** COGS % divides by meal revenue without the delivery fee; contribution % divides by revenue with it. Mise
   uses net sales (with delivery fees charged) for contribution and labels the food + packaging share "of meal revenue".
3. **4.33 weeks per month.** Mise bills weekly; months are shown as four or five billing weeks.
4. **Uniform discount.** 15% is applied to everything, including consumables; Mise applies it only to retail estimates.
5. **Fitness factor 1.3** scales the whole landed meal although the note describes extra protein and a different side.
6. **Diet labels.** "Vegetarian" Baigan Pie depends on rennet-free Parmesan; "gluten-free" Stuffing depends on the seasoning
   powder; Panang Curry is correctly not vegan (fish sauce).
7. **Rounding.** Prices are rounded to TT$5 before contribution is computed.
8. **Yields are assumptions** (Baigan 10, Curry 4, Fish 4, Turkey 20, Pastelles 6, Stuffing 10); the document states none, and
   the evaluations report them as missing until a chef confirms.

None of the workbook's prices is approved: the demo loads them as unverified market estimates marked `demo_fixture`.
