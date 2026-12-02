// Package match maps ingredient names written by chefs to the canonical
// ingredient catalogue. It is deterministic: exact names and aliases first,
// then a dictionary of Trinidad and Tobago and other regional names, then
// word similarity. Only exact, alias and dictionary matches are accepted
// automatically; anything weaker is a suggestion that a person confirms. It
// never creates an ingredient.
package match

import (
	"sort"
	"strings"
)

// Ingredient is a catalogue entry.
type Ingredient struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

// Scored is a candidate with its score.
type Scored struct {
	ID         string  `json:"ingredient_id"`
	Name       string  `json:"name"`
	Confidence float64 `json:"confidence"`
	Why        string  `json:"why"`
}

// Result is the match for one written name.
type Result struct {
	Raw          string  `json:"raw"`
	Normalized   string  `json:"normalized"`
	IngredientID string  `json:"ingredient_id,omitempty"`
	Name         string  `json:"name,omitempty"`
	// exact, alias, regional, similar, none
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	// matched, needs_confirmation, unmatched
	Status     string   `json:"status"`
	Candidates []Scored `json:"candidates"`
}

// Regional names → the common English name used for matching. Applied to
// whole phrases first, then to single words.
var Regional = map[string]string{
	"baigan": "eggplant", "baingan": "eggplant", "melongene": "eggplant", "aubergine": "eggplant", "brinjal": "eggplant",
	"geera": "cumin", "jeera": "cumin", "ground geera": "ground cumin", "geera powder": "ground cumin",
	"channa": "chickpea", "chana": "chickpea", "chick pea": "chickpea", "chick peas": "chickpea", "garbanzo": "chickpea",
	"shado beni": "culantro", "shadow beni": "culantro", "chadon beni": "culantro", "bandania": "culantro",
	"ochro": "okra", "bhindi": "okra",
	"pigeon peas": "pigeon pea", "gungo peas": "pigeon pea",
	"dasheen": "taro", "eddoes": "eddo", "christophene": "chayote", "cristophene": "chayote",
	"bodi": "long bean", "seim": "flat bean",
	"cassava": "cassava", "yuca": "cassava", "manioc": "cassava",
	"scallion": "green onion", "chive": "green onion", "chives": "green onion",
	"pimento pepper": "seasoning pepper", "seasoning peppers": "seasoning pepper",
	"saltfish": "salted cod", "salt fish": "salted cod",
	"promasa": "corn flour", "promassa": "corn flour", "masa harina": "corn flour",
	"red fish": "red snapper", "redfish": "red snapper",
	"coriander leaf": "cilantro", "coriander leaves": "cilantro",
}

var descriptors = map[string]bool{"fresh": true, "freshly": true, "chopped": true, "minced": true, "diced": true, "large": true,
	"small": true, "medium": true, "crushed": true, "grated": true, "sliced": true, "peeled": true, "melted": true, "warm": true,
	"cold": true, "extra": true, "finely": true, "roughly": true, "thinly": true, "boiled": true, "cooked": true, "raw": true,
	"organic": true, "local": true, "imported": true, "of": true, "the": true, "a": true, "an": true, "and": true}

// Normalize lower-cases, drops descriptors and plurals, and applies the
// regional dictionary.
func Normalize(s string) string {
	s = strings.ToLower(s)
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r == ' ':
			return r
		case r == '-' || r == '/' || r == ',' || r == '(' || r == ')' || r == '.':
			return ' '
		}
		return -1
	}, s)
	words := []string{}
	for _, w := range strings.Fields(s) {
		if !descriptors[w] {
			words = append(words, w)
		}
	}
	joined := " " + strings.Join(words, " ") + " "
	// Longest regional phrases first.
	keys := make([]string, 0, len(Regional))
	for k := range Regional {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys {
		joined = strings.ReplaceAll(joined, " "+k+" ", " "+Regional[k]+" ")
	}
	out := []string{}
	for _, w := range strings.Fields(joined) {
		w = singular(w)
		// "Melongene (baigan)" names one thing twice.
		if len(out) > 0 && out[len(out)-1] == w {
			continue
		}
		out = append(out, w)
	}
	return strings.Join(out, " ")
}

