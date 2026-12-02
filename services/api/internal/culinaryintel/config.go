package culinaryintel

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/httpx"
	"mise.tt/api/internal/platform/outbox"
	"mise.tt/api/internal/platform/qty"
)

// ---------------------------------------------------------------- pricing policies

// PolicyRecord is a stored pricing policy.
type PolicyRecord struct {
	costing.Policy
	Description string     `json:"description"`
	ApprovalRef string     `json:"approval_ref"`
	CreatedBy   *string    `json:"created_by"`
	ApprovedBy  *string    `json:"approved_by"`
	ApprovedAt  *time.Time `json:"approved_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

const policyCols = `id, name, description, status, is_test_scenario, vat_treatment, vat_bps, target_food_cost_bps, target_food_packaging_bps,
	min_contribution_bps, min_contribution_minor, target_price_minor, max_ingredient_cost_minor, packaging_minor, labour_minor,
	consumables_minor, other_direct_minor, delivery_allocation_minor, payment_fee_bps, payment_fee_fixed_minor, waste_allowance_bps,
	retail_discount_bps, price_rounding_minor, approval_ref, created_by, approved_by, approved_at, updated_at`

func scanPolicy(r pgx.Row) (*PolicyRecord, error) {
	var p PolicyRecord
	var vat, food, fp, minc, payBps, waste, disc, round *int32
	err := r.Scan(&p.ID, &p.Name, &p.Description, &p.Status, &p.TestScenario, &p.VATTreatment, &vat, &food, &fp, &minc, &p.MinContributionMinor,
		&p.TargetPriceMinor, &p.MaxIngredientCostMinor, &p.PackagingMinor, &p.LabourMinor, &p.ConsumablesMinor, &p.OtherDirectMinor,
		&p.DeliveryAllocationMinor, &payBps, &p.PaymentFeeFixedMinor, &waste, &disc, &round, &p.ApprovalRef, &p.CreatedBy, &p.ApprovedBy,
		&p.ApprovedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.VATBps, p.TargetFoodCostBps, p.TargetFoodPackagingBps, p.MinContributionBps = i32(vat), i32(food), i32(fp), i32(minc)
	p.PaymentFeeBps, p.WasteAllowanceBps, p.RetailDiscountBps, p.PriceRoundingMinor = i32(payBps), i32(waste), i32(disc), i32(round)
	return &p, nil
}

func i32(v *int32) *int64 {
	if v == nil {
		return nil
	}
	x := int64(*v)
	return &x
}

// Policies lists pricing policies (archived last).
func (s *Service) Policies(ctx context.Context) ([]*PolicyRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+policyCols+` FROM commercial_pricing_policies
		ORDER BY CASE status WHEN 'approved' THEN 0 WHEN 'draft' THEN 1 ELSE 2 END, updated_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*PolicyRecord{}
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) policy(ctx context.Context, q db.Querier, id string) (*PolicyRecord, error) {
	if !uuidRe.MatchString(id) {
		return nil, httpx.ErrNotFound
	}
	p, err := scanPolicy(q.QueryRow(ctx, `SELECT `+policyCols+` FROM commercial_pricing_policies WHERE id = $1`, id))
	return p, notFoundIf(err)
}

