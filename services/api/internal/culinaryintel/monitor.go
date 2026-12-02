package culinaryintel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"mise.tt/api/internal/platform/consumer"
	"mise.tt/api/internal/support"
)

// ConsumerName is the event consumer of price changes.
const ConsumerName = "culinary_intel"

// Dispatcher hands ingredient_price.changed events to the job queue.
func (s *Service) Dispatcher(settle time.Duration) *consumer.Dispatcher {
	return &consumer.Dispatcher{Pool: s.pool, Name: ConsumerName, SettleDelay: settle, Routes: map[string]consumer.Route{
		EventPriceChanged: {Kind: JobPriceChanged, Payload: func(id int64, agg string) any { return map[string]any{"event_id": id, "ingredient_id": agg} }},
	}}
}

// Assessment of a price change on one recipe version or kit.
type PriceImpact struct {
	ID                 string     `json:"id"`
	IngredientName     string     `json:"ingredient_name"`
	TriggerKind        string     `json:"trigger_kind"`
	RecipeName         *string    `json:"recipe_name"`
	KitName            *string    `json:"kit_name"`
	OldPerServingMinor *int64     `json:"old_per_serving_minor"`
	NewPerServingMinor *int64     `json:"new_per_serving_minor"`
	OldContributionBps *int64     `json:"old_contribution_bps"`
	NewContributionBps *int64     `json:"new_contribution_bps"`
	ThresholdExceeded  bool       `json:"threshold_exceeded"`
	Alerted            bool       `json:"alerted"`
	CreatedAt          time.Time  `json:"created_at"`
}

