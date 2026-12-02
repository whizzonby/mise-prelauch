package culinary

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/qty"
)

// Sub-recipe expansion: the ingredient lines a version gets from the
// sub-recipes it uses, each scaled to one batch of the parent. Production
// planning, forecasting, labels, approval checks and allergen totals all use
// it, so a sub-recipe's ingredients are ordered, labelled and declared like
// the parent's own.
//
// One parent batch uses `share` of one sub-recipe batch:
//
//	unit batch    share = quantity
//	unit portion  share = quantity ÷ the sub-recipe's stated servings
//	other unit    share = quantity (converted to the sub-recipe's yield unit) ÷ its batch yield
//
// Each sub-recipe line then needs line quantity × share per parent batch;
// nested sub-recipes multiply their shares. Conversions here stay within one
// kind of measure: a sub-recipe used by weight but yielding by volume needs
// its yield stated in the unit it is used in.

// BOMLine is one ingredient line contributed by a sub-recipe.
type BOMLine struct {
	// The sub-recipe version the line belongs to.
	VersionID      string
	LineID         string
	IngredientID   string
	IngredientName string
	Quantity       qty.Q
	Unit           string
	Preparation    string
	YieldPercent   *string
	BaseUnit       string
	Active         bool
	Allergens      []string
	// Factor: the line's quantity is multiplied by this per parent batch.
	Factor qty.Q
	// Via: the sub-recipe names from the parent down ("Red Curry Paste").
	Via []string
}

// SubRecipeError explains why a sub-recipe cannot be expanded.
type SubRecipeError struct {
	Name, Reason string
}

func (e *SubRecipeError) Error() string { return "sub-recipe " + e.Name + ": " + e.Reason }

// SubPick chooses the version of a sub-recipe to expand.
type SubPick struct {
	// Week: the published version in force for this delivery week. Zero:
	// the latest approved or published version (approval checks, labels).
	Week time.Time
	// AnyStatus: the latest version whatever its status (allergen totals,
	// so nothing a draft sub-recipe contains is ever left undeclared).
	AnyStatus bool
}

