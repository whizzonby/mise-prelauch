# Sprint 10.1 audit: culinary intelligence, recipe costing and commercial evaluation

Brief: `E:\FULL MISE DEV\Sprint 10.1`. Reference fixtures: `MISE RECIPES (TO BE COMPLETED).docx` and `Mise Subscription Cost Plan.xlsx`
(both read in full; copied to `services/api/internal/culinaryintel/testdata/`). Branch `sprint-10.1/culinary-intelligence` off `611de92`.
Plan: [SPRINT_10_1_PLAN.md](SPRINT_10_1_PLAN.md).

The rule for this sprint is to **extend** what exists. Below is what exists, what can be reused, and what is missing.

## 1. What exists and is reused

| Area | Where | What it gives us | Reuse |
|---|---|---|---|
| Recipes and versions | `internal/culinary/recipes.go`, migration `00009` | `recipes`, `recipe_versions` (draft → submitted → under_review → approved → published → archived; approved versions immutable by trigger), ingredient lines with exact `numeric` quantities, `yield_percent` (usable share), optional flag, substitution policy, steps, allergens (contains / may contain), nutrition, reviews with invalidation on edit | Imported recipes become ordinary **draft** versions through `CreateRecipe` + `SaveDraft`. Costing snapshots link to `recipe_versions.id`. |
| Chef submission workflow | `internal/culinary/workflow.go` | Submit, culinary review, request changes / reject, nutrition sign-off, final approval, publish (per delivery week), archive, revise; self-review forbidden; outbox events `recipe.submitted/approved/published` | Untouched. AI evaluation sits **beside** it as advisory data; the commercial review adds its own approval record and never moves a version's status. |
| Chef ownership | `canEdit`, `recipe_collaborators`, `chef_profiles.user_id` | Who a recipe "belongs" to | Chef self-scope for evaluations ("authorized chefs reviewing their own submissions"). |
| Ingredient catalogue | `internal/culinary/ingredients.go` | Canonical ingredients, case-insensitive duplicate guard across names **and** aliases, `ingredient_aliases`, allergens per ingredient, preparation state | Matching reads names + aliases; new regional aliases go in as aliases (no new ingredients created automatically). |
| Units and conversions | `units_of_measure`, `ingredient_unit_conversions`, `culinary.Converter` | Exact within-dimension factors; cross-dimension only through an **ingredient-specific** recorded conversion, pieces always approximate | Reused as the only conversion path. Extended with US kitchen units and named count units (§3). |
| Exact arithmetic | `internal/platform/qty` (big.Rat decimals), `internal/platform/money` | Exact quantities, rounding once, half away from zero | All costing arithmetic. Money output in integer minor units (cents). |
| Reference costs | `ingredient_cost_references` (`origin`: reference / supplier_quote / purchase_order / receipt), `culinary.RecipeCosting` | A per-version estimate from the newest reference cost; marks lines `no_reference` / `unconvertible`; packaging reference per kit | Superseded for evaluation by the new price-resolution policy, but its sources are inputs to it. The old endpoint stays (back-compat). |
| Suppliers and prices | `internal/suppliers/products.go`, `supplier_products` (pack quantity + unit, confirmed ingredient mapping), `supplier_prices` (valid_from / valid_until, origin price_list / quotation / verbal / other, quotation link), `suppliers.status` (approved / suspended …) | Supplier price history per pack, with validity windows | Price tiers 1–2 (contract, quotation). Package sizes come from the product. |
| Quotations / purchasing / receiving | `internal/procurement`, `quotations`, `purchase_orders`, `goods_receipts` | Actual ordered and received unit costs (written as cost references with origin `purchase_order` / `receipt`) | Price tier 3 (recent verified purchase prices = receipts). |
| Inventory | `internal/inventory` | Lots, stock | Not needed for costing (cost is policy-based, not FIFO). |
| Subscription plans | `internal/plans`, `subscription_plans` (meals_per_week, weekly billing only, segment everyday / fitness / family / school / premium / corporate, `self_serve`), `plan_prices` (immutable, effective-dated) | Configured plans and prices | Category engine evaluates against these; plan costing reads plan prices. Billing interval is `week` only: monthly figures are shown as 4- and 5-billing-week months, never ×4.33. |
| Management finance | `internal/finance` (expenses, recurring costs, coverage), `finance/scenario` (deterministic big.Rat engine, presets labelled as illustrative) | Pattern for deterministic, reproducible, hashed scenarios | Same pattern for pricing scenarios (input hash, labelled hypotheticals). |
| Analytics registry | `internal/analytics` | Metric definitions | Not extended: commercial figures are per-recipe estimates, not observed metrics. |
| Mise Intelligence | `internal/intelligence` (`Tools` registry, per-tool permission + domain permission, `Fact` with nil = missing, numeric validation of every model number against tool results, `scrub`, run history, budgets) | Read-only tools, numerical grounding | 10 new culinary tools in a new `culinary` domain. The numeric validator is reused for the AI commercial review. |
| AI provider abstraction | `internal/intelligence/ai` (`Provider`, structured output `Schema`, `Retrying`, `Mock`, OpenAI adapter) and AI settings (switch, monthly budget, per-user daily limit, prices, approval reference) | Provider calls, budgets, mocks | Recipe extraction (structured output) and the commercial review use the same provider, the **same budget and switch**, and record usage in the same ledger. |
| Background jobs | `internal/platform/jobs` (transactional enqueue, retries, stuck requeue), `outbox` + `consumer.Dispatcher` (event → job routing with offsets) | Durable, idempotent processing | Bulk extraction and evaluation jobs; price-change consumer. |
| Alerts | `admin_alerts` via `backoffice.Raise` (deduped, permission-scoped) | Notifying authorized management | Price-change threshold alerts. |
| RBAC + audit | `identity` permissions/roles seeded by migrations; `audit.Record`; `rbac_matrix_test.go` parses `internal/*/*.go` routes | Granular permissions, audit trail, automatic route coverage | New permissions and role grants in migration `00026`. New handlers live in a **top-level** package so the matrix test sees them. |
| Admin console | `apps/admin` (Next.js), server actions, `components/charts.tsx`, `admin-ui.tsx`, design tokens, `/recipes`, `/recipe-approvals`, `/intelligence/command-center` | UI kit and patterns | New pages under `/culinary/intelligence`. |
| OpenAPI | `docs/api/openapi.yaml` + contract test (served ⇔ documented) + `@mise/api-client` (`openapi-typescript`) | Contract | Extended and regenerated. |

