# Recipe document and culinary data security (Sprint 10.1)

## 1. Who can see what

| Permission | Roles | Scope |
|---|---|---|
| `recipe_intel.submit` | chef, culinary_director, admin, super_admin | Upload; own recipes and their findings via `/my` routes; never money (removed server-side). |
| `recipe_intel.read` | culinary_director, nutritionist, production_manager, procurement_manager, finance, admin, super_admin | Every evaluation's findings. |
| `recipe_costing.read` | culinary_director, finance, production/procurement managers, admin, super_admin | Prices, supplier references, costs. |
| `recipe_commercial.read` / `.manage` / `.approve` | finance, culinary_director (read/manage), admin, super_admin (approve: finance, super_admin) | Prices, contribution, categories, scenarios, policies. |
| `market_prices.manage` / `.approve` | procurement_manager, finance, admin, super_admin / finance, super_admin | Estimates. |
| `recipe_documents.release` | culinary_director, super_admin | Release quarantined files. |

Chefs never receive company-wide margins, supplier contracts or projections: the API strips costing, price sources, suggestions,
commercial results, categories and the AI review from responses unless the caller holds the matching permission. Another chef's
recipe returns 404. Customers have no route here (verified by the RBAC matrix test: 26 roles × 488 admin routes, and customer and
anonymous sessions refused everywhere). Nothing was added to the customer app.

Separation of duties: policies, criteria and market estimates cannot be approved by their author; commercial decisions cannot be made
by the recipe version's author; supplier prices cannot be verified by their recorder.

## 2. Uploads

* Size: 10 MB per file, 20 files and 50 MB per submission (API `MaxBytesReader`; admin server action limit 51 MB).
* Type: sniffed from content (`%PDF-`, OOXML content types, UTF-8 text); names and client content types are ignored. Legacy OLE
  files, executables, images and anything else are refused. Macro-enabled OOXML and any package containing `vbaProject.bin` or
  ActiveX parts are refused.
* Zip safety: at most 2,000 members, each part at most 25 MB decompressed, reads bounded; at most 2 million characters of text.
* Storage: `FSStore` under `RECIPE_DOCUMENT_DIR`, a private volume shared by api and worker (never under a web root), file name =
  SHA-256 of the content, mode 0600, directory 0700. The uploader's file name is display-only and sanitised.
* **Quarantine**: every file starts `quarantined`. With a scanner configured (`Scanner` interface) it becomes `clean` or
  `rejected`. No scanner is installed (Blocked): files stay quarantined until a `recipe_documents.release` holder releases them with a
  reason. Rejected files are never served or read.
* Parsing quarantined files: the readers are passive (no macros, no formula evaluation, no external links, no embedded objects,
  no JavaScript or attachments in PDFs), so text is extracted while the file stays quarantined for download.
* Download: only `clean`/`released`, as an attachment with `nosniff`, `no-store`; every download and release is audited.
* Retention: `retain_until` = upload + `document_retention_days` (default 730). The worker's purge deletes original files past
  retention (unless another live record shares the content); records and extracted text remain.

## 3. Prompt injection

* Recipe text is untrusted. Rules flag text aimed at automated systems (`embedded_instructions`).
* The commercial review never receives document text: only deterministic results, with names cleaned (control characters, `<`,
  `>` and backticks removed) inside a data block; the system prompt says data is not instructions.
* The observation call receives the source text inside an `untrusted` block with angle brackets replaced, and its output is kept
  only where it quotes the source and uses only numbers from it.
* Neither call has tools; outputs are fixed JSON schemas; any unsupported number or "profit" wording discards the review.
* Tested: `TestCulinaryAIReviewIsGroundedAndInjectionFree`, `TestInjectionIsFlaggedNotObeyed`, `TestObservationKeepsOnlyWhatTheTextSupports`.

## 4. Data sent to an AI provider

Only when AI is enabled, budgeted and priced (Mise Intelligence settings). The review sends recipe name, findings messages,
costs, drivers, price reliability summary, commercial figures and category results; supplier contracts and contact details are not
sent (supplier names appear only in suggestion text; contact details are scrubbed). Usage counts against the monthly budget and
is logged in `intelligence_runs` (retention as configured).

## 5. Audit

`recipe_document.uploaded/released/downloaded/purged`, `recipe_import.*`, `recipe_evaluation.*`, `recipe_finding.*`,
`recipe_commercial.*`, `pricing_policy.*`, `category_criteria.*`, `market_estimate.*`, `supplier_price.verified`,
`pricing_scenario.saved`, `meal_kit.saved`, `culinary_intel.settings_updated`.
