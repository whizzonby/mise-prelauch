// Package culinaryintel is Sprint 10.1's admin-only culinary intelligence:
// recipe document intake, deterministic extraction and validation,
// ingredient matching, price resolution, recipe and meal-kit costing,
// commercial pricing and contribution, subscription category fit, pricing
// scenarios, plan costing, bulk evaluation and price-change monitoring.
//
// Every number is computed by the costing package from recorded data. The
// optional AI layer only suggests (extraction) or explains (review); its
// output is validated against the deterministic results and never changes a
// recipe, a price, a category or a menu. Evaluations are advisory: the
// existing recipe workflow and explicit human decisions stay in charge.
package culinaryintel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"mise.tt/api/internal/culinary"
	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/httpx"
	"mise.tt/api/internal/platform/qty"
	"mise.tt/api/internal/support"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Alerts raises admin alerts (backoffice implements it).
type Alerts interface {
	Raise(ctx context.Context, q db.Querier, a support.Alert) error
}

// Service is the culinary intelligence service.
type Service struct {
	pool     *pgxpool.Pool
	Culinary *culinary.Service
	Store    DocumentStore
	Scanner  Scanner
	AI       AI
	Alerts   Alerts
	Now      func() time.Time
}

// NewService builds the service.
func NewService(pool *pgxpool.Pool, cul *culinary.Service) *Service {
	return &Service{pool: pool, Culinary: cul, Now: time.Now}
}

// Pool exposes the pool (Intelligence tools read through it).
func (s *Service) Pool() *pgxpool.Pool { return s.pool }

func fieldErr(field, msg string) error {
	return httpx.ValidationError([]httpx.FieldError{{Field: field, Code: "invalid", Message: msg}})
}

func conflict(code, msg string) error { return httpx.NewError(http.StatusConflict, code, msg) }

var errForbidden = httpx.NewError(http.StatusForbidden, "forbidden", "You do not have access to this.")

func notFoundIf(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	return err
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func runes(s string) int { return len([]rune(s)) }

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func day(t time.Time) string { return t.In(ttLocation()).Format(time.DateOnly) }

func ttLocation() *time.Location {
	if l, err := time.LoadLocation("America/Port_of_Spain"); err == nil {
		return l
	}
	return time.FixedZone("AST", -4*3600)
}

// ---------------------------------------------------------------- access

// Access is what the caller may see of the money side.
type Access struct {
	All        bool // recipe_intel.read: every recipe
	Costing    bool // recipe_costing.read
	Commercial bool // recipe_commercial.read
}

func access(p *identity.Principal) Access {
	return Access{All: p.Can(identity.PermRecipeIntelRead), Costing: p.Can(identity.PermRecipeCostingRead),
		Commercial: p.Can(identity.PermRecipeCommercialRead)}
}

// ownsRecipe: the caller is the recipe's chef, its creator or a collaborator.
func (s *Service) ownsRecipe(ctx context.Context, q db.Querier, p *identity.Principal, recipeID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM recipes r LEFT JOIN chef_profiles c ON c.id = r.chef_id WHERE r.id = $1
		AND (r.created_by = $2 OR c.user_id = $2 OR EXISTS (SELECT 1 FROM recipe_collaborators rc WHERE rc.recipe_id = r.id AND rc.user_id = $2)))`,
		recipeID, p.UserID).Scan(&ok)
	return ok, err
}

// canSeeRecipe: recipe_intel.read for any recipe, or recipe_intel.submit /
// recipes.edit for the caller's own.
func (s *Service) canSeeRecipe(ctx context.Context, p *identity.Principal, recipeID string) error {
	if p.Can(identity.PermRecipeIntelRead) {
		return nil
	}
	if !p.Can(identity.PermRecipeIntelSubmit) && !p.Can(identity.PermRecipesEdit) {
		return errForbidden
	}
	ok, err := s.ownsRecipe(ctx, s.pool, p, recipeID)
	if err != nil {
		return err
	}
	if !ok {
		// Do not confirm another chef's recipe exists.
		return httpx.ErrNotFound
	}
	return nil
}

// actor rebuilds a staff principal for work done in the background on a
// person's behalf (imports run as the person who uploaded the file, with
// that person's current permissions).
func (s *Service) actor(ctx context.Context, userID string) (*identity.Principal, error) {
	p := &identity.Principal{UserID: userID}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT rp.permission_key FROM user_roles ur JOIN role_permissions rp ON rp.role_key = ur.role_key
		JOIN users u ON u.id = ur.user_id WHERE ur.user_id = $1 AND u.status = 'active'`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		p.Permissions = append(p.Permissions, identity.Permission(k))
	}
	if len(p.Permissions) == 0 {
		return nil, errors.New("culinaryintel: the uploader no longer has an active staff account")
	}
	return p, rows.Err()
}

// ---------------------------------------------------------------- settings