## 2. What is missing (built this sprint)

1. **Document intake.** No file upload exists anywhere in the Go API (supplier documents are metadata only; chat attachments are
   disabled). Needed: private storage, type sniffing, size limits, quarantine, hashing, secure download, retention.
2. **Text extraction** from .docx / .xlsx / .pdf. Go module has no document libraries (the project keeps dependencies minimal).
   .docx and .xlsx are zip + XML (standard library). PDF needs a small text extractor (text PDFs only; scanned PDFs need OCR: deferred).
3. **Recipe parsing** (multiple recipes per document, ingredient line grammar: fractions, unicode fractions, "1 ½", "to taste",
   "or" alternatives, size words, notes in brackets, tab-separated columns).
4. **Kitchen units.** `units_of_measure` has only g, kg, ml, l, piece, portion. No lb, oz, cup, tbsp, tsp, and no clove / bunch / stalk /
   can. Converting "2 tbsp" today is impossible.
5. **Sub-recipes.** A version cannot reference another recipe (Red Curry Paste inside Panang Curry). No batch yield quantity
   ("~1 cup") on a version.
6. **Meal-kit composition.** A catalogue meal maps to exactly one recipe. No main + side + sauce + packaging + recipe card + delivery
   allocation model.
7. **Price resolution policy.** No ranking of sources, no contract basis, no verification flag, no "price already discounted" flag,
   no market estimates separate from purchases, no expiry warnings in costing.
8. **Commercial engine.** No pricing policy, contribution, cost coverage, selling-price recommendation, category criteria.
9. **Validation engine, ingredient matcher, AI review, simulator, bulk pipeline, price-change monitoring, culinary AI tools, UI.**
10. **No domain event on price change.** `suppliers.RecordPrice` writes a cost reference but emits no outbox event.

## 3. Design consequences

- **Units.** Add `lb` (453.59237 g), `oz` (28.349523125 g), `cup` (236.5882365 ml, US), `tbsp` (14.78676478125 ml), `tsp`
  (4.92892159375 ml), `fl_oz` (29.5735295625 ml). `to_base` widens from `numeric(20,6)` to `numeric(30,12)` so these are exact.
  Named counts (`clove`, `bunch`, `stalk`, `can`, `sprig`, `leaf`, `head`, `pack`, `handful`, `sheet`) get a new dimension `named`:
  the converter treats **each named unit as its own dimension**, so a clove never silently equals a piece or a bunch; it needs an
  ingredient-specific conversion (e.g. garlic: 1 clove ≈ 5 g, approximate). Volume → mass is never generic (brief §6).
- **Recipe quantity vs purchase quantity.** Line quantity is net (as used). Purchase quantity = net ÷ usable share (trim/edible yield).
  A separate **waste allowance** is a cost uplift policy, applied only to lines with no recorded trim yield, so trim and waste are
  never applied twice; each line reports the factors applied to it.
