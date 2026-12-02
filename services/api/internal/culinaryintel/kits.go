package culinaryintel

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/httpx"
	"mise.tt/api/internal/platform/qty"
)

// Kit is a meal kit: recipe components plus kit-level costs.
type Kit struct {
	ID                      string         `json:"id"`
	Name                    string         `json:"name"`
	MealID                  *string        `json:"meal_id"`
	Kind                    string         `json:"kind"`
	Portions                int            `json:"portions"`
	PackagingMinor          *int64         `json:"packaging_minor"`
	RecipeCardMinor         *int64         `json:"recipe_card_minor"`
	DeliveryAllocationMinor *int64         `json:"delivery_allocation_minor"`
	Status                  string         `json:"status"`
	TestScenario            bool           `json:"is_test_scenario"`
	Components              []KitComponent `json:"components"`
	UpdatedAt               time.Time      `json:"updated_at"`
}

// KitComponent is one recipe in a kit.
type KitComponent struct {
	Role              string  `json:"role"`
	RecipeID          string  `json:"recipe_id"`
	RecipeName        string  `json:"recipe_name"`
	Version           *int    `json:"version"`
	Servings          string  `json:"servings"`
	Preparation       string  `json:"preparation"`
	AdditionalPortion bool    `json:"additional_portion"`
}

// KitInput creates or replaces a kit.
type KitInput struct {
	Name                    string         `json:"name"`
	MealID                  string         `json:"meal_id"`
	Kind                    string         `json:"kind"`
	Portions                int            `json:"portions"`
	PackagingMinor          *int64         `json:"packaging_minor"`
	RecipeCardMinor         *int64         `json:"recipe_card_minor"`
	DeliveryAllocationMinor *int64         `json:"delivery_allocation_minor"`
	TestScenario            bool           `json:"is_test_scenario"`
	Components              []KitComponent `json:"components"`
}

