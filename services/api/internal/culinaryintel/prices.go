package culinaryintel

import (
	"context"
	"fmt"
	"strings"
	"time"

	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/qty"
)

// Price resolution policy (brief §7). For an ingredient on a day, in order:
//
//  1. an approved supplier's contract price in force (mapping confirmed);
//  2. an approved supplier's quotation or price list in force;
//  3. a verified purchase price: a goods receipt within the receipt age limit;
//  4. a reference cost entered by culinary or procurement staff;
//  5. a market estimate: approved, then verified, then unverified (labelled);
//  6. an expired supplier price, as a last resort, with a warning.
//
// Within a tier the most recent record wins. Nothing is invented: with none
// of these, the ingredient has no price and the costing is incomplete.

// candidate is one price on record.
type candidate struct {
	tier  int
	price costing.Price
	at    time.Time
}

// ResolvePrice returns the price the policy selects, and the other usable
// supplier prices (for cost-saving comparisons).
func (s *Service) ResolvePrice(ctx context.Context, q db.Querier, ingredientID string, asOf time.Time, st *Settings) (*costing.Price, []costing.Price, error) {
	d := asOf.Format(time.DateOnly)
	var cands []candidate
	// Supplier prices (contract, quotation, price list, verbal, other).
	rows, err := q.Query(ctx, `
		SELECT sp.id, sp.origin, s.name, s.status, sp.amount_minor, sp.currency, trim_scale(p.pack_quantity)::text, p.pack_unit,
		       sp.valid_from::text, COALESCE(sp.valid_until::text, ''), sp.valid_until IS NOT NULL AND sp.valid_until < $2::date,
		       sp.discount_included, sp.contract_reference, v.price_id IS NOT NULL, sp.created_at, p.pack_description
		FROM supplier_prices sp
		JOIN supplier_products p ON p.id = sp.product_id
		JOIN suppliers s ON s.id = p.supplier_id
		LEFT JOIN supplier_price_verifications v ON v.price_id = sp.id
		WHERE p.ingredient_id = $1 AND p.active AND p.mapping_status = 'confirmed' AND sp.valid_from <= $2::date
		ORDER BY sp.valid_from DESC, sp.created_at DESC LIMIT 50`, ingredientID, d)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var (
			id, origin, supplier, supStatus, cur, packQty, packUnit, from, until, contractRef, packDesc string
			amount                                                                                     int64
			expired, discountIncluded, verified                                                         bool
			created                                                                                     time.Time
		)
		if err := rows.Scan(&id, &origin, &supplier, &supStatus, &amount, &cur, &packQty, &packUnit, &from, &until, &expired,
			&discountIncluded, &contractRef, &verified, &created, &packDesc); err != nil {
			rows.Close()
			return nil, nil, err
		}
		pr := costing.Price{Source: origin, Ref: id, Supplier: supplier, AmountMinor: amount, Currency: cur, PerQuantity: qty.MustParse(packQty),
			Unit: packUnit, EffectiveFrom: from, ExpiresOn: until, Verified: verified || origin == "contract", Expired: expired, DiscountIncluded: discountIncluded}
		if packDesc != "" {
			pr.Warnings = append(pr.Warnings, "Pack: "+packDesc)
		}
		if supStatus != "approved" {
			// Prices from suppliers that are not approved are never used.
			continue
		}
		tier := 2
		if origin == "contract" {
			tier = 1
			if contractRef != "" {
				pr.Warnings = append(pr.Warnings, "Contract "+contractRef)
			}
		}
		if origin == "verbal" || origin == "other" {
			pr.Warnings = append(pr.Warnings, "Recorded from a "+origin+" source.")
		}
		if expired {
			tier = 6
			pr.Warnings = append(pr.Warnings, "Expired on "+until+"; used only because no current price exists.")
		}
		cands = append(cands, candidate{tier, pr, created})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Receipts (actual purchase prices) and staff reference costs.
	rows, err = q.Query(ctx, `
		SELECT id, origin, amount_minor, currency, trim_scale(per_quantity)::text, unit, source, effective_from::text, created_at
		FROM ingredient_cost_references
		WHERE ingredient_id = $1 AND kind = 'ingredient' AND origin IN ('receipt', 'reference') AND effective_from <= $2::date
		  AND (origin <> 'receipt' OR effective_from >= $2::date - $3::int)
		ORDER BY effective_from DESC, created_at DESC LIMIT 20`, ingredientID, d, st.ReceiptMaxAgeDays)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id, origin, cur, per, unit, source, from string
		var amount int64
		var created time.Time
		if err := rows.Scan(&id, &origin, &amount, &cur, &per, &unit, &source, &from, &created); err != nil {
			rows.Close()
			return nil, nil, err
		}
		pr := costing.Price{Ref: id, AmountMinor: amount, Currency: cur, PerQuantity: qty.MustParse(per), Unit: unit, EffectiveFrom: from,
			DiscountIncluded: true}
		tier := 4
		if origin == "receipt" {
			tier, pr.Source, pr.Verified = 3, "receipt", true
			pr.Warnings = append(pr.Warnings, source)
		} else {
			pr.Source = "reference"
			pr.Warnings = append(pr.Warnings, "Reference cost: "+source)
		}
		cands = append(cands, candidate{tier, pr, created})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Market estimates.
	rows, err = q.Query(ctx, `
		SELECT id, status, origin, amount_minor, currency, trim_scale(per_quantity)::text, unit, source, observed_on::text,
		       COALESCE(expires_on::text, ''), retail, created_at
		FROM market_price_estimates
		WHERE ingredient_id = $1 AND status <> 'rejected' AND observed_on <= $2::date
		  AND (expires_on IS NULL OR expires_on >= $2::date) AND observed_on >= $2::date - $3::int
		ORDER BY CASE status WHEN 'approved' THEN 0 WHEN 'verified' THEN 1 ELSE 2 END, observed_on DESC, created_at DESC LIMIT 20`,
		ingredientID, d, st.EstimateMaxAgeDays)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id, status, origin, cur, per, unit, source, observed, expires string
		var amount int64
		var retail bool
		var created time.Time
		if err := rows.Scan(&id, &status, &origin, &amount, &cur, &per, &unit, &source, &observed, &expires, &retail, &created); err != nil {
			rows.Close()
			return nil, nil, err
		}
		pr := costing.Price{Source: "market_estimate", Ref: id, AmountMinor: amount, Currency: cur, PerQuantity: qty.MustParse(per), Unit: unit,
			EffectiveFrom: observed, ExpiresOn: expires, Verified: status == "approved" || status == "verified", Retail: retail}
		pr.Warnings = append(pr.Warnings, "Market estimate ("+status+"): "+source)
		if origin == "ai_suggestion" {
			pr.Warnings = append(pr.Warnings, "Suggested by AI; not a recorded observation.")
		}
		if origin == "demo_fixture" {
			pr.Warnings = append(pr.Warnings, "Indicative figure from the December 2026 cost plan workbook (test data).")
		}
		cands = append(cands, candidate{5, pr, created})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(cands) == 0 {
		return nil, nil, nil
	}
	best := cands[0]
	for _, c := range cands[1:] {
		if c.tier < best.tier {
			best = c
		}
	}
	var others []costing.Price
	for _, c := range cands {
		if c.price.Ref != best.price.Ref && c.tier <= 2 {
			others = append(others, c.price)
		}
	}
	p := best.price
	return &p, others, nil
}