- **Discount duplication.** Each resolved price carries `discount_included`. A policy discount (e.g. the workbook's 15%) applies only to
  prices that are retail estimates **and** not already discounted; never to contract or quotation prices.
- **Chef confidentiality.** Chefs see validation findings and clarification requests on their own recipes, never cost, supplier,
  price, contribution or category data (fields are removed server-side, not hidden in the UI).
- **No customer surface.** Every new route is under `/api/v1/admin/` with staff sessions; the Flutter app is not touched.

## 4. Reference fixtures: what the documents actually say

Recipes document (7 recipes, 1 of them a sub-recipe): Baked Baigan Pie, Panang Mushroom Curry, Red Curry Paste, Smoked Whole Fish,
Turkey in a Brown Sugar-Mustard Glaze, Trini Beef and Pork Pastelles, Sweet Potato Eggplant Stuffing. **No recipe states a yield.**

Issues present in the source (the validation engine must find these without being told):

| Recipe | Issue |
|---|---|
| Baigan Pie | Lists ¼ cup **coconut oil**; method heats "the **olive** oil". Lists **3 lbs tomatoes** (fresh); method adds "the **canned** tomatoes". Method uses salt and pepper; black pepper is listed with no quantity. Eggplant given as "2 medium … (about 2 ½ pounds)". Vegetable oil "about 1 ½ to 2 cups" (range). |
| Panang Curry | **Peanut butter** (peanut allergen; school nut policy). **Fish sauce** (fish allergen; not vegan or vegetarian). Uses **4 oz Red Curry Paste**, a sub-recipe with **no batch yield**. "Lover heat" typo. |
| Red Curry Paste | No batch yield. "Coriander Seed **or** Ground Coriander", "Fresh Ginger **or** Galangal" (alternatives with different cost and flavour). |
| Smoked Whole Fish | "4 Whole fish": **no weight, no species**. Wood chips and foil used in the method, not listed. "butter **or** Lemon Coconut Oil" (dairy allergen depends on choice). Salt and pepper in method, not listed. |
| Turkey | 15 lb bird, **no serving yield**. Salt in method, not listed; Maggi listed, not in method. Brown paper bag is packaging/consumable, not food. |
| Pastelles | "Separate into **12** equal dough balls", 12 fig leaves: pieces stated, **servings not** (workbook assumes 6 servings of 2). |
| Stuffing | No yield. "**2 cans** Chick Peas": can size unspecified. "2 whole Eggplants", "5 Tomatoes" by count, not weight. |

Workbook (`Plans`, `Recipes`, `Lines`, `Prices`, `Notes`): indicative December 2026 retail prices (most marked `Est`), assumed yields
(Baigan 10, Curry 4, Fish 4, Turkey 20, Pastelles 6, Stuffing 10), 15% buying discount, 8% waste, 42% food + packaging target, TT$5
packaging, TT$35 delivery per drop, TT$20 box per drop, 4.33 weeks per month. Its cached results: average main TT$36.852883, side
TT$12.02, main + side TT$48.872883, landed TT$44.865307, base price TT$118.726921.

Inconsistencies found in the workbook itself (reported, not "fixed"):

1. **Butter.** Smoked Fish costs 2 tbsp of butter as 0.0625 lb; Pastelles costs 2 tbsp as **0.125 lb** (double). At TT$58.95/lb the
   Pastelles batch is overstated by TT$3.68 (TT$0.61 per serving).
2. **Two revenue denominators.** `COGS %` divides by the weekly meal price excluding the delivery fee; `Contribution %` divides by price
   **plus** delivery fee. The brief requires one documented denominator.
3. **4.33 weeks per month** is used for monthly prices; Mise bills weekly.
4. **Uniform discount.** The 15% discount is applied to everything, including smoking consumables and the brown paper bag, and to
   prices that would already be wholesale.
5. **Fitness food-cost factor 1.3** scales the whole landed meal (main and side) though the note says "+30% protein portion, veg
   instead of starchy side".
6. **Diet labels not supported by the ingredients:** Baigan Pie "Vegetarian" (Parmesan is traditionally made with animal rennet);
   Stuffing "gluten-free" (all-purpose seasoning powders commonly contain wheat); Panang "Pescatarian (fish sauce)" is right, so it
   is **not vegan** despite the mushrooms.
7. **Prices rounded to TT$5** per meal before the weekly price; contribution is computed on the rounded price.

## 5. Risks

| Risk | Mitigation |
|---|---|
| No AI provider key (owner decision 25 Nov, unchanged) | Deterministic parser and validation do the work; AI extraction/review behind the existing switch and budget; mocked in tests; live verification Blocked. |
| PDF variety | Text PDFs only; scanned PDFs are reported as "no text layer, needs OCR" (Deferred). |
| No malware scanner on this machine | Scanner interface; uploads start **quarantined**; downloads blocked until a scanner clears them or an authorized person releases them (audited). ClamAV adapter documented, not installed (Blocked). |
| Low-memory PC | Run Go tests per package; Playwright one spec at a time. |
| Workbook prices mistaken for approved prices | Fixture data lives in test code and a `misectl` demo seeder that writes **market estimates marked unverified + demo**; nothing is written as a supplier price or approved policy. |
