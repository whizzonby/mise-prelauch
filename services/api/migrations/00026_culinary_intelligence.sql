-- Sprint 10.1: culinary intelligence, recipe costing and commercial evaluation.
--
-- Extends the recipe model (kitchen units, batch yields, sub-recipes) and adds
-- an admin-only evaluation layer beside the existing approval workflow:
-- private recipe documents, imports that become ordinary draft versions,
-- validation findings, ingredient matches, market price estimates, a
-- supplier price basis, pricing policies, category criteria, meal kits,
-- immutable costing snapshots, evaluations, commercial review decisions,
-- pricing scenarios and price-change assessments.
--
-- Nothing here approves a price, a policy or a category: approvals are
-- explicit rows written by authorized people. Workbook figures are never
-- loaded by this migration.

-- +goose Up

-- ---------------------------------------------------------------- units

-- Exact kitchen factors need more than 6 decimals (1 tbsp = 14.78676478125 ml).
ALTER TABLE units_of_measure ALTER COLUMN to_base TYPE numeric(30, 12);
ALTER TABLE units_of_measure DROP CONSTRAINT units_of_measure_dimension_check;
-- 'named' units (clove, bunch, can, ...) each measure only themselves: the
-- converter never relates two named units, or a named unit to a piece,
-- without an ingredient-specific conversion.
ALTER TABLE units_of_measure ADD CONSTRAINT units_of_measure_dimension_check
    CHECK (dimension IN ('mass', 'volume', 'count', 'portion', 'named'));

INSERT INTO units_of_measure (code, name, dimension, to_base, position) VALUES
    ('oz',      'Ounces (avoirdupois)',  'mass',   28.349523125,     7),
    ('lb',      'Pounds',                'mass',   453.59237,        8),
    ('tsp',     'Teaspoons (US)',        'volume', 4.92892159375,    9),
    ('tbsp',    'Tablespoons (US)',      'volume', 14.78676478125,   10),
    ('fl_oz',   'Fluid ounces (US)',     'volume', 29.5735295625,    11),
    ('cup',     'Cups (US)',             'volume', 236.5882365,      12),
    ('clove',   'Cloves',                'named',  1, 20),
    ('bunch',   'Bunches',               'named',  1, 21),
    ('stalk',   'Stalks',                'named',  1, 22),
    ('sprig',   'Sprigs',                'named',  1, 23),
    ('leaf',    'Leaves',                'named',  1, 24),
    ('head',    'Heads',                 'named',  1, 25),
    ('can',     'Cans',                  'named',  1, 26),
    ('pack',    'Packs',                 'named',  1, 27),
    ('handful', 'Handfuls',              'named',  1, 28),
    ('sheet',   'Sheets',                'named',  1, 29),
    ('batch',   'Batches (sub-recipe)',  'named',  1, 30)
ON CONFLICT (code) DO NOTHING;

-- ---------------------------------------------------------------- recipe model

-- What one batch of the BOM makes as a quantity (a sub-recipe's yield, such
-- as 1 cup of curry paste). NULL = not stated.
ALTER TABLE recipe_versions
    ADD COLUMN yield_quantity numeric(14, 3) CHECK (yield_quantity IS NULL OR yield_quantity > 0),
    ADD COLUMN yield_unit     text REFERENCES units_of_measure (code),
    ADD CONSTRAINT recipe_versions_yield_pair CHECK ((yield_quantity IS NULL) = (yield_unit IS NULL)),
    -- false: an imported recipe whose document states no yield; yield_servings
    -- then holds the column default and must not be used until confirmed.
    ADD COLUMN yield_stated boolean NOT NULL DEFAULT true;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION recipe_version_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'recipe versions are never deleted' USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status IN ('draft', 'changes_requested') THEN
        RETURN NEW;
    END IF;
    -- Past the draft stage only the workflow columns move.
    IF (NEW.recipe_id, NEW.number, NEW.yield_servings, NEW.serving_size, NEW.serving_size_g, NEW.kitchen_prep_minutes,
        NEW.customer_cook_minutes, NEW.storage_instructions, NEW.packaging_instructions, NEW.customer_instructions,
        NEW.dietary_tags, NEW.cross_contact_note, NEW.author_id, NEW.based_on, NEW.created_at, NEW.yield_quantity, NEW.yield_unit, NEW.yield_stated)
       IS DISTINCT FROM
       (OLD.recipe_id, OLD.number, OLD.yield_servings, OLD.serving_size, OLD.serving_size_g, OLD.kitchen_prep_minutes,
        OLD.customer_cook_minutes, OLD.storage_instructions, OLD.packaging_instructions, OLD.customer_instructions,
        OLD.dietary_tags, OLD.cross_contact_note, OLD.author_id, OLD.based_on, OLD.created_at, OLD.yield_quantity, OLD.yield_unit, OLD.yield_stated) THEN
        RAISE EXCEPTION 'recipe version % is % and cannot be edited', OLD.id, OLD.status USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status IN ('approved', 'published', 'archived') AND NEW.status IN ('draft', 'submitted', 'under_review', 'changes_requested') THEN
        RAISE EXCEPTION 'recipe version % is % and cannot reopen', OLD.id, OLD.status USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status IN ('published', 'archived') AND NEW.effective_from IS DISTINCT FROM OLD.effective_from THEN
        RAISE EXCEPTION 'the effective week of a published version is fixed' USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- A sub-recipe used by a version: quantity in the sub-recipe's yield unit, in