// HandlePriceChanged recalculates draft assessments of every recipe (and
// kit) that uses the ingredient, directly or through a sub-recipe. Historic
// snapshots stay; published customer prices are never touched. Idempotent:
// one assessment per trigger and recipe version or kit.
func (s *Service) HandlePriceChanged(ctx context.Context, payload json.RawMessage) error {
	var in struct {
		EventID int64 `json:"event_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || in.EventID <= 0 {
		return nil
	}
	var raw []byte
	if err := s.pool.QueryRow(ctx, `SELECT payload FROM domain_events WHERE id = $1`, in.EventID).Scan(&raw); err != nil {
		return nil // event gone: nothing to do
	}
	var ev struct {
		IngredientID string `json:"ingredient_id"`
		Kind         string `json:"trigger_kind"`
		Ref          string `json:"trigger_ref"`
	}
	if json.Unmarshal(raw, &ev) != nil || !uuidRe.MatchString(ev.IngredientID) {
		return nil
	}
	trigger := fmt.Sprintf("%s:%s", ev.Kind, ev.Ref)
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	pol, err := s.ProductionPolicy(ctx, s.pool)
	if err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, `
		WITH RECURSIVE uses(recipe_id) AS (
		    SELECT DISTINCT v.recipe_id FROM recipe_version_ingredients l JOIN recipe_versions v ON v.id = l.version_id WHERE l.ingredient_id = $1
		    UNION
		    SELECT v.recipe_id FROM uses u JOIN recipe_version_components c ON c.sub_recipe_id = u.recipe_id JOIN recipe_versions v ON v.id = c.version_id
		)
		SELECT DISTINCT ON (v.recipe_id) v.id, v.recipe_id, r.name FROM recipe_versions v JOIN uses u ON u.recipe_id = v.recipe_id JOIN recipes r ON r.id = v.recipe_id
		WHERE v.status <> 'archived' ORDER BY v.recipe_id, v.number DESC`, ev.IngredientID)
	if err != nil {
		return err
	}
	type target struct{ versionID, recipeID, name string }
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.versionID, &t.recipeID, &t.name); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, t)
	}
	rows.Close()
	var ingredient string
	_ = s.pool.QueryRow(ctx, `SELECT name FROM ingredients WHERE id = $1`, ev.IngredientID).Scan(&ingredient)
	now := s.Now()
	for _, t := range targets {
		var done bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM price_change_assessments WHERE trigger_ref = $1 AND version_id = $2)`, trigger, t.versionID).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		var oldSnap *string
		var oldPer *int64
		var oldContrib *int32
		_ = s.pool.QueryRow(ctx, `SELECT id, per_serving_minor, contribution_bps FROM recipe_costing_snapshots WHERE version_id = $1 ORDER BY created_at DESC LIMIT 1`,
			t.versionID).Scan(&oldSnap, &oldPer, &oldContrib)
		b, err := s.assess(ctx, s.pool, t.versionID, pol, nil, now)
		if err != nil {
			return err
		}
		var contrib *int64
		if b.assess.Commercial != nil {
			contrib = b.assess.Commercial.ContributionBps
		}
		resRaw, _ := json.Marshal(b.res)
		var newSnap string
		if err := s.pool.QueryRow(ctx, `INSERT INTO recipe_costing_snapshots (recipe_id, version_id, policy_id, reason, input_hash, as_of, complete,
			batch_cost_minor, per_serving_minor, contribution_bps, result) VALUES ($1, $2, $3, 'price_change', $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
			t.recipeID, t.versionID, policyID(pol), b.hash, day(now), b.res.Complete, b.res.BatchMinor, b.res.PerServingMinor, contrib, resRaw).Scan(&newSnap); err != nil {
			return err
		}
		exceeded := false
		var why []string
		if oldPer != nil && b.res.PerServingMinor != nil && *oldPer > 0 {
			if rise := (*b.res.PerServingMinor - *oldPer) * 10_000 / *oldPer; rise >= int64(st.CostIncreaseAlertBps) {
				exceeded = true
				why = append(why, fmt.Sprintf("cost per serving %s → %s (+%s%%)", money(*oldPer), money(*b.res.PerServingMinor), pctStr(rise)))
			}
		}
		if oldContrib != nil && contrib != nil {
			if drop := int64(*oldContrib) - *contrib; drop >= int64(st.MarginDropAlertBps) {
				exceeded = true
				why = append(why, fmt.Sprintf("contribution margin %s%% → %s%%", pctStr(int64(*oldContrib)), pctStr(*contrib)))
			}
		}
		var oc *int64
		if oldContrib != nil {
			v := int64(*oldContrib)
			oc = &v
		}
		var id string
		err = s.pool.QueryRow(ctx, `INSERT INTO price_change_assessments (ingredient_id, trigger_kind, trigger_ref, recipe_id, version_id, old_snapshot_id, new_snapshot_id,
			old_per_serving_minor, new_per_serving_minor, old_contribution_bps, new_contribution_bps, threshold_exceeded)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT DO NOTHING RETURNING id`,
			ev.IngredientID, kindOf(ev.Kind), trigger, t.recipeID, t.versionID, oldSnap, newSnap, oldPer, b.res.PerServingMinor, oc, contrib, exceeded).Scan(&id)
		if err != nil {
			continue // a concurrent run recorded it
		}
		if exceeded && s.Alerts != nil {
			meals := s.upcomingMeals(ctx, t.recipeID)
			body := fmt.Sprintf("%s changed price (%s). %s: %s.", ingredient, strings.ReplaceAll(kindOf(ev.Kind), "_", " "), t.name, strings.Join(why, "; "))
			if len(meals) > 0 {
				body += " On upcoming menus as " + strings.Join(meals, ", ") + ", so every active plan offering those menus is affected."
			}
			body += " Draft assessments were recalculated; no customer price was changed."
			if err := s.Alerts.Raise(ctx, s.pool, support.Alert{DedupeKey: "price-change:" + trigger + ":" + t.versionID, Kind: "recipe_cost_change",
				Severity: "warning", Title: "Ingredient price change affects " + t.name, Body: truncate(body, 1000), ResourceType: "recipe", ResourceID: t.recipeID,
				Permission: "recipe_costing.read"}); err != nil {
				return err
			}
			if _, err := s.pool.Exec(ctx, `UPDATE price_change_assessments SET alerted = true WHERE id = $1`, id); err != nil {
				return err
			}
		}
	}
	// Kits that contain an affected recipe get a fresh cost snapshot too.
	if len(targets) > 0 {
		ids := []string{}
		for _, t := range targets {
			ids = append(ids, t.recipeID)
		}
		krows, err := s.pool.Query(ctx, `SELECT DISTINCT kit_id FROM meal_kit_components c JOIN meal_kits k ON k.id = c.kit_id
			WHERE c.recipe_id = ANY($1::uuid[]) AND k.status <> 'archived'`, ids)
		if err != nil {
			return err
		}
		var kits []string
		for krows.Next() {
			var k string
			if krows.Scan(&k) == nil {
				kits = append(kits, k)
			}
		}
		krows.Close()
		for _, k := range kits {
			var done bool
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM price_change_assessments WHERE trigger_ref = $1 AND kit_id = $2)`, trigger, k).Scan(&done); err != nil || done {
				continue
			}
			var oldPer *int64
			var oldContrib *int32
			var oldSnap *string
			_ = s.pool.QueryRow(ctx, `SELECT id, per_serving_minor, contribution_bps FROM recipe_costing_snapshots WHERE kit_id = $1 ORDER BY created_at DESC LIMIT 1`, k).
				Scan(&oldSnap, &oldPer, &oldContrib)
			kc, err := s.CostKit(ctx, k, "", nil, true, "")
			if err != nil {
				return err
			}
			var contrib *int64
			if kc.Commercial != nil {
				contrib = kc.Commercial.ContributionBps
			}
			var oc *int64
			if oldContrib != nil {
				v := int64(*oldContrib)
				oc = &v
			}
			if _, err := s.pool.Exec(ctx, `INSERT INTO price_change_assessments (ingredient_id, trigger_kind, trigger_ref, kit_id, old_snapshot_id, new_snapshot_id,
				old_per_serving_minor, new_per_serving_minor, old_contribution_bps, new_contribution_bps) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT DO NOTHING`,
				ev.IngredientID, kindOf(ev.Kind), trigger, k, oldSnap, nilIfEmpty(kc.SnapshotID), oldPer, kc.FoodPerPortion, oc, contrib); err != nil {
				return err
			}
		}
	}
	return nil
}

