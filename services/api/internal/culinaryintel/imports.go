package culinaryintel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/culinary"
	"mise.tt/api/internal/culinaryintel/extract"
	"mise.tt/api/internal/culinaryintel/match"
	"mise.tt/api/internal/culinaryintel/parse"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/httpx"
	"mise.tt/api/internal/platform/jobs"
	"mise.tt/api/internal/platform/qty"
)

// Job kinds.
const (
	JobProcessBatch = "culinaryintel.process_batch"
	JobDraftItem    = "culinaryintel.draft_item"
	JobEvaluate     = "culinaryintel.evaluate"
	JobPriceChanged = "culinaryintel.price_changed"
	JobPurge        = "culinaryintel.purge_documents"
)

// Upload is one file in a submission.
type Upload struct {
	Name string
	Data []byte
}

// Batch is a submission of documents or pasted recipes.
type Batch struct {
	ID          string         `json:"id"`
	Code        string         `json:"code"`
	Title       string         `json:"title"`
	ChefID      *string        `json:"chef_id"`
	ChefName    *string        `json:"chef_name"`
	Status      string         `json:"status"`
	CreatedBy   *string        `json:"created_by"`
	CreatedAt   time.Time      `json:"created_at"`
	CompletedAt *time.Time     `json:"completed_at"`
	Progress    map[string]int `json:"progress"`
	Documents   []*Document    `json:"documents,omitempty"`
	Items       []Item         `json:"items,omitempty"`
}

// Item is one recipe found in a submission.
type Item struct {
	ID                string     `json:"id"`
	DocumentID        *string    `json:"document_id"`
	Position          int        `json:"position"`
	Title             string     `json:"title"`
	Status            string     `json:"status"`
	Method            string     `json:"method"`
	RecipeID          *string    `json:"recipe_id"`
	VersionID         *string    `json:"version_id"`
	DuplicateOfItem   *string    `json:"duplicate_of_item"`
	DuplicateOfRecipe *string    `json:"duplicate_of_recipe"`
	Error             string     `json:"error"`
	Attempts          int        `json:"attempts"`
	EvaluationID      *string    `json:"evaluation_id"`
	EvaluationStatus  *string    `json:"evaluation_status"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// LineMatch is how one extracted ingredient line maps to the catalogue.
type LineMatch struct {
	LineIndex      int            `json:"line_index"`
	RawName        string         `json:"raw_name"`
	IngredientID   *string        `json:"ingredient_id"`
	IngredientName *string        `json:"ingredient_name"`
	Method         string         `json:"method"`
	Confidence     float64        `json:"confidence"`
	Status         string         `json:"status"`
	Candidates     []match.Scored `json:"candidates"`
}

// SubmissionInput starts a submission.
type SubmissionInput struct {
	Title  string
	ChefID string
	Files  []Upload
	// Pasted recipe text (manual entry), optional.
	Text string
}

func (s *Service) nextBatchCode(ctx context.Context, q db.Querier) (string, error) {
	var n int64
	if err := q.QueryRow(ctx, `UPDATE recipe_import_counters SET last = last + 1 RETURNING last`).Scan(&n); err != nil {
		return "", err
	}
	return fmt.Sprintf("IMP-%04d", n), nil
}

// Submit stores the documents (quarantined) and queues their extraction.
func (s *Service) Submit(ctx context.Context, p *identity.Principal, in SubmissionInput) (*Batch, error) {
	in.Title = strings.TrimSpace(in.Title)
	if runes(in.Title) > 120 {
		return nil, fieldErr("title", "Keep the title under 120 characters.")
	}
	if len(in.Files) == 0 && strings.TrimSpace(in.Text) == "" {
		return nil, fieldErr("files", "Add at least one document, or paste a recipe.")
	}
	if len(in.Files) > 20 {
		return nil, fieldErr("files", "Up to 20 documents per submission.")
	}
	if runes(in.Text) > 60000 {
		return nil, fieldErr("text", "Pasted text is limited to 60,000 characters.")
	}
	if in.ChefID != "" {
		if !uuidRe.MatchString(in.ChefID) {
			return nil, fieldErr("chef_id", "Choose a chef.")
		}
		if !p.Can(identity.PermRecipesApprove) {
			return nil, httpx.NewError(403, "forbidden", "Only the culinary director submits on behalf of another chef.")
		}
	}
	var id string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		code, err := s.nextBatchCode(ctx, tx)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO recipe_import_batches (code, title, chef_id, created_by) VALUES ($1, $2, $3, $4) RETURNING id`,
			code, in.Title, nilIfEmpty(in.ChefID), p.UserID).Scan(&id); err != nil {
			return err
		}
		for i, f := range in.Files {
			if _, _, err := s.storeDocument(ctx, tx, p, id, in.ChefID, f.Name, f.Data); err != nil {
				var he *httpx.Error
				if errors.As(err, &he) && len(in.Files) > 1 {
					return fieldErr(fmt.Sprintf("files[%d]", i), cleanName(f.Name)+": "+he.Message)
				}
				return err
			}
		}
		if t := strings.TrimSpace(in.Text); t != "" {
			blocks := []extract.Block{}
			for i, line := range strings.Split(strings.ReplaceAll(t, "\r\n", "\n"), "\n") {
				if strings.TrimSpace(line) != "" {
					blocks = append(blocks, extract.Block{Ref: fmt.Sprintf("line %d", i+1), Text: line})
				}
			}
			if err := s.addItems(ctx, tx, id, nil, parse.Recipes(blocks), "manual"); err != nil {
				return err
			}
		}
		if err := jobs.Enqueue(ctx, tx, JobProcessBatch, map[string]string{"batch_id": id}); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_import.submitted", "recipe_import_batch", id, map[string]any{"files": len(in.Files), "pasted": in.Text != ""})
	})
	if err != nil {
		return nil, err
	}
	return s.Batch(ctx, p, id)
}