-- 'batch' (a share of one batch) or in 'portion' (its servings).
CREATE TABLE recipe_version_components (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    version_id    uuid NOT NULL REFERENCES recipe_versions (id) ON DELETE CASCADE,
    position      smallint NOT NULL CHECK (position BETWEEN 0 AND 50),
    sub_recipe_id uuid NOT NULL REFERENCES recipes (id) ON DELETE RESTRICT,
    quantity      numeric(14, 3) NOT NULL CHECK (quantity > 0),
    unit          text NOT NULL REFERENCES units_of_measure (code),
    note          text NOT NULL DEFAULT '' CHECK (char_length(note) <= 300),
    CONSTRAINT recipe_version_components_position UNIQUE (version_id, position)
);
CREATE INDEX recipe_version_components_sub_idx ON recipe_version_components (sub_recipe_id);
CREATE TRIGGER recipe_components_guard BEFORE INSERT OR UPDATE OR DELETE ON recipe_version_components
    FOR EACH ROW EXECUTE FUNCTION recipe_content_guard();

-- ---------------------------------------------------------------- documents and imports

CREATE TABLE recipe_import_counters (last bigint NOT NULL DEFAULT 0);
INSERT INTO recipe_import_counters DEFAULT VALUES;

CREATE TABLE recipe_import_batches (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code         text NOT NULL UNIQUE,
    title        text NOT NULL DEFAULT '' CHECK (char_length(title) <= 120),
    chef_id      uuid REFERENCES chef_profiles (id) ON DELETE SET NULL,
    status       text NOT NULL DEFAULT 'queued'
                 CHECK (status IN ('queued', 'processing', 'completed', 'completed_with_errors', 'failed')),
    created_by   uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz
);

-- Original files, kept privately as uploaded. stored_name is the SHA-256 of
-- the content; nothing from the uploader's file name reaches the file system.
CREATE TABLE recipe_documents (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id        uuid REFERENCES recipe_import_batches (id) ON DELETE SET NULL,
    sha256          text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    original_name   text NOT NULL CHECK (char_length(original_name) BETWEEN 1 AND 200),
    media_type      text NOT NULL CHECK (media_type IN (
                        'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
                        'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
                        'application/pdf', 'text/plain')),
    size_bytes      integer NOT NULL CHECK (size_bytes > 0),
    -- quarantined until a scanner clears it (clean) or an authorized person
    -- releases it (released); rejected files are never served.
    status          text NOT NULL DEFAULT 'quarantined' CHECK (status IN ('quarantined', 'clean', 'released', 'rejected')),
    scan_result     text NOT NULL DEFAULT '' CHECK (char_length(scan_result) <= 300),
    scanned_at      timestamptz,
    released_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    released_at     timestamptz,
    release_reason  text NOT NULL DEFAULT '' CHECK (char_length(release_reason) <= 300),
    text_chars      integer,
    extraction_note text NOT NULL DEFAULT '' CHECK (char_length(extraction_note) <= 500),
    chef_id         uuid REFERENCES chef_profiles (id) ON DELETE SET NULL,
    uploaded_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    retain_until    date NOT NULL,
    purged_at       timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX recipe_documents_sha_idx ON recipe_documents (sha256);
CREATE INDEX recipe_documents_batch_idx ON recipe_documents (batch_id);

-- One recipe found in a document (or entered by hand), before and after it
-- became a draft recipe version.
CREATE TABLE recipe_import_items (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id             uuid NOT NULL REFERENCES recipe_import_batches (id) ON DELETE CASCADE,
    document_id          uuid REFERENCES recipe_documents (id) ON DELETE SET NULL,
    position             smallint NOT NULL CHECK (position BETWEEN 0 AND 500),
    title                text NOT NULL DEFAULT '' CHECK (char_length(title) <= 200),
    status               text NOT NULL DEFAULT 'pending'
                         CHECK (status IN ('pending', 'extracted', 'drafted', 'duplicate', 'failed', 'discarded')),
    method               text NOT NULL DEFAULT 'deterministic' CHECK (method IN ('deterministic', 'ai', 'manual')),
    -- The structured recipe as extracted (never edited afterwards) and the
    -- source references of each part (paragraph, sheet!cell, page).
    extraction           jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(extraction) = 'object'),
    source_text          text NOT NULL DEFAULT '' CHECK (char_length(source_text) <= 60000),
    ai_suggestion        jsonb,
    content_hash         text NOT NULL CHECK (content_hash ~ '^[0-9a-f]{64}$'),
    duplicate_of_item    uuid REFERENCES recipe_import_items (id) ON DELETE SET NULL,
    duplicate_of_recipe  uuid REFERENCES recipes (id) ON DELETE SET NULL,
    recipe_id            uuid REFERENCES recipes (id) ON DELETE SET NULL,
    version_id           uuid REFERENCES recipe_versions (id) ON DELETE SET NULL,
    error                text NOT NULL DEFAULT '' CHECK (char_length(error) <= 500),
    attempts             integer NOT NULL DEFAULT 0,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT recipe_import_items_position UNIQUE (batch_id, document_id, position)
);
CREATE INDEX recipe_import_items_hash_idx ON recipe_import_items (content_hash);
CREATE INDEX recipe_import_items_version_idx ON recipe_import_items (version_id);