// ProductionPolicy is the approved policy, or nil when none is approved.
func (s *Service) ProductionPolicy(ctx context.Context, q db.Querier) (*PolicyRecord, error) {
	p, err := scanPolicy(q.QueryRow(ctx, `SELECT `+policyCols+` FROM commercial_pricing_policies WHERE status = 'approved' LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// PolicyInput creates or edits a draft policy.
type PolicyInput struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	TestScenario bool   `json:"is_test_scenario"`
	costing.Policy
}

func validatePolicy(in *PolicyInput) error {
	var f []httpx.FieldError
	bad := func(field, msg string) { f = append(f, httpx.FieldError{Field: field, Code: "invalid", Message: msg}) }
	in.Name = strings.TrimSpace(in.Name)
	if n := runes(in.Name); n < 1 || n > 100 {
		bad("name", "Name the policy (up to 100 characters).")
	}
	if runes(in.Description) > 2000 {
		bad("description", "Keep the description under 2,000 characters.")
	}
	if in.VATTreatment == "" {
		in.VATTreatment = "undecided"
	}
	if !slices.Contains([]string{"excluded", "included", "undecided"}, in.VATTreatment) {
		bad("vat_treatment", "VAT treatment is excluded, included or undecided.")
	}
	if in.VATTreatment == "included" && in.VATBps == nil {
		bad("vat_bps", "Give the VAT rate when prices include VAT.")
	}
	rng := func(field string, v *int64, lo, hi int64) {
		if v != nil && (*v < lo || *v > hi) {
			bad(field, "Out of range.")
		}
	}
	rng("vat_bps", in.VATBps, 0, 5000)
	rng("target_food_cost_bps", in.TargetFoodCostBps, 1, 10000)
	rng("target_food_packaging_bps", in.TargetFoodPackagingBps, 1, 10000)
	rng("min_contribution_bps", in.MinContributionBps, -10000, 9999)
	rng("payment_fee_bps", in.PaymentFeeBps, 0, 2000)
	rng("waste_allowance_bps", in.WasteAllowanceBps, 0, 5000)
	rng("retail_discount_bps", in.RetailDiscountBps, 0, 9000)
	rng("price_rounding_minor", in.PriceRoundingMinor, 1, 100000)
	for field, v := range map[string]*int64{"target_price_minor": in.TargetPriceMinor, "max_ingredient_cost_minor": in.MaxIngredientCostMinor,
		"packaging_minor": in.PackagingMinor, "labour_minor": in.LabourMinor, "consumables_minor": in.ConsumablesMinor,
		"other_direct_minor": in.OtherDirectMinor, "delivery_allocation_minor": in.DeliveryAllocationMinor, "payment_fee_fixed_minor": in.PaymentFeeFixedMinor} {
		rng(field, v, 0, 100_000_000)
	}
	if len(f) > 0 {
		return httpx.ValidationError(f)
	}
	return nil
}

func policyArgs(in PolicyInput) []any {
	return []any{in.Name, in.Description, in.TestScenario, in.VATTreatment, in.VATBps, in.TargetFoodCostBps, in.TargetFoodPackagingBps,
		in.MinContributionBps, in.MinContributionMinor, in.TargetPriceMinor, in.MaxIngredientCostMinor, in.PackagingMinor, in.LabourMinor,
		in.ConsumablesMinor, in.OtherDirectMinor, in.DeliveryAllocationMinor, in.PaymentFeeBps, in.PaymentFeeFixedMinor, in.WasteAllowanceBps,
		in.RetailDiscountBps, in.PriceRoundingMinor}
}

// CreatePolicy adds a draft policy.
func (s *Service) CreatePolicy(ctx context.Context, p *identity.Principal, in PolicyInput) (*PolicyRecord, error) {
	if err := validatePolicy(&in); err != nil {
		return nil, err
	}
	var id string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO commercial_pricing_policies (name, description, is_test_scenario, vat_treatment, vat_bps,
			target_food_cost_bps, target_food_packaging_bps, min_contribution_bps, min_contribution_minor, target_price_minor,
			max_ingredient_cost_minor, packaging_minor, labour_minor, consumables_minor, other_direct_minor, delivery_allocation_minor,
			payment_fee_bps, payment_fee_fixed_minor, waste_allowance_bps, retail_discount_bps, price_rounding_minor, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22) RETURNING id`,
			append(policyArgs(in), p.UserID)...).Scan(&id); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "pricing_policy.created", "pricing_policy", id, map[string]any{"test_scenario": in.TestScenario})
	})
	if err != nil {
		return nil, err
	}
	return s.policy(ctx, s.pool, id)
}