// reliability summarises where a costing's prices came from.
type Reliability struct {
	Lines          int            `json:"lines"`
	BySource       map[string]int `json:"by_source"`
	Verified       int            `json:"verified"`
	Unverified     int            `json:"unverified"`
	Expired        int            `json:"expired"`
	Missing        int            `json:"missing"`
	Summary        string         `json:"summary"`
}

func reliability(res *costing.Result) Reliability {
	r := Reliability{BySource: map[string]int{}}
	for _, l := range res.Lines {
		r.Lines++
		if l.Price == nil {
			r.Missing++
			continue
		}
		r.BySource[l.Price.Source]++
		switch {
		case l.Price.Expired:
			r.Expired++
		case l.Price.Verified:
			r.Verified++
		default:
			r.Unverified++
		}
	}
	parts := []string{fmt.Sprintf("%d of %d lines priced from verified records", r.Verified, r.Lines)}
	if r.Unverified > 0 {
		parts = append(parts, fmt.Sprintf("%d from unverified estimates or quotes", r.Unverified))
	}
	if r.Expired > 0 {
		parts = append(parts, fmt.Sprintf("%d from expired prices", r.Expired))
	}
	if r.Missing > 0 {
		parts = append(parts, fmt.Sprintf("%d with no price", r.Missing))
	}
	r.Summary = strings.Join(parts, "; ") + "."
	return r
}