-- How each extracted ingredient line maps to the catalogue.
CREATE TABLE recipe_line_matches (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    item_id        uuid NOT NULL REFERENCES recipe_import_items (id) ON DELETE CASCADE,
    line_index     smallint NOT NULL CHECK (line_index BETWEEN 0 AND 500),
    raw_name       text NOT NULL CHECK (char_length(raw_name) <= 200),
    ingredient_id  uuid REFERENCES ingredients (id) ON DELETE SET NULL,
    method         text NOT NULL CHECK (method IN ('exact', 'alias', 'regional', 'similar', 'ai', 'manual', 'none')),
    confidence     numeric(4, 3) NOT NULL DEFAULT 0 CHECK (confidence BETWEEN 0 AND 1),
    status         text NOT NULL CHECK (status IN ('matched', 'needs_confirmation', 'confirmed', 'rejected', 'unmatched')),
    candidates     jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(candidates) = 'array'),
    decided_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    decided_at     timestamptz,
    CONSTRAINT recipe_line_matches_line UNIQUE (item_id, line_index)
);

-- ---------------------------------------------------------------- findings

CREATE TABLE recipe_findings (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    recipe_id      uuid NOT NULL REFERENCES recipes (id) ON DELETE CASCADE,
    version_id     uuid NOT NULL REFERENCES recipe_versions (id) ON DELETE CASCADE,
    evaluation_id  uuid,
    code           text NOT NULL CHECK (code ~ '^[a-z][a-z0-9_]{1,60}$'),
    -- Stable identity of the finding within a version (code + subject), so a
    -- re-run updates rather than duplicates.
    fingerprint    text NOT NULL CHECK (char_length(fingerprint) <= 200),
    severity       text NOT NULL CHECK (severity IN ('blocker', 'warning', 'info')),
    source         text NOT NULL CHECK (source IN ('deterministic', 'ai')),
    category       text NOT NULL CHECK (category IN ('quantity', 'yield', 'unit', 'consistency', 'allergen', 'dietary',
                       'portion', 'packaging', 'sub_recipe', 'pricing', 'security', 'other')),
    message        text NOT NULL CHECK (char_length(message) BETWEEN 1 AND 1000),
    detail         jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(detail) = 'object'),
    status         text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'responded', 'resolved', 'dismissed', 'superseded')),
    chef_response  text NOT NULL DEFAULT '' CHECK (char_length(chef_response) <= 2000),
    responded_by   uuid REFERENCES users (id) ON DELETE SET NULL,
    responded_at   timestamptz,
    resolved_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    resolved_at    timestamptz,
    resolution     text NOT NULL DEFAULT '' CHECK (char_length(resolution) <= 1000),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT recipe_findings_fingerprint UNIQUE (version_id, source, fingerprint)
);
CREATE INDEX recipe_findings_recipe_idx ON recipe_findings (recipe_id, status);

-- ---------------------------------------------------------------- prices

-- Contracts become a price origin; the discount flag says the amount is
-- already net of any purchasing discount (so no policy discount applies).
ALTER TABLE supplier_prices DROP CONSTRAINT supplier_prices_origin_check;
ALTER TABLE supplier_prices ADD CONSTRAINT supplier_prices_origin_check
    CHECK (origin IN ('price_list', 'quotation', 'verbal', 'contract', 'other'));
ALTER TABLE supplier_prices
    ADD COLUMN contract_reference text NOT NULL DEFAULT '' CHECK (char_length(contract_reference) <= 200),
    ADD COLUMN discount_included  boolean NOT NULL DEFAULT false;

-- supplier_prices is append-only, so verification is its own record.
CREATE TABLE supplier_price_verifications (
    price_id    uuid PRIMARY KEY REFERENCES supplier_prices (id) ON DELETE CASCADE,
    verified_by uuid REFERENCES users (id) ON DELETE SET NULL,
    note        text NOT NULL DEFAULT '' CHECK (char_length(note) <= 300),
    verified_at timestamptz NOT NULL DEFAULT now()
);