// UpdatePolicy edits a draft policy. Approved policies are never edited: a
// change is a new draft.
func (s *Service) UpdatePolicy(ctx context.Context, p *identity.Principal, id string, in PolicyInput) (*PolicyRecord, error) {
	if err := validatePolicy(&in); err != nil {
		return nil, err
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := s.policy(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.Status != "draft" {
			return conflict("policy_locked", "Only a draft policy can be edited. Copy it into a new draft to change it.")
		}
		if _, err := tx.Exec(ctx, `UPDATE commercial_pricing_policies SET name = $1, description = $2, is_test_scenario = $3, vat_treatment = $4,
			vat_bps = $5, target_food_cost_bps = $6, target_food_packaging_bps = $7, min_contribution_bps = $8, min_contribution_minor = $9,
			target_price_minor = $10, max_ingredient_cost_minor = $11, packaging_minor = $12, labour_minor = $13, consumables_minor = $14,
			other_direct_minor = $15, delivery_allocation_minor = $16, payment_fee_bps = $17, payment_fee_fixed_minor = $18,
			waste_allowance_bps = $19, retail_discount_bps = $20, price_rounding_minor = $21, updated_at = now() WHERE id = $22`,
			append(policyArgs(in), id)...); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "pricing_policy.updated", "pricing_policy", id, nil)
	})
	if err != nil {
		return nil, err
	}
	return s.policy(ctx, s.pool, id)
}

