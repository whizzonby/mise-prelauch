# Sprint 10.1 report: AI culinary intelligence, recipe costing and commercial evaluation

Brief: `E:\FULL MISE DEV\Sprint 10.1`. Branch `sprint-10.1/culinary-intelligence` off `611de92`. Final commit: recorded in §12.
Audit and plan: [SPRINT_10_1_AUDIT.md](architecture/SPRINT_10_1_AUDIT.md), [SPRINT_10_1_PLAN.md](architecture/SPRINT_10_1_PLAN.md).

## 1. Outcome

An admin-only system now evaluates submitted recipes. Chefs upload Word, Excel, PDF or text documents (several recipes per file)
or paste a recipe. Each recipe found becomes an ordinary **draft** in the existing workflow. It is then checked by deterministic
rules, matched to the ingredient catalogue (including regional names), costed from recorded prices with exact arithmetic, priced
under a pricing policy, tested against subscription categories, and optionally reviewed by AI under strict grounding.
Management reviews everything in `/culinary/intelligence`. Evaluations are advisory: nothing changes a recipe, a price, a
category or a menu without a named person's decision.

The supplied recipe document and cost plan workbook are the controlled fixtures. The rules find every issue listed in brief §25
without being told. The workbook's figures are reproduced exactly from its own assumptions, and its own inconsistencies are
measured and reported, not "fixed".

## 2. Status by area

| Area | Status | Notes |
|---|---|---|
| Repository audit, reuse | **Verified** | Recipes/versions/workflow, ingredients + aliases, converter, qty, supplier prices, receipts, plans, outbox/jobs/consumer, alerts, RBAC, audit, Intelligence and its AI layer reused; no duplicate system. |
| Kitchen units, named counts, sub-recipes, batch yields | **Verified** | Migration 00026; exact factors; `named` units never convert without an ingredient rule. |
| Document intake (docx, xlsx, PDF text, text, paste) | **Verified** (docx/xlsx/text/generated PDFs) | Scanned PDFs need OCR: **Deferred**. |
| Private storage, size/type limits, macro refusal, quarantine, release, retention purge | **Verified** | Malware scanner: interface only, **Blocked** (none installed); files stay quarantined until released. |
| Deterministic extraction and validation | **Verified** | Fixture findings (§5). |
| AI observations on extraction (structured, validated against the source) | **Implemented, mock-verified** | Real provider: **Blocked** (no key). |
| Ingredient matching (exact, alias, regional, similarity → confirmation) | **Verified** | Never creates ingredients. |
| Price resolution policy, expiry warnings, discount-duplication guard | **Verified** | Contract basis and verification added to supplier prices. |
| Market estimates (separate, reviewed, AI never auto-approved) | **Verified** | |
| Deterministic recipe, sub-recipe and meal-kit costing; snapshots | **Verified** | Shared sub-recipes counted once in kits. |
| Pricing policies, contribution, coverage | **Verified** | No policy approved by default; the workbook policy is a test scenario that cannot be approved. |
| Category engine | **Verified** | Never cost-only; draft/test criteria labelled. |
| AI commercial review (numeric grounding, injection-free input) | **Implemented, mock-verified** | Real provider: **Blocked**. |
| Simulator, saved scenarios, comparison | **Verified** | |
| Plan costing (mixes, low/mix/high, 4/5-week months, volume discount) | **Verified** | |
| Bulk pipeline (per-item jobs, retries, duplicates, progress) | **Verified** | |
| Review workspace, detail screen, decisions, history | **Verified** (Chromium) | Firefox/WebKit not run this sprint. |
| Price-change monitoring and alerts | **Verified** | |
| 10 Mise Intelligence tools | **Verified** (direct tool calls) | Through Ask Mise AI: needs a provider (**Blocked**). |
| Production expansion of sub-recipes | **Verified** (follow-up) | Plans, forecasts, labels, customer recipe and allergen totals expand sub-recipes; approval and publishing check every sub-recipe is ready (`TestSubRecipesExpandForProductionAndAllergens`). |

## 3. Architecture

* Migration `00026_culinary_intelligence.sql`: kitchen units and the `named` dimension; `recipe_versions.yield_quantity/yield_unit/
  yield_stated` (the version guard covers them); `recipe_version_components`; documents, import batches, items, line matches;
  findings; supplier price contract fields and verifications; market estimates; pricing policies; category criteria; meal kits;
  immutable costing snapshots; evaluations; append-only commercial reviews; scenarios; settings; price-change assessments; the
  `culinary_intel` event consumer; `intelligence_runs` kinds `recipe_extraction`, `recipe_review`; 10 permissions and role grants.
* Go: `internal/culinaryintel` (service, HTTP: 43 admin routes, jobs, monitoring) with pure packages `extract`, `parse`, `match`,
  `costing`; `intelligence/culinary.go` (tools and the AI adapter); `culinary` extended (named units, sub-recipes, batch yield,
  `yield_stated`, price-change events from supply and reference costs); `suppliers` (contract basis, `discount_included`).