func (s *Service) Kits(ctx context.Context) ([]*Kit, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM meal_kits WHERE status <> 'archived' ORDER BY name LIMIT 300`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []*Kit{}
	for _, id := range ids {
		k, err := s.kit(ctx, s.pool, id)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

func (s *Service) kit(ctx context.Context, q db.Querier, id string) (*Kit, error) {
	if !uuidRe.MatchString(id) {
		return nil, httpx.ErrNotFound
	}
	var k Kit
	err := q.QueryRow(ctx, `SELECT id, name, meal_id, kind, portions, packaging_minor, recipe_card_minor, delivery_allocation_minor, status, is_test_scenario, updated_at
		FROM meal_kits WHERE id = $1`, id).Scan(&k.ID, &k.Name, &k.MealID, &k.Kind, &k.Portions, &k.PackagingMinor, &k.RecipeCardMinor, &k.DeliveryAllocationMinor,
		&k.Status, &k.TestScenario, &k.UpdatedAt)
	if err != nil {
		return nil, notFoundIf(err)
	}
	rows, err := q.Query(ctx, `SELECT c.role, c.recipe_id, r.name, c.version, trim_scale(c.servings)::text, c.preparation, c.additional_portion
		FROM meal_kit_components c JOIN recipes r ON r.id = c.recipe_id WHERE c.kit_id = $1 ORDER BY c.position`, id)
	if err != nil {
		return nil, err
	}
	k.Components, err = pgx.CollectRows(rows, pgx.RowToStructByPos[KitComponent])
	return &k, err
}

// SaveKit creates (id "") or replaces a kit.
func (s *Service) SaveKit(ctx context.Context, p *identity.Principal, id string, in KitInput) (*Kit, error) {
	in.Name = strings.TrimSpace(in.Name)
	var f []httpx.FieldError
	bad := func(field, msg string) { f = append(f, httpx.FieldError{Field: field, Code: "invalid", Message: msg}) }
	if n := runes(in.Name); n < 1 || n > 120 {
		bad("name", "Name the kit (up to 120 characters).")
	}
	if in.Kind == "" {
		in.Kind = "raw"
	}
	if !slices.Contains([]string{"raw", "prepared", "mixed"}, in.Kind) {
		bad("kind", "Kind is raw, prepared or mixed.")
	}
	if in.Portions == 0 {
		in.Portions = 1
	}
	if in.Portions < 1 || in.Portions > 50 {
		bad("portions", "Between 1 and 50 portions.")
	}
	if in.MealID != "" && !uuidRe.MatchString(in.MealID) {
		bad("meal_id", "Choose a meal.")
	}
	if len(in.Components) == 0 || len(in.Components) > 30 {
		bad("components", "Add 1 to 30 components.")
	}
	for i, c := range in.Components {
		if !slices.Contains([]string{"main", "side", "sauce", "seasoning", "other"}, c.Role) {
			bad(fmt.Sprintf("components[%d].role", i), "Role is main, side, sauce, seasoning or other.")
		}
		if !uuidRe.MatchString(c.RecipeID) {
			bad(fmt.Sprintf("components[%d].recipe_id", i), "Choose a recipe.")
		}
		if c.Servings == "" {
			in.Components[i].Servings = "1"
		}
		if sv, err := qty.Parse(in.Components[i].Servings); err != nil || sv.Sign() <= 0 {
			bad(fmt.Sprintf("components[%d].servings", i), "Servings of the recipe per kit portion, above zero.")
		}
		if c.Preparation == "" {
			in.Components[i].Preparation = "raw"
		}
		if !slices.Contains([]string{"raw", "prepared"}, in.Components[i].Preparation) {
			bad(fmt.Sprintf("components[%d].preparation", i), "Preparation is raw or prepared.")
		}
	}
	for field, v := range map[string]*int64{"packaging_minor": in.PackagingMinor, "recipe_card_minor": in.RecipeCardMinor, "delivery_allocation_minor": in.DeliveryAllocationMinor} {
		if v != nil && (*v < 0 || *v > 10_000_000) {
			bad(field, "Out of range.")
		}
	}
	if len(f) > 0 {
		return nil, httpx.ValidationError(f)
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO meal_kits (name, meal_id, kind, portions, packaging_minor, recipe_card_minor, delivery_allocation_minor,
				is_test_scenario, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`, in.Name, nilIfEmpty(in.MealID), in.Kind, in.Portions,
				in.PackagingMinor, in.RecipeCardMinor, in.DeliveryAllocationMinor, in.TestScenario, p.UserID).Scan(&id); err != nil {
				return err
			}
		} else {
			res, err := tx.Exec(ctx, `UPDATE meal_kits SET name = $2, meal_id = $3, kind = $4, portions = $5, packaging_minor = $6, recipe_card_minor = $7,
				delivery_allocation_minor = $8, is_test_scenario = $9, updated_at = now() WHERE id = $1 AND status <> 'archived'`, id, in.Name, nilIfEmpty(in.MealID),
				in.Kind, in.Portions, in.PackagingMinor, in.RecipeCardMinor, in.DeliveryAllocationMinor, in.TestScenario)
			if err != nil {
				return err
			}
			if res.RowsAffected() == 0 {
				return httpx.ErrNotFound
			}
			if _, err := tx.Exec(ctx, `DELETE FROM meal_kit_components WHERE kit_id = $1`, id); err != nil {
				return err
			}
		}
		for i, c := range in.Components {
			if _, err := tx.Exec(ctx, `INSERT INTO meal_kit_components (kit_id, position, role, recipe_id, version, servings, preparation, additional_portion)
				VALUES ($1, $2, $3, $4, $5, $6::numeric, $7, $8)`, id, i, c.Role, c.RecipeID, c.Version, c.Servings, c.Preparation, c.AdditionalPortion); err != nil {
				if strings.Contains(err.Error(), "foreign key") {
					return fieldErr(fmt.Sprintf("components[%d].recipe_id", i), "Recipe not found.")
				}
				return err
			}
		}
		return auditRecord(ctx, tx, p.UserID, "meal_kit.saved", "meal_kit", id, map[string]any{"components": len(in.Components)})
	})
	if err != nil {
		return nil, err
	}
	return s.kit(ctx, s.pool, id)
}

// KitCostLine is one costed kit component.
type KitCostLine struct {
	Role              string  `json:"role"`
	RecipeName        string  `json:"recipe_name"`
	Version           int     `json:"version"`
	Preparation       string  `json:"preparation"`
	Servings          string  `json:"servings"`
	PerServingMinor   *int64  `json:"per_serving_minor"`
	CostMinor         *int64  `json:"cost_minor"`
	Complete          bool    `json:"complete"`
	Counted           bool    `json:"counted"`
	Note              string  `json:"note,omitempty"`
}

// KitCosting is a kit's cost per portion and commercial result.
type KitCosting struct {
	Kit              *Kit                `json:"kit"`
	Lines            []KitCostLine       `json:"lines"`
	FoodPerPortion   *int64              `json:"food_per_portion_minor"`
	Complete         bool                `json:"complete"`
	Gaps             []string            `json:"gaps"`
	Commercial       *costing.Commercial `json:"commercial"`
	PolicyNote       string              `json:"policy_note,omitempty"`
	Hypothetical     bool                `json:"hypothetical"`
	SnapshotID       string              `json:"snapshot_id,omitempty"`
	foodExact        *big.Rat
}