// ApprovePolicy makes a draft the production policy (archiving the previous
// one). Test scenarios cannot be approved; the approver must not be the
// author and must give an approval reference.
func (s *Service) ApprovePolicy(ctx context.Context, p *identity.Principal, id, ref string) (*PolicyRecord, error) {
	ref = strings.TrimSpace(ref)
	if n := runes(ref); n < 3 || n > 300 {
		return nil, fieldErr("approval_ref", "Give the approval reference (a decision record, minutes or an email).")
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := s.policy(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case cur.Status != "draft":
			return conflict("invalid_transition", "Only a draft policy can be approved.")
		case cur.TestScenario:
			return conflict("test_scenario", "A test scenario is for analysis only and cannot become the production pricing policy.")
		case cur.CreatedBy != nil && *cur.CreatedBy == p.UserID:
			return httpx.NewError(403, "own_policy", "You drafted this policy, so someone else must approve it.")
		}
		if _, err := tx.Exec(ctx, `UPDATE commercial_pricing_policies SET status = 'archived', updated_at = now() WHERE status = 'approved'`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE commercial_pricing_policies SET status = 'approved', approved_by = $2, approved_at = now(), approval_ref = $3,
			updated_at = now() WHERE id = $1`, id, p.UserID, ref); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "pricing_policy.approved", "pricing_policy", id, map[string]any{"approval_ref": ref})
	})
	if err != nil {
		return nil, err
	}
	return s.policy(ctx, s.pool, id)
}

// ArchivePolicy withdraws a policy.
func (s *Service) ArchivePolicy(ctx context.Context, p *identity.Principal, id string) (*PolicyRecord, error) {
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.policy(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE commercial_pricing_policies SET status = 'archived', updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "pricing_policy.archived", "pricing_policy", id, nil)
	})
	if err != nil {
		return nil, err
	}
	return s.policy(ctx, s.pool, id)
}

// ---------------------------------------------------------------- category criteria

// CriteriaRecord is a stored category definition.
type CriteriaRecord struct {
	ID           string           `json:"id"`
	Key          string           `json:"key"`
	Label        string           `json:"label"`
	PlanID       *string          `json:"plan_id"`
	PlanName     *string          `json:"plan_name"`
	Status       string           `json:"status"`
	TestScenario bool             `json:"is_test_scenario"`
	Criteria     costing.Criteria `json:"criteria"`
	Notes        string           `json:"notes"`
	CreatedBy    *string          `json:"created_by"`
	ApprovedAt   *time.Time       `json:"approved_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

const criteriaCols = `c.id, c.key, c.label, c.plan_id, p.name, c.status, c.is_test_scenario, c.criteria, c.notes, c.created_by, c.approved_at, c.updated_at`

func scanCriteria(r pgx.Row) (*CriteriaRecord, error) {
	var c CriteriaRecord
	var raw []byte
	if err := r.Scan(&c.ID, &c.Key, &c.Label, &c.PlanID, &c.PlanName, &c.Status, &c.TestScenario, &raw, &c.Notes, &c.CreatedBy, &c.ApprovedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &c.Criteria)
	return &c, nil
}

// CategoryCriteria lists category definitions (not archived unless all).
func (s *Service) CategoryCriteria(ctx context.Context, q db.Querier, all bool) ([]*CriteriaRecord, error) {
	rows, err := q.Query(ctx, `SELECT `+criteriaCols+` FROM commercial_category_criteria c LEFT JOIN subscription_plans p ON p.id = c.plan_id
		WHERE $1 OR c.status <> 'archived' ORDER BY CASE c.status WHEN 'approved' THEN 0 ELSE 1 END, c.key, c.updated_at DESC`, all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CriteriaRecord{}
	for rows.Next() {
		c, err := scanCriteria(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CriteriaInput creates or edits a draft category definition.
type CriteriaInput struct {
	Key          string           `json:"key"`
	Label        string           `json:"label"`
	PlanID       string           `json:"plan_id"`
	TestScenario bool             `json:"is_test_scenario"`
	Criteria     costing.Criteria `json:"criteria"`
	Notes        string           `json:"notes"`
}

func (s *Service) SaveCriteria(ctx context.Context, p *identity.Principal, id string, in CriteriaInput) (*CriteriaRecord, error) {
	in.Key, in.Label, in.Notes = strings.TrimSpace(in.Key), strings.TrimSpace(in.Label), strings.TrimSpace(in.Notes)
	var f []httpx.FieldError
	if !regexpKey.MatchString(in.Key) {
		f = append(f, httpx.FieldError{Field: "key", Code: "invalid", Message: "Key: lower-case letters, digits and underscores (for example school_lunch)."})
	}
	if n := runes(in.Label); n < 1 || n > 60 {
		f = append(f, httpx.FieldError{Field: "label", Code: "invalid", Message: "Label up to 60 characters."})
	}
	if in.PlanID != "" && !uuidRe.MatchString(in.PlanID) {
		f = append(f, httpx.FieldError{Field: "plan_id", Code: "invalid", Message: "Choose a plan."})
	}
	if runes(in.Notes) > 1000 {
		f = append(f, httpx.FieldError{Field: "notes", Code: "invalid", Message: "Notes up to 1,000 characters."})
	}
	if len(f) > 0 {
		return nil, httpx.ValidationError(f)
	}
	raw, _ := json.Marshal(in.Criteria)
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO commercial_category_criteria (key, label, plan_id, is_test_scenario, criteria, notes, created_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`, in.Key, in.Label, nilIfEmpty(in.PlanID), in.TestScenario, raw, in.Notes, p.UserID).Scan(&id); err != nil {
				return err
			}
			return auditRecord(ctx, tx, p.UserID, "category_criteria.created", "category_criteria", id, map[string]any{"key": in.Key})
		}
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM commercial_category_criteria WHERE id = $1 FOR UPDATE`, id).Scan(&status); err != nil {
			return notFoundIf(err)
		}
		if status != "draft" {
			return conflict("criteria_locked", "Only draft criteria can be edited.")
		}
		if _, err := tx.Exec(ctx, `UPDATE commercial_category_criteria SET key = $2, label = $3, plan_id = $4, is_test_scenario = $5, criteria = $6,
			notes = $7, updated_at = now() WHERE id = $1`, id, in.Key, in.Label, nilIfEmpty(in.PlanID), in.TestScenario, raw, in.Notes); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "category_criteria.updated", "category_criteria", id, nil)
	})
	if err != nil {
		return nil, err
	}
	return scanCriteria(s.pool.QueryRow(ctx, `SELECT `+criteriaCols+` FROM commercial_category_criteria c LEFT JOIN subscription_plans p ON p.id = c.plan_id WHERE c.id = $1`, id))
}

// ApproveCriteria approves draft criteria (replacing the approved ones with
// the same key). Separation of duties as for policies.
func (s *Service) ApproveCriteria(ctx context.Context, p *identity.Principal, id string) (*CriteriaRecord, error) {
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var status, key string
		var test bool
		var by *string
		if err := tx.QueryRow(ctx, `SELECT status, key, is_test_scenario, created_by FROM commercial_category_criteria WHERE id = $1 FOR UPDATE`, id).
			Scan(&status, &key, &test, &by); err != nil {
			return notFoundIf(err)
		}
		switch {
		case status != "draft":
			return conflict("invalid_transition", "Only draft criteria can be approved.")
		case test:
			return conflict("test_scenario", "Test-scenario criteria are for analysis only and cannot be approved.")
		case by != nil && *by == p.UserID:
			return httpx.NewError(403, "own_criteria", "You drafted these criteria, so someone else must approve them.")
		}
		if _, err := tx.Exec(ctx, `UPDATE commercial_category_criteria SET status = 'archived', updated_at = now() WHERE key = $1 AND status = 'approved'`, key); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE commercial_category_criteria SET status = 'approved', approved_by = $2, approved_at = now(), updated_at = now() WHERE id = $1`,
			id, p.UserID); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "category_criteria.approved", "category_criteria", id, map[string]any{"key": key})
	})
	if err != nil {
		return nil, err
	}
	return scanCriteria(s.pool.QueryRow(ctx, `SELECT `+criteriaCols+` FROM commercial_category_criteria c LEFT JOIN subscription_plans p ON p.id = c.plan_id WHERE c.id = $1`, id))
}

// ---------------------------------------------------------------- market estimates

// Estimate is a market price estimate.
type Estimate struct {
	ID              string     `json:"id"`
	IngredientID    string     `json:"ingredient_id"`
	IngredientName  string     `json:"ingredient_name"`
	AmountMinor     int64      `json:"amount_minor"`
	Currency        string     `json:"currency"`
	PerQuantity     string     `json:"per_quantity"`
	Unit            string     `json:"unit"`
	Source          string     `json:"source"`
	SourceReference string     `json:"source_reference"`
	ObservedOn      string     `json:"observed_on"`
	ExpiresOn       *string    `json:"expires_on"`
	Retail          bool       `json:"retail"`
	Status          string     `json:"status"`
	Origin          string     `json:"origin"`
	Note            string     `json:"note"`
	RecordedBy      *string    `json:"recorded_by"`
	ReviewedAt      *time.Time `json:"reviewed_at"`
	CreatedAt       time.Time  `json:"created_at"`
}

const estimateCols = `e.id, e.ingredient_id, i.name, e.amount_minor, e.currency, trim_scale(e.per_quantity)::text, e.unit, e.source, e.source_reference,
	e.observed_on::text, e.expires_on::text, e.retail, e.status, e.origin, e.note, e.recorded_by, e.reviewed_at, e.created_at`

func scanEstimate(r pgx.Row) (*Estimate, error) {
	var e Estimate
	err := r.Scan(&e.ID, &e.IngredientID, &e.IngredientName, &e.AmountMinor, &e.Currency, &e.PerQuantity, &e.Unit, &e.Source, &e.SourceReference,
		&e.ObservedOn, &e.ExpiresOn, &e.Retail, &e.Status, &e.Origin, &e.Note, &e.RecordedBy, &e.ReviewedAt, &e.CreatedAt)
	return &e, err
}

// Estimates lists market estimates, newest first.
func (s *Service) Estimates(ctx context.Context, ingredientID, status string) ([]*Estimate, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+estimateCols+` FROM market_price_estimates e JOIN ingredients i ON i.id = e.ingredient_id
		WHERE ($1 = '' OR e.ingredient_id::text = $1) AND ($2 = '' OR e.status = $2) ORDER BY e.observed_on DESC, e.created_at DESC LIMIT 500`,
		ingredientID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Estimate{}
	for rows.Next() {
		e, err := scanEstimate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EstimateInput records a market estimate.
type EstimateInput struct {
	IngredientID    string `json:"ingredient_id"`
	AmountMinor     int64  `json:"amount_minor"`
	PerQuantity     string `json:"per_quantity"`
	Unit            string `json:"unit"`
	Source          string `json:"source"`
	SourceReference string `json:"source_reference"`
	ObservedOn      string `json:"observed_on"`
	ExpiresOn       string `json:"expires_on"`
	Retail          *bool  `json:"retail"`
	Note            string `json:"note"`
}

// RecordEstimate records an unverified estimate (origin staff; the demo
// seeder passes demo_fixture).
func (s *Service) RecordEstimate(ctx context.Context, p *identity.Principal, in EstimateInput, origin string) (*Estimate, error) {
	var f []httpx.FieldError
	bad := func(field, msg string) { f = append(f, httpx.FieldError{Field: field, Code: "invalid", Message: msg}) }
	if !uuidRe.MatchString(in.IngredientID) {
		bad("ingredient_id", "Choose the ingredient.")
	}
	if in.AmountMinor < 0 || in.AmountMinor > 100_000_000 {
		bad("amount_minor", "Enter the price in cents.")
	}
	per, err := qty.Parse(in.PerQuantity)
	if err != nil || per.Sign() <= 0 {
		bad("per_quantity", "Enter the quantity the price buys.")
	}
	in.Source = strings.TrimSpace(in.Source)
	if n := runes(in.Source); n < 3 || n > 300 {
		bad("source", "Say where the price was seen (market, shop, online grocer, survey).")
	}
	if runes(in.SourceReference) > 500 || runes(in.Note) > 500 {
		bad("source_reference", "Keep the reference and note under 500 characters.")
	}
	observed, err := time.Parse(time.DateOnly, in.ObservedOn)
	if err != nil || observed.After(s.Now().Add(24*time.Hour)) {
		bad("observed_on", "Enter the date the price was seen (not in the future).")
	}
	var expires *string
	if in.ExpiresOn != "" {
		if e, err := time.Parse(time.DateOnly, in.ExpiresOn); err != nil || e.Before(observed) {
			bad("expires_on", "The expiry must be on or after the observation date.")
		} else {
			expires = &in.ExpiresOn
		}
	}
	if len(f) > 0 {
		return nil, httpx.ValidationError(f)
	}
	retail := true
	if in.Retail != nil {
		retail = *in.Retail
	}
	var id string
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		conv, err := s.converter(ctx, tx)
		if err != nil {
			return err
		}
		if conv.c.Dimension(in.Unit) == "" {
			return fieldErr("unit", "Choose a unit.")
		}
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ingredients WHERE id = $1)`, in.IngredientID).Scan(&ok); err != nil {
			return err
		} else if !ok {
			return fieldErr("ingredient_id", "Ingredient not found.")
		}
		if err := tx.QueryRow(ctx, `INSERT INTO market_price_estimates (ingredient_id, amount_minor, per_quantity, unit, source, source_reference,
			observed_on, expires_on, retail, origin, note, recorded_by) VALUES ($1, $2, $3::numeric, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id`,
			in.IngredientID, in.AmountMinor, per.String(), in.Unit, in.Source, strings.TrimSpace(in.SourceReference), observed, expires, retail, origin,
			strings.TrimSpace(in.Note), nilIfEmpty(p.UserID)).Scan(&id); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "market_estimate.recorded", "market_estimate", id, map[string]any{"amount_minor": in.AmountMinor, "origin": origin})
	})
	if err != nil {
		return nil, err
	}
	return scanEstimate(s.pool.QueryRow(ctx, `SELECT `+estimateCols+` FROM market_price_estimates e JOIN ingredients i ON i.id = e.ingredient_id WHERE e.id = $1`, id))
}