-- Indicative market prices, kept apart from anything Mise paid or was quoted.
CREATE TABLE market_price_estimates (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ingredient_id    uuid NOT NULL REFERENCES ingredients (id) ON DELETE CASCADE,
    amount_minor     bigint NOT NULL CHECK (amount_minor >= 0),
    currency         text NOT NULL DEFAULT 'TTD' CHECK (currency ~ '^[A-Z]{3}$'),
    per_quantity     numeric(14, 3) NOT NULL CHECK (per_quantity > 0),
    unit             text NOT NULL REFERENCES units_of_measure (code),
    -- Where the figure comes from (market, online grocer, survey) and a
    -- reference (URL, survey title, receipt photo id).
    source           text NOT NULL CHECK (char_length(source) BETWEEN 1 AND 300),
    source_reference text NOT NULL DEFAULT '' CHECK (char_length(source_reference) <= 500),
    observed_on      date NOT NULL,
    expires_on       date,
    -- A shelf (retail) price, before any purchasing discount.
    retail           boolean NOT NULL DEFAULT true,
    -- unverified (recorded), verified (checked against the source),
    -- approved (management accepts it for estimates), rejected.
    status           text NOT NULL DEFAULT 'unverified' CHECK (status IN ('unverified', 'verified', 'approved', 'rejected')),
    -- Who produced the number: a person, or an AI suggestion (never approved
    -- automatically).
    origin           text NOT NULL DEFAULT 'staff' CHECK (origin IN ('staff', 'ai_suggestion', 'demo_fixture')),
    note             text NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
    recorded_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    reviewed_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    reviewed_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT market_price_estimates_dates CHECK (expires_on IS NULL OR expires_on >= observed_on),
    CONSTRAINT market_price_estimates_ai_not_approved CHECK (origin <> 'ai_suggestion' OR status IN ('unverified', 'rejected') OR reviewed_by IS NOT NULL)
);
CREATE INDEX market_price_estimates_idx ON market_price_estimates (ingredient_id, observed_on DESC);

-- ---------------------------------------------------------------- policies and criteria

-- Every nullable figure means "not configured": the engines report the cost
-- as missing (incomplete coverage), never as zero.
CREATE TABLE commercial_pricing_policies (
    id                         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name                       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    description                text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
    status                     text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'approved', 'archived')),
    -- A scenario for analysis only; never the production policy.
    is_test_scenario           boolean NOT NULL DEFAULT false,
    currency                   text NOT NULL DEFAULT 'TTD' CHECK (currency ~ '^[A-Z]{3}$'),
    vat_treatment              text NOT NULL DEFAULT 'undecided' CHECK (vat_treatment IN ('excluded', 'included', 'undecided')),
    vat_bps                    integer CHECK (vat_bps IS NULL OR vat_bps BETWEEN 0 AND 5000),
    target_food_cost_bps       integer CHECK (target_food_cost_bps IS NULL OR target_food_cost_bps BETWEEN 1 AND 10000),
    target_food_packaging_bps  integer CHECK (target_food_packaging_bps IS NULL OR target_food_packaging_bps BETWEEN 1 AND 10000),
    min_contribution_bps       integer CHECK (min_contribution_bps IS NULL OR min_contribution_bps BETWEEN -10000 AND 9999),
    min_contribution_minor     bigint,
    target_price_minor         bigint CHECK (target_price_minor IS NULL OR target_price_minor > 0),
    max_ingredient_cost_minor  bigint CHECK (max_ingredient_cost_minor IS NULL OR max_ingredient_cost_minor >= 0),
    -- Per portion.
    packaging_minor            bigint CHECK (packaging_minor IS NULL OR packaging_minor >= 0),
    labour_minor               bigint CHECK (labour_minor IS NULL OR labour_minor >= 0),
    consumables_minor          bigint CHECK (consumables_minor IS NULL OR consumables_minor >= 0),
    other_direct_minor         bigint CHECK (other_direct_minor IS NULL OR other_direct_minor >= 0),
    delivery_allocation_minor  bigint CHECK (delivery_allocation_minor IS NULL OR delivery_allocation_minor >= 0),
    -- Payment processing: a share of the gross charge plus a fixed fee.
    payment_fee_bps            integer CHECK (payment_fee_bps IS NULL OR payment_fee_bps BETWEEN 0 AND 2000),
    payment_fee_fixed_minor    bigint CHECK (payment_fee_fixed_minor IS NULL OR payment_fee_fixed_minor >= 0),
    -- Cost uplift for lines that carry no measured trim yield.
    waste_allowance_bps        integer CHECK (waste_allowance_bps IS NULL OR waste_allowance_bps BETWEEN 0 AND 5000),
    -- Discount assumed on retail market estimates only (never on supplier,
    -- contract, receipt or already-discounted prices).
    retail_discount_bps        integer CHECK (retail_discount_bps IS NULL OR retail_discount_bps BETWEEN 0 AND 9000),
    price_rounding_minor       integer CHECK (price_rounding_minor IS NULL OR price_rounding_minor BETWEEN 1 AND 100000),
    approval_ref               text NOT NULL DEFAULT '' CHECK (char_length(approval_ref) <= 300),
    created_by                 uuid REFERENCES users (id) ON DELETE SET NULL,
    approved_by                uuid REFERENCES users (id) ON DELETE SET NULL,
    approved_at                timestamptz,
    created_at                 timestamptz NOT NULL DEFAULT now(),
    updated_at                 timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT commercial_pricing_policies_approved CHECK (status <> 'approved' OR (approved_by IS NOT NULL AND approved_at IS NOT NULL)),
    CONSTRAINT commercial_pricing_policies_test_not_production CHECK (NOT (is_test_scenario AND status = 'approved'))
);
-- At most one production policy is in force.
CREATE UNIQUE INDEX commercial_pricing_policies_one_approved ON commercial_pricing_policies ((true)) WHERE status = 'approved';

