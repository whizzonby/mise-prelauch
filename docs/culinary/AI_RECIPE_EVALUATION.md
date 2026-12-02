# Recipe evaluation (Sprint 10.1)

Admin-only. Code: `services/api/internal/culinaryintel` (service, HTTP, jobs) with pure packages `extract`, `parse`, `match`,
`costing`. UI: `/culinary/intelligence`.

An evaluation is **advisory**. It never changes a recipe, a price, a category, an allergen or nutrition claim, or a menu. People
decide in the existing recipe workflow and in recorded commercial decisions.

## 1. Flow

```
Chef submits (upload / paste / structured editor)
  → documents stored privately, quarantined                       (documents.go)
  → job culinaryintel.process_batch: extract text, split recipes  (extract, parse)
  → job culinaryintel.draft_item (one per recipe, retried alone):
       duplicate check → match ingredients → ordinary DRAFT recipe version
       → optional AI observations (validated against the source text)
       → evaluation (deterministic) → optional AI commercial review (validated)
  → review workspace: findings, chef answers, commercial decision
  → existing workflow: submit → culinary review → nutrition sign-off → approval → publish
```

Imported recipes are ordinary `draft` versions owned by the submitting chef. The document as extracted (`recipe_import_items.extraction`
and `source_text`) is never edited; references (`p12`, `Lines!14`, `page 2 line 7`) point back into it.

## 2. Extraction (deterministic)

| Format | Reader | Notes |
|---|---|---|
| Word .docx | zip + XML (stdlib) | Paragraphs, styles, list paragraphs, tables (cells joined by tabs). |
| Excel .xlsx | zip + XML | Every sheet; **cached values only** (formulas never evaluated); hidden sheets flagged; external links ignored. |
| PDF | own text reader | Flate streams, object streams, ToUnicode maps, Tj/TJ/'/". Encrypted PDFs refused. Scanned PDFs: "needs OCR" (not supported). |
| Plain text / pasted | lines | — |

Type is sniffed from content, never the name. Macro-enabled files and files containing `vbaProject.bin` are refused.