// addItems records parsed recipes as import items (idempotent per position).
func (s *Service) addItems(ctx context.Context, q db.Querier, batchID string, docID *string, rs []parse.Recipe, method string) error {
	for i, r := range rs {
		raw, _ := json.Marshal(r)
		text := r.Text()
		sum := sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(text), " "))))
		if _, err := q.Exec(ctx, `INSERT INTO recipe_import_items (batch_id, document_id, position, title, status, method, extraction, source_text, content_hash)
			VALUES ($1, $2, $3, $4, 'extracted', $5, $6, $7, $8) ON CONFLICT (batch_id, document_id, position) DO NOTHING`,
			batchID, docID, i, truncate(r.Title, 200), method, raw, truncate(text, 60000), hex.EncodeToString(sum[:])); err != nil {
			return err
		}
	}
	return nil
}

// HandleProcessBatch extracts each document of a batch into items and
// queues drafting. Re-running it adds nothing twice.
func (s *Service) HandleProcessBatch(ctx context.Context, payload json.RawMessage) error {
	var in struct {
		BatchID string `json:"batch_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || !uuidRe.MatchString(in.BatchID) {
		return nil // malformed: never retried
	}
	if _, err := s.pool.Exec(ctx, `UPDATE recipe_import_batches SET status = 'processing', updated_at = now() WHERE id = $1 AND status = 'queued'`, in.BatchID); err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, `SELECT id, sha256, media_type, status FROM recipe_documents d WHERE batch_id = $1
		AND NOT EXISTS (SELECT 1 FROM recipe_import_items i WHERE i.document_id = d.id) ORDER BY created_at`, in.BatchID)
	if err != nil {
		return err
	}
	type doc struct{ id, sha, media, status string }
	var docs []doc
	for rows.Next() {
		var d doc
		if err := rows.Scan(&d.id, &d.sha, &d.media, &d.status); err != nil {
			rows.Close()
			return err
		}
		docs = append(docs, d)
	}
	rows.Close()
	for _, d := range docs {
		note := ""
		if d.status == "rejected" {
			note = "Rejected by the malware scanner; not read."
		} else if s.Store == nil {
			note = "Document storage is not configured."
		} else if data, err := s.Store.Get(ctx, d.sha); err != nil {
			note = "The stored file could not be read."
		} else if doc, err := extract.Read(d.media, data); err != nil {
			note = "The file could not be read: " + strings.TrimPrefix(err.Error(), "extract: ")
		} else {
			rs := parse.Recipes(doc.Blocks)
			note = strings.Join(doc.Notes, " ")
			if len(rs) == 0 {
				note = strings.TrimSpace(note + " No recipe was recognised (a title followed by ingredient lines with quantities).")
			}
			if err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `UPDATE recipe_documents SET text_chars = $2 WHERE id = $1`, d.id, len(doc.Text())); err != nil {
					return err
				}
				return s.addItems(ctx, tx, in.BatchID, &d.id, rs, "deterministic")
			}); err != nil {
				return err
			}
		}
		if _, err := s.pool.Exec(ctx, `UPDATE recipe_documents SET extraction_note = $2 WHERE id = $1`, d.id, truncate(note, 500)); err != nil {
			return err
		}
	}
	// Queue every item not yet drafted.
	items, err := s.pool.Query(ctx, `SELECT id FROM recipe_import_items WHERE batch_id = $1 AND status IN ('pending', 'extracted') ORDER BY document_id NULLS FIRST, position`, in.BatchID)
	if err != nil {
		return err
	}
	var ids []string
	for items.Next() {
		var id string
		if err := items.Scan(&id); err != nil {
			items.Close()
			return err
		}
		ids = append(ids, id)
	}
	items.Close()
	for _, id := range ids {
		if err := jobs.Enqueue(ctx, s.pool, JobDraftItem, map[string]string{"item_id": id}); err != nil {
			return err
		}
	}
	return s.refreshBatch(ctx, in.BatchID)
}

// HandleDraftItem turns one item into a draft recipe and evaluates it. A
// failure marks only this item; the job runner retries it.
func (s *Service) HandleDraftItem(ctx context.Context, payload json.RawMessage) error {
	var in struct {
		ItemID string `json:"item_id"`
		Force  bool   `json:"force"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || !uuidRe.MatchString(in.ItemID) {
		return nil
	}
	err := s.draftItem(ctx, in.ItemID, in.Force, 0)
	var batch string
	_ = s.pool.QueryRow(ctx, `SELECT batch_id FROM recipe_import_items WHERE id = $1`, in.ItemID).Scan(&batch)
	if err != nil {
		_, _ = s.pool.Exec(ctx, `UPDATE recipe_import_items SET status = 'failed', error = $2, attempts = attempts + 1, updated_at = now() WHERE id = $1`,
			in.ItemID, truncate(err.Error(), 500))
		if batch != "" {
			_ = s.refreshBatch(ctx, batch)
		}
		return err
	}
	if batch != "" {
		return s.refreshBatch(ctx, batch)
	}
	return nil
}

func (s *Service) draftItem(ctx context.Context, itemID string, force bool, depth int) error {
	if depth > 3 {
		return errDepth
	}
	var (
		batchID, status, hash, creator string
		chefID, recipeID, versionID    *string
		raw                            []byte
		title                          string
	)
	err := s.pool.QueryRow(ctx, `SELECT i.batch_id, i.status, i.content_hash, i.extraction, i.title, i.recipe_id, i.version_id, b.chef_id, COALESCE(b.created_by::text, '')
		FROM recipe_import_items i JOIN recipe_import_batches b ON b.id = i.batch_id WHERE i.id = $1`, itemID).
		Scan(&batchID, &status, &hash, &raw, &title, &recipeID, &versionID, &chefID, &creator)
	if err != nil {
		return notFoundIf(err)
	}
	if status == "discarded" || (status == "duplicate" && !force) {
		return nil
	}
	if creator == "" {
		return errors.New("the person who submitted this batch no longer exists")
	}
	p, err := s.actor(ctx, creator)
	if err != nil {
		return err
	}
	if versionID == nil {
		// Duplicates: the same text already drafted, or a recipe of the same name.
		if !force {
			var dupItem, dupRecipe *string
			_ = s.pool.QueryRow(ctx, `SELECT id FROM recipe_import_items WHERE content_hash = $1 AND id <> $2 AND recipe_id IS NOT NULL ORDER BY created_at LIMIT 1`,
				hash, itemID).Scan(&dupItem)
			_ = s.pool.QueryRow(ctx, `SELECT id FROM recipes WHERE lower(btrim(name)) = lower(btrim($1)) ORDER BY created_at LIMIT 1`, title).Scan(&dupRecipe)
			if dupItem != nil || dupRecipe != nil {
				_, err := s.pool.Exec(ctx, `UPDATE recipe_import_items SET status = 'duplicate', duplicate_of_item = $2, duplicate_of_recipe = $3, updated_at = now() WHERE id = $1`,
					itemID, dupItem, dupRecipe)
				return err
			}
		}
		var r parse.Recipe
		if err := json.Unmarshal(raw, &r); err != nil {
			return fmt.Errorf("extraction unreadable: %w", err)
		}
		rid, vid, err := s.createDraft(ctx, p, itemID, batchID, chefID, r, depth)
		if err != nil {
			return err
		}
		recipeID, versionID = &rid, &vid
	}
	// Advisory AI observations on the source text (validated against it).
	s.observeWithAI(ctx, p.UserID, itemID)
	// Evaluate the draft (deterministic; AI only if available).
	if _, err := s.evaluateVersion(ctx, p.UserID, *versionID, EvalOptions{BatchID: batchID}); err != nil {
		return fmt.Errorf("evaluation: %w", err)
	}
	_, err = s.pool.Exec(ctx, `UPDATE recipe_import_items SET status = 'drafted', error = '', updated_at = now() WHERE id = $1`, itemID)
	return err
}

// createDraft makes the recipe and its first draft version from an
// extraction: matched lines with usable units go into the draft; the rest
// stay listed on the import for a person to resolve. The extraction itself
// is never changed.
func (s *Service) createDraft(ctx context.Context, p *identity.Principal, itemID, batchID string, chefID *string, r parse.Recipe, depth int) (string, string, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return "", "", err
	}
	plain := make([]match.Ingredient, len(catalog))
	for i, c := range catalog {
		plain[i] = c.Ingredient
	}
	conv, err := s.converter(ctx, s.pool)
	if err != nil {
		return "", "", err
	}
	var lines []culinary.LineInput
	var comps []culinary.ComponentInput
	type mrow struct {
		idx int
		m   match.Result
	}
	var ms []mrow
	for i, in := range r.Ingredients {
		if in.SubRecipe != "" {
			// Draft the sub-recipe from the same batch first, then use it.
			var subItem string
			if err := s.pool.QueryRow(ctx, `SELECT id FROM recipe_import_items WHERE batch_id = $1 AND title = $2 AND id <> $3 ORDER BY position LIMIT 1`,
				batchID, in.SubRecipe, itemID).Scan(&subItem); err == nil {
				if err := s.draftItem(ctx, subItem, true, depth+1); err != nil {
					return "", "", err
				}
				var subRecipe *string
				_ = s.pool.QueryRow(ctx, `SELECT recipe_id FROM recipe_import_items WHERE id = $1`, subItem).Scan(&subRecipe)
				if subRecipe != nil && in.Quantity != nil && in.Unit != "" {
					comps = append(comps, culinary.ComponentInput{SubRecipeID: *subRecipe, Quantity: draftQty(*in.Quantity), Unit: in.Unit, Note: "From the document: " + in.Raw})
					continue
				}
			}
		}
		m := match.Find(in.Name, plain)
		ms = append(ms, mrow{i, m})
		if in.Quantity != nil && in.Unit == "" && in.UnitText == "" {
			// A bare count ("5 large eggs") is a count of pieces.
			in.Unit = "piece"
		}
		if m.Status != "matched" || in.Quantity == nil || in.Unit == "" {
			continue
		}
		q := *in.Quantity
		note := ""
		if in.QuantityMax != nil {
			q = *in.QuantityMax
			note = "The document gives " + in.Quantity.String() + " to " + in.QuantityMax.String() + "; the upper figure is used."
		}
		if q.Round(3).Cmp(q) != 0 {
			note = strings.TrimSpace(note + " Rounded to 3 decimals from the document's fraction.")
		}
		var base string
		for _, c := range catalog {
			if c.ID == m.IngredientID {
				base = c.base
			}
		}
		if _, _, err := conv.c.Convert(ctx, m.IngredientID, qty.Int(1), in.Unit, base); err != nil {
			continue // no conversion to the ingredient's unit yet: resolved on the import
		}
		lines = append(lines, culinary.LineInput{IngredientID: m.IngredientID, Quantity: draftQty(q), Unit: in.Unit, Preparation: truncate(in.Preparation, 100),
			Optional: in.Optional, Note: truncate(strings.TrimSpace(note+" "+in.Note), 300)})
	}
	name := truncate(strings.TrimSpace(r.Title), 100)
	desc := truncate(r.Description, 2000)
	rin := culinary.RecipeInput{Name: &name, Description: &desc}
	if chefID != nil {
		rin.ChefID = chefID
	}
	rec, err := s.Culinary.CreateRecipe(ctx, p, rin)
	if err != nil {
		return "", "", err
	}
	steps := []string{}
	for _, st := range r.Steps {
		steps = append(steps, truncate(st.Text, 1000))
	}
	summary := truncate("Imported ("+r.TitleRef+"); the original is kept on the import.", 500)
	din := culinary.DraftInput{Ingredients: &lines, Components: &comps, PreparationSteps: &steps, ChangeSummary: &summary,
		KitchenPrepMinutes: r.PrepMinutes, CustomerCookMinutes: r.CookMinutes}
	if r.YieldServings != nil && *r.YieldServings >= 1 && *r.YieldServings <= 100 {
		din.YieldServings = r.YieldServings
	}
	if r.YieldQuantity != nil && r.YieldUnit != "" {
		yq, yu := draftQty(*r.YieldQuantity), r.YieldUnit
		din.YieldQuantity, din.YieldUnit = &yq, &yu
	}
	v, err := s.Culinary.SaveDraft(ctx, p, rec.ID, din)
	if err != nil {
		return "", "", fmt.Errorf("draft: %w", err)
	}
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if din.YieldServings == nil {
			// The document states no servings: the column default must not
			// pass for a stated yield.
			if _, err := tx.Exec(ctx, `UPDATE recipe_versions SET yield_stated = false WHERE id = $1`, v.ID); err != nil {
				return err
			}
		}
		for _, mr := range ms {
			cands, _ := json.Marshal(mr.m.Candidates)
			if _, err := tx.Exec(ctx, `INSERT INTO recipe_line_matches (item_id, line_index, raw_name, ingredient_id, method, confidence, status, candidates)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (item_id, line_index) DO NOTHING`,
				itemID, mr.idx, truncate(r.Ingredients[mr.idx].Name, 200), nilIfEmpty(mr.m.IngredientID), mr.m.Method, mr.m.Confidence, mr.m.Status, cands); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE recipe_import_items SET recipe_id = $2, version_id = $3, updated_at = now() WHERE id = $1`, itemID, rec.ID, v.ID); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_import.drafted", "recipe_import_item", itemID, map[string]any{"recipe_id": rec.ID, "lines_in_draft": len(lines),
			"lines_in_source": len(r.Ingredients)})
	})
	return rec.ID, v.ID, err
}

func draftQty(q qty.Q) string { return q.Round(3).String() }

type catEntry struct {
	match.Ingredient
	base string
}

func (s *Service) catalog(ctx context.Context) ([]catEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.id, i.name, i.base_unit, COALESCE((SELECT array_agg(a.alias) FROM ingredient_aliases a WHERE a.ingredient_id = i.id), '{}')
		FROM ingredients i WHERE i.active`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catEntry
	for rows.Next() {
		var c catEntry
		if err := rows.Scan(&c.ID, &c.Name, &c.base, &c.Aliases); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) refreshBatch(ctx context.Context, batchID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE recipe_import_batches b SET updated_at = now(),
		  status = CASE
		    WHEN EXISTS (SELECT 1 FROM recipe_import_items i WHERE i.batch_id = b.id AND i.status IN ('pending', 'extracted'))
		      OR EXISTS (SELECT 1 FROM recipe_documents d WHERE d.batch_id = b.id AND NOT EXISTS (SELECT 1 FROM recipe_import_items i WHERE i.document_id = d.id) AND d.extraction_note = '' AND d.status <> 'rejected')
		      THEN 'processing'
		    WHEN EXISTS (SELECT 1 FROM recipe_import_items i WHERE i.batch_id = b.id AND i.status = 'failed')
		      OR EXISTS (SELECT 1 FROM recipe_documents d WHERE d.batch_id = b.id AND d.status = 'rejected') THEN 'completed_with_errors'
		    WHEN NOT EXISTS (SELECT 1 FROM recipe_import_items i WHERE i.batch_id = b.id) THEN 'completed_with_errors'
		    ELSE 'completed' END,
		  completed_at = CASE WHEN completed_at IS NULL THEN now() ELSE completed_at END
		WHERE id = $1`, batchID)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE recipe_import_batches SET completed_at = NULL WHERE id = $1 AND status = 'processing'`, batchID)
	return err
}

// ---------------------------------------------------------------- reading batches

const batchCols = `b.id, b.code, b.title, b.chef_id, c.display_name, b.status, b.created_by, b.created_at, b.completed_at`

func scanBatch(r pgx.Row) (*Batch, error) {
	var b Batch
	err := r.Scan(&b.ID, &b.Code, &b.Title, &b.ChefID, &b.ChefName, &b.Status, &b.CreatedBy, &b.CreatedAt, &b.CompletedAt)
	return &b, err
}

// Batches lists submissions (the caller's own unless recipe_intel.read).
func (s *Service) Batches(ctx context.Context, p *identity.Principal) ([]*Batch, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+batchCols+` FROM recipe_import_batches b LEFT JOIN chef_profiles c ON c.id = b.chef_id
		WHERE $1 OR b.created_by = $2 ORDER BY b.created_at DESC LIMIT 200`, p.Can(identity.PermRecipeIntelRead), p.UserID)
	if err != nil {
		return nil, err
	}
	var out []*Batch
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, b)
	}
	rows.Close()
	for _, b := range out {
		if b.Progress, err = s.progress(ctx, b.ID); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []*Batch{}
	}
	return out, nil
}

