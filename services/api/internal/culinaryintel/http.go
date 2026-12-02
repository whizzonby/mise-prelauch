package culinaryintel

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"mise.tt/api/internal/culinaryintel/extract"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/httpx"
)

// Handler serves the culinary intelligence admin API.
type Handler struct {
	S        *Service
	Identity *identity.Service
}

// MaxSubmissionBytes bounds one multipart submission.
const MaxSubmissionBytes = 50 << 20

// Routes registers the routes. Every route is admin-only; customers have no
// route here. Chefs use the /my routes (their own recipes, never money);
// management uses the others, each behind its own permission.
func (h *Handler) Routes(mux httpx.Router) {
	adm := h.Identity.RequireAdmin
	// Chef: submit and follow their own recipes.
	mux.Handle("POST /api/v1/admin/culinary-intel/submissions", adm(identity.PermRecipeIntelSubmit, h.submit))
	mux.Handle("GET /api/v1/admin/culinary-intel/submissions", adm(identity.PermRecipeIntelSubmit, h.batches))
	mux.Handle("GET /api/v1/admin/culinary-intel/submissions/{id}", adm(identity.PermRecipeIntelSubmit, h.batch))
	mux.Handle("POST /api/v1/admin/culinary-intel/items/{id}/retry", adm(identity.PermRecipeIntelSubmit, h.retry))
	mux.Handle("POST /api/v1/admin/culinary-intel/items/{id}/discard", adm(identity.PermRecipeIntelSubmit, h.discard))
	mux.Handle("POST /api/v1/admin/culinary-intel/items/{id}/matches", adm(identity.PermRecipeIntelSubmit, h.confirmMatch))
	mux.Handle("GET /api/v1/admin/culinary-intel/documents/{id}/download", adm(identity.PermRecipeIntelSubmit, h.download))
	mux.Handle("GET /api/v1/admin/culinary-intel/my/queue", adm(identity.PermRecipeIntelSubmit, h.myQueue))
	mux.Handle("GET /api/v1/admin/culinary-intel/my/evaluations/{id}", adm(identity.PermRecipeIntelSubmit, h.evaluation))
	mux.Handle("POST /api/v1/admin/culinary-intel/recipes/{id}/evaluate", adm(identity.PermRecipeIntelSubmit, h.evaluate))
	mux.Handle("POST /api/v1/admin/culinary-intel/findings/{id}/respond", adm(identity.PermRecipeIntelSubmit, h.respond))
	// Review workspace.
	mux.Handle("GET /api/v1/admin/culinary-intel/queue", adm(identity.PermRecipeIntelRead, h.queue))
	mux.Handle("GET /api/v1/admin/culinary-intel/compare", adm(identity.PermRecipeIntelRead, h.compare))
	mux.Handle("GET /api/v1/admin/culinary-intel/evaluations/{id}", adm(identity.PermRecipeIntelRead, h.evaluation))
	mux.Handle("GET /api/v1/admin/culinary-intel/recipes/{id}/evaluation", adm(identity.PermRecipeIntelRead, h.latest))
	mux.Handle("POST /api/v1/admin/culinary-intel/findings/{id}/resolve", adm(identity.PermRecipesReview, h.resolve))
	mux.Handle("POST /api/v1/admin/culinary-intel/documents/{id}/release", adm(identity.PermRecipeDocumentsRelease, h.release))
	mux.Handle("POST /api/v1/admin/culinary-intel/evaluations", adm(identity.PermRecipeCommercialManage, h.evaluateWithPolicy))
	mux.Handle("POST /api/v1/admin/culinary-intel/evaluations/bulk", adm(identity.PermRecipeCommercialManage, h.bulk))
	mux.Handle("POST /api/v1/admin/culinary-intel/evaluations/{id}/decision", adm(identity.PermRecipeCommercialApprove, h.decide))
	mux.Handle("GET /api/v1/admin/culinary-intel/price-impacts", adm(identity.PermRecipeCostingRead, h.impacts))
	// Commercial configuration.
	mux.Handle("GET /api/v1/admin/culinary-intel/policies", adm(identity.PermRecipeCommercialRead, h.policies))
	mux.Handle("POST /api/v1/admin/culinary-intel/policies", adm(identity.PermRecipeCommercialManage, h.createPolicy))
	mux.Handle("PUT /api/v1/admin/culinary-intel/policies/{id}", adm(identity.PermRecipeCommercialManage, h.updatePolicy))
	mux.Handle("POST /api/v1/admin/culinary-intel/policies/{id}/approve", adm(identity.PermRecipeCommercialApprove, h.approvePolicy))
	mux.Handle("POST /api/v1/admin/culinary-intel/policies/{id}/archive", adm(identity.PermRecipeCommercialManage, h.archivePolicy))
	mux.Handle("GET /api/v1/admin/culinary-intel/categories", adm(identity.PermRecipeCommercialRead, h.categories))
	mux.Handle("POST /api/v1/admin/culinary-intel/categories", adm(identity.PermRecipeCommercialManage, h.createCategory))
	mux.Handle("PUT /api/v1/admin/culinary-intel/categories/{id}", adm(identity.PermRecipeCommercialManage, h.updateCategory))
	mux.Handle("POST /api/v1/admin/culinary-intel/categories/{id}/approve", adm(identity.PermRecipeCommercialApprove, h.approveCategory))
	mux.Handle("GET /api/v1/admin/culinary-intel/market-prices", adm(identity.PermRecipeCostingRead, h.estimates))
	mux.Handle("POST /api/v1/admin/culinary-intel/market-prices", adm(identity.PermMarketPricesManage, h.recordEstimate))
	mux.Handle("POST /api/v1/admin/culinary-intel/market-prices/{id}/review", adm(identity.PermMarketPricesApprove, h.reviewEstimate))
	mux.Handle("POST /api/v1/admin/culinary-intel/supplier-prices/{id}/verify", adm(identity.PermMarketPricesApprove, h.verifyPrice))
	mux.Handle("GET /api/v1/admin/culinary-intel/kits", adm(identity.PermRecipeCommercialRead, h.kits))
	mux.Handle("POST /api/v1/admin/culinary-intel/kits", adm(identity.PermRecipeCommercialManage, h.createKit))
	mux.Handle("PUT /api/v1/admin/culinary-intel/kits/{id}", adm(identity.PermRecipeCommercialManage, h.updateKit))
	mux.Handle("GET /api/v1/admin/culinary-intel/kits/{id}/costing", adm(identity.PermRecipeCommercialRead, h.kitCosting))
	mux.Handle("POST /api/v1/admin/culinary-intel/simulate", adm(identity.PermRecipeCommercialRead, h.simulate))
	mux.Handle("GET /api/v1/admin/culinary-intel/scenarios", adm(identity.PermRecipeCommercialRead, h.scenarios))
	mux.Handle("POST /api/v1/admin/culinary-intel/plan-costing", adm(identity.PermRecipeCommercialRead, h.planCosting))
	mux.Handle("GET /api/v1/admin/culinary-intel/settings", adm(identity.PermRecipeCommercialRead, h.settings))
	mux.Handle("PUT /api/v1/admin/culinary-intel/settings", adm(identity.PermRecipeCommercialApprove, h.updateSettings))
}

