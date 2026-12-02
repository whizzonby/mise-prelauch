// Package parse turns extracted document text into structured recipe drafts
// deterministically: recipes are split by their titles, ingredient lines are
// read with an exact grammar (fractions, ranges, units, sizes, "or"
// alternatives, "to taste"), and method steps are kept as written. Nothing is
// corrected: what the chef wrote is kept in Raw, and anything uncertain is
// left for the validation rules to report.
package parse

import (
	"regexp"
	"strconv"
	"strings"

	"mise.tt/api/internal/platform/qty"
)

// Ingredient is one parsed ingredient line.
type Ingredient struct {
	Ref     string `json:"ref"`
	Raw     string `json:"raw"`
	Section string `json:"section,omitempty"`
	// Quantity as written (exact); nil when none is given. QuantityMax is the
	// top of a range ("1 1/2 to 2 cups").
	Quantity    *qty.Q `json:"quantity"`
	QuantityMax *qty.Q `json:"quantity_max,omitempty"`
	// Unit is a units_of_measure code ("" when none or not recognised);
	// UnitText is the word written.
	Unit     string `json:"unit"`
	UnitText string `json:"unit_text,omitempty"`
	// Size word for counted items (small, medium, large, whole).
	Size        string `json:"size,omitempty"`
	Name        string `json:"name"`
	Preparation string `json:"preparation,omitempty"`
	Note        string `json:"note,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
	ToTaste     bool   `json:"to_taste,omitempty"`
	AsNeeded    bool   `json:"as_needed,omitempty"`
	// Alternatives written with "or" ("Fresh Ginger or Galangal").
	Alternatives []Alternative `json:"alternatives,omitempty"`
	// A second measure given in brackets ("(about 2 1/2 pounds)").
	AltQuantity *qty.Q `json:"alt_quantity,omitempty"`
	AltUnit     string `json:"alt_unit,omitempty"`
	// SubRecipe: the title of another recipe in the same document this line uses.
	SubRecipe string `json:"sub_recipe,omitempty"`
}

// Alternative is an "or" option with its own quantity when written.
type Alternative struct {
	Name     string `json:"name"`
	Quantity *qty.Q `json:"quantity,omitempty"`
	Unit     string `json:"unit,omitempty"`
	UnitText string `json:"unit_text,omitempty"`
}

var (
	fractions = strings.NewReplacer("½", " 1/2", "¼", " 1/4", "¾", " 3/4", "⅓", " 1/3", "⅔", " 2/3", "⅛", " 1/8",
		"⅜", " 3/8", "⅝", " 5/8", "⅞", " 7/8", "⅕", " 1/5", "⁄", "/", "–", "-", "—", "-", " ", " ", "\t", " ")
	numPat    = `(?:\d+\s+\d+/\d+|\d+/\d+|\d+(?:\.\d+)?)`
	leadQtyRe = regexp.MustCompile(`^(` + numPat + `)(?:\s*(?:-|to)\s*(` + numPat + `))?\s*`)
	anyQtyRe  = regexp.MustCompile(`(?i)(?:about|approx\.?|approximately|around)?\s*(` + numPat + `)(?:\s*(?:-|to)\s*(` + numPat + `))?\s+([a-z.]+)`)
	parenRe   = regexp.MustCompile(`\(([^()]*)\)`)
	spaceRe   = regexp.MustCompile(`\s+`)
)

// Clean normalises a line: unicode fractions, dashes and tabs.
func Clean(s string) string {
	s = fractions.Replace(s)
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

// Number parses "1 1/2", "3/4", "2", "0.5" exactly.
func Number(s string) (qty.Q, bool) {
	s = strings.TrimSpace(s)
	f := strings.Fields(s)
	switch len(f) {
	case 1:
		if a, b, ok := strings.Cut(f[0], "/"); ok {
			n, err1 := strconv.ParseInt(a, 10, 64)
			d, err2 := strconv.ParseInt(b, 10, 64)
			if err1 != nil || err2 != nil || d == 0 {
				return qty.Q{}, false
			}
			return qty.Int(n).Div(qty.Int(d)), true
		}
		v, err := qty.Parse(f[0])
		return v, err == nil
	case 2:
		w, ok1 := Number(f[0])
		fr, ok2 := Number(f[1])
		if !ok1 || !ok2 || !strings.Contains(f[1], "/") {
			return qty.Q{}, false
		}
		return w.Add(fr), true
	}
	return qty.Q{}, false
}

func unitOf(word string) (code string, known, ambiguous bool) {
	w := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(word), "."))
	if c, ok := unitWords[w]; ok {
		return c, c != "", c == ""
	}
	if ambiguousUnitWords[w] {
		return "", false, true
	}
	return "", false, false
}

// ParseLine reads one ingredient line.
func ParseLine(ref, raw string) Ingredient {
	in := Ingredient{Ref: ref, Raw: raw}
	s := Clean(raw)
	// Bracketed notes: flags, a second measure, or preparation.
	var notes []string
	s = parenRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.TrimSpace(m[1 : len(m)-1])
		l := strings.ToLower(inner)
		switch {
		case l == "optional":
			in.Optional = true
		case strings.Contains(l, "to taste"):
			in.ToTaste = true
		case strings.Contains(l, "as needed"):
			in.AsNeeded = true
		default:
			if q, unit, _, ok := measureIn(inner); ok && unit != "" {
				in.AltQuantity, in.AltUnit = &q, unit
			}
			notes = append(notes, inner)
		}
		return " "
	})
	s = strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	l := strings.ToLower(s)
	if strings.Contains(l, "to taste") {
		in.ToTaste = true
	}
	if strings.Contains(l, "as needed") || strings.Contains(l, "for frying") || strings.HasPrefix(l, "extra ") {
		in.AsNeeded = true
	}
	if strings.Contains(l, "optional") {
		in.Optional = true
	}
	rest := s
	if m := leadQtyRe.FindStringSubmatch(rest); m != nil {
		if q, ok := Number(m[1]); ok {
			in.Quantity = &q
			if m[2] != "" {
				if q2, ok := Number(m[2]); ok {
					in.QuantityMax = &q2
				}
			}
			rest = strings.TrimSpace(rest[len(m[0]):])
		}
	}
	if in.Quantity != nil {
		rest = in.takeUnit(rest)
	}
	// "Fresh Ginger or Galangal", "1 Large Brown Paper Bag or 3 sheets Parchment Paper".
	namePart, prep, _ := strings.Cut(rest, ",")
	parts := splitOr(namePart)
	in.Name = cleanName(parts[0])
	for _, p := range parts[1:] {
		alt := Alternative{Name: cleanName(p)}
		if m := leadQtyRe.FindStringSubmatch(strings.TrimSpace(p)); m != nil {
			if q, ok := Number(m[1]); ok {
				alt.Quantity = &q
				tail := strings.TrimSpace(strings.TrimSpace(p)[len(m[0]):])
				if f := strings.Fields(tail); len(f) > 0 {
					if code, known, amb := unitOf(f[0]); known || amb {
						alt.Unit, alt.UnitText = code, f[0]
						tail = strings.TrimSpace(tail[len(f[0]):])
					}
				}
				alt.Name = cleanName(tail)
			}
		}
		in.Alternatives = append(in.Alternatives, alt)
	}
	in.Preparation = strings.TrimSpace(prep)
	// A measure written later in the line ("Vegetable oil, for frying, as
	// needed, about 1 1/2 to 2 cups").
	if in.Quantity == nil {
		if q, unit, word, ok := measureIn(in.Preparation); ok {
			in.Quantity, in.Unit, in.UnitText = &q, unit, word
			if mm := anyQtyRe.FindStringSubmatch(in.Preparation); mm != nil && mm[2] != "" {
				if q2, ok := Number(mm[2]); ok {
					in.QuantityMax = &q2
				}
			}
		}
	}
	if in.Name == "" && len(notes) > 0 {
		in.Name = notes[0]
		notes = notes[1:]
	}
	if strings.HasPrefix(strings.ToLower(in.Name), "extra ") {
		in.Note = strings.TrimSpace(in.Name[len("extra "):])
		in.Name = in.Note
		if n, purpose, ok := strings.Cut(strings.ToLower(in.Name), " for "); ok {
			in.Name, in.Note = cleanName(s[len("extra "):len("extra ")+len(n)]), "for "+purpose
		}
	}
	in.Note = strings.TrimSpace(strings.Join(append([]string{in.Note}, notes...), "; "))
	in.Note = strings.Trim(in.Note, "; ")
	return in
}

// takeUnit reads a unit (or a size word, then perhaps a unit) after the quantity.
func (in *Ingredient) takeUnit(rest string) string {
	for i := 0; i < 2; i++ {
		f := strings.Fields(rest)
		if len(f) == 0 {
			return rest
		}
		w := f[0]
		lw := strings.ToLower(strings.TrimSuffix(w, "."))
		if lw == "fl" && len(f) > 1 && strings.HasPrefix(strings.ToLower(f[1]), "oz") {
			in.Unit, in.UnitText = "fl_oz", w+" "+f[1]
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest[len(w):]), f[1]))
		}
		if sizeWords[lw] && in.Size == "" {
			in.Size = lw
			rest = strings.TrimSpace(rest[len(w):])
			continue
		}
		// A one-letter "c"/"t"/"g"/"l" counts only when followed by more words.
		if len(lw) == 1 && len(f) == 1 {
			return rest
		}
		if code, known, amb := unitOf(w); known || amb {
			in.Unit, in.UnitText = code, w
			rest = strings.TrimSpace(rest[len(w):])
			if strings.HasPrefix(strings.ToLower(rest), "of ") {
				rest = rest[3:]
			}
			return rest
		}
		return rest
	}
	return rest
}

// measureIn finds "about 2 1/2 pounds" in free text.
func measureIn(s string) (qty.Q, string, string, bool) {
	for _, m := range anyQtyRe.FindAllStringSubmatch(s, -1) {
		q, ok := Number(m[1])
		if !ok {
			continue
		}
		if code, known, _ := unitOf(m[3]); known {
			return q, code, m[3], true
		}
	}
	return qty.Q{}, "", "", false
}

func splitOr(s string) []string {
	out := []string{}
	for _, p := range regexp.MustCompile(`(?i)\s+or\s+`).Split(s, -1) {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func cleanName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "of ")
	return strings.Trim(strings.TrimSpace(s), " ,;:.-")
}