CREATE TABLE commercial_category_criteria (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key              text NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{1,40}$'),
    label            text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 60),
    plan_id          uuid REFERENCES subscription_plans (id) ON DELETE SET NULL,
    status           text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'approved', 'archived')),
    is_test_scenario boolean NOT NULL DEFAULT false,
    -- See internal/culinaryintel/costing.Criteria.
    criteria         jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(criteria) = 'object'),
    notes            text NOT NULL DEFAULT '' CHECK (char_length(notes) <= 1000),
    created_by       uuid REFERENCES users (id) ON DELETE SET NULL,
    approved_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    approved_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT commercial_category_criteria_approved CHECK (status <> 'approved' OR (approved_by IS NOT NULL AND approved_at IS NOT NULL)),
    CONSTRAINT commercial_category_criteria_test CHECK (NOT (is_test_scenario AND status = 'approved'))
);
CREATE UNIQUE INDEX commercial_category_criteria_one_approved ON commercial_category_criteria (key) WHERE status = 'approved';

-- ---------------------------------------------------------------- meal kits

CREATE TABLE meal_kits (
    id                        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name                      text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    meal_id                   uuid REFERENCES meals (id) ON DELETE SET NULL,
    -- raw: ingredients packed for the customer to cook; prepared: cooked
    -- components; mixed: some of each.
    kind                      text NOT NULL DEFAULT 'raw' CHECK (kind IN ('raw', 'prepared', 'mixed')),
    portions                  smallint NOT NULL DEFAULT 1 CHECK (portions BETWEEN 1 AND 50),
    -- Per kit; NULL = not configured (reported as missing).
    packaging_minor           bigint CHECK (packaging_minor IS NULL OR packaging_minor >= 0),
    recipe_card_minor         bigint CHECK (recipe_card_minor IS NULL OR recipe_card_minor >= 0),
    delivery_allocation_minor bigint CHECK (delivery_allocation_minor IS NULL OR delivery_allocation_minor >= 0),
    status                    text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'active', 'archived')),
    is_test_scenario          boolean NOT NULL DEFAULT false,
    created_by                uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at                timestamptz NOT NULL DEFAULT now(),
    updated_at                timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE meal_kit_components (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kit_id      uuid NOT NULL REFERENCES meal_kits (id) ON DELETE CASCADE,
    position    smallint NOT NULL CHECK (position BETWEEN 0 AND 30),
    role        text NOT NULL CHECK (role IN ('main', 'side', 'sauce', 'seasoning', 'other')),
    recipe_id   uuid NOT NULL REFERENCES recipes (id) ON DELETE RESTRICT,
    -- NULL: the recipe's latest version.
    version     integer CHECK (version IS NULL OR version > 0),
    -- Recipe servings per kit portion (1 = one serving of the recipe).
    servings    numeric(8, 3) NOT NULL DEFAULT 1 CHECK (servings > 0),
    preparation text NOT NULL DEFAULT 'raw' CHECK (preparation IN ('raw', 'prepared')),
    -- A recipe that another component already contains as a sub-recipe is
    -- counted again only when it is a deliberate extra portion.
    additional_portion boolean NOT NULL DEFAULT false,
    CONSTRAINT meal_kit_components_position UNIQUE (kit_id, position)
);

-- ---------------------------------------------------------------- evaluations

-- Immutable cost calculations, each with the price records it used.
CREATE TABLE recipe_costing_snapshots (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    recipe_id         uuid REFERENCES recipes (id) ON DELETE CASCADE,
    version_id        uuid REFERENCES recipe_versions (id) ON DELETE CASCADE,
    kit_id            uuid REFERENCES meal_kits (id) ON DELETE CASCADE,
    policy_id         uuid REFERENCES commercial_pricing_policies (id) ON DELETE SET NULL,
    reason            text NOT NULL CHECK (reason IN ('evaluation', 'price_change', 'manual')),
    input_hash        text NOT NULL CHECK (input_hash ~ '^[0-9a-f]{64}$'),
    as_of             date NOT NULL,
    currency          text NOT NULL DEFAULT 'TTD',
    complete          boolean NOT NULL,
    batch_cost_minor  bigint,
    per_serving_minor bigint,
    contribution_bps  integer,
    result            jsonb NOT NULL CHECK (jsonb_typeof(result) = 'object'),
    created_by        uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT recipe_costing_snapshots_subject CHECK (version_id IS NOT NULL OR kit_id IS NOT NULL)
);
CREATE INDEX recipe_costing_snapshots_version_idx ON recipe_costing_snapshots (version_id, created_at DESC);
CREATE INDEX recipe_costing_snapshots_kit_idx ON recipe_costing_snapshots (kit_id, created_at DESC);
CREATE TRIGGER recipe_costing_snapshots_immutable BEFORE UPDATE OR DELETE ON recipe_costing_snapshots
    FOR EACH ROW EXECUTE FUNCTION forbid_change();