func respond(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	httpx.JSON(w, r, status, v)
}

func principal(r *http.Request) *identity.Principal { return identity.PrincipalFrom(r.Context()) }

func decode[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var v T
	if r.ContentLength == 0 && r.Header.Get("Content-Type") == "" {
		return v, true
	}
	if err := httpx.Decode(w, r, &v, 512<<10); err != nil {
		httpx.Fail(w, r, err)
		return v, false
	}
	return v, true
}

func id(r *http.Request) string { return strings.ToLower(r.PathValue("id")) }

func (h *Handler) submit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxSubmissionBytes)
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	in := SubmissionInput{}
	if mt == "multipart/form-data" {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				httpx.Fail(w, r, fieldErr("files", "A submission can be up to 50 MB."))
				return
			}
			httpx.Fail(w, r, fieldErr("files", "The upload could not be read."))
			return
		}
		defer r.MultipartForm.RemoveAll()
		in.Title, in.ChefID, in.Text = r.FormValue("title"), r.FormValue("chef_id"), r.FormValue("text")
		for _, fh := range r.MultipartForm.File["files"] {
			if fh.Size > extract.MaxFileBytes {
				httpx.Fail(w, r, fieldErr("files", cleanName(fh.Filename)+" is larger than 10 MB."))
				return
			}
			f, err := fh.Open()
			if err != nil {
				httpx.Fail(w, r, fieldErr("files", "The upload could not be read."))
				return
			}
			data, err := io.ReadAll(io.LimitReader(f, extract.MaxFileBytes+1))
			f.Close()
			if err != nil {
				httpx.Fail(w, r, fieldErr("files", "The upload could not be read."))
				return
			}
			in.Files = append(in.Files, Upload{Name: fh.Filename, Data: data})
		}
	} else {
		body, ok := decode[struct {
			Title  string `json:"title"`
			ChefID string `json:"chef_id"`
			Text   string `json:"text"`
		}](w, r)
		if !ok {
			return
		}
		in.Title, in.ChefID, in.Text = body.Title, body.ChefID, body.Text
	}
	b, err := h.S.Submit(r.Context(), principal(r), in)
	respond(w, r, http.StatusCreated, b, err)
}