// ReviewEstimate verifies, approves or rejects an estimate. Approving one
// signals a price change (draft assessments are recalculated).
func (s *Service) ReviewEstimate(ctx context.Context, p *identity.Principal, id, status, note string) (*Estimate, error) {
	if !slices.Contains([]string{"verified", "approved", "rejected"}, status) {
		return nil, fieldErr("status", "Status is verified, approved or rejected.")
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var ingredient, recordedBy, cur string
		if err := tx.QueryRow(ctx, `SELECT ingredient_id, COALESCE(recorded_by::text, ''), status FROM market_price_estimates WHERE id = $1 FOR UPDATE`, id).
			Scan(&ingredient, &recordedBy, &cur); err != nil {
			return notFoundIf(err)
		}
		if status == "approved" && recordedBy == p.UserID {
			return httpx.NewError(403, "own_estimate", "You recorded this estimate, so someone else must approve it.")
		}
		if _, err := tx.Exec(ctx, `UPDATE market_price_estimates SET status = $2, reviewed_by = $3, reviewed_at = now(),
			note = CASE WHEN $4 = '' THEN note ELSE $4 END WHERE id = $1`, id, status, p.UserID, strings.TrimSpace(note)); err != nil {
			return err
		}
		if status == "approved" {
			if err := PriceChanged(ctx, tx, ingredient, "market_estimate", id); err != nil {
				return err
			}
		}
		return auditRecord(ctx, tx, p.UserID, "market_estimate."+status, "market_estimate", id, nil)
	})
	if err != nil {
		return nil, err
	}
	return scanEstimate(s.pool.QueryRow(ctx, `SELECT `+estimateCols+` FROM market_price_estimates e JOIN ingredients i ON i.id = e.ingredient_id WHERE e.id = $1`, id))
}

