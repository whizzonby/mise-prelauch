# Sprint 10.1 plan: culinary intelligence, recipe costing and commercial evaluation

Brief: `E:\FULL MISE DEV\Sprint 10.1`. Audit: [SPRINT_10_1_AUDIT.md](SPRINT_10_1_AUDIT.md). Branch `sprint-10.1/culinary-intelligence`
off `611de92`. Resume from **Progress** at the bottom after any interruption.

## 1. Decisions

| Topic | Decision | Why |
|---|---|---|
| Package | New top-level `internal/culinaryintel` (service, HTTP, jobs) with pure sub-packages `.../extract`, `.../parse`, `.../costing` (no DB) | Keeps `culinary` focused; pure engines are unit-testable; RBAC matrix test reads `internal/*/*.go`. |
| Recipe model | Extend `culinary` minimally: version `yield_quantity` + `yield_unit` (batch yield, e.g. 1 cup), `recipe_version_components` (sub-recipes), copied by `Revise`, editable only in drafts | Brief §3/§9 sub-recipes; reuse versioning and immutability triggers. |
| Units | Migration adds lb, oz, cup, tbsp, tsp, fl_oz (exact) and `named` count units; converter treats each named unit as its own dimension | Brief §6; no generic volume→mass. |
| Imported recipes | Become ordinary `draft` versions with `import_item_id`; originals and per-line source references kept | Brief §3 "remain drafts until reviewed"; §4 "never silently correct". |
| Extraction | Deterministic parser first; AI structured extraction (JSON schema, validated by Go) only when AI is enabled; AI output is a *suggestion* compared with the deterministic parse | Works without a key; brief §3 "structured AI outputs validated by the backend". |
| Findings | `source`: `deterministic` or `ai`; severity blocker / warning / info; chef responses per finding; corrected version supersedes | Brief §4. |
| Matching | normalise → exact name/alias → regional dictionary (baigan, melongene, geera, channa, …) → token similarity; < certain ⇒ `needs_confirmation`; AI suggestion only for unresolved; never creates ingredients | Brief §5. |
| Prices | Resolution order: approved contract → valid quotation / price list → verified receipt (≤ 90 days) → approved market estimate. Expired = warning, still shown as such; missing = no price (cost incomplete) | Brief §7–8. |
| Discount | Policy discount applies only to `market_estimate` prices flagged retail and not `discount_included` | Brief §7 last bullet. |
| Money | `big.Rat` internally, integer minor units out, rounded once per reported figure | Brief §9. |
| Pricing policy | Table of policies, `draft`/`approved`/`archived`, `is_test_scenario`; only an approved non-test policy is "production"; the workbook policy exists only in tests and the demo seeder (test scenario) | Brief §11. |
| Contribution | Denominator = **net sales excluding VAT** (selling price ÷ (1 + VAT) when VAT-inclusive; = price when excluded); contribution = net sales − direct variable costs in scope; each cost component reports included / missing / not applicable; incomplete coverage shown | Brief §12. |
| Categories | `commercial_category_criteria` (category key, optional plan link, status, JSON criteria); results eligible / conditional / ineligible / insufficient_data, each with reasons; none approved by default | Brief §13. |
| AI review | Structured output; inputs = deterministic results only (no supplier names/contracts); every number validated against the deterministic figures (reuse intelligence validator); fails closed (review discarded, reason stored) | Brief §14, §24. |
| Jobs | `culinaryintel.extract_document`, `culinaryintel.evaluate_recipe`, `culinaryintel.price_changed`; idempotency keys = content hash + version + policy | Brief §18, §22. |
| Price events | `suppliers.RecordPrice` and receipts emit outbox `ingredient_price.changed`; consumer → job | Brief §22. |
| Storage | `DocumentStore` interface, local private directory `RECIPE_DOCUMENT_DIR` (outside web roots), SHA-256 names, 10 MB/file, 20 files/batch; quarantine until scanner clean or audited manual release | Brief §24. |
| UI | `/culinary/intelligence` (queue, compare), `/culinary/intelligence/[id]` (detail + simulator), `/culinary/intelligence/import`, `/culinary/intelligence/plans` (plan costing), `/culinary/intelligence/settings` (policies, criteria, market prices) | Brief §19–20. |