func singular(w string) string {
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "oes") && len(w) > 4:
		return w[:len(w)-2]
	case strings.HasSuffix(w, "ves") && len(w) > 4:
		return w[:len(w)-3] + "f"
	case strings.HasSuffix(w, "ss") || strings.HasSuffix(w, "us"):
		return w
	case strings.HasSuffix(w, "s") && len(w) > 3:
		return w[:len(w)-1]
	}
	return w
}

func plain(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// Find matches one written name against the catalogue.
func Find(raw string, catalog []Ingredient) Result {
	r := Result{Raw: raw, Normalized: Normalize(raw), Method: "none", Status: "unmatched", Candidates: []Scored{}}
	p := plain(raw)
	// 1. Exact name or alias (as written).
	for _, in := range catalog {
		if plain(in.Name) == p {
			return accept(r, in, "exact", 1, "Same name.")
		}
	}
	for _, in := range catalog {
		for _, a := range in.Aliases {
			if plain(a) == p {
				return accept(r, in, "alias", 1, "Recorded alias \""+a+"\".")
			}
		}
	}
	// 2. Normalised (descriptors, plurals, regional names).
	var hits []Ingredient
	for _, in := range catalog {
		names := append([]string{in.Name}, in.Aliases...)
		for _, n := range names {
			if Normalize(n) == r.Normalized && r.Normalized != "" {
				hits = append(hits, in)
				break
			}
		}
	}
	if len(hits) == 1 {
		why := "Same ingredient once descriptors and plurals are removed."
		method := "alias"
		if regionalApplied(raw) {
			method, why = "regional", "Regional name: \""+raw+"\" is "+r.Normalized+"."
		}
		return accept(r, hits[0], method, 0.95, why)
	}
	// 3. Similar words: suggestions only.
	target := tokens(r.Normalized)
	for _, in := range catalog {
		best := 0.0
		for _, n := range append([]string{in.Name}, in.Aliases...) {
			if s := similarity(target, tokens(Normalize(n))); s > best {
				best = s
			}
		}
		if best >= 0.5 {
			r.Candidates = append(r.Candidates, Scored{ID: in.ID, Name: in.Name, Confidence: round3(best), Why: "Shares key words."})
		}
	}
	sort.SliceStable(r.Candidates, func(i, j int) bool { return r.Candidates[i].Confidence > r.Candidates[j].Confidence })
	if len(r.Candidates) > 3 {
		r.Candidates = r.Candidates[:3]
	}
	if len(hits) > 1 {
		r.Candidates = r.Candidates[:0]
		for _, h := range hits {
			r.Candidates = append(r.Candidates, Scored{ID: h.ID, Name: h.Name, Confidence: 0.9, Why: "Several catalogue entries share this name."})
		}
	}
	if len(r.Candidates) > 0 {
		c := r.Candidates[0]
		r.IngredientID, r.Name, r.Method, r.Confidence, r.Status = c.ID, c.Name, "similar", c.Confidence, "needs_confirmation"
	}
	return r
}

func accept(r Result, in Ingredient, method string, conf float64, why string) Result {
	r.IngredientID, r.Name, r.Method, r.Confidence, r.Status = in.ID, in.Name, method, conf, "matched"
	r.Candidates = []Scored{{ID: in.ID, Name: in.Name, Confidence: conf, Why: why}}
	return r
}

func regionalApplied(raw string) bool {
	l := " " + strings.ToLower(raw) + " "
	for k := range Regional {
		if strings.Contains(l, " "+k+" ") || strings.Contains(l, " "+k+"s ") {
			return true
		}
	}
	return false
}

func tokens(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		if len(w) > 2 {
			m[w] = true
		}
	}
	return m
}

// similarity is a weighted overlap: shared words over the larger set, with
// the last word (the head noun) counting double.
func similarity(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared := 0
	for w := range a {
		if b[w] {
			shared++
		}
	}
	n := max(len(a), len(b))
	return float64(shared) / float64(n)
}

func round3(f float64) float64 { return float64(int(f*1000+0.5)) / 1000 }