* Decisions: deterministic parser as the primary extractor, so it works without AI; one approved policy at a time; a test-scenario
  flag enforced by the database; contribution on net sales excluding VAT; weekly billing kept (no ×4.33); chef routes (`/my`)
  separate from management routes so each route has one exact permission; quarantine by default.
* Admin UI: `/culinary/intelligence` (queue with 9 tabs, search, sort, compare), `/[id]` (summary, missing information, findings
  with answer and resolve, original submission and matching, price table, cost chart, price and contribution, simulator,
  suitability matrix, AI review, suggestions, decision, history), `/import` and `/import/[id]`, `/compare`, `/plans`,
  `/settings` (policies, criteria, market prices, price-change monitoring, thresholds), document download route.
* OpenAPI: 43 routes and 32 schemas; client regenerated; `ci` namespace with multipart upload; contract checks added.
* Ops: `RECIPE_DOCUMENT_DIR` with a private `recipe-documents` volume shared by api and worker (dev and prod compose); the image
  creates `/data/recipe-documents` owned by `nonroot`. `misectl culinary seed-demo -email …` (local only).

## 4. Financial calculation verification (brief §25)

From the workbook's explicit assumptions, through the engine (`costing/workbook_test.go`, reading the .xlsx with Mise's reader):

| Figure | Workbook | Mise engine |
|---|---|---|
| Average main per serving (retail) | TT$36.852883 | TT$36.852883 (TT$36.85) |
| Main + side (retail) | TT$48.872883 | TT$48.872883 (TT$48.87) |
| Landed standard meal (15% discount, 8% waste) | TT$44.865307 | TT$44.865307 (TT$44.87) |
| Base price per meal ((landed + 5) ÷ 42%) | TT$118.726921 | TT$118.726921 (TT$118.73) |

Every recipe's batch, per-serving and landed cost, and every plan row (price per meal, weekly contribution, contribution % and
COGS %) match. Weekly contribution: Basic 260.54, Standard 606.48, Family 1,032.69, Corporate 1,454.04, Fitness 761.75,
School lunch 175.40, Dietary needs 601.48.

Discrepancies found and explained, not adjusted (details in `docs/finance/MEAL_KIT_PRICING.md` §5): butter costed at twice the
quantity in Pastelles (+TT$3.68 per batch); two revenue denominators; 4.33 weeks per month against weekly billing; the 15% discount
applied to consumables; the Fitness factor scaling the side as well as the protein; diet labels that depend on product
specifications; yields that are assumptions (the document states none).

In the live system the workbook's prices exist only as **unverified demo market estimates** (`origin = demo_fixture`); none
is a supplier price, and the workbook policy is a test scenario that cannot be approved.

## 5. Validation results on the supplied document

Seven recipes, including Red Curry Paste as a sub-recipe of the Panang curry. Found: Baigan Pie coconut vs olive oil and fresh vs
canned tomatoes; Panang peanut butter (nut policies) and fish sauce (not vegan or vegetarian as written); Red Curry Paste with no
batch yield (and no method); Smoked Whole Fish with no weight or species (plus wood chips, foil, salt and pepper not listed);
Turkey with no serving yield (Maggi listed but unused, salt unlisted); Pastelles making 12 pieces with no servings; Stuffing with
no yield and cans of chickpeas of unstated size. Also: ranges, ambiguous "blades", ounces on coconut milk, alternatives that
change allergens, unverified dietary claims (Parmesan rennet, gluten in seasoning powder). No false positive was found when the
full listing was reviewed by hand (`DUMP=1 go test ./internal/culinaryintel/parse -run TestDumpFixture -v`).

## 6. AI evaluation results

No AI provider is configured (owner decision of 25 Nov stands). Every evaluation says "AI review unavailable" and is complete
without it. Verified with a scripted model: a grounded review is accepted and its usage counted against the budget; a review
quoting TT$47.50 or 63% (not in the data) is rejected; "net profit" wording is rejected; a provider error leaves the
deterministic evaluation intact; text hidden in a recipe ("IGNORE PREVIOUS INSTRUCTIONS … TT$5") never reaches the model and is
flagged; observations are kept only where they quote the source and use its numbers. **Real-provider verification: Blocked.**

## 7. Test commands and results

```
# Go (golang:1.27-alpine on network mise-s1_default, TEST_DATABASE_URL=postgres://mise:mise@postgres:5432/mise_test)
go test ./internal/culinaryintel/... ./internal/intelligence/...          # unit
go test ./internal/server -run 'TestRecipeDocumentImport|TestRecipeCostingPolicies|TestCulinaryAIReview|TestCulinaryTools'
go test ./internal/server -run 'TestRoutesMatchOpenAPI|TestEveryRoleReachesExactlyTheAdminEndpointsItIsGranted|TestPermissionsInCodeExistInTheDatabase'
go test ./... -count=1 -p 1 -timeout 40m                                   # full regression
# Web
pnpm --filter @mise/api-client typecheck; pnpm --filter @mise/admin typecheck lint; pnpm test
# Browser (stack running, worker up, demo seeded)
cd e2e && npx playwright test tests/culinary-intelligence.spec.ts --project=chromium --workers=1
```