The splitter finds a recipe title (short line followed within three lines by a quantity line), sections ("The Sauce:", "Filling"),
ingredient lines, a method header or method sentences. The line grammar reads fractions (`1/4`, `½`, `1 ½`), ranges (`1 1/2 to 2
cups`), units (exact kitchen units and named counts), size words, "or" alternatives with their own quantities, bracketed notes,
"to taste", "as needed", "optional", and a second measure in brackets (`(about 2 1/2 pounds)`). Yields, piece counts ("into 12
equal dough balls"), batch yields ("makes about 1 cup"), times and equipment are read only when stated.

## 3. Validation rules

Every finding has `source` = `deterministic` (rule) or `ai` (observation), a severity (`blocker`, `warning`, `info`) and a stable
fingerprint, so a re-run updates instead of duplicating and findings that no longer apply become `superseded`.

| Code | What it catches |
|---|---|
| `missing_quantity`, `to_taste`, `quantity_range` | No quantity, seasoning to taste, a range (costed at the upper figure, labelled). |
| `missing_yield`, `yield_not_confirmed` | No servings stated. The draft's `yield_stated=false` keeps the column default from passing as a yield; final approval is blocked until confirmed. |
| `missing_sub_recipe_yield` | A recipe used by another has no batch yield, so the share used cannot be costed. |
| `unclear_portion` | Pieces stated, servings not. |
| `ambiguous_unit` | Unit words with no size ("blades"), ounces on liquids (weight or fluid?). |
| `unspecified_package_size` | "2 cans" without the can size. |
| `missing_protein_weight`, `missing_species` | Meat/fish counted not weighed; "whole fish" with no species. |
| `count_without_weight`, `count_with_weight` | Produce counted not weighed (sizes vary). |
| `method_ingredient_not_listed`, `listed_not_used` | Method vs list, with regional synonyms (baigan = eggplant…); "mix all ingredients" suppresses the second. |
| `contradictory_specification` | The method names another variant of a listed ingredient (olive vs coconut oil, canned vs fresh tomatoes). |
| `alternative_ingredients`, `alternative_changes_allergens` | "X or Y" lines; allergen differences between the options. |
| `potential_allergen` | Keyword allergens (peanuts and tree nuts as warnings for nut-free policies). Absence of a keyword is never "free from". |
| `unsupported_dietary_claim`, `unverified_dietary_claim`, `not_vegan_as_written` | Claims ruled out, or depending on a product specification (Parmesan rennet; wheat in seasoning powders). |
| `consumable_listed` | Non-food items (bags, foil, wood chips) costed as consumables. |
| `embedded_instructions` | Text aimed at an automated system; treated as text only. |
| `missing_price`, `missing_conversion`, `expired_price`, `unverified_price`, `approximate_conversion`, `sub_recipe_incomplete` | From costing. |
| `commercial_*` | Policy threshold failures (cost ceiling, minimum contribution). |

Chefs answer findings (`respond`); reviewers close them (`resolve`/`dismiss`). Corrections are made by editing the draft (or a new
revision) and re-evaluating; the original submission is never silently corrected.

### Reference fixture results (brief §25)

Running the rules on the supplied document finds, without being told: Baigan Pie coconut vs olive oil and fresh vs canned tomatoes;
Panang Curry peanut butter (peanuts) and fish sauce (fish; not vegan or vegetarian as written); Red Curry Paste missing batch yield
(it is used by the curry) and no method; Smoked Whole Fish counted not weighed and no species, plus wood chips, foil, salt and pepper
used but not listed; Turkey no serving yield, Maggi listed but unused, salt unlisted; Pastelles 12 pieces with no servings; Stuffing
no yield, cans of chickpeas with no size, eggplants and tomatoes counted. Tests: `parse/fixture_test.go`,
`server/culinary_intel_test.go`.

## 4. Ingredient matching

`match.Find`: exact name → recorded alias → normalised (descriptors, plurals) → **regional dictionary** (baigan/melongene →
eggplant, geera/jeera → cumin, channa/chick peas → chickpea, shado beni → culantro, promasa → corn flour, …) → word similarity.
Exact, alias and dictionary results are `matched`; anything weaker or ambiguous (channa: canned or dried?) is
`needs_confirmation` with candidates. Unmatched lines stay on the import. **No ingredient is created automatically.** A confirmed
match adds the line to the open draft if its unit converts to the ingredient's base unit.

## 5. AI layer (optional)

The provider, switch, monthly budget, prices and usage ledger are Mise Intelligence's (`intelligence_ai_settings`,
`intelligence_runs` with kinds `recipe_extraction` and `recipe_review`). With no provider configured (the current state) the
evaluation is complete without AI and says so.

* **Observations** (`ObserveSystemPrompt`, schema `ObserveSchema`): the model reads the item's source text, marked untrusted. Kept
  only if every quoted line/quote appears in the source and every number in a concern appears in the source
  (`ValidateObservation`); kept ones become `source=ai`, `info` findings.
* **Commercial review** (`ReviewSystemPrompt`, `ReviewSchema`): the model receives deterministic results only (never the document
  text), as data. Every number in its output must equal a figure it was given (or that figure rounded as written; cents also in
  TT$, basis points also as %); "net profit"/"profit margin" wording is refused. Any violation discards the review
  (`ai_status=rejected`, reason stored). Provider failures leave `ai_status=failed`; the deterministic evaluation stands.
* No tools are offered to either call; nothing the model writes can change data.

## 6. Bulk and idempotency

Each recipe is its own job (`draft_item`), retried by the job runner; one failure marks only that item and the batch ends
`completed_with_errors`. Items are unique per (batch, document, position). Duplicates (same normalised text, or a recipe of the same
name) are marked and not drafted unless imported anyway. Evaluations are keyed by version + content timestamp + policy + day;
"force" adds a random nonce. `EvaluateMany` queues up to 200.