// CostKit costs a kit per portion. A recipe that another component already
// contains as a sub-recipe is not counted twice unless it is marked as a
// deliberate additional portion.
func (s *Service) CostKit(ctx context.Context, id, polID string, over *Overrides, save bool, actor string) (*KitCosting, error) {
	k, err := s.kit(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	var pol *PolicyRecord
	if polID != "" {
		if pol, err = s.policy(ctx, s.pool, polID); err != nil {
			return nil, fieldErr("policy_id", "Choose a pricing policy.")
		}
	} else if pol, err = s.ProductionPolicy(ctx, s.pool); err != nil {
		return nil, err
	}
	cp := costing.CostPolicy{}
	if pol != nil {
		cp = pol.CostPolicy()
	}
	now := s.Now()
	run, err := s.newRun(ctx, s.pool, now, cp, over)
	if err != nil {
		return nil, err
	}
	out := &KitCosting{Kit: k, Complete: true, Gaps: []string{}, Hypothetical: !over.empty()}
	food := new(big.Rat)
	// Sub-recipes used inside each component.
	inside := map[string]string{}
	for _, c := range k.Components {
		v, err := run.latestVersion(ctx, c.RecipeID)
		if err != nil {
			return nil, err
		}
		for _, sub := range v.Components {
			inside[sub.SubRecipeID] = c.RecipeName
		}
	}
	for _, c := range k.Components {
		line := KitCostLine{Role: c.Role, RecipeName: c.RecipeName, Preparation: c.Preparation, Servings: c.Servings, Counted: true}
		var vid string
		if c.Version != nil {
			err = s.pool.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 AND number = $2`, c.RecipeID, *c.Version).Scan(&vid)
		} else {
			err = s.pool.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 ORDER BY number DESC LIMIT 1`, c.RecipeID).Scan(&vid)
		}
		if err != nil {
			return nil, notFoundIf(err)
		}
		v, err := run.version(ctx, vid)
		if err != nil {
			return nil, err
		}
		line.Version = v.Number
		if parent, ok := inside[c.RecipeID]; ok && !c.AdditionalPortion {
			line.Counted = false
			line.Note = "Already inside " + parent + " as a sub-recipe; not counted again. Mark it as an additional portion if the kit includes extra."
			out.Lines = append(out.Lines, line)
			continue
		}
		res, err := run.cost(ctx, v, false, 0)
		if err != nil {
			return nil, err
		}
		line.Complete = res.Complete
		if ps := res.PerServingIngredients(); ps != nil {
			line.PerServingMinor = res.PerServingIngredientsMinor
			cost := new(big.Rat).Mul(ps, qty.MustParse(c.Servings).Rat())
			line.CostMinor = minorOf(cost)
			food.Add(food, cost)
		}
		if !res.Complete {
			out.Complete = false
			out.Gaps = append(out.Gaps, c.RecipeName+": "+strings.Join(res.Gaps, " "))
		}
		if c.Preparation == "prepared" && pol != nil && pol.LabourMinor == nil {
			line.Note = "Prepared component: kitchen labour is not configured in the policy, so it is missing from the cost."
		}
		out.Lines = append(out.Lines, line)
	}
	if out.Complete {
		out.foodExact = food
		out.FoodPerPortion = minorOf(food)
	}
	if pol != nil {
		in := costing.CommercialInput{FoodCost: out.foodExact, Policy: pol.Policy, KitPackagingMinor: k.PackagingMinor, KitDeliveryMinor: k.DeliveryAllocationMinor,
			KitRecipeCardMinor: k.RecipeCardMinor, Hypothetical: out.Hypothetical}
		if over != nil {
			if over.PackagingMinor != nil {
				in.KitPackagingMinor = over.PackagingMinor
			}
			if over.DeliveryAllocationMinor != nil {
				in.KitDeliveryMinor = over.DeliveryAllocationMinor
			}
			if over.LabourMinor != nil {
				in.Policy.LabourMinor = over.LabourMinor
			}
			if over.TargetContributionBps != nil {
				in.Policy.MinContributionBps = over.TargetContributionBps
			}
			in.SellingPriceMinor = over.SellingPriceMinor
		}
		out.Commercial = costing.Evaluate(in)
		if pol.TestScenario {
			out.PolicyNote = "Test scenario \"" + pol.Name + "\": analysis only."
		} else if pol.Status != "approved" {
			out.PolicyNote = "Draft policy \"" + pol.Name + "\": not approved."
		}
	} else {
		out.PolicyNote = "No pricing policy is approved."
	}
	if save && out.Hypothetical {
		return out, nil
	}
	if save {
		raw, _ := json.Marshal(out)
		var contrib *int64
		if out.Commercial != nil {
			contrib = out.Commercial.ContributionBps
		}
		if err := s.pool.QueryRow(ctx, `INSERT INTO recipe_costing_snapshots (kit_id, policy_id, reason, input_hash, as_of, complete, per_serving_minor, contribution_bps, result, created_by)
			VALUES ($1, $2, 'manual', $3, $4, $5, $6, $7, $8, $9) RETURNING id`, id, policyID(pol), hashJSON(raw), day(now), out.Complete, out.FoodPerPortion,
			contrib, raw, nilIfEmpty(actor)).Scan(&out.SnapshotID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func minorOf(r *big.Rat) *int64 {
	if r == nil {
		return nil
	}
	v := costing.Minor(r)
	return &v
}
