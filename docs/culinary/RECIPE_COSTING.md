# Recipe costing (Sprint 10.1)

Code: `services/api/internal/culinaryintel/costing` (pure, deterministic), `culinaryintel/cost.go`, `prices.go`.

## 1. Rules

* Exact arithmetic (`math/big.Rat`, `platform/qty`); money out as integer minor units (TT$ cents), rounded **once per reported figure**,
  half away from zero.
* A missing price, quantity, conversion or yield is **missing** (null + a gap + a finding), never zero. An incomplete costing gives
  no cost per serving to price from.
* No language model performs any of this arithmetic.

## 2. Units

`units_of_measure` gained exact kitchen units: `oz` 28.349523125 g, `lb` 453.59237 g, `tsp` 4.92892159375 ml, `tbsp`
14.78676478125 ml, `fl_oz` 29.5735295625 ml, `cup` 236.5882365 ml (US); `to_base` widened to `numeric(30,12)` to hold them exactly.
Named counts (`clove`, `bunch`, `stalk`, `sprig`, `leaf`, `head`, `can`, `pack`, `handful`, `sheet`, `batch`) have dimension
`named`: the converter treats each as **its own dimension**, so a clove never equals a piece or a bunch, and volume never becomes
mass, without an ingredient-specific conversion (pieces and named units are always approximate).

## 3. Quantities, yield and waste

| Concept | Where | Effect |
|---|---|---|
| Recipe (net) quantity | the recipe line | What goes into the dish. |
| Edible / trim yield | `recipe_version_ingredients.yield_percent` | **Purchase quantity = net ÷ usable share.** Factor `trim_yield`. |
| Waste allowance | policy `waste_allowance_bps` | A **cost uplift**, applied only to lines **without** a trim yield. Factor `waste_allowance`. |
| Sub-recipe | `recipe_version_components` | Share of one batch × the sub-recipe's batch cost. The sub-recipe's own factors are inside its cost and never re-applied. |

Each costed line lists the factors applied to it, so double application is visible (and tested: `TestTrimYieldAndWasteAllowanceDoNotStack`).

Sub-recipe use is in `batch`, `portion` or a unit that converts to the sub-recipe's batch yield (`yield_quantity` + `yield_unit`).
"4 oz" of a paste whose yield is "1 cup" does not convert (mass vs volume) and is reported, not guessed.

### Sub-recipes in production

`culinary.ExpandComponents` expands a version's sub-recipes (recursively, up to five levels) into their ingredient lines, each with a
factor = the share of one sub-recipe batch per parent batch (`batch`, `portion` ÷ stated servings, or a quantity converted within
its kind of measure ÷ the stated batch yield). It is used by:

* **production plans**: requirements total the parent's lines and its sub-recipes' lines; requirement sources point at the
  sub-recipe's own BOM lines (traceability). The sub-recipe version is the one **published for the plan's week**; if none is, the
  plan refuses to calculate (`sub_recipe_not_ready`) rather than under-ordering;
* **forecasting**: the same, for forecast ingredient needs (a meal whose sub-recipe cannot be expanded is listed, not half-counted);
* **final approval**: every sub-recipe must have an approved or published version and a share that can be worked out;
* **publishing**: every sub-recipe must be published for the parent's effective week;
* **allergens**: a sub-recipe's ingredient allergens and declared allergens (latest versions) count as the parent's, so they must be
  declared before nutrition sign-off;
* **labels**: sub-recipes appear as compound ingredients ("Red Curry Paste (lemongrass, peanuts, …)");
* **the customer recipe** in the app: sub-recipes are listed by name and quantity.

## 4. Price resolution (one approved policy, `ResolvePrice`)

1. Approved supplier, confirmed product mapping, **contract** price in force (`supplier_prices.origin = contract`, with reference).
2. Approved supplier, confirmed mapping, **quotation / price list** (and verbal/other, labelled) in force.
3. **Receipt** (actual purchase) within `receipt_max_age_days` (default 90).
4. **Reference cost** entered by staff (`ingredient_cost_references.origin = reference`).
5. **Market estimate** (`market_price_estimates`): approved, then verified, then unverified (labelled), within
   `estimate_max_age_days` (default 120) and not expired.
6. An **expired** supplier price, only if nothing else exists, with a warning.

Within a tier the most recent record wins. Unapproved suppliers and unconfirmed product mappings are never used. Each resolved price
carries source, record id, supplier, effective date, expiry, currency, package (`per_quantity` + `unit`), verification and
`discount_included`.

### Discounts

The policy's `retail_discount_bps` (the workbook's 15% buying discount) applies **only** to prices that are retail market estimates
and not `discount_included`. Supplier prices, contracts, receipts and reference costs never take it (`discount_already_included`
or no factor). Test: `TestDiscountIsNeverAppliedTwice`.

## 5. Results

`costing.Result`: lines (net, purchase and price-unit quantities, price, factors, cost, status), sub-recipes, ingredients /
consumables / batch totals, cost per serving (null without a stated yield), completeness and gaps, and cost drivers (share of batch).
Each evaluation stores an immutable `recipe_costing_snapshots` row (input hash, price references inside `result`); price changes add
new snapshots and never edit old ones.

## 6. Workbook reproduction (brief §25)

`costing/workbook_test.go` reads the supplied workbook through the xlsx reader and costs every recipe with its own units and prices:

| Figure | Workbook | Engine |
|---|---|---|
| Average main per serving (retail) | 36.852883 | 36.852883 |
| Main + side (retail) | 48.872883 | 48.872883 |
| Landed standard meal (×0.85 ×1.08) | 44.865307 | 44.865307 |
| Base price per meal ((landed + 5) ÷ 0.42) | 118.726921 | 118.726921 |

Every recipe's batch, per-serving and landed figures and every plan row (price, contribution, both percentages) match to the cent.
Discrepancies in the workbook are measured, not fixed: see [`docs/finance/MEAL_KIT_PRICING.md`](../finance/MEAL_KIT_PRICING.md) §5.