// VerifySupplierPrice records that a supplier price was checked.
func (s *Service) VerifySupplierPrice(ctx context.Context, p *identity.Principal, priceID, note string) error {
	if !uuidRe.MatchString(priceID) {
		return httpx.ErrNotFound
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var by *string
		var ingredient *string
		if err := tx.QueryRow(ctx, `SELECT sp.recorded_by::text, p.ingredient_id::text FROM supplier_prices sp JOIN supplier_products p ON p.id = sp.product_id
			WHERE sp.id = $1`, priceID).Scan(&by, &ingredient); err != nil {
			return notFoundIf(err)
		}
		if by != nil && *by == p.UserID {
			return httpx.NewError(403, "own_price", "You recorded this price, so someone else must verify it.")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO supplier_price_verifications (price_id, verified_by, note) VALUES ($1, $2, $3) ON CONFLICT (price_id) DO NOTHING`,
			priceID, p.UserID, strings.TrimSpace(note)); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "supplier_price.verified", "supplier_price", priceID, nil)
	})
}

// EventPriceChanged is the domain event a price change records.
const EventPriceChanged = "ingredient_price.changed"

// PriceChanged records the event, in the caller's transaction.
func PriceChanged(ctx context.Context, q db.Querier, ingredientID, kind, ref string) error {
	return outbox.Record(ctx, q, outbox.Event{Type: EventPriceChanged, AggregateType: "ingredient", AggregateID: ingredientID,
		DedupeKey: kind + ":" + ref, Payload: map[string]any{"ingredient_id": ingredientID, "trigger_kind": kind, "trigger_ref": ref}})
}
