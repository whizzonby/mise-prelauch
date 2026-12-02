package parse

import (
	"regexp"
	"strconv"
	"strings"

	"mise.tt/api/internal/culinaryintel/extract"
	"mise.tt/api/internal/platform/qty"
)

// Step is one method paragraph.
type Step struct {
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

// Recipe is one recipe found in a document, as written.
type Recipe struct {
	Title       string       `json:"title"`
	TitleRef    string       `json:"title_ref"`
	Description string       `json:"description,omitempty"`
	Sections    []string     `json:"sections,omitempty"`
	Ingredients []Ingredient `json:"ingredients"`
	Steps       []Step       `json:"steps"`
	// Stated yield only; nil means the document does not say.
	YieldServings *int   `json:"yield_servings"`
	YieldText     string `json:"yield_text,omitempty"`
	// Pieces the method divides the batch into ("12 equal dough balls").
	YieldPieces *int `json:"yield_pieces,omitempty"`
	// Stated batch yield as a quantity ("makes about 1 cup").
	YieldQuantity *qty.Q `json:"yield_quantity,omitempty"`
	YieldUnit     string `json:"yield_unit,omitempty"`
	PrepMinutes *int `json:"prep_minutes"`
	CookMinutes *int `json:"cook_minutes"`
	Equipment   []string `json:"equipment"`
	// All source references, first to last.
	Refs []string `json:"refs"`
}

// Text is the recipe as plain text (for hashing and the source view).
func (r *Recipe) Text() string {
	var b strings.Builder
	b.WriteString(r.Title + "\n")
	if r.Description != "" {
		b.WriteString(r.Description + "\n")
	}
	for _, i := range r.Ingredients {
		b.WriteString(i.Raw + "\n")
	}
	for _, s := range r.Steps {
		b.WriteString(s.Text + "\n")
	}
	return b.String()
}

var (
	methodHeaderRe = regexp.MustCompile(`(?i)^(method|methods|directions|instructions|procedure|preparation method)\s*:?\s*$`)
	batchYieldRe   = regexp.MustCompile(`(?i)\b(?:makes|yields?|yield:)\s*(?:about\s+|approximately\s+|~\s*)?(` + numPat + `)\s+([a-z.]+)`)
	yieldRe        = regexp.MustCompile(`(?i)\b(?:serves|makes|yields?|feeds)\s*:?\s*(?:about\s+|approximately\s+)?(\d+)`)
	yield2Re       = regexp.MustCompile(`(?i)\b(\d+)\s+(?:servings|portions|people|persons)\b`)
	piecesRe       = regexp.MustCompile(`(?i)\binto\s+(\d+)\s+(?:equal\s+)?(?:dough\s+)?(?:balls|pieces|portions|parts|pastelles|patties|rolls|squares)\b`)
	prepTimeRe     = regexp.MustCompile(`(?i)\bprep(?:aration)?\s+time\s*:?\s*(\d+)\s*(min|minutes|mins|hours?|hrs?)\b`)
	cookTimeRe     = regexp.MustCompile(`(?i)\bcook(?:ing)?\s+time\s*:?\s*(\d+)\s*(min|minutes|mins|hours?|hrs?)\b`)
	stepNumRe      = regexp.MustCompile(`^\s*(?:step\s*)?\d{1,2}[.)]\s+`)
	sectionWords   = map[string]bool{"filling": true, "dough": true, "sauce": true, "the sauce": true, "marinade": true, "garnish": true,
		"topping": true, "dressing": true, "glaze": true, "base": true, "crust": true, "batter": true, "assembly": true, "seasoning": true,
		"the eggplant": true, "for the sauce": true, "for the filling": true, "for the dough": true, "for serving": true, "to serve": true}
)

type kind int

const (
	kOther kind = iota
	kIngredientQty
	kIngredientBare
	kMethodHeader
	kSection
	kSentence
)

func wordCount(s string) int { return len(strings.Fields(s)) }

func classify(text string) kind {
	t := Clean(text)
	l := strings.ToLower(strings.TrimSpace(t))
	switch {
	case t == "":
		return kOther
	case methodHeaderRe.MatchString(t):
		return kMethodHeader
	case leadQtyRe.MatchString(t) && wordCount(t) <= 18 && !strings.HasSuffix(t, ".") && !stepNumRe.MatchString(text):
		return kIngredientQty
	case strings.HasSuffix(t, ":") && wordCount(t) <= 5:
		return kSection
	case sectionWords[strings.TrimSuffix(l, ":")]:
		return kSection
	case !strings.HasSuffix(t, ".") && wordCount(t) <= 14 && !stepNumRe.MatchString(text) &&
		(strings.Contains(l, "to taste") || strings.Contains(l, "as needed") || strings.HasPrefix(l, "freshly ") ||
			strings.HasPrefix(l, "extra ") || strings.Contains(l, "for frying") || strings.Contains(l, "(optional)")):
		return kIngredientBare
	case wordCount(t) >= 9 || strings.HasSuffix(t, ".") || stepNumRe.MatchString(text):
		return kSentence
	}
	return kOther
}

// Recipes splits a document into recipes.
func Recipes(blocks []extract.Block) []Recipe {
	type row struct {
		b extract.Block
		k kind
	}
	rows := make([]row, 0, len(blocks))
	for _, b := range blocks {
		if strings.TrimSpace(b.Text) == "" {
			continue
		}
		rows = append(rows, row{b, classify(b.Text)})
	}
	// A title: a short line that is not itself an ingredient, followed within
	// three lines by a quantity ingredient line (allowing a section header).
	isTitle := func(i int) bool {
		r := rows[i]
		t := Clean(r.b.Text)
		if r.k != kOther || wordCount(t) > 10 || len([]rune(t)) > 80 || strings.HasSuffix(t, ":") {
			return false
		}
		for j := i + 1; j < len(rows) && j <= i+3; j++ {
			switch rows[j].k {
			case kIngredientQty:
				return true
			case kSection, kOther:
				continue
			default:
				return false
			}
		}
		return false
	}
	var out []Recipe
	var cur *Recipe
	mode := "" // ingredients | method
	section := ""
	start := func(i int) {
		out = append(out, Recipe{Title: strings.TrimSpace(Clean(rows[i].b.Text)), TitleRef: rows[i].b.Ref, Ingredients: []Ingredient{},
			Steps: []Step{}, Equipment: []string{}, Refs: []string{rows[i].b.Ref}})
		cur = &out[len(out)-1]
		mode, section = "head", ""
	}
	for i, r := range rows {
		if isTitle(i) && (cur == nil || mode != "ingredients" || !looksLikeBareIngredient(r.b.Text)) {
			start(i)
			continue
		}
		if cur == nil {
			// Text before the first recipe: a document heading or notes.
			continue
		}
		cur.Refs = append(cur.Refs, r.b.Ref)
		switch r.k {
		case kMethodHeader:
			mode = "method"
		case kSection:
			if mode == "method" {
				cur.Steps = append(cur.Steps, Step{Ref: r.b.Ref, Text: strings.TrimSpace(r.b.Text)})
				continue
			}
			section = strings.TrimSuffix(strings.TrimSpace(Clean(r.b.Text)), ":")
			cur.Sections = append(cur.Sections, section)
			mode = "ingredients"
		case kIngredientQty, kIngredientBare:
			if mode == "method" {
				cur.Steps = append(cur.Steps, Step{Ref: r.b.Ref, Text: strings.TrimSpace(r.b.Text)})
				continue
			}
			mode = "ingredients"
			in := ParseLine(r.b.Ref, r.b.Text)
			in.Section = section
			cur.Ingredients = append(cur.Ingredients, in)
		case kSentence:
			if mode == "head" && len(cur.Ingredients) == 0 {
				cur.Description = strings.TrimSpace(cur.Description + " " + strings.TrimSpace(r.b.Text))
				continue
			}
			mode = "method"
			cur.Steps = append(cur.Steps, Step{Ref: r.b.Ref, Text: strings.TrimSpace(stepNumRe.ReplaceAllString(r.b.Text, ""))})
		default:
			// A short line among ingredients without a quantity ("Freshly ground
			// black pepper") is an ingredient; in the method it is a step.
			if mode == "ingredients" || mode == "head" {
				in := ParseLine(r.b.Ref, r.b.Text)
				in.Section = section
				cur.Ingredients = append(cur.Ingredients, in)
				mode = "ingredients"
			} else {
				cur.Steps = append(cur.Steps, Step{Ref: r.b.Ref, Text: strings.TrimSpace(r.b.Text)})
			}
		}
	}
	for i := range out {
		finish(&out[i], out)
	}
	return out
}

func looksLikeBareIngredient(s string) bool { return classify(s) == kIngredientBare }

func finish(r *Recipe, all []Recipe) {
	text := r.Title + "\n" + r.Description + "\n"
	method := ""
	for _, s := range r.Steps {
		method += s.Text + "\n"
	}
	text += method
	batch := false
	if m := batchYieldRe.FindStringSubmatch(Clean(text)); m != nil {
		if code, known, _ := unitOf(m[2]); known && code != "piece" && code != "batch" {
			if q, ok := Number(m[1]); ok {
				r.YieldQuantity, r.YieldUnit, batch = &q, code, true
			}
		}
	}
	if batch {
		// A batch yield, not a number of servings.
	} else if m := yieldRe.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 500 {
			r.YieldServings, r.YieldText = &n, strings.TrimSpace(m[0])
		}
	} else if m := yield2Re.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 500 {
			r.YieldServings, r.YieldText = &n, strings.TrimSpace(m[0])
		}
	}
	if m := piecesRe.FindStringSubmatch(method); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			r.YieldPieces = &n
		}
	}
	r.PrepMinutes = minutes(prepTimeRe, text)
	r.CookMinutes = minutes(cookTimeRe, text)
	for _, e := range equipmentWords {
		if containsWord(method, e) {
			dup := false
			for _, have := range r.Equipment {
				if strings.Contains(have, e) || strings.Contains(e, have) {
					dup = true
				}
			}
			if !dup {
				r.Equipment = append(r.Equipment, e)
			}
		}
	}
	// Lines that name another recipe in the document are sub-recipes.
	for i := range r.Ingredients {
		n := norm(r.Ingredients[i].Name)
		for _, o := range all {
			if o.Title == r.Title {
				continue
			}
			t := norm(o.Title)
			if wordCount(t) >= 2 && (n == t || strings.Contains(n, t)) {
				r.Ingredients[i].SubRecipe = o.Title
			}
		}
	}
}

func minutes(re *regexp.Regexp, text string) *int {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(m[2]), "h") {
		n *= 60
	}
	return &n
}
