package culinaryintel

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/platform/httpx"
	"mise.tt/api/internal/platform/qty"
)

// Read helpers for Mise Intelligence tools. They return what the stored
// evaluations say; the tools apply the caller's permissions.

// RecipeSummary is a recipe's latest completed evaluation.
type RecipeSummary struct {
	RecipeID      string      `json:"recipe_id"`
	Code          string      `json:"code"`
	Name          string      `json:"name"`
	VersionStatus string      `json:"version_status"`
	EvaluationID  string      `json:"evaluation_id"`
	Assessment    *Assessment `json:"assessment"`
	OpenBlockers  int         `json:"open_blockers"`
	OpenWarnings  int         `json:"open_warnings"`
	Responded     int         `json:"responded"`
}

// FindRecipe resolves a recipe by id, code (RCP-0001) or name.
func (s *Service) FindRecipe(ctx context.Context, ref string) (string, string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", fieldErr("recipe", "Name the recipe.")
	}
	var id, name string
	err := s.pool.QueryRow(ctx, `SELECT id, name FROM recipes WHERE id::text = lower($1) OR upper(code) = upper($1) OR lower(name) = lower($1)
		ORDER BY (lower(name) = lower($1)) DESC LIMIT 1`, ref).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.pool.QueryRow(ctx, `SELECT id, name FROM recipes WHERE name ILIKE '%' || $1 || '%' ORDER BY length(name) LIMIT 1`, escapeLike(ref)).Scan(&id, &name)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", httpx.ErrNotFound
	}
	return id, name, err
}

// Summaries lists each recipe's latest completed evaluation (of its latest
// version), newest first.
func (s *Service) Summaries(ctx context.Context) ([]RecipeSummary, error) {
	rows, err := s.pool.Query(ctx, `
		WITH lv AS (SELECT DISTINCT ON (recipe_id) recipe_id, id, status FROM recipe_versions ORDER BY recipe_id, number DESC)
		SELECT r.id, r.code, r.name, lv.status, e.id, e.deterministic,
		       (SELECT count(*) FROM recipe_findings f WHERE f.version_id = lv.id AND f.status = 'open' AND f.severity = 'blocker')::int,
		       (SELECT count(*) FROM recipe_findings f WHERE f.version_id = lv.id AND f.status = 'open' AND f.severity = 'warning')::int,
		       (SELECT count(*) FROM recipe_findings f WHERE f.version_id = lv.id AND f.status = 'responded')::int
		FROM recipes r JOIN lv ON lv.recipe_id = r.id
		JOIN LATERAL (SELECT id, deterministic FROM recipe_evaluations e WHERE e.version_id = lv.id AND e.status = 'completed' ORDER BY e.created_at DESC LIMIT 1) e ON true
		ORDER BY r.name LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecipeSummary{}
	for rows.Next() {
		var rs RecipeSummary
		var det []byte
		if err := rows.Scan(&rs.RecipeID, &rs.Code, &rs.Name, &rs.VersionStatus, &rs.EvaluationID, &det, &rs.OpenBlockers, &rs.OpenWarnings, &rs.Responded); err != nil {
			return nil, err
		}
		var a Assessment
		if json.Unmarshal(det, &a) == nil {
			rs.Assessment = &a
		}
		out = append(out, rs)
	}
	return out, rows.Err()
}

// Fresh assesses a recipe's latest version now, with the production policy
// (or a given one) and optional hypothetical overrides. Nothing is stored.
func (s *Service) Fresh(ctx context.Context, recipeID, policyID string, over *Overrides) (*Assessment, error) {
	var vid string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 ORDER BY number DESC LIMIT 1`, recipeID).Scan(&vid); err != nil {
		return nil, notFoundIf(err)
	}
	var pol *PolicyRecord
	var err error
	if policyID != "" {
		pol, err = s.policy(ctx, s.pool, policyID)
	} else {
		pol, err = s.ProductionPolicy(ctx, s.pool)
	}
	if err != nil {
		return nil, err
	}
	b, err := s.assess(ctx, s.pool, vid, pol, over, s.Now())
	if err != nil {
		return nil, err
	}
	return b.assess, nil
}

// PriceOverrideFor returns a hypothetical price for an ingredient changed by
// percent (e.g. 20 for +20%), from its currently resolved price.
func (s *Service) PriceOverrideFor(ctx context.Context, ingredientID string, percent qty.Q) (*PriceOverride, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	p, _, err := s.ResolvePrice(ctx, s.pool, ingredientID, s.Now(), st)
	if err != nil || p == nil {
		return nil, err
	}
	factor := qty.Int(100).Add(percent).Div(qty.Int(100))
	amount := qty.Int(p.AmountMinor).Mul(factor).Round(0)
	v, _ := amount.Rat().Float64()
	return &PriceOverride{AmountMinor: int64(v), PerQuantity: p.PerQuantity.String(), Unit: p.Unit}, nil
}

// IngredientsNamed finds catalogue ingredients whose name or alias contains
// the words (for "fish": every fish).
func (s *Service) IngredientsNamed(ctx context.Context, words string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.id, i.name FROM ingredients i WHERE i.name ILIKE '%' || $1 || '%'
		OR EXISTS (SELECT 1 FROM ingredient_aliases a WHERE a.ingredient_id = i.id AND a.alias ILIKE '%' || $1 || '%')
		OR i.category = lower($1) ORDER BY i.name LIMIT 50`, escapeLike(strings.TrimSpace(words)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}