CREATE TABLE recipe_evaluations (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    recipe_id       uuid NOT NULL REFERENCES recipes (id) ON DELETE CASCADE,
    version_id      uuid NOT NULL REFERENCES recipe_versions (id) ON DELETE CASCADE,
    batch_id        uuid REFERENCES recipe_import_batches (id) ON DELETE SET NULL,
    policy_id       uuid REFERENCES commercial_pricing_policies (id) ON DELETE SET NULL,
    snapshot_id     uuid REFERENCES recipe_costing_snapshots (id) ON DELETE SET NULL,
    -- version + content + policy + day: the same request twice is one evaluation.
    idempotency_key text NOT NULL UNIQUE CHECK (char_length(idempotency_key) <= 200),
    status          text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    -- {findings_summary, costing, commercial, categories, coverage}
    deterministic   jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(deterministic) = 'object'),
    ai_status       text NOT NULL DEFAULT 'not_requested'
                    CHECK (ai_status IN ('not_requested', 'unavailable', 'completed', 'rejected', 'failed')),
    ai_review       jsonb,
    ai_note         text NOT NULL DEFAULT '' CHECK (char_length(ai_note) <= 500),
    ai_run_id       uuid,
    error           text NOT NULL DEFAULT '' CHECK (char_length(error) <= 500),
    attempts        integer NOT NULL DEFAULT 0,
    requested_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    started_at      timestamptz,
    completed_at    timestamptz
);
CREATE INDEX recipe_evaluations_version_idx ON recipe_evaluations (version_id, created_at DESC);
CREATE INDEX recipe_evaluations_batch_idx ON recipe_evaluations (batch_id);
ALTER TABLE recipe_findings ADD CONSTRAINT recipe_findings_evaluation_fk
    FOREIGN KEY (evaluation_id) REFERENCES recipe_evaluations (id) ON DELETE SET NULL;

-- Commercial review decisions (append-only). Advisory evaluations never
-- change a recipe, a price or a menu: these rows are the human decisions.
CREATE TABLE recipe_commercial_reviews (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    evaluation_id       uuid NOT NULL REFERENCES recipe_evaluations (id) ON DELETE CASCADE,
    version_id          uuid NOT NULL REFERENCES recipe_versions (id) ON DELETE CASCADE,
    decision            text NOT NULL CHECK (decision IN ('approve_categories', 'return_to_chef', 'reject', 'hold')),
    categories          text[] NOT NULL DEFAULT '{}',
    proposed_price_minor bigint CHECK (proposed_price_minor IS NULL OR proposed_price_minor > 0),
    notes               text NOT NULL CHECK (char_length(notes) BETWEEN 3 AND 2000),
    decided_by          uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX recipe_commercial_reviews_version_idx ON recipe_commercial_reviews (version_id, created_at DESC);
CREATE TRIGGER recipe_commercial_reviews_immutable BEFORE UPDATE OR DELETE ON recipe_commercial_reviews
    FOR EACH ROW EXECUTE FUNCTION forbid_change();

-- Saved what-if scenarios: always hypothetical, never an approved figure.
CREATE TABLE recipe_pricing_scenarios (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    version_id  uuid REFERENCES recipe_versions (id) ON DELETE CASCADE,
    kit_id      uuid REFERENCES meal_kits (id) ON DELETE CASCADE,
    policy_id   uuid REFERENCES commercial_pricing_policies (id) ON DELETE SET NULL,
    overrides   jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(overrides) = 'object'),
    result      jsonb NOT NULL CHECK (jsonb_typeof(result) = 'object'),
    input_hash  text NOT NULL CHECK (input_hash ~ '^[0-9a-f]{64}$'),
    created_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT recipe_pricing_scenarios_subject CHECK (version_id IS NOT NULL OR kit_id IS NOT NULL)
);

-- ---------------------------------------------------------------- price-change monitoring