func (p SubPick) version(ctx context.Context, q db.Querier, recipeID string) (string, bool, error) {
	if !p.Week.IsZero() {
		return RecipeVersionForRecipe(ctx, q, recipeID, p.Week)
	}
	cond := `status IN ('approved', 'published')`
	if p.AnyStatus {
		cond = `true`
	}
	var id string
	err := q.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 AND `+cond+` ORDER BY number DESC LIMIT 1`, recipeID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

func (p SubPick) missing() string {
	switch {
	case !p.Week.IsZero():
		return "has no published version for the week of " + p.Week.Format(time.DateOnly)
	case p.AnyStatus:
		return "has no version"
	}
	return "has no approved or published version yet"
}

// ExpandComponents returns the lines a version's sub-recipes contribute to
// one batch of it, recursively. It returns a *SubRecipeError when a share
// cannot be worked out (no suitable version, no stated yield, units that do
// not convert); nothing is guessed.
func ExpandComponents(ctx context.Context, q db.Querier, versionID string, pick SubPick) ([]BOMLine, error) {
	conv, err := NewConverter(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []BOMLine
	var walk func(vid string, factor qty.Q, via []string, depth int) error
	walk = func(vid string, factor qty.Q, via []string, depth int) error {
		if depth > 5 {
			return &SubRecipeError{Name: strings.Join(via, " › "), Reason: "sub-recipes nest more than five levels deep"}
		}
		rows, err := q.Query(ctx, `SELECT c.sub_recipe_id, r.name, trim_scale(c.quantity)::text, c.unit
			FROM recipe_version_components c JOIN recipes r ON r.id = c.sub_recipe_id WHERE c.version_id = $1 ORDER BY c.position`, vid)
		if err != nil {
			return err
		}
		type comp struct{ recipe, name, amount, unit string }
		var comps []comp
		for rows.Next() {
			var c comp
			if err := rows.Scan(&c.recipe, &c.name, &c.amount, &c.unit); err != nil {
				rows.Close()
				return err
			}
			comps = append(comps, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range comps {
			path := append(slices.Clone(via), c.name)
			subVID, ok, err := pick.version(ctx, q, c.recipe)
			if err != nil {
				return err
			}
			if !ok {
				return &SubRecipeError{Name: c.name, Reason: pick.missing()}
			}
			var servings int
			var stated bool
			var yq, yu *string
			if err := q.QueryRow(ctx, `SELECT yield_servings, yield_stated, trim_scale(yield_quantity)::text, yield_unit FROM recipe_versions WHERE id = $1`, subVID).
				Scan(&servings, &stated, &yq, &yu); err != nil {
				return err
			}
			amount := qty.MustParse(c.amount)
			var share qty.Q
			switch c.unit {
			case "batch":
				share = amount
			case "portion":
				if !stated || servings <= 0 {
					return &SubRecipeError{Name: c.name, Reason: "is used in portions but its number of servings is not stated"}
				}
				share = amount.Div(qty.Int(int64(servings)))
			default:
				if yq == nil || yu == nil {
					return &SubRecipeError{Name: c.name, Reason: fmt.Sprintf("is used in %s but its batch yield is not stated (for example \"makes 1 cup\")", c.unit)}
				}
				if conv.Dimension(c.unit) == "" || conv.Dimension(c.unit) != conv.Dimension(*yu) {
					return &SubRecipeError{Name: c.name, Reason: fmt.Sprintf("is used in %s but yields %s %s; state the yield in a unit of the same kind", c.unit, *yq, *yu)}
				}
				inYield, _, err := conv.Convert(ctx, "", amount, c.unit, *yu)
				if err != nil {
					return &SubRecipeError{Name: c.name, Reason: "its quantity does not convert to its yield unit"}
				}
				share = inYield.Div(qty.MustParse(*yq))
			}
			f := factor.Mul(share)
			lrows, err := q.Query(ctx, `
				SELECT l.id, l.ingredient_id, i.name, trim_scale(l.quantity)::text, l.unit, l.preparation, trim_scale(l.yield_percent)::text,
				       i.base_unit, i.active, i.allergens
				FROM recipe_version_ingredients l JOIN ingredients i ON i.id = l.ingredient_id WHERE l.version_id = $1 ORDER BY l.position`, subVID)
			if err != nil {
				return err
			}
			for lrows.Next() {
				b := BOMLine{VersionID: subVID, Factor: f, Via: path}
				var amt string
				if err := lrows.Scan(&b.LineID, &b.IngredientID, &b.IngredientName, &amt, &b.Unit, &b.Preparation, &b.YieldPercent, &b.BaseUnit, &b.Active, &b.Allergens); err != nil {
					lrows.Close()
					return err
				}
				b.Quantity = qty.MustParse(amt)
				out = append(out, b)
			}
			lrows.Close()
			if err := lrows.Err(); err != nil {
				return err
			}
			if err := walk(subVID, f, path, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(versionID, qty.Int(1), nil, 0); err != nil {
		return nil, err
	}
	return out, nil
}

// subRecipeAllergens are the allergens of every ingredient in the
// sub-recipes a version uses (their latest versions, recursively), and what
// those sub-recipes declare. Shares do not matter here: any amount counts.
func subRecipeAllergens(ctx context.Context, q db.Querier, versionID string) ([]string, error) {
	rows, err := q.Query(ctx, `
		WITH RECURSIVE subs(version_id, depth) AS (
		    SELECT (SELECT v.id FROM recipe_versions v WHERE v.recipe_id = c.sub_recipe_id ORDER BY v.number DESC LIMIT 1), 1
		    FROM recipe_version_components c WHERE c.version_id = $1
		    UNION
		    SELECT (SELECT v.id FROM recipe_versions v WHERE v.recipe_id = c.sub_recipe_id ORDER BY v.number DESC LIMIT 1), s.depth + 1
		    FROM subs s JOIN recipe_version_components c ON c.version_id = s.version_id WHERE s.depth < 6
		)
		SELECT DISTINCT a FROM (
		    SELECT unnest(i.allergens) a FROM subs s JOIN recipe_version_ingredients l ON l.version_id = s.version_id JOIN ingredients i ON i.id = l.ingredient_id
		    UNION
		    SELECT ra.allergen FROM subs s JOIN recipe_allergens ra ON ra.version_id = s.version_id AND ra.kind = 'contains'
		) x ORDER BY a`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
