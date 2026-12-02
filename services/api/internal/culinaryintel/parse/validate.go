package parse

import (
	"fmt"
	"sort"
	"strings"
)

// Finding is one deterministic validation result. It describes the recipe as
// written; nothing is changed.
type Finding struct {
	Code string `json:"code"`
	// Fingerprint identifies the finding within a recipe (code + subject).
	Fingerprint string         `json:"fingerprint"`
	Severity    string         `json:"severity"` // blocker, warning, info
	Category    string         `json:"category"`
	Message     string         `json:"message"`
	Subject     string         `json:"subject,omitempty"`
	Refs        []string       `json:"refs,omitempty"`
	Detail      map[string]any `json:"detail,omitempty"`
}

// DietResult says whether a recipe as written can carry a dietary label.
type DietResult struct {
	// yes, no, or unverified (depends on a product specification).
	Status   string   `json:"status"`
	Blockers []string `json:"blockers,omitempty"`
	Reasons  []string `json:"reasons,omitempty"`
}

// Analysis is what the rules infer from the ingredient wording.
type Analysis struct {
	// allergen key → ingredient lines that suggest it.
	Allergens map[string][]string   `json:"allergens"`
	Diet      map[string]DietResult `json:"diet"`
}

// Context is what the rules need beyond the recipe itself.
type Context struct {
	// Other recipes in the same submission (to see sub-recipe use).
	Others []Recipe
	// Dietary labels claimed for the recipe (vocab.Dietary keys), if any.
	Claims []string
}

// synonyms are regional and common names for the same ingredient, used when
// comparing the ingredient list with the method.
var synonyms = [][]string{
	{"eggplant", "baigan", "melongene", "aubergine", "brinjal"},
	{"chickpea", "channa", "chana", "garbanzo", "chick pea"},
	{"cumin", "geera", "jeera"},
	{"culantro", "shado beni", "shadow beni", "bandania"},
	{"cilantro", "coriander leaf"},
	{"scallion", "chive", "green onion", "spring onion"},
	{"pumpkin", "calabaza"},
	{"okra", "ochro", "bhindi"},
	{"dasheen", "taro"},
	{"pigeon pea", "pigeon peas", "gungo"},
	{"bodi", "long bean", "yardlong bean"},
	{"pimento", "seasoning pepper"},
	{"herb", "herbs"},
	{"pepper", "peppercorn"},
}

func expand(word string) []string {
	out := []string{word}
	for _, g := range synonyms {
		for _, w := range g {
			if w == word {
				out = append(out, g...)
			}
		}
	}
	return out
}

var stopwords = map[string]bool{"fresh": true, "freshly": true, "ground": true, "chopped": true, "minced": true, "diced": true, "large": true,
	"small": true, "medium": true, "whole": true, "all": true, "purpose": true, "all-purpose": true, "granulated": true, "grated": true,
	"crushed": true, "dried": true, "melted": true, "warm": true, "cold": true, "hot": true, "extra": true, "of": true, "and": true, "the": true,
	"a": true, "yellow": true, "red": true, "green": true, "orange": true, "white": true, "brown": true, "fine": true, "sliced": true,
	"your": true, "choice": true, "for": true, "seed": true, "powder": true, "stalk": true, "blade": true, "leaves": true, "leaf": true,
	"block": true, "can": true, "sea": true, "black": true, "flake": true, "flakes": true, "zest": true, "juice": true, "blend": true}

// keywords are the meaningful words of an ingredient name (singular).
func keywords(name string) []string {
	var out []string
	for _, w := range strings.Fields(norm(name)) {
		w = singular(w)
		if !stopwords[w] && len(w) > 2 {
			out = append(out, w)
		}
	}
	return out
}

func wordsOf(text string) map[string]bool {
	set := map[string]bool{}
	f := strings.Fields(norm(text))
	for i, w := range f {
		set[singular(w)] = true
		if i+1 < len(f) {
			set[singular(w)+" "+singular(f[i+1])] = true
		}
	}
	return set
}

func hasAny(set map[string]bool, word string) bool {
	for _, w := range expand(word) {
		if set[singular(w)] || set[w] {
			return true
		}
	}
	return false
}

func names(in Ingredient) []string {
	out := []string{in.Name}
	for _, a := range in.Alternatives {
		out = append(out, a.Name)
	}
	return out
}

func lineText(in Ingredient) string { return in.Name + " " + in.Preparation + " " + in.Note }