// Settings are the owner's culinary intelligence settings.
type Settings struct {
	CostIncreaseAlertBps  int        `json:"cost_increase_alert_bps"`
	MarginDropAlertBps    int        `json:"margin_drop_alert_bps"`
	ReceiptMaxAgeDays     int        `json:"receipt_max_age_days"`
	EstimateMaxAgeDays    int        `json:"estimate_max_age_days"`
	DocumentRetentionDays int        `json:"document_retention_days"`
	AIReviewEnabled       bool       `json:"ai_review_enabled"`
	UpdatedAt             *time.Time `json:"updated_at"`
}

func (s *Service) Settings(ctx context.Context) (*Settings, error) {
	// Re-created if a test reset emptied it (TRUNCATE users CASCADE).
	if _, err := s.pool.Exec(ctx, `INSERT INTO culinary_intel_settings DEFAULT VALUES ON CONFLICT DO NOTHING`); err != nil {
		return nil, err
	}
	var st Settings
	err := s.pool.QueryRow(ctx, `SELECT cost_increase_alert_bps, margin_drop_alert_bps, receipt_max_age_days, estimate_max_age_days,
		document_retention_days, ai_review_enabled, updated_at FROM culinary_intel_settings`).Scan(
		&st.CostIncreaseAlertBps, &st.MarginDropAlertBps, &st.ReceiptMaxAgeDays, &st.EstimateMaxAgeDays, &st.DocumentRetentionDays,
		&st.AIReviewEnabled, &st.UpdatedAt)
	return &st, err
}

// UpdateSettings replaces the settings.
func (s *Service) UpdateSettings(ctx context.Context, p *identity.Principal, in Settings) (*Settings, error) {
	switch {
	case in.CostIncreaseAlertBps < 1 || in.CostIncreaseAlertBps > 100000:
		return nil, fieldErr("cost_increase_alert_bps", "Between 0.01% and 1000%.")
	case in.MarginDropAlertBps < 1 || in.MarginDropAlertBps > 10000:
		return nil, fieldErr("margin_drop_alert_bps", "Between 0.01 and 100 percentage points.")
	case in.ReceiptMaxAgeDays < 1 || in.ReceiptMaxAgeDays > 730:
		return nil, fieldErr("receipt_max_age_days", "Between 1 and 730 days.")
	case in.EstimateMaxAgeDays < 1 || in.EstimateMaxAgeDays > 730:
		return nil, fieldErr("estimate_max_age_days", "Between 1 and 730 days.")
	case in.DocumentRetentionDays < 30 || in.DocumentRetentionDays > 3650:
		return nil, fieldErr("document_retention_days", "Between 30 and 3650 days.")
	}
	if _, err := s.Settings(ctx); err != nil {
		return nil, err
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE culinary_intel_settings SET cost_increase_alert_bps = $1, margin_drop_alert_bps = $2,
			receipt_max_age_days = $3, estimate_max_age_days = $4, document_retention_days = $5, ai_review_enabled = $6,
			updated_by = $7, updated_at = now()`, in.CostIncreaseAlertBps, in.MarginDropAlertBps, in.ReceiptMaxAgeDays,
			in.EstimateMaxAgeDays, in.DocumentRetentionDays, in.AIReviewEnabled, p.UserID); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "culinary_intel.settings_updated", "culinary_intel_settings", "", nil)
	})
	if err != nil {
		return nil, err
	}
	return s.Settings(ctx)
}

// ---------------------------------------------------------------- conversion

// converter adapts the culinary converter (exact units, ingredient-specific
// cross-dimension rules only) to the costing engine.
type converter struct {
	ctx context.Context
	c   *culinary.Converter
}

func (s *Service) converter(ctx context.Context, q db.Querier) (*converter, error) {
	c, err := culinary.NewConverter(ctx, q)
	if err != nil {
		return nil, err
	}
	return &converter{ctx: ctx, c: c}, nil
}

func (a *converter) Convert(key string, amount qty.Q, from, to string) (qty.Q, bool, error) {
	ingredient := key
	if strings.HasPrefix(key, "sub:") || !uuidRe.MatchString(key) {
		// Sub-recipes have no density on record: same-dimension units only.
		if a.c.Dimension(from) == "" || a.c.Dimension(from) != a.c.Dimension(to) {
			return qty.Q{}, false, costing.ErrNoConversion
		}
		ingredient = "00000000-0000-0000-0000-000000000000"
	}
	out, approx, err := a.c.Convert(a.ctx, ingredient, amount, from, to)
	if errors.Is(err, culinary.ErrIncompatible) {
		return qty.Q{}, false, costing.ErrNoConversion
	}
	return out, approx, err
}

func dateOnly(t time.Time) time.Time { y, m, d := t.Date(); return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
var regexpKey = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)

// AI is the optional language-model layer (see ai.go).
type AI interface {
	// Available says whether AI may be used now, and why not.
	Available(ctx context.Context) (bool, string)
	// Review writes the commercial review from deterministic results.
	Review(ctx context.Context, actor string, in ReviewInput) (*ReviewOutput, *AIRun, error)
	// Observe reads untrusted recipe text into structured observations.
	Observe(ctx context.Context, actor, sourceText string) (*Observation, *AIRun, error)
}

// identityAll reads as a system process with every permission (used only to
// assemble the AI review input inside the service; never returned).
var identityAll = identity.Principal{Permissions: identity.AllPermissions}