CREATE TABLE culinary_intel_settings (
    id                          boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- Alert when a recipe's estimated cost per serving rises by at least this
    -- share, or its contribution margin falls by at least this many points.
    cost_increase_alert_bps     integer NOT NULL DEFAULT 1000 CHECK (cost_increase_alert_bps BETWEEN 1 AND 100000),
    margin_drop_alert_bps       integer NOT NULL DEFAULT 300 CHECK (margin_drop_alert_bps BETWEEN 1 AND 10000),
    receipt_max_age_days        integer NOT NULL DEFAULT 90 CHECK (receipt_max_age_days BETWEEN 1 AND 730),
    estimate_max_age_days       integer NOT NULL DEFAULT 120 CHECK (estimate_max_age_days BETWEEN 1 AND 730),
    document_retention_days     integer NOT NULL DEFAULT 730 CHECK (document_retention_days BETWEEN 30 AND 3650),
    ai_review_enabled           boolean NOT NULL DEFAULT true,
    updated_by                  uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_at                  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO culinary_intel_settings DEFAULT VALUES;

CREATE TABLE price_change_assessments (
    id                        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ingredient_id             uuid NOT NULL REFERENCES ingredients (id) ON DELETE CASCADE,
    trigger_kind              text NOT NULL CHECK (trigger_kind IN ('supplier_price', 'receipt', 'market_estimate', 'manual')),
    trigger_ref               text NOT NULL CHECK (char_length(trigger_ref) <= 100),
    recipe_id                 uuid REFERENCES recipes (id) ON DELETE CASCADE,
    version_id                uuid REFERENCES recipe_versions (id) ON DELETE CASCADE,
    kit_id                    uuid REFERENCES meal_kits (id) ON DELETE CASCADE,
    old_snapshot_id           uuid REFERENCES recipe_costing_snapshots (id) ON DELETE SET NULL,
    new_snapshot_id           uuid REFERENCES recipe_costing_snapshots (id) ON DELETE SET NULL,
    old_per_serving_minor     bigint,
    new_per_serving_minor     bigint,
    old_contribution_bps      integer,
    new_contribution_bps      integer,
    threshold_exceeded        boolean NOT NULL DEFAULT false,
    alerted                   boolean NOT NULL DEFAULT false,
    created_at                timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT price_change_assessments_once UNIQUE NULLS NOT DISTINCT (trigger_ref, version_id, kit_id)
);
CREATE INDEX price_change_assessments_created_idx ON price_change_assessments (created_at DESC);

INSERT INTO event_consumer_offsets (consumer) VALUES ('culinary_intel') ON CONFLICT DO NOTHING;

-- ---------------------------------------------------------------- AI usage

ALTER TABLE intelligence_runs DROP CONSTRAINT intelligence_runs_kind_check;
ALTER TABLE intelligence_runs ADD CONSTRAINT intelligence_runs_kind_check
    CHECK (kind IN ('ask', 'briefing', 'meal_concepts', 'recipe_extraction', 'recipe_review'));

-- ---------------------------------------------------------------- permissions

INSERT INTO permissions (key, description) VALUES
    ('recipe_intel.submit',        'Upload recipe documents and bulk-submit own recipes; read findings on own recipes.'),
    ('recipe_intel.read',          'Read recipe evaluations, validation findings and import batches for every recipe (no money).'),
    ('recipe_costing.read',        'Read ingredient prices, supplier price references and recipe cost breakdowns.'),
    ('recipe_commercial.read',     'Read selling-price estimates, contribution, category fit, plan costing and pricing scenarios.'),
    ('recipe_commercial.manage',   'Draft pricing policies and category criteria, run evaluations, save scenarios, manage meal kits.'),
    ('recipe_commercial.approve',  'Approve pricing policies and category criteria; record commercial review decisions.'),
    ('market_prices.manage',       'Record indicative market price estimates.'),
    ('market_prices.approve',      'Verify, approve or reject market price estimates and supplier price records.'),
    ('recipe_documents.release',   'Release a quarantined recipe document for download.'),
    ('intelligence_culinary.read', 'Use culinary and recipe-commercial tools in Mise Intelligence.');

INSERT INTO role_permissions (role_key, permission_key)
SELECT r, p FROM (VALUES
    ('super_admin',         ARRAY['recipe_intel.submit', 'recipe_intel.read', 'recipe_costing.read', 'recipe_commercial.read',
                                  'recipe_commercial.manage', 'recipe_commercial.approve', 'market_prices.manage',
                                  'market_prices.approve', 'recipe_documents.release', 'intelligence_culinary.read']),
    ('admin',               ARRAY['recipe_intel.submit', 'recipe_intel.read', 'recipe_costing.read', 'recipe_commercial.read',
                                  'recipe_commercial.manage', 'market_prices.manage', 'intelligence_culinary.read']),
    ('culinary_director',   ARRAY['recipe_intel.submit', 'recipe_intel.read', 'recipe_costing.read', 'recipe_commercial.read',
                                  'recipe_commercial.manage', 'recipe_documents.release']),
    ('finance',             ARRAY['recipe_intel.read', 'recipe_costing.read', 'recipe_commercial.read', 'recipe_commercial.manage',
                                  'recipe_commercial.approve', 'market_prices.manage', 'market_prices.approve', 'intelligence_culinary.read']),
    ('production_manager',  ARRAY['recipe_intel.read', 'recipe_costing.read']),
    ('procurement_manager', ARRAY['recipe_intel.read', 'recipe_costing.read', 'market_prices.manage']),
    ('nutritionist',        ARRAY['recipe_intel.read']),
    ('chef',                ARRAY['recipe_intel.submit'])
) AS g(r, perms), unnest(perms) AS p
WHERE EXISTS (SELECT 1 FROM roles WHERE key = r);

-- +goose Down

DELETE FROM role_permissions WHERE permission_key IN ('recipe_intel.submit', 'recipe_intel.read', 'recipe_costing.read',
    'recipe_commercial.read', 'recipe_commercial.manage', 'recipe_commercial.approve', 'market_prices.manage',
    'market_prices.approve', 'recipe_documents.release', 'intelligence_culinary.read');
DELETE FROM permissions WHERE key IN ('recipe_intel.submit', 'recipe_intel.read', 'recipe_costing.read',
    'recipe_commercial.read', 'recipe_commercial.manage', 'recipe_commercial.approve', 'market_prices.manage',
    'market_prices.approve', 'recipe_documents.release', 'intelligence_culinary.read');

DELETE FROM intelligence_runs WHERE kind IN ('recipe_extraction', 'recipe_review');
ALTER TABLE intelligence_runs DROP CONSTRAINT intelligence_runs_kind_check;
ALTER TABLE intelligence_runs ADD CONSTRAINT intelligence_runs_kind_check CHECK (kind IN ('ask', 'briefing', 'meal_concepts'));

DELETE FROM event_consumer_offsets WHERE consumer = 'culinary_intel';
DROP TABLE price_change_assessments;
DROP TABLE culinary_intel_settings;
DROP TABLE recipe_pricing_scenarios;
DROP TABLE recipe_commercial_reviews;
ALTER TABLE recipe_findings DROP CONSTRAINT recipe_findings_evaluation_fk;
DROP TABLE recipe_evaluations;
DROP TABLE recipe_costing_snapshots;
DROP TABLE meal_kit_components;
DROP TABLE meal_kits;
DROP TABLE commercial_category_criteria;
DROP TABLE commercial_pricing_policies;
DROP TABLE market_price_estimates;
DROP TABLE supplier_price_verifications;
ALTER TABLE supplier_prices DROP COLUMN discount_included, DROP COLUMN contract_reference;
DELETE FROM supplier_prices WHERE origin = 'contract';
ALTER TABLE supplier_prices DROP CONSTRAINT supplier_prices_origin_check;
ALTER TABLE supplier_prices ADD CONSTRAINT supplier_prices_origin_check CHECK (origin IN ('price_list', 'quotation', 'verbal', 'other'));
DROP TABLE recipe_findings;
DROP TABLE recipe_line_matches;
DROP TABLE recipe_import_items;
DROP TABLE recipe_documents;
DROP TABLE recipe_import_batches;
DROP TABLE recipe_import_counters;
DROP TABLE recipe_version_components;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION recipe_version_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'recipe versions are never deleted' USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status IN ('draft', 'changes_requested') THEN
        RETURN NEW;
    END IF;
    IF (NEW.recipe_id, NEW.number, NEW.yield_servings, NEW.serving_size, NEW.serving_size_g, NEW.kitchen_prep_minutes,
        NEW.customer_cook_minutes, NEW.storage_instructions, NEW.packaging_instructions, NEW.customer_instructions,
        NEW.dietary_tags, NEW.cross_contact_note, NEW.author_id, NEW.based_on, NEW.created_at)
       IS DISTINCT FROM
       (OLD.recipe_id, OLD.number, OLD.yield_servings, OLD.serving_size, OLD.serving_size_g, OLD.kitchen_prep_minutes,
        OLD.customer_cook_minutes, OLD.storage_instructions, OLD.packaging_instructions, OLD.customer_instructions,
        OLD.dietary_tags, OLD.cross_contact_note, OLD.author_id, OLD.based_on, OLD.created_at) THEN
        RAISE EXCEPTION 'recipe version % is % and cannot be edited', OLD.id, OLD.status USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status IN ('approved', 'published', 'archived') AND NEW.status IN ('draft', 'submitted', 'under_review', 'changes_requested') THEN
        RAISE EXCEPTION 'recipe version % is % and cannot reopen', OLD.id, OLD.status USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status IN ('published', 'archived') AND NEW.effective_from IS DISTINCT FROM OLD.effective_from THEN
        RAISE EXCEPTION 'the effective week of a published version is fixed' USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

ALTER TABLE recipe_versions DROP CONSTRAINT recipe_versions_yield_pair, DROP COLUMN yield_unit, DROP COLUMN yield_quantity, DROP COLUMN yield_stated;
DELETE FROM units_of_measure WHERE code IN ('oz', 'lb', 'tsp', 'tbsp', 'fl_oz', 'cup', 'clove', 'bunch', 'stalk', 'sprig',
    'leaf', 'head', 'can', 'pack', 'handful', 'sheet', 'batch');
ALTER TABLE units_of_measure DROP CONSTRAINT units_of_measure_dimension_check;
ALTER TABLE units_of_measure ADD CONSTRAINT units_of_measure_dimension_check CHECK (dimension IN ('mass', 'volume', 'count', 'portion'));
ALTER TABLE units_of_measure ALTER COLUMN to_base TYPE numeric(20, 6);