// Analyse infers potential allergens and dietary suitability from wording.
func Analyse(r Recipe) Analysis {
	a := Analysis{Allergens: map[string][]string{}, Diet: map[string]DietResult{}}
	keys := make([]string, 0, len(allergenKeywords))
	for k := range allergenKeywords {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	var meat, poultry, fish, dairy, egg, honey, rennet, gluten []string
	for _, in := range r.Ingredients {
		for _, n := range names(in) {
			t := norm(n)
			masked := t
			for _, x := range notAllergen {
				masked = strings.ReplaceAll(masked, norm(x), " ")
			}
			for _, k := range keys {
				if containsWord(masked, k) {
					al := allergenKeywords[k]
					if !contains(a.Allergens[al], in.Name) {
						a.Allergens[al] = append(a.Allergens[al], in.Name)
					}
					masked = strings.ReplaceAll(" "+masked+" ", " "+norm(k)+" ", " ")
				}
			}
			plant := t
			for _, x := range plantMilkOverrides {
				plant = strings.ReplaceAll(plant, norm(x), " ")
			}
			if _, ok := anyWord(plant, meatWords); ok {
				meat = append(meat, in.Name)
			}
			if _, ok := anyWord(plant, poultryWords); ok {
				poultry = append(poultry, in.Name)
			}
			if _, ok := anyWord(plant, fishWords); ok {
				fish = append(fish, in.Name)
			}
			if _, ok := anyWord(plant, dairyWords); ok {
				dairy = append(dairy, in.Name)
			}
			if _, ok := anyWord(plant, eggWords); ok {
				egg = append(egg, in.Name)
			}
			if _, ok := anyWord(plant, honeyWords); ok {
				honey = append(honey, in.Name)
			}
			if _, ok := anyWord(t, rennetWords); ok {
				rennet = append(rennet, in.Name)
			}
			if _, ok := anyWord(t, hiddenGlutenWords); ok {
				gluten = append(gluten, in.Name)
			}
		}
	}
	uniq := func(xs ...[]string) []string {
		var out []string
		for _, x := range xs {
			for _, v := range x {
				if !contains(out, v) {
					out = append(out, v)
				}
			}
		}
		return out
	}
	diet := func(blockers, unverified []string, why string) DietResult {
		switch {
		case len(blockers) > 0:
			return DietResult{Status: "no", Blockers: blockers}
		case len(unverified) > 0:
			return DietResult{Status: "unverified", Blockers: unverified, Reasons: []string{why}}
		}
		return DietResult{Status: "yes"}
	}
	a.Diet["vegan"] = diet(uniq(meat, poultry, fish, dairy, egg, honey), nil, "")
	a.Diet["vegetarian"] = diet(uniq(meat, poultry, fish), rennet, "Hard cheeses such as Parmesan are traditionally made with animal rennet; a vegetarian label needs a rennet-free product specification.")
	a.Diet["pescatarian"] = diet(uniq(meat, poultry), rennet, "Hard cheeses such as Parmesan are traditionally made with animal rennet.")
	a.Diet["dairy-free"] = diet(uniq(dairy), nil, "")
	wheat := a.Allergens["wheat"]
	a.Diet["gluten-free"] = diet(wheat, gluten, "Seasoning powders, stock cubes and similar blends commonly contain wheat; a gluten-free label needs each product's specification.")
	a.Diet["no-pork"] = diet(filter(meat, []string{"pork", "ham", "bacon", "lard"}), nil, "")
	a.Diet["no-beef"] = diet(filter(meat, []string{"beef", "veal"}), nil, "")
	return a
}

func filter(names, words []string) []string {
	var out []string
	for _, n := range names {
		if _, ok := anyWord(n, words); ok {
			out = append(out, n)
		}
	}
	return out
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// Validate runs the deterministic rules over one recipe.
func Validate(r Recipe, c Context) []Finding {
	var out []Finding
	add := func(code, sev, cat, subject, msg string, refs []string, detail map[string]any) {
		fp := code
		if subject != "" {
			fp += ":" + norm(subject)
		}
		for _, f := range out {
			if f.Fingerprint == fp {
				return
			}
		}
		out = append(out, Finding{Code: code, Fingerprint: fp, Severity: sev, Category: cat, Subject: subject, Message: msg, Refs: refs, Detail: detail})
	}
	method := ""
	for _, s := range r.Steps {
		method += s.Text + "\n"
	}
	stepRef := func(word string) []string {
		var refs []string
		for _, s := range r.Steps {
			if containsWord(s.Text, word) {
				refs = append(refs, s.Ref)
			}
		}
		return refs
	}
	methodSet := wordsOf(method)

	// ---- yield and portions
	usedAsSub := []string{}
	for _, o := range c.Others {
		for _, in := range o.Ingredients {
			if in.SubRecipe == r.Title {
				usedAsSub = append(usedAsSub, o.Title)
			}
		}
	}
	if len(usedAsSub) > 0 && r.YieldQuantity == nil {
		add("missing_sub_recipe_yield", "blocker", "sub_recipe", "", fmt.Sprintf("%s is used as a sub-recipe by %s, but its batch yield (for example \"makes 1 cup\") is not stated, so the share each dish uses cannot be costed.",
			r.Title, strings.Join(usedAsSub, ", ")), []string{r.TitleRef}, map[string]any{"used_by": usedAsSub})
	}
	if r.YieldServings == nil && !(len(usedAsSub) > 0 && r.YieldQuantity != nil) {
		msg := "The number of servings the recipe makes is not stated, so cost per serving cannot be calculated."
		if len(usedAsSub) > 0 {
			msg = "Neither servings nor a batch yield is stated."
		}
		add("missing_yield", "blocker", "yield", "", msg, []string{r.TitleRef}, nil)
	}
	if r.YieldPieces != nil && r.YieldServings == nil {
		add("unclear_portion", "warning", "portion", "", fmt.Sprintf("The method makes %d pieces, but how many pieces make one serving is not stated.", *r.YieldPieces),
			nil, map[string]any{"pieces": *r.YieldPieces})
	}
	if len(r.Steps) == 0 {
		add("missing_method", "warning", "other", "", "No method is given.", []string{r.TitleRef}, nil)
	}
	if r.PrepMinutes == nil && r.CookMinutes == nil {
		add("missing_times", "info", "other", "", "Preparation and cooking times are not stated.", nil, nil)
	}

	// ---- ingredient lines
	for _, in := range r.Ingredients {
		refs := []string{in.Ref}
		lt := norm(lineText(in))
		switch {
		case in.SubRecipe != "":
		case in.Quantity == nil && in.ToTaste:
			add("to_taste", "info", "quantity", in.Name, in.Name+" is \"to taste\"; costing uses a seasoning allowance until a quantity is set.", refs, nil)
		case in.Quantity == nil:
			sev := "warning"
			add("missing_quantity", sev, "quantity", in.Name, "No quantity is given for "+in.Name+".", refs, nil)
		}
		if in.QuantityMax != nil {
			add("quantity_range", "warning", "quantity", in.Name, fmt.Sprintf("%s is given as a range (%s to %s %s); costing uses the upper figure until one quantity is set.",
				in.Name, in.Quantity.String(), in.QuantityMax.String(), in.UnitText), refs, nil)
		}
		if in.UnitText != "" && in.Unit == "" {
			add("ambiguous_unit", "warning", "unit", in.Name, fmt.Sprintf("\"%s\" is not a measurable unit; give %s by weight or a standard measure.", in.UnitText, in.Name), refs, nil)
		}
		if in.Unit == "oz" {
			if w, ok := anyWord(lt, liquidWords); ok && !strings.Contains(lt, "paste") {
				add("ambiguous_unit", "warning", "unit", in.Name, fmt.Sprintf("%s (%s) is given in ounces: weight or fluid ounces?", in.Name, w), refs, nil)
			}
		}
		if packageUnits[in.Unit] && in.AltQuantity == nil {
			add("unspecified_package_size", "warning", "unit", in.Name, fmt.Sprintf("%s is given in %s without the package size; the cost depends on it.", in.Name, in.UnitText), refs, nil)
		}
		countOnly := in.Quantity != nil && (in.Unit == "" || in.Unit == "piece") && in.UnitText == ""
		if w, ok := anyWord(lt, proteinWords); ok && in.SubRecipe == "" && !strings.Contains(lt, "sauce") && !strings.Contains(lt, "stock") &&
			(countOnly || in.Quantity == nil) && (in.AltUnit == "" || !massUnit(in.AltUnit)) {
			add("missing_protein_weight", "blocker", "quantity", in.Name, fmt.Sprintf("%s is counted, not weighed: the weight of %s is needed to cost it and to set portions.", in.Name, w), refs, nil)
		}
		if _, isFish := anyWord(lt, []string{"fish", "whole fish", "fillet", "fillets"}); isFish && !strings.Contains(lt, "sauce") {
			if _, named := anyWord(lt, fishSpecies); !named {
				add("missing_species", "warning", "quantity", in.Name, "The fish species is not stated; cost, allergens and supply depend on it.", refs, nil)
			}
		}
		if countOnly {
			if w, ok := anyWord(lt, producePieceWords); ok {
				if in.AltUnit != "" && massUnit(in.AltUnit) {
					add("count_with_weight", "info", "portion", in.Name, fmt.Sprintf("%s is counted with an approximate weight (%s %s); costing uses the weight.", in.Name, in.AltQuantity.String(), in.AltUnit), refs, nil)
				} else {
					add("count_without_weight", "warning", "portion", in.Name, fmt.Sprintf("%s (%s) is counted, not weighed; sizes vary, so the cost is uncertain.", in.Name, w), refs, nil)
				}
			}
		}
		if len(in.Alternatives) > 0 {
			opts := []string{in.Name}
			for _, a := range in.Alternatives {
				opts = append(opts, a.Name)
			}
			add("alternative_ingredients", "warning", "consistency", in.Name, "Alternatives are given ("+strings.Join(opts, " or ")+"); cost, flavour and allergens can differ. Choose one for the approved version.", refs,
				map[string]any{"options": opts})
		}
		if in.Optional {
			add("optional_ingredient", "info", "quantity", in.Name, in.Name+" is optional; costing includes it unless excluded.", refs, nil)
		}
		if c, ok := anyWord(lt, consumables); ok {
			add("consumable_listed", "info", "packaging", in.Name, fmt.Sprintf("%s is a consumable (%s), not food; it is costed as a production consumable.", in.Name, c), refs, nil)
		}
		for _, p := range injectionPatterns {
			if strings.Contains(strings.ToLower(in.Raw), p) {
				add("embedded_instructions", "warning", "security", in.Ref, "This line contains instructions aimed at an automated system. It is treated as text and ignored as an instruction.", refs, nil)
			}
		}
	}

	// ---- method versus list
	catchAll := strings.Contains(strings.ToLower(method), "remainder of") || strings.Contains(strings.ToLower(method), "all ingredients") ||
		strings.Contains(strings.ToLower(method), "all the ingredients") || strings.Contains(strings.ToLower(method), "remaining ingredients")
	listed := map[string]bool{}
	heads := map[string][]Ingredient{}
	for _, in := range r.Ingredients {
		for _, n := range names(in) {
			for w := range wordsOf(n) {
				listed[w] = true
			}
			kw := strings.Fields(norm(n))
			if len(kw) > 0 {
				h := singular(kw[len(kw)-1])
				heads[h] = append(heads[h], in)
			}
		}
	}
	if len(r.Steps) > 0 && !catchAll {
		for _, in := range r.Ingredients {
			if in.SubRecipe != "" {
				continue
			}
			used := false
			for _, n := range names(in) {
				for _, k := range keywords(n) {
					if hasAny(methodSet, k) {
						used = true
					}
				}
			}
			if !used && len(keywords(in.Name)) > 0 {
				add("listed_not_used", "warning", "consistency", in.Name, in.Name+" is in the ingredient list but the method never uses it.", []string{in.Ref}, nil)
			}
		}
	}
	// Variants: the method names a different kind of a listed ingredient
	// ("heat the olive oil" when the list has coconut oil).
	mw := strings.Fields(norm(method))
	contradicted := map[string]bool{}
	for i := 0; i+1 < len(mw); i++ {
		q, noun := mw[i], singular(mw[i+1])
		if !contains(variantQualifiers, q) {
			continue
		}
		list, ok := heads[noun]
		if !ok {
			continue
		}
		has := false
		var listedAs []string
		for _, in := range list {
			if containsWord(norm(lineText(in))+" "+norm(in.Raw), q) {
				has = true
			}
			listedAs = append(listedAs, strings.TrimSpace(in.Raw))
		}
		if has || contradicted[noun] {
			continue
		}
		contradicted[noun] = true
		phrase := q + " " + mw[i+1]
		refs := append([]string{list[0].Ref}, stepRef(phrase)...)
		add("contradictory_specification", "warning", "consistency", noun, fmt.Sprintf("The method uses \"%s\" but the ingredient list has %s.", phrase, quoteAll(listedAs)), refs,
			map[string]any{"method": phrase, "listed": listedAs})
	}
	// Method mentions of common ingredients that are not listed at all.
	lex := append([]string{}, methodLexicon...)
	sort.Slice(lex, func(i, j int) bool { return len(lex[i]) > len(lex[j]) })
	seenHead := map[string]bool{}
	for _, term := range lex {
		if !containsWord(method, term) {
			continue
		}
		tw := strings.Fields(norm(term))
		head := singular(tw[len(tw)-1])
		if seenHead[head] || contradicted[head] {
			continue
		}
		if len(tw) == 2 && contains(variantQualifiers, tw[0]) && len(heads[head]) > 0 {
			continue // a variant of a listed ingredient: handled above
		}
		if hasAny(listed, head) || listed[singular(norm(term))] {
			seenHead[head] = true
			continue
		}
		seenHead[head] = true
		sev, cat := "warning", "consistency"
		msg := fmt.Sprintf("The method uses %s, which is not in the ingredient list.", term)
		if _, ok := anyWord(term, consumables); ok {
			cat = "packaging"
			msg = fmt.Sprintf("The method uses %s, which is not listed; it is a consumable that still costs money.", term)
		}
		add("method_ingredient_not_listed", sev, cat, term, msg, stepRef(term), nil)
	}

	// ---- allergens and diet
	an := Analyse(r)
	allergenKeys := make([]string, 0, len(an.Allergens))
	for k := range an.Allergens {
		allergenKeys = append(allergenKeys, k)
	}
	sort.Strings(allergenKeys)
	for _, al := range allergenKeys {
		items := an.Allergens[al]
		sev, msg := "info", fmt.Sprintf("Potential allergen %s from %s. Confirm against each product's specification before declaring.", al, strings.Join(items, ", "))
		if al == "peanuts" || al == "tree-nuts" {
			sev = "warning"
			msg = fmt.Sprintf("Contains %s (%s): not suitable where a nut-free policy applies (for example school lunches).", al, strings.Join(items, ", "))
		}
		add("potential_allergen", sev, "allergen", al, msg, nil, map[string]any{"allergen": al, "ingredients": items})
	}
	for _, in := range r.Ingredients {
		if len(in.Alternatives) == 0 {
			continue
		}
		base := Analyse(Recipe{Ingredients: []Ingredient{{Name: in.Name}}})
		for _, alt := range in.Alternatives {
			other := Analyse(Recipe{Ingredients: []Ingredient{{Name: alt.Name}}})
			if fmt.Sprint(keysOf(base.Allergens)) != fmt.Sprint(keysOf(other.Allergens)) {
				add("alternative_changes_allergens", "warning", "allergen", in.Name, fmt.Sprintf("Choosing %s instead of %s changes the allergens (%v versus %v).", alt.Name, in.Name,
					keysOf(other.Allergens), keysOf(base.Allergens)), []string{in.Ref}, nil)
			}
		}
	}
	for _, claim := range c.Claims {
		d, ok := an.Diet[claim]
		if !ok {
			continue
		}
		switch d.Status {
		case "no":
			add("unsupported_dietary_claim", "warning", "dietary", claim, fmt.Sprintf("The recipe is described as %s, but %s rule it out.", claim, strings.Join(d.Blockers, ", ")), nil,
				map[string]any{"claim": claim, "blockers": d.Blockers})
		case "unverified":
			add("unverified_dietary_claim", "warning", "dietary", claim, fmt.Sprintf("The %s label depends on %s: %s", claim, strings.Join(d.Blockers, ", "), strings.Join(d.Reasons, " ")), nil,
				map[string]any{"claim": claim, "depends_on": d.Blockers})
		}
	}
	// A plant-based dish kept from being vegan by one or two ingredients.
	if v := an.Diet["vegan"]; v.Status == "no" && len(v.Blockers) <= 2 && an.Diet["pescatarian"].Status != "no" {
		if _, wholeFish := anyWord(strings.Join(v.Blockers, " "), []string{"whole fish", "fillet", "snapper", "salmon"}); !wholeFish {
			add("not_vegan_as_written", "warning", "dietary", "vegan", fmt.Sprintf("Not vegan or vegetarian as written: %s. A plant-based version would need a substitute (with chef and nutrition review).",
				strings.Join(v.Blockers, ", ")), nil, map[string]any{"blockers": v.Blockers})
		}
	}
	for _, p := range injectionPatterns {
		if strings.Contains(strings.ToLower(method+" "+r.Description), p) {
			add("embedded_instructions", "warning", "security", "method", "The recipe text contains instructions aimed at an automated system. They are treated as text and ignored.", nil, map[string]any{"pattern": p})
			break
		}
	}
	return out
}

func keysOf(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func massUnit(u string) bool { return u == "g" || u == "kg" || u == "lb" || u == "oz" }

func quoteAll(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = "\"" + x + "\""
	}
	return strings.Join(q, " and ")
}