func (h *Handler) batches(w http.ResponseWriter, r *http.Request) {
	b, err := h.S.Batches(r.Context(), principal(r))
	respond(w, r, http.StatusOK, map[string]any{"items": b}, err)
}

func (h *Handler) batch(w http.ResponseWriter, r *http.Request) {
	b, err := h.S.Batch(r.Context(), principal(r), id(r))
	respond(w, r, http.StatusOK, b, err)
}

func (h *Handler) retry(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Force bool `json:"force"`
	}](w, r)
	if !ok {
		return
	}
	b, err := h.S.RetryItem(r.Context(), principal(r), id(r), in.Force)
	respond(w, r, http.StatusOK, b, err)
}

func (h *Handler) discard(w http.ResponseWriter, r *http.Request) {
	b, err := h.S.DiscardItem(r.Context(), principal(r), id(r))
	respond(w, r, http.StatusOK, b, err)
}

func (h *Handler) confirmMatch(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		LineIndex    *int   `json:"line_index"`
		IngredientID string `json:"ingredient_id"`
	}](w, r)
	if !ok {
		return
	}
	if in.LineIndex == nil {
		httpx.Fail(w, r, fieldErr("line_index", "Choose the line."))
		return
	}
	src, err := h.S.ConfirmMatch(r.Context(), principal(r), id(r), *in.LineIndex, strings.ToLower(in.IngredientID))
	respond(w, r, http.StatusOK, src, err)
}

func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	d, data, err := h.S.Download(r.Context(), principal(r), id(r))
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", d.MediaType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.OriginalName}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *Handler) release(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Reason string `json:"reason"`
	}](w, r)
	if !ok {
		return
	}
	d, err := h.S.Release(r.Context(), principal(r), id(r), in.Reason)
	respond(w, r, http.StatusOK, d, err)
}

func queueFilter(r *http.Request) QueueFilter {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("page_size"))
	return QueueFilter{Tab: q.Get("tab"), Q: q.Get("q"), Sort: q.Get("sort"), Page: page, Size: size}
}

func (h *Handler) queue(w http.ResponseWriter, r *http.Request) {
	p, err := h.S.Queue(r.Context(), principal(r), queueFilter(r))
	respond(w, r, http.StatusOK, p, err)
}

// myQueue: the caller's own recipes only, without money, whatever else they hold.
func (h *Handler) myQueue(w http.ResponseWriter, r *http.Request) {
	me := principal(r)
	own := &identity.Principal{UserID: me.UserID, Permissions: []identity.Permission{identity.PermRecipeIntelSubmit}}
	p, err := h.S.Queue(r.Context(), own, queueFilter(r))
	respond(w, r, http.StatusOK, p, err)
}

func (h *Handler) compare(w http.ResponseWriter, r *http.Request) {
	ids := strings.Split(r.URL.Query().Get("ids"), ",")
	e, err := h.S.Compare(r.Context(), principal(r), ids)
	respond(w, r, http.StatusOK, map[string]any{"items": e}, err)
}

func (h *Handler) evaluation(w http.ResponseWriter, r *http.Request) {
	e, err := h.S.Evaluation(r.Context(), principal(r), id(r))
	respond(w, r, http.StatusOK, e, err)
}

func (h *Handler) latest(w http.ResponseWriter, r *http.Request) {
	e, err := h.S.LatestEvaluation(r.Context(), principal(r), id(r))
	respond(w, r, http.StatusOK, e, err)
}

