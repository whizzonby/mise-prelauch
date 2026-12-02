package culinaryintel

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/culinary"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/httpx"
)

// Finding is a stored finding.
type Finding struct {
	ID           string         `json:"id"`
	Code         string         `json:"code"`
	Severity     string         `json:"severity"`
	Source       string         `json:"source"`
	Category     string         `json:"category"`
	Message      string         `json:"message"`
	Detail       map[string]any `json:"detail"`
	Status       string         `json:"status"`
	ChefResponse string         `json:"chef_response"`
	RespondedAt  *time.Time     `json:"responded_at"`
	Resolution   string         `json:"resolution"`
	ResolvedAt   *time.Time     `json:"resolved_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// Decision is a commercial review decision.
type Decision struct {
	ID                 string    `json:"id"`
	Decision           string    `json:"decision"`
	Categories         []string  `json:"categories"`
	ProposedPriceMinor *int64    `json:"proposed_price_minor"`
	Notes              string    `json:"notes"`
	DecidedByName      string    `json:"decided_by_name"`
	CreatedAt          time.Time `json:"created_at"`
}

// Source is the original submission behind an imported version.
type Source struct {
	ItemID     string          `json:"item_id"`
	BatchID    string          `json:"batch_id"`
	BatchCode  string          `json:"batch_code"`
	Document   *Document       `json:"document"`
	Method     string          `json:"method"`
	SourceText string          `json:"source_text"`
	Extraction json.RawMessage `json:"extraction"`
	Matches    []LineMatch     `json:"matches"`
}

// Evaluation is one stored evaluation as the caller may see it.
type Evaluation struct {
	ID            string          `json:"id"`
	RecipeID      string          `json:"recipe_id"`
	RecipeCode    string          `json:"recipe_code"`
	RecipeName    string          `json:"recipe_name"`
	ChefName      string          `json:"chef_name"`
	VersionID     string          `json:"version_id"`
	Version       int             `json:"version"`
	VersionStatus string          `json:"version_status"`
	BatchID       *string         `json:"batch_id"`
	PolicyID      *string         `json:"policy_id"`
	SnapshotID    *string         `json:"snapshot_id"`
	Status        string          `json:"status"`
	Assessment    *Assessment     `json:"assessment"`
	AIStatus      string          `json:"ai_status"`
	AIReview      json.RawMessage `json:"ai_review"`
	AINote        string          `json:"ai_note"`
	Error         string          `json:"error"`
	CreatedAt     time.Time       `json:"created_at"`
	CompletedAt   *time.Time      `json:"completed_at"`
	Findings      []Finding       `json:"findings"`
	Decisions     []Decision      `json:"decisions"`
	Source        *Source         `json:"source"`
	// The version in full (ingredients, method, reviews: the approval history).
	RecipeVersion *culinary.Version `json:"recipe_version"`
	Access        Access            `json:"access"`
}

// Evaluation returns one evaluation, filtered for the caller.
func (s *Service) Evaluation(ctx context.Context, p *identity.Principal, id string) (*Evaluation, error) {
	if !uuidRe.MatchString(id) {
		return nil, httpx.ErrNotFound
	}
	var e Evaluation
	var det []byte
	err := s.pool.QueryRow(ctx, `
		SELECT e.id, e.recipe_id, r.code, r.name, COALESCE(c.display_name, ''), e.version_id, v.number, v.status, e.batch_id, e.policy_id,
		       e.snapshot_id, e.status, e.deterministic, e.ai_status, e.ai_review, e.ai_note, e.error, e.created_at, e.completed_at
		FROM recipe_evaluations e JOIN recipes r ON r.id = e.recipe_id JOIN recipe_versions v ON v.id = e.version_id
		LEFT JOIN chef_profiles c ON c.id = r.chef_id WHERE e.id = $1`, id).Scan(
		&e.ID, &e.RecipeID, &e.RecipeCode, &e.RecipeName, &e.ChefName, &e.VersionID, &e.Version, &e.VersionStatus, &e.BatchID, &e.PolicyID,
		&e.SnapshotID, &e.Status, &det, &e.AIStatus, &e.AIReview, &e.AINote, &e.Error, &e.CreatedAt, &e.CompletedAt)
	if err != nil {
		return nil, notFoundIf(err)
	}
	if err := s.canSeeRecipe(ctx, p, e.RecipeID); err != nil {
		return nil, err
	}
	acc := access(p)
	e.Access = acc
	var a Assessment
	if len(det) > 2 && json.Unmarshal(det, &a) == nil {
		e.Assessment = a.filter(acc)
	}
	if !acc.Commercial {
		// The AI review discusses prices and margins.
		e.AIReview = nil
	}
	if e.Findings, err = s.findings(ctx, s.pool, e.VersionID); err != nil {
		return nil, err
	}
	if e.Decisions, err = s.decisions(ctx, e.VersionID); err != nil {
		return nil, err
	}
	if e.RecipeVersion, err = s.Culinary.VersionByID(ctx, s.pool, e.VersionID); err != nil {
		return nil, err
	}
	if e.Source, err = s.source(ctx, p, e.VersionID); err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Service) findings(ctx context.Context, q db.Querier, versionID string) ([]Finding, error) {
	rows, err := q.Query(ctx, `SELECT id, code, severity, source, category, message, detail, status, chef_response, responded_at, resolution, resolved_at, updated_at
		FROM recipe_findings WHERE version_id = $1 AND status <> 'superseded'
		ORDER BY CASE severity WHEN 'blocker' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END, category, code`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Finding{}
	for rows.Next() {
		var f Finding
		var raw []byte
		if err := rows.Scan(&f.ID, &f.Code, &f.Severity, &f.Source, &f.Category, &f.Message, &raw, &f.Status, &f.ChefResponse, &f.RespondedAt,
			&f.Resolution, &f.ResolvedAt, &f.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &f.Detail)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) decisions(ctx context.Context, versionID string) ([]Decision, error) {
	rows, err := s.pool.Query(ctx, `SELECT d.id, d.decision, d.categories, d.proposed_price_minor, d.notes, COALESCE(btrim(u.first_name || ' ' || u.last_name), ''), d.created_at
		FROM recipe_commercial_reviews d LEFT JOIN users u ON u.id = d.decided_by WHERE d.version_id = $1 ORDER BY d.created_at`, versionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Decision])
}

func (s *Service) source(ctx context.Context, p *identity.Principal, versionID string) (*Source, error) {
	var src Source
	var docID *string
	err := s.pool.QueryRow(ctx, `SELECT i.id, i.batch_id, b.code, i.document_id, i.method, i.source_text, i.extraction
		FROM recipe_import_items i JOIN recipe_import_batches b ON b.id = i.batch_id WHERE i.version_id = $1 ORDER BY i.created_at DESC LIMIT 1`, versionID).
		Scan(&src.ItemID, &src.BatchID, &src.BatchCode, &docID, &src.Method, &src.SourceText, &src.Extraction)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if docID != nil {
		d, err := scanDoc(s.pool.QueryRow(ctx, `SELECT `+docCols+` FROM recipe_documents d LEFT JOIN users u ON u.id = d.uploaded_by WHERE d.id = $1`, *docID))
		if err == nil {
			src.Document = d
		}
	}
	if src.Matches, err = s.matches(ctx, src.ItemID); err != nil {
		return nil, err
	}
	return &src, nil
}

// LatestEvaluation returns the newest evaluation of a recipe's latest version.
func (s *Service) LatestEvaluation(ctx context.Context, p *identity.Principal, recipeID string) (*Evaluation, error) {
	if !uuidRe.MatchString(recipeID) {
		return nil, httpx.ErrNotFound
	}
	var id string
	err := s.pool.QueryRow(ctx, `SELECT e.id FROM recipe_evaluations e
		WHERE e.recipe_id = $1 AND e.version_id = (SELECT id FROM recipe_versions WHERE recipe_id = $1 ORDER BY number DESC LIMIT 1)
		ORDER BY e.created_at DESC LIMIT 1`, recipeID).Scan(&id)
	if err != nil {
		return nil, notFoundIf(err)
	}
	return s.Evaluation(ctx, p, id)
}

// ---------------------------------------------------------------- queue

// QueueFilter narrows the review queue.
type QueueFilter struct {
	// pending, evaluated, missing_info, high_cost, allergens, recommended,
	// approved, returned, all
	Tab  string
	Q    string
	Sort string // updated, cost, contribution, findings, name
	Page int
	Size int
}

// QueueItem is one recipe in the review workspace.
type QueueItem struct {
	RecipeID       string     `json:"recipe_id"`
	RecipeCode     string     `json:"recipe_code"`
	RecipeName     string     `json:"recipe_name"`
	ChefName       string     `json:"chef_name"`
	Version        int        `json:"version"`
	VersionStatus  string     `json:"version_status"`
	EvaluationID   *string    `json:"evaluation_id"`
	EvalStatus     *string    `json:"evaluation_status"`
	Blockers       int        `json:"blockers"`
	Warnings       int        `json:"warnings"`
	Allergens      []string   `json:"potential_allergens"`
	PerServingMinor *int64    `json:"per_serving_minor,omitempty"`
	CostComplete   *bool      `json:"cost_complete,omitempty"`
	SellingPriceMinor *int64  `json:"selling_price_minor,omitempty"`
	ContributionBps *int64    `json:"contribution_bps,omitempty"`
	Categories     []string   `json:"eligible_categories,omitempty"`
	LastDecision   *string    `json:"last_decision,omitempty"`
	FromImport     bool       `json:"from_import"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// QueuePage is a page of the queue.
type QueuePage struct {
	Items  []QueueItem    `json:"items"`
	Total  int            `json:"total"`
	Page   int            `json:"page"`
	Counts map[string]int `json:"counts"`
	Access Access         `json:"access"`
}

// Queue lists recipes for review. Chefs see their own recipes, without money.
func (s *Service) Queue(ctx context.Context, p *identity.Principal, f QueueFilter) (*QueuePage, error) {
	if f.Size < 1 || f.Size > 100 {
		f.Size = 50
	}
	if f.Page < 1 {
		f.Page = 1
	}
	acc := access(p)
	rows, err := s.pool.Query(ctx, `
		WITH lv AS (
		    SELECT DISTINCT ON (v.recipe_id) v.recipe_id, v.id, v.number, v.status, v.updated_at
		    FROM recipe_versions v ORDER BY v.recipe_id, v.number DESC
		), le AS (
		    SELECT DISTINCT ON (e.version_id) e.version_id, e.id, e.status, e.deterministic, e.created_at
		    FROM recipe_evaluations e ORDER BY e.version_id, e.created_at DESC
		)
		SELECT r.id, r.code, r.name, COALESCE(c.display_name, ''), lv.number, lv.status, le.id, le.status, le.deterministic,
		       (SELECT count(*) FROM recipe_findings f WHERE f.version_id = lv.id AND f.status IN ('open', 'responded') AND f.severity = 'blocker')::int,
		       (SELECT count(*) FROM recipe_findings f WHERE f.version_id = lv.id AND f.status IN ('open', 'responded') AND f.severity = 'warning')::int,
		       (SELECT d.decision FROM recipe_commercial_reviews d WHERE d.version_id = lv.id ORDER BY d.created_at DESC LIMIT 1),
		       EXISTS (SELECT 1 FROM recipe_import_items i WHERE i.version_id = lv.id),
		       GREATEST(lv.updated_at, COALESCE(le.created_at, lv.updated_at))
		FROM recipes r JOIN lv ON lv.recipe_id = r.id LEFT JOIN le ON le.version_id = lv.id
		LEFT JOIN chef_profiles c ON c.id = r.chef_id
		WHERE ($1 OR r.created_by = $2 OR c.user_id = $2 OR EXISTS (SELECT 1 FROM recipe_collaborators rc WHERE rc.recipe_id = r.id AND rc.user_id = $2))
		  AND ($3 = '' OR r.name ILIKE '%' || $3 || '%' OR r.code ILIKE '%' || $3 || '%' OR c.display_name ILIKE '%' || $3 || '%')
		ORDER BY GREATEST(lv.updated_at, COALESCE(le.created_at, lv.updated_at)) DESC LIMIT 2000`, acc.All, p.UserID, escapeLike(strings.TrimSpace(f.Q)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []QueueItem{}
	for rows.Next() {
		var it QueueItem
		var det []byte
		if err := rows.Scan(&it.RecipeID, &it.RecipeCode, &it.RecipeName, &it.ChefName, &it.Version, &it.VersionStatus, &it.EvaluationID, &it.EvalStatus, &det,
			&it.Blockers, &it.Warnings, &it.LastDecision, &it.FromImport, &it.UpdatedAt); err != nil {
			return nil, err
		}
		it.Allergens = []string{}
		var a Assessment
		if len(det) > 2 && json.Unmarshal(det, &a) == nil {
			for k := range a.Analysis.Allergens {
				it.Allergens = append(it.Allergens, k)
			}
			slices.Sort(it.Allergens)
			if acc.Costing && a.Costing != nil {
				it.PerServingMinor, it.CostComplete = a.Costing.PerServingMinor, &a.Costing.Complete
			}
			if acc.Commercial {
				if a.Commercial != nil {
					it.SellingPriceMinor, it.ContributionBps = a.Commercial.SellingPriceMinor, a.Commercial.ContributionBps
				}
				for _, c := range a.Categories {
					if c.Status == "eligible" && c.CriteriaStatus == "approved" {
						it.Categories = append(it.Categories, c.Label)
					}
				}
			}
		}
		all = append(all, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// High cost: the dearest quarter of evaluated recipes with a complete cost.
	var costs []int64
	for _, it := range all {
		if it.PerServingMinor != nil && it.CostComplete != nil && *it.CostComplete {
			costs = append(costs, *it.PerServingMinor)
		}
	}
	slices.Sort(costs)
	var highCut *int64
	if len(costs) >= 4 {
		v := costs[len(costs)*3/4]
		highCut = &v
	}
	in := func(it QueueItem, tab string) bool {
		switch tab {
		case "pending":
			return it.EvaluationID == nil || slices.Contains([]string{"draft", "submitted"}, it.VersionStatus) && it.LastDecision == nil
		case "evaluated":
			return it.EvalStatus != nil && *it.EvalStatus == "completed"
		case "missing_info":
			return it.Blockers > 0
		case "high_cost":
			return highCut != nil && it.PerServingMinor != nil && *it.PerServingMinor >= *highCut
		case "allergens":
			return len(it.Allergens) > 0
		case "recommended":
			return len(it.Categories) > 0
		case "approved":
			return slices.Contains([]string{"approved", "published"}, it.VersionStatus)
		case "returned":
			return it.VersionStatus == "changes_requested" || (it.LastDecision != nil && (*it.LastDecision == "return_to_chef" || *it.LastDecision == "reject"))
		}
		return true
	}
	out := &QueuePage{Items: []QueueItem{}, Page: f.Page, Counts: map[string]int{}, Access: acc}
	tabs := []string{"pending", "evaluated", "missing_info", "high_cost", "allergens", "recommended", "approved", "returned", "all"}
	var sel []QueueItem
	for _, it := range all {
		for _, t := range tabs {
			if in(it, t) {
				out.Counts[t]++
			}
		}
		if f.Tab == "" || in(it, f.Tab) {
			sel = append(sel, it)
		}
	}
	val := func(v *int64) int64 {
		if v == nil {
			return -1 << 62
		}
		return *v
	}
	switch f.Sort {
	case "cost":
		slices.SortStableFunc(sel, func(a, b QueueItem) int { return cmp64(val(b.PerServingMinor), val(a.PerServingMinor)) })
	case "contribution":
		slices.SortStableFunc(sel, func(a, b QueueItem) int { return cmp64(val(b.ContributionBps), val(a.ContributionBps)) })
	case "findings":
		slices.SortStableFunc(sel, func(a, b QueueItem) int { return (b.Blockers*100 + b.Warnings) - (a.Blockers*100 + a.Warnings) })
	case "name":
		slices.SortStableFunc(sel, func(a, b QueueItem) int { return strings.Compare(strings.ToLower(a.RecipeName), strings.ToLower(b.RecipeName)) })
	}
	out.Total = len(sel)
	start := (f.Page - 1) * f.Size
	if start < len(sel) {
		out.Items = sel[start:min(start+f.Size, len(sel))]
	}
	return out, nil
}

func cmp64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func escapeLike(s string) string { return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s) }

// Compare returns several evaluations side by side.
func (s *Service) Compare(ctx context.Context, p *identity.Principal, ids []string) ([]*Evaluation, error) {
	if len(ids) < 2 || len(ids) > 6 {
		return nil, fieldErr("ids", "Compare two to six evaluations.")
	}
	out := []*Evaluation{}
	for _, id := range ids {
		e, err := s.Evaluation(ctx, p, strings.TrimSpace(id))
		if err != nil {
			return nil, err
		}
		e.Source, e.RecipeVersion = nil, nil // keep the comparison light
		out = append(out, e)
	}
	return out, nil
}

// ---------------------------------------------------------------- findings

// RespondToFinding: the recipe's chef answers a finding (clarification).
func (s *Service) RespondToFinding(ctx context.Context, p *identity.Principal, id, response string) (*Finding, error) {
	response = strings.TrimSpace(response)
	if n := runes(response); n < 2 || n > 2000 {
		return nil, fieldErr("response", "Write a response (up to 2,000 characters).")
	}
	var versionID string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var recipeID, status string
		if err := tx.QueryRow(ctx, `SELECT recipe_id, version_id, status FROM recipe_findings WHERE id = $1 FOR UPDATE`, id).Scan(&recipeID, &versionID, &status); err != nil {
			return notFoundIf(err)
		}
		own, err := s.ownsRecipe(ctx, tx, p, recipeID)
		if err != nil {
			return err
		}
		if !own && !p.Can(identity.PermRecipesApprove) {
			return httpx.NewError(403, "not_your_recipe", "Only the recipe's chef or collaborators answer its findings.")
		}
		if status == "resolved" || status == "dismissed" || status == "superseded" {
			return conflict("finding_closed", "This finding is already closed.")
		}
		if _, err := tx.Exec(ctx, `UPDATE recipe_findings SET chef_response = $2, responded_by = $3, responded_at = now(), status = 'responded', updated_at = now()
			WHERE id = $1`, id, response, p.UserID); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_finding.responded", "recipe_finding", id, nil)
	})
	if err != nil {
		return nil, err
	}
	return s.finding(ctx, id)
}

// ResolveFinding: a reviewer closes a finding (resolved or dismissed). The
// recipe itself is never changed here.
func (s *Service) ResolveFinding(ctx context.Context, p *identity.Principal, id, status, note string) (*Finding, error) {
	if status != "resolved" && status != "dismissed" {
		return nil, fieldErr("status", "Status is resolved or dismissed.")
	}
	note = strings.TrimSpace(note)
	if n := runes(note); n < 3 || n > 1000 {
		return nil, fieldErr("resolution", "Say how it was resolved or why it is dismissed.")
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var cur, sev string
		if err := tx.QueryRow(ctx, `SELECT status, severity FROM recipe_findings WHERE id = $1 FOR UPDATE`, id).Scan(&cur, &sev); err != nil {
			return notFoundIf(err)
		}
		if cur == "superseded" {
			return conflict("finding_closed", "This finding no longer applies.")
		}
		if _, err := tx.Exec(ctx, `UPDATE recipe_findings SET status = $2, resolution = $3, resolved_by = $4, resolved_at = now(), updated_at = now() WHERE id = $1`,
			id, status, note, p.UserID); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_finding."+status, "recipe_finding", id, map[string]any{"severity": sev})
	})
	if err != nil {
		return nil, err
	}
	return s.finding(ctx, id)
}

func (s *Service) finding(ctx context.Context, id string) (*Finding, error) {
	var f Finding
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, code, severity, source, category, message, detail, status, chef_response, responded_at, resolution, resolved_at, updated_at
		FROM recipe_findings WHERE id = $1`, id).Scan(&f.ID, &f.Code, &f.Severity, &f.Source, &f.Category, &f.Message, &raw, &f.Status, &f.ChefResponse,
		&f.RespondedAt, &f.Resolution, &f.ResolvedAt, &f.UpdatedAt)
	if err != nil {
		return nil, notFoundIf(err)
	}
	_ = json.Unmarshal(raw, &f.Detail)
	return &f, nil
}

// ---------------------------------------------------------------- commercial decisions

// DecisionInput is a commercial review decision.
type DecisionInput struct {
	Decision           string   `json:"decision"`
	Categories         []string `json:"categories"`
	ProposedPriceMinor *int64   `json:"proposed_price_minor"`
	Notes              string   `json:"notes"`
}

// Decide records a commercial decision on an evaluation. It never changes a
// recipe, a published price or a menu. Returning to the chef also sends the
// version back through the culinary workflow when the decider may do that.
func (s *Service) Decide(ctx context.Context, p *identity.Principal, evalID string, in DecisionInput) (*Evaluation, error) {
	if !slices.Contains([]string{"approve_categories", "return_to_chef", "reject", "hold"}, in.Decision) {
		return nil, fieldErr("decision", "Decision is approve_categories, return_to_chef, reject or hold.")
	}
	in.Notes = strings.TrimSpace(in.Notes)
	if n := runes(in.Notes); n < 3 || n > 2000 {
		return nil, fieldErr("notes", "Explain the decision (3 to 2,000 characters).")
	}
	if in.ProposedPriceMinor != nil && *in.ProposedPriceMinor <= 0 {
		return nil, fieldErr("proposed_price_minor", "A proposed price is positive.")
	}
	var recipeID, versionID string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var det []byte
		var author *string
		var status string
		if err := tx.QueryRow(ctx, `SELECT e.recipe_id, e.version_id, e.deterministic, v.author_id::text, e.status FROM recipe_evaluations e
			JOIN recipe_versions v ON v.id = e.version_id WHERE e.id = $1`, evalID).Scan(&recipeID, &versionID, &det, &author, &status); err != nil {
			return notFoundIf(err)
		}
		if status != "completed" {
			return conflict("evaluation_incomplete", "Only a completed evaluation can be decided.")
		}
		if author != nil && *author == p.UserID {
			return httpx.NewError(403, "own_recipe", "You wrote this version, so someone else must make the commercial decision.")
		}
		if in.Decision == "approve_categories" {
			var a Assessment
			_ = json.Unmarshal(det, &a)
			allowed := map[string]bool{}
			for _, c := range a.Categories {
				if c.CriteriaStatus == "approved" && (c.Status == "eligible" || c.Status == "conditional") {
					allowed[c.Key] = true
				}
			}
			if len(in.Categories) == 0 {
				return fieldErr("categories", "Choose at least one category.")
			}
			for _, c := range in.Categories {
				if !allowed[c] {
					return fieldErr("categories", "\""+c+"\" is not an approved category this recipe is eligible or conditionally eligible for.")
				}
			}
		} else {
			in.Categories = []string{}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO recipe_commercial_reviews (evaluation_id, version_id, decision, categories, proposed_price_minor, notes, decided_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, evalID, versionID, in.Decision, in.Categories, in.ProposedPriceMinor, in.Notes, p.UserID); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_commercial."+in.Decision, "recipe_evaluation", evalID,
			map[string]any{"categories": in.Categories, "proposed_price_minor": in.ProposedPriceMinor})
	})
	if err != nil {
		return nil, err
	}
	if in.Decision == "return_to_chef" && p.Can(identity.PermRecipesReview) {
		var st string
		_ = s.pool.QueryRow(ctx, `SELECT status FROM recipe_versions WHERE id = $1`, versionID).Scan(&st)
		if st == "submitted" || st == "under_review" {
			if _, err := s.Culinary.RequestChanges(ctx, p, recipeID, "culinary", culinary.ReviewInput{Decision: "changes_requested",
				Notes: "Commercial review: " + in.Notes}); err != nil {
				return nil, err
			}
		}
	}
	return s.Evaluation(ctx, p, evalID)
}