func (s *Service) progress(ctx context.Context, batchID string) (map[string]int, error) {
	m := map[string]int{"documents": 0, "items": 0, "extracted": 0, "drafted": 0, "duplicate": 0, "failed": 0, "discarded": 0, "evaluated": 0}
	var docs, evaluated int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM recipe_documents WHERE batch_id = $1`, batchID).Scan(&docs); err != nil {
		return nil, err
	}
	m["documents"] = docs
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM recipe_import_items WHERE batch_id = $1 GROUP BY status`, batchID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return nil, err
		}
		m[st] += n
		m["items"] += n
	}
	rows.Close()
	_ = s.pool.QueryRow(ctx, `SELECT count(DISTINCT e.version_id) FROM recipe_evaluations e JOIN recipe_import_items i ON i.version_id = e.version_id
		WHERE i.batch_id = $1 AND e.status = 'completed'`, batchID).Scan(&evaluated)
	m["evaluated"] = evaluated
	return m, nil
}

// Batch returns one submission with its documents and items.
func (s *Service) Batch(ctx context.Context, p *identity.Principal, id string) (*Batch, error) {
	if !uuidRe.MatchString(id) {
		return nil, httpx.ErrNotFound
	}
	b, err := scanBatch(s.pool.QueryRow(ctx, `SELECT `+batchCols+` FROM recipe_import_batches b LEFT JOIN chef_profiles c ON c.id = b.chef_id WHERE b.id = $1`, id))
	if err != nil {
		return nil, notFoundIf(err)
	}
	if !p.Can(identity.PermRecipeIntelRead) && (b.CreatedBy == nil || *b.CreatedBy != p.UserID) {
		return nil, httpx.ErrNotFound
	}
	if b.Progress, err = s.progress(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+docCols+` FROM recipe_documents d LEFT JOIN users u ON u.id = d.uploaded_by WHERE d.batch_id = $1 ORDER BY d.created_at`, id)
	if err != nil {
		return nil, err
	}
	b.Documents = []*Document{}
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		b.Documents = append(b.Documents, d)
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `SELECT i.id, i.document_id, i.position, i.title, i.status, i.method, i.recipe_id, i.version_id, i.duplicate_of_item,
		i.duplicate_of_recipe, i.error, i.attempts,
		(SELECT e.id FROM recipe_evaluations e WHERE e.version_id = i.version_id ORDER BY e.created_at DESC LIMIT 1),
		(SELECT e.status FROM recipe_evaluations e WHERE e.version_id = i.version_id ORDER BY e.created_at DESC LIMIT 1), i.updated_at
		FROM recipe_import_items i WHERE i.batch_id = $1 ORDER BY i.document_id NULLS FIRST, i.position`, id)
	if err != nil {
		return nil, err
	}
	b.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Item])
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (s *Service) matches(ctx context.Context, itemID string) ([]LineMatch, error) {
	rows, err := s.pool.Query(ctx, `SELECT m.line_index, m.raw_name, m.ingredient_id, i.name, m.method, m.confidence::float8, m.status, m.candidates
		FROM recipe_line_matches m LEFT JOIN ingredients i ON i.id = m.ingredient_id WHERE m.item_id = $1 ORDER BY m.line_index`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LineMatch{}
	for rows.Next() {
		var m LineMatch
		var raw []byte
		if err := rows.Scan(&m.LineIndex, &m.RawName, &m.IngredientID, &m.IngredientName, &m.Method, &m.Confidence, &m.Status, &raw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &m.Candidates)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- item actions

func (s *Service) itemForAction(ctx context.Context, p *identity.Principal, id string) (batchID string, err error) {
	if !uuidRe.MatchString(id) {
		return "", httpx.ErrNotFound
	}
	var by *string
	if err := s.pool.QueryRow(ctx, `SELECT i.batch_id, b.created_by::text FROM recipe_import_items i JOIN recipe_import_batches b ON b.id = i.batch_id WHERE i.id = $1`, id).
		Scan(&batchID, &by); err != nil {
		return "", notFoundIf(err)
	}
	if !p.Can(identity.PermRecipeIntelRead) && (by == nil || *by != p.UserID) {
		return "", httpx.ErrNotFound
	}
	return batchID, nil
}

// RetryItem queues a failed (or duplicate, with force) item again.
func (s *Service) RetryItem(ctx context.Context, p *identity.Principal, id string, force bool) (*Batch, error) {
	batch, err := s.itemForAction(ctx, p, id)
	if err != nil {
		return nil, err
	}
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM recipe_import_items WHERE id = $1 FOR UPDATE`, id).Scan(&status); err != nil {
			return err
		}
		if status != "failed" && status != "duplicate" {
			return conflict("not_retryable", "Only a failed item, or a duplicate you want imported anyway, can be retried.")
		}
		if status == "duplicate" && !force {
			return fieldErr("force", "This item duplicates an earlier recipe. Confirm to import it anyway.")
		}
		if _, err := tx.Exec(ctx, `UPDATE recipe_import_items SET status = 'extracted', error = '', updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE recipe_import_batches SET status = 'processing', completed_at = NULL WHERE id = $1`, batch); err != nil {
			return err
		}
		if err := jobs.Enqueue(ctx, tx, JobDraftItem, map[string]any{"item_id": id, "force": force}); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_import.retried", "recipe_import_item", id, map[string]any{"force": force})
	})
	if err != nil {
		return nil, err
	}
	return s.Batch(ctx, p, batch)
}

// DiscardItem drops an item that should not become a recipe.
func (s *Service) DiscardItem(ctx context.Context, p *identity.Principal, id string) (*Batch, error) {
	batch, err := s.itemForAction(ctx, p, id)
	if err != nil {
		return nil, err
	}
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		res, err := tx.Exec(ctx, `UPDATE recipe_import_items SET status = 'discarded', updated_at = now() WHERE id = $1 AND recipe_id IS NULL`, id)
		if err != nil {
			return err
		}
		if res.RowsAffected() == 0 {
			return conflict("already_drafted", "This item is already a draft recipe; archive or edit the recipe instead.")
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_import.discarded", "recipe_import_item", id, nil)
	})
	if err != nil {
		return nil, err
	}
	_ = s.refreshBatch(ctx, batch)
	return s.Batch(ctx, p, batch)
}

// ConfirmMatch: a person maps an extracted line to a catalogue ingredient
// (or rejects the suggestion). A confirmed line is added to the draft when
// the draft is still open and the unit converts.
func (s *Service) ConfirmMatch(ctx context.Context, p *identity.Principal, itemID string, line int, ingredientID string) (*Source, error) {
	if _, err := s.itemForAction(ctx, p, itemID); err != nil {
		return nil, err
	}
	var raw []byte
	var recipeID, versionID *string
	if err := s.pool.QueryRow(ctx, `SELECT extraction, recipe_id, version_id FROM recipe_import_items WHERE id = $1`, itemID).Scan(&raw, &recipeID, &versionID); err != nil {
		return nil, notFoundIf(err)
	}
	var r parse.Recipe
	if err := json.Unmarshal(raw, &r); err != nil || line < 0 || line >= len(r.Ingredients) {
		return nil, fieldErr("line_index", "No such line.")
	}
	status := "confirmed"
	if ingredientID == "" {
		status = "rejected"
	} else if !uuidRe.MatchString(ingredientID) {
		return nil, fieldErr("ingredient_id", "Choose an ingredient from the catalogue.")
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO recipe_line_matches (item_id, line_index, raw_name, ingredient_id, method, confidence, status, decided_by, decided_at)
			VALUES ($1, $2, $3, $4, 'manual', 1, $5, $6, now())
			ON CONFLICT (item_id, line_index) DO UPDATE SET ingredient_id = EXCLUDED.ingredient_id, method = 'manual', confidence = 1, status = EXCLUDED.status,
			  decided_by = EXCLUDED.decided_by, decided_at = now()`, itemID, line, truncate(r.Ingredients[line].Name, 200), nilIfEmpty(ingredientID), status, p.UserID); err != nil {
			return err
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_import.match_"+status, "recipe_import_item", itemID, map[string]any{"line": line, "ingredient_id": ingredientID})
	})
	if err != nil {
		return nil, err
	}
	in := r.Ingredients[line]
	if status == "confirmed" && recipeID != nil && in.Quantity != nil && in.Unit != "" {
		v, err := s.Culinary.Version(ctx, *recipeID, 0)
		if err == nil && (v.Status == "draft" || v.Status == "changes_requested") {
			lines := []culinary.LineInput{}
			for _, l := range v.Lines {
				lines = append(lines, culinary.LineInput{IngredientID: l.IngredientID, Quantity: l.Quantity.String(), Unit: l.Unit, Preparation: l.Preparation,
					YieldPercent: l.YieldPercent, Optional: l.Optional, Substitution: l.Substitution, Note: l.Note})
			}
			q := *in.Quantity
			if in.QuantityMax != nil {
				q = *in.QuantityMax
			}
			lines = append(lines, culinary.LineInput{IngredientID: ingredientID, Quantity: draftQty(q), Unit: in.Unit, Preparation: truncate(in.Preparation, 100),
				Optional: in.Optional, Note: truncate("Confirmed from the document: "+in.Raw, 300)})
			if _, err := s.Culinary.SaveDraft(ctx, p, *recipeID, culinary.DraftInput{Ingredients: &lines}); err != nil {
				var he *httpx.Error
				if errors.As(err, &he) {
					return nil, httpx.NewError(422, "line_not_added", "The match is saved, but the line could not be added to the draft: "+he.Message)
				}
				return nil, err
			}
		}
	}
	return s.source(ctx, p, *versionID)
}

// EvaluateMany queues evaluations of several recipes' latest versions (bulk).
func (s *Service) EvaluateMany(ctx context.Context, p *identity.Principal, recipeIDs []string, policyID string) (int, error) {
	if len(recipeIDs) == 0 || len(recipeIDs) > 200 {
		return 0, fieldErr("recipe_ids", "Choose 1 to 200 recipes.")
	}
	n := 0
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		for _, id := range recipeIDs {
			if !uuidRe.MatchString(id) {
				return fieldErr("recipe_ids", "Choose recipes from the list.")
			}
			if err := s.canSeeRecipe(ctx, p, id); err != nil {
				return err
			}
			var vid string
			if err := tx.QueryRow(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = $1 ORDER BY number DESC LIMIT 1`, id).Scan(&vid); err != nil {
				return notFoundIf(err)
			}
			if err := jobs.Enqueue(ctx, tx, JobEvaluate, map[string]string{"version_id": vid, "actor": p.UserID, "policy_id": policyID}); err != nil {
				return err
			}
			n++
		}
		return auditRecord(ctx, tx, p.UserID, "recipe_evaluation.bulk_requested", "recipe", "", map[string]any{"count": n})
	})
	return n, err
}

// HandleEvaluate runs one queued evaluation.
func (s *Service) HandleEvaluate(ctx context.Context, payload json.RawMessage) error {
	var in struct {
		VersionID string `json:"version_id"`
		Actor     string `json:"actor"`
		PolicyID  string `json:"policy_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || !uuidRe.MatchString(in.VersionID) {
		return nil
	}
	_, err := s.evaluateVersion(ctx, in.Actor, in.VersionID, EvalOptions{PolicyID: in.PolicyID})
	return err
}