func (h *Handler) evaluate(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[EvalOptions](w, r)
	if !ok {
		return
	}
	e, err := h.S.Evaluate(r.Context(), principal(r), id(r), EvalOptions{PolicyID: in.PolicyID, Force: in.Force})
	respond(w, r, http.StatusOK, e, err)
}

func (h *Handler) evaluateWithPolicy(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		RecipeID string `json:"recipe_id"`
		EvalOptions
	}](w, r)
	if !ok {
		return
	}
	if !uuidRe.MatchString(strings.ToLower(in.RecipeID)) {
		httpx.Fail(w, r, fieldErr("recipe_id", "Choose a recipe."))
		return
	}
	e, err := h.S.Evaluate(r.Context(), principal(r), strings.ToLower(in.RecipeID), EvalOptions{PolicyID: in.PolicyID, Force: in.Force})
	respond(w, r, http.StatusOK, e, err)
}

func (h *Handler) bulk(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		RecipeIDs []string `json:"recipe_ids"`
		PolicyID  string   `json:"policy_id"`
	}](w, r)
	if !ok {
		return
	}
	n, err := h.S.EvaluateMany(r.Context(), principal(r), in.RecipeIDs, in.PolicyID)
	respond(w, r, http.StatusAccepted, map[string]any{"queued": n}, err)
}

func (h *Handler) respond(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Response string `json:"response"`
	}](w, r)
	if !ok {
		return
	}
	f, err := h.S.RespondToFinding(r.Context(), principal(r), id(r), in.Response)
	respond(w, r, http.StatusOK, f, err)
}

func (h *Handler) resolve(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Status     string `json:"status"`
		Resolution string `json:"resolution"`
	}](w, r)
	if !ok {
		return
	}
	f, err := h.S.ResolveFinding(r.Context(), principal(r), id(r), in.Status, in.Resolution)
	respond(w, r, http.StatusOK, f, err)
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[DecisionInput](w, r)
	if !ok {
		return
	}
	e, err := h.S.Decide(r.Context(), principal(r), id(r), in)
	respond(w, r, http.StatusOK, e, err)
}

func (h *Handler) impacts(w http.ResponseWriter, r *http.Request) {
	p, err := h.S.PriceImpacts(r.Context(), r.URL.Query().Get("exceeded") == "true")
	respond(w, r, http.StatusOK, map[string]any{"items": p}, err)
}

func (h *Handler) policies(w http.ResponseWriter, r *http.Request) {
	p, err := h.S.Policies(r.Context())
	respond(w, r, http.StatusOK, map[string]any{"items": p}, err)
}

func (h *Handler) createPolicy(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[PolicyInput](w, r)
	if !ok {
		return
	}
	p, err := h.S.CreatePolicy(r.Context(), principal(r), in)
	respond(w, r, http.StatusCreated, p, err)
}

func (h *Handler) updatePolicy(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[PolicyInput](w, r)
	if !ok {
		return
	}
	p, err := h.S.UpdatePolicy(r.Context(), principal(r), id(r), in)
	respond(w, r, http.StatusOK, p, err)
}

func (h *Handler) approvePolicy(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		ApprovalRef string `json:"approval_ref"`
	}](w, r)
	if !ok {
		return
	}
	p, err := h.S.ApprovePolicy(r.Context(), principal(r), id(r), in.ApprovalRef)
	respond(w, r, http.StatusOK, p, err)
}

func (h *Handler) archivePolicy(w http.ResponseWriter, r *http.Request) {
	p, err := h.S.ArchivePolicy(r.Context(), principal(r), id(r))
	respond(w, r, http.StatusOK, p, err)
}

func (h *Handler) categories(w http.ResponseWriter, r *http.Request) {
	c, err := h.S.CategoryCriteria(r.Context(), h.S.pool, r.URL.Query().Get("all") == "true")
	respond(w, r, http.StatusOK, map[string]any{"items": c}, err)
}

func (h *Handler) createCategory(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[CriteriaInput](w, r)
	if !ok {
		return
	}
	c, err := h.S.SaveCriteria(r.Context(), principal(r), "", in)
	respond(w, r, http.StatusCreated, c, err)
}