## 2. Permissions (migration 00026)

| Permission | Meaning | Roles |
|---|---|---|
| `recipe_intel.submit` | Upload documents / bulk-submit own recipes; read own findings | chef, culinary_director, admin, super_admin |
| `recipe_intel.read` | Read every evaluation's findings and status (not money) | culinary_director, nutritionist, production_manager, procurement_manager, finance, admin, super_admin |
| `recipe_costing.read` | Ingredient prices, supplier refs, cost breakdowns | culinary_director, finance, production_manager, procurement_manager, admin, super_admin |
| `recipe_commercial.read` | Selling prices, contribution, categories, plan costing, scenarios | culinary_director, finance, admin, super_admin |
| `recipe_commercial.manage` | Draft policies/criteria, run & save scenarios, request evaluations | finance, culinary_director, admin, super_admin |
| `recipe_commercial.approve` | Approve policies/criteria, record commercial review decisions | finance, super_admin |
| `market_prices.manage` | Record market price estimates | procurement_manager, finance, admin, super_admin |
| `market_prices.approve` | Verify/approve estimates | finance, super_admin |
| `recipe_documents.release` | Release a quarantined document | culinary_director, super_admin |
| `intelligence_culinary.read` | Culinary domain of Mise Intelligence | culinary_director, finance, super_admin (+ admin) |

Chefs: own recipes only (service-scoped), findings only; money fields stripped server-side.

## 3. Stages

1. Audit + plan (this file).
2. Migration 00026 (units, sub-recipes, documents, imports, findings, matches, market estimates, price basis, policies, criteria,
   kits, snapshots, evaluations, scenarios, permissions); converter `named` dimension; sub-recipes in drafts/revise.
3. Pure engines: `extract` (docx/xlsx/pdf/text), `parse` (recipe splitter + ingredient grammar), validation rules, matcher, costing,
   pricing/contribution, categories, plan costing. Unit tests incl. **fixture tests** (§25) and **workbook reproduction**.
4. Service + HTTP: documents (upload/quarantine/download/retention), import batches + items → drafts, findings + chef responses,
   matching confirmation, market estimates, price resolution, evaluation run + snapshots, kits, policies, criteria, simulator +
   scenarios, plan costing, commercial review decisions; jobs + idempotency; price-change consumer + alerts.
5. AI: extraction schema, review schema + numeric grounding + injection defences; 10 Intelligence tools.
6. OpenAPI + client regeneration; Go integration tests (Postgres) incl. RBAC/unauthorized/customer/chef-scope/prompt injection.
7. Admin UI pages; misectl demo seeder (fixtures as test-scenario data); Playwright spec; screenshots.
8. Docs (§27), regression, report, commit.

## 4. Out of scope / blocked

Real AI provider verification (no key), malware scanner install, OCR for scanned PDFs, publishing any price or policy, customer
app changes.

## Progress

- [x] Stage 1 audit + plan
- [x] Stage 2 migration + culinary model extensions (checkpoint ccef649)
- [x] Stage 3 pure engines + fixture/workbook tests (ccef649)
- [x] Stage 4 service, HTTP, jobs, price monitoring
- [x] Stage 5 AI review + 10 Intelligence tools (AI extraction deferred: deterministic parser is the extractor)
- [x] Stage 6 OpenAPI/client + integration tests (RBAC matrix 488 routes, contract test pass)
- [x] Stage 7 admin UI, seeder, Playwright (3/3), screenshots
- [x] Stage 8 docs, regression, report, commit (docs/SPRINT_10_1_REPORT.md)