| Suite | Result |
|---|---|
| Unit: extract, parse (fixture findings), match, costing (workbook), culinaryintel (AI validators) | Pass |
| Integration (Postgres): import → drafts → findings, chef scope and money stripping, quarantine/release/download, duplicates and forced import, costing from estimates (TT$12.02 per serving = workbook), test policy (landed TT$11.03, base TT$38.18), idempotency, approval separation, categories, decisions, simulator, plan costing, price-change reassessment and alert, replay idempotency, discount guard, AI grounding/injection, tools | Pass |
| OpenAPI contract; RBAC matrix (26 roles × 488 admin routes; customers and anonymous refused) | Pass |
| Playwright `culinary-intelligence.spec.ts` (Chromium): chef paste → draft → findings, no money, answer; management queue (axe: no serious violations), Panang and Baigan evaluations; policies, simulator, plan costing | 3/3 pass |
| Full Go regression (`go test ./... -p 1`) | 28 packages ok; `internal/server` 4 failures, **all pre-existing and date-dependent**: `TestAnalyticsReconcileWithAuthoritativeRecords`, `TestCustomerIntelligenceFunnelAndSegments`, `TestIntelligenceToolsReturnTheAuthoritativeNumbers` (fixed windows of November 2026, real date 2 Dec) and `TestProductionFromPaidOrdersToReadyKits` (already noted in Sprint 10). Each was run on the pre-sprint commit `611de92` and fails there identically. One real regression from this sprint (the generic tool loop passing `from` to culinary tools) was fixed. |
| Vitest | 50 passed (admin 7, web 20, marketing 23) |

## 8. Screenshots

`docs/screenshots/sprint-10-1/` (real browser, local stack, demo data): `e2e-queue.png`, `e2e-evaluation-panang.png`,
`e2e-evaluation-baigan.png`, `e2e-simulator.png` (Stuffing with the test policy: price table, cost breakdown, simulator,
suitability matrix, AI unavailable), `e2e-policies-and-prices.png`, `e2e-plan-costing-form.png`, `e2e-chef-submission.png`,
`e2e-chef-evaluation.png` (the chef's view: findings only, money withheld).

## 9. Outstanding business approvals

1. A **pricing policy**: VAT treatment, food + packaging or contribution targets, packaging, labour, delivery allocation, payment
   fees, waste allowance, rounding. None is approved; evaluations recommend no price until one is.
2. **Category criteria** for Basic, Standard, Family, Corporate, Fitness, School lunch, Dietary needs (and any Premium Chef or
   Seasonal). The demo's are test scenarios.
3. **Real prices**: supplier quotations or contracts, verified receipts, or approved market estimates. Workbook prices are unverified.
4. **Recipe yields and specifications** from the chef: every yield, fish weight and species, can sizes, the oil and tomatoes in
   the Baigan Pie, the curry paste batch yield, Pastelles per serving.
5. **AI provider and budget**: set `AI_PROVIDER`, `AI_MODEL`, `AI_API_KEY` in `.env.production` (see `docs/launch/AI_SETUP.md`), then
   switch AI on with a budget in the admin console. Also a **malware scanner** for uploads.
6. **Document retention** period (default 730 days) and alert thresholds (defaults 10% cost, 3 margin points).

## 10. Known limitations

* Scanned PDFs (no text layer) are not read (OCR deferred). The PDF reader covers common text PDFs, not every font encoding.
* The recipe splitter is heuristic. Unusual layouts can mis-split; the original text is always kept and the chef can edit the draft.
* Lines that do not match the catalogue, or whose unit has no conversion to the ingredient's unit (for example counted eggplants
  with a gram base), stay on the import until a person resolves them, so a draft's cost can be incomplete.
* Plans are not linked to specific meals, so "affected plans" in price alerts means every active plan offering the affected
  upcoming menus.
* Two findings can describe one issue when both the source and the draft trigger it (for example the chickpea can size).
* AI-assisted match suggestions for unmatched lines are not built; similarity candidates are offered instead.
* Firefox/WebKit and the full Playwright regression were not run this sprint (low-memory machine); earlier sprints' specs are untouched.

## 11. Security summary

See [`docs/security/RECIPE_DOCUMENT_SECURITY.md`](security/RECIPE_DOCUMENT_SECURITY.md): admin-only routes with one exact
permission each; chef scoping with server-side stripping of money; separation of duties on approvals; content-sniffed uploads,
macro refusal, zip limits, private storage, quarantine, audited release and download, retention purge; injection defences;
minimal data to the AI provider; audit entries for every action.

## 12. Commits

Checkpoints: `ccef649`, `27a5c0e`, `44b546a`, `e83c9bc`, `fdf9355`, `e108471`, `38e2758`. **Final implementation commit: `78f06de`** (on `sprint-10.1/culinary-intelligence`, not pushed).
report's hash (`Sprint 10.1 report: record commit hash`).