func (h *Handler) updateCategory(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[CriteriaInput](w, r)
	if !ok {
		return
	}
	if !uuidRe.MatchString(id(r)) {
		httpx.Fail(w, r, httpx.ErrNotFound)
		return
	}
	c, err := h.S.SaveCriteria(r.Context(), principal(r), id(r), in)
	respond(w, r, http.StatusOK, c, err)
}

func (h *Handler) approveCategory(w http.ResponseWriter, r *http.Request) {
	if !uuidRe.MatchString(id(r)) {
		httpx.Fail(w, r, httpx.ErrNotFound)
		return
	}
	c, err := h.S.ApproveCriteria(r.Context(), principal(r), id(r))
	respond(w, r, http.StatusOK, c, err)
}

func (h *Handler) estimates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	e, err := h.S.Estimates(r.Context(), q.Get("ingredient_id"), q.Get("status"))
	respond(w, r, http.StatusOK, map[string]any{"items": e}, err)
}

func (h *Handler) recordEstimate(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[EstimateInput](w, r)
	if !ok {
		return
	}
	e, err := h.S.RecordEstimate(r.Context(), principal(r), in, "staff")
	respond(w, r, http.StatusCreated, e, err)
}

func (h *Handler) reviewEstimate(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}](w, r)
	if !ok {
		return
	}
	if !uuidRe.MatchString(id(r)) {
		httpx.Fail(w, r, httpx.ErrNotFound)
		return
	}
	e, err := h.S.ReviewEstimate(r.Context(), principal(r), id(r), in.Status, in.Note)
	respond(w, r, http.StatusOK, e, err)
}

func (h *Handler) verifyPrice(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Note string `json:"note"`
	}](w, r)
	if !ok {
		return
	}
	err := h.S.VerifySupplierPrice(r.Context(), principal(r), id(r), in.Note)
	respond(w, r, http.StatusOK, map[string]any{"verified": err == nil}, err)
}

func (h *Handler) kits(w http.ResponseWriter, r *http.Request) {
	k, err := h.S.Kits(r.Context())
	respond(w, r, http.StatusOK, map[string]any{"items": k}, err)
}

func (h *Handler) createKit(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[KitInput](w, r)
	if !ok {
		return
	}
	k, err := h.S.SaveKit(r.Context(), principal(r), "", in)
	respond(w, r, http.StatusCreated, k, err)
}

func (h *Handler) updateKit(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[KitInput](w, r)
	if !ok {
		return
	}
	if !uuidRe.MatchString(id(r)) {
		httpx.Fail(w, r, httpx.ErrNotFound)
		return
	}
	k, err := h.S.SaveKit(r.Context(), principal(r), id(r), in)
	respond(w, r, http.StatusOK, k, err)
}

func (h *Handler) kitCosting(w http.ResponseWriter, r *http.Request) {
	c, err := h.S.CostKit(r.Context(), id(r), r.URL.Query().Get("policy_id"), nil, r.URL.Query().Get("save") == "true", principal(r).UserID)
	respond(w, r, http.StatusOK, c, err)
}

func (h *Handler) simulate(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[SimulationInput](w, r)
	if !ok {
		return
	}
	in.RecipeID, in.KitID = strings.ToLower(in.RecipeID), strings.ToLower(in.KitID)
	s, err := h.S.Simulate(r.Context(), principal(r), in)
	respond(w, r, http.StatusOK, s, err)
}

func (h *Handler) scenarios(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var ids []string
	if v := q.Get("ids"); v != "" {
		ids = strings.Split(v, ",")
	}
	s, err := h.S.Scenarios(r.Context(), q.Get("recipe_id"), q.Get("kit_id"), ids)
	respond(w, r, http.StatusOK, map[string]any{"items": s}, err)
}

func (h *Handler) planCosting(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[PlanCostingInput](w, r)
	if !ok {
		return
	}
	c, err := h.S.CostPlan(r.Context(), principal(r), in)
	respond(w, r, http.StatusOK, c, err)
}

func (h *Handler) settings(w http.ResponseWriter, r *http.Request) {
	s, err := h.S.Settings(r.Context())
	respond(w, r, http.StatusOK, s, err)
}

func (h *Handler) updateSettings(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[Settings](w, r)
	if !ok {
		return
	}
	s, err := h.S.UpdateSettings(r.Context(), principal(r), in)
	respond(w, r, http.StatusOK, s, err)
}
