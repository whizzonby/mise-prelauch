# Culinary tools in Mise Intelligence (Sprint 10.1)

Code: `services/api/internal/intelligence/culinary.go`. Domain `culinary`, which needs `intelligence_culinary.read` (granted to
super_admin, admin and finance) in addition to `intelligence.read` (to open Mise Intelligence) and each tool's data permission.
Tools are read-only, typed and run with the caller's own permissions; a "what-if" tool recalculates without saving anything. There
is no SQL access and no write-capable tool.

| Tool | Args | Needs | Returns |
|---|---|---|---|
| `get_recipe_cost_breakdown` | `recipe` | recipe_costing.read | Batch cost, cost per serving, completeness; table of lines with price sources; gaps. |
| `get_meal_kit_cost` | `kit` | recipe_commercial.read | Components (counted or not), food per portion, price, contribution, missing costs. |
| `get_recipe_cost_drivers` | `recipe` | recipe_costing.read | Largest drivers (cost, share), suggestions (never applied), price reliability. |
| `get_recipe_validation_findings` | `recipe` | recipe_intel.read | Open findings with source, severity, chef responses. |
| `get_subscription_category_fit` | `recipe?`, `category?` | recipe_commercial.read | Category results with reasons; counts per result. |
| `compare_recipe_costs` | `recipes?` | recipe_costing.read | Cost per serving; with recipe_commercial.read also price and contribution, sorted by margin. |
| `run_recipe_pricing_scenario` | `recipe`, `ingredient?`, `percent?`, `price_minor?` | recipe_commercial.read | Recorded vs hypothetical cost, price, contribution. |
| `get_supplier_price_impact` | `ingredient?`, `percent?` | recipe_costing.read | With an ingredient and %: each affected recipe before/after. Without: ingredients by cost across recipes and recorded price changes. |
| `get_subscription_contribution` | `plan` | recipe_commercial.read | Weekly low / mix / high economics for the evaluated menu, four- and five-week months, missing costs. |
| `get_pending_recipe_reviews` | — | recipe_intel.read | Queue counts; recipes with open blocking findings (candidates to return to the chef). |

Recipes are found by id, code (`RCP-0001`) or name. Every number is a `Fact` (money in minor units, ratios, counts) or a table
cell from the stored deterministic evaluations or the costing engine, so Ask Mise AI's numeric validation applies unchanged.

Questions these answer: which submitted recipes are too expensive for Basic (`get_subscription_category_fit category=basic`);
which meals have the best contribution (`compare_recipe_costs`); which ingredient prices weigh on margins
(`get_supplier_price_impact`); what could we charge (`get_recipe_cost_breakdown` + `run_recipe_pricing_scenario`); which recipes
suit school lunches (`category=school_lunch`); what if fish rises 20% (`get_supplier_price_impact ingredient=fish percent=20`);
which recipes to return to the chef (`get_pending_recipe_reviews`).

The two direct model calls of culinary intelligence (observations and the commercial review) are described in
[`docs/culinary/AI_RECIPE_EVALUATION.md`](../culinary/AI_RECIPE_EVALUATION.md) §5; prompts are versioned
(`culinary-observe-2026-12-02`, `culinary-review-2026-12-02`) and logged in `intelligence_runs`.