func kindOf(k string) string {
	switch k {
	case "supplier_price", "receipt", "market_estimate":
		return k
	}
	return "manual"
}

// upcomingMeals: the recipe's catalogue meal on current or future menus.
func (s *Service) upcomingMeals(ctx context.Context, recipeID string) []string {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT m.name FROM recipes r JOIN meals m ON m.id = r.meal_id
		JOIN weekly_menu_meals wm ON wm.meal_id = m.id JOIN weekly_menus w ON w.id = wm.menu_id
		WHERE r.id = $1 AND w.status IN ('draft', 'scheduled', 'published') AND w.week_start >= (now() AT TIME ZONE 'America/Port_of_Spain')::date - 6`, recipeID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			out = append(out, n)
		}
	}
	return out
}

// PriceImpacts lists recent price-change assessments.
func (s *Service) PriceImpacts(ctx context.Context, onlyExceeded bool) ([]PriceImpact, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.id, i.name, a.trigger_kind, r.name, k.name, a.old_per_serving_minor, a.new_per_serving_minor,
		a.old_contribution_bps::bigint, a.new_contribution_bps::bigint, a.threshold_exceeded, a.alerted, a.created_at
		FROM price_change_assessments a JOIN ingredients i ON i.id = a.ingredient_id LEFT JOIN recipes r ON r.id = a.recipe_id LEFT JOIN meal_kits k ON k.id = a.kit_id
		WHERE NOT $1 OR a.threshold_exceeded ORDER BY a.created_at DESC LIMIT 200`, onlyExceeded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PriceImpact{}
	for rows.Next() {
		var p PriceImpact
		if err := rows.Scan(&p.ID, &p.IngredientName, &p.TriggerKind, &p.RecipeName, &p.KitName, &p.OldPerServingMinor, &p.NewPerServingMinor,
			&p.OldContributionBps, &p.NewContributionBps, &p.ThresholdExceeded, &p.Alerted, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
