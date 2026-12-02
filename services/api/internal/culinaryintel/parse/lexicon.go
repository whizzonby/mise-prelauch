package parse

import "strings"

// Culinary knowledge the deterministic rules use. It flags what is
// *potentially* present from ingredient wording; it never clears an allergen
// (absence of a keyword is not "free from"). Allergen keys are
// internal/vocab MealAllergens.

// unitWords maps written units to unit codes (units_of_measure). Words not
// here (blades, pinch, dash, knob) are kept as written and reported as
// ambiguous.
var unitWords = map[string]string{
	"g": "g", "gram": "g", "grams": "g", "gr": "g",
	"kg": "kg", "kgs": "kg", "kilogram": "kg", "kilograms": "kg", "kilo": "kg", "kilos": "kg",
	"mg": "",
	"ml": "ml", "millilitre": "ml", "millilitres": "ml", "milliliter": "ml", "milliliters": "ml",
	"l": "l", "litre": "l", "litres": "l", "liter": "l", "liters": "l",
	"lb": "lb", "lbs": "lb", "pound": "lb", "pounds": "lb",
	"oz": "oz", "ozs": "oz", "ounce": "oz", "ounces": "oz",
	"floz": "fl_oz", "fl_oz": "fl_oz",
	"cup": "cup", "cups": "cup", "c": "cup",
	"tbsp": "tbsp", "tbsps": "tbsp", "tbs": "tbsp", "tablespoon": "tbsp", "tablespoons": "tbsp", "tbl": "tbsp", "tbsp.": "tbsp",
	"tsp": "tsp", "tsps": "tsp", "teaspoon": "tsp", "teaspoons": "tsp", "tsp.": "tsp",
	"clove": "clove", "cloves": "clove",
	"bunch": "bunch", "bunches": "bunch",
	"stalk": "stalk", "stalks": "stalk",
	"sprig": "sprig", "sprigs": "sprig",
	"leaf": "leaf", "leaves": "leaf",
	"head": "head", "heads": "head",
	"can": "can", "cans": "can", "tin": "can", "tins": "can",
	"pack": "pack", "packs": "pack", "packet": "pack", "packets": "pack", "package": "pack", "packages": "pack",
	"handful": "handful", "handfuls": "handful",
	"sheet": "sheet", "sheets": "sheet",
	"piece": "piece", "pieces": "piece", "pc": "piece", "pcs": "piece",
	"batch": "batch", "batches": "batch",
}

// ambiguousUnitWords are unit-like words with no agreed size.
var ambiguousUnitWords = map[string]bool{
	"blade": true, "blades": true, "pinch": true, "pinches": true, "dash": true, "dashes": true, "knob": true,
	"splash": true, "drizzle": true, "bag": true, "bags": true, "jar": true, "jars": true, "bottle": true, "bottles": true,
	"box": true, "slab": true, "chunk": true, "scoop": true, "scoops": true, "glug": true, "bowl": true,
}

// packageUnits are package units whose size must be stated (a "can" of
// chickpeas could be 400 g or 2.5 kg).
var packageUnits = map[string]bool{"can": true, "pack": true}

var sizeWords = map[string]bool{"small": true, "medium": true, "large": true, "big": true, "extra-large": true, "jumbo": true, "whole": true, "baby": true}

// allergenKeywords: phrase → allergen key. Longest phrases are tried first by
// the caller (so "peanut butter" wins over "butter").
var allergenKeywords = map[string]string{
	"peanut": "peanuts", "peanuts": "peanuts", "peanut butter": "peanuts", "groundnut": "peanuts",
	"almond": "tree-nuts", "almonds": "tree-nuts", "cashew": "tree-nuts", "cashews": "tree-nuts", "walnut": "tree-nuts",
	"walnuts": "tree-nuts", "pecan": "tree-nuts", "pecans": "tree-nuts", "hazelnut": "tree-nuts", "pistachio": "tree-nuts",
	"macadamia": "tree-nuts", "brazil nut": "tree-nuts",
	"milk": "milk", "whole milk": "milk", "butter": "milk", "cheese": "milk", "mozzarella": "milk", "parmesan": "milk",
	"cheddar": "milk", "cream": "milk", "sour cream": "milk", "yogurt": "milk", "yoghurt": "milk", "ghee": "milk",
	"paneer": "milk", "condensed milk": "milk", "evaporated milk": "milk",
	"egg": "eggs", "eggs": "eggs", "mayonnaise": "eggs",
	"fish": "fish", "fish sauce": "fish", "snapper": "fish", "red fish": "fish", "kingfish": "fish", "carite": "fish",
	"salmon": "fish", "tuna": "fish", "anchovy": "fish", "anchovies": "fish", "saltfish": "fish", "cod": "fish",
	"shrimp": "shellfish", "prawn": "shellfish", "prawns": "shellfish", "crab": "shellfish", "lobster": "shellfish",
	"shrimp paste": "shellfish", "oyster sauce": "shellfish", "mussels": "shellfish", "conch": "shellfish",
	"flour": "wheat", "all-purpose flour": "wheat", "all purpose flour": "wheat", "breadcrumbs": "wheat", "bread": "wheat",
	"pasta": "wheat", "noodles": "wheat", "couscous": "wheat", "roti": "wheat", "soy sauce": "wheat",
	"soy": "soy", "soya": "soy", "tofu": "soy", "edamame": "soy", "miso": "soy",
	"sesame": "sesame", "tahini": "sesame",
}

// notAllergen overrides keyword hits for phrases that only look like one.
var notAllergen = []string{"corn flour", "cornflour", "coconut milk", "coconut cream", "rice flour", "cassava flour",
	"chick pea flour", "chickpea flour", "oyster mushroom", "oyster mushrooms", "butternut", "cocoa butter", "peanut-free",
	"cream of tartar", "fish-free", "butter beans", "nutmeg"}

// Animal-product classes for dietary checks.
var (
	meatWords    = []string{"beef", "pork", "ham", "bacon", "lamb", "goat", "mutton", "veal", "sausage", "chorizo", "minced beef", "minced pork", "lard", "gelatin", "gelatine"}
	poultryWords = []string{"chicken", "turkey", "duck", "hen"}
	fishWords    = []string{"fish", "snapper", "red fish", "kingfish", "carite", "salmon", "tuna", "anchovy", "anchovies", "saltfish", "cod", "fish sauce", "shrimp", "prawn", "crab", "lobster", "shrimp paste", "oyster sauce", "conch", "mussels"}
	dairyWords   = []string{"milk", "butter", "cheese", "mozzarella", "parmesan", "cheddar", "cream", "sour cream", "yogurt", "yoghurt", "ghee", "paneer"}
	eggWords     = []string{"egg", "eggs", "mayonnaise"}
	honeyWords   = []string{"honey"}
	// Ingredients that often hide animal rennet or wheat; a claim that relies
	// on them needs a supplier specification.
	rennetWords        = []string{"parmesan", "parmigiano", "pecorino", "grana padano"}
	hiddenGlutenWords  = []string{"all purpose seasoning", "all-purpose seasoning", "seasoning powder", "maggi", "stock cube", "bouillon", "soy sauce", "breadcrumbs"}
	plantMilkOverrides = []string{"coconut milk", "almond milk", "soy milk", "oat milk", "coconut cream", "peanut butter", "cocoa butter"}
)

// proteinWords are the costly proteins sold by weight.
var proteinWords = []string{"fish", "snapper", "red fish", "kingfish", "carite", "salmon", "tuna", "turkey", "chicken", "beef", "pork",
	"lamb", "goat", "mutton", "shrimp", "prawn", "duck", "ham", "minced beef", "minced pork"}

// fishSpecies are words that name a species (a "whole fish" without one is unspecified).
var fishSpecies = []string{"snapper", "red fish", "redfish", "kingfish", "carite", "grouper", "mahi", "dolphin", "tilapia", "salmon",
	"tuna", "cod", "mackerel", "jack", "bonito", "shark", "flying fish", "flyingfish", "salt fish", "saltfish", "sea bass", "bass", "trout"}

// liquidWords are liquids, for which "oz" is ambiguous (weight or fluid ounces).
var liquidWords = []string{"milk", "coconut milk", "cream", "water", "stock", "broth", "juice", "sauce", "oil", "vinegar", "wine", "syrup"}

// producePieceWords are produce items whose size varies (counts need a weight to cost).
var producePieceWords = []string{"eggplant", "eggplants", "baigan", "melongene", "tomato", "tomatoes", "sweet potato", "potato", "potatoes",
	"pumpkin", "cabbage", "cauliflower", "pineapple", "breadfruit", "cassava", "dasheen", "eddoes", "yam", "squash", "christophene"}

// methodLexicon: ingredients cooks often use in a method without listing
// them. A hit with no matching listed ingredient is reported.
var methodLexicon = []string{"salt", "pepper", "black pepper", "olive oil", "oil", "butter", "sugar", "flour", "garlic", "onion", "lemon",
	"lime", "stock", "wine", "vinegar", "wood chips", "woodchips", "foil", "tin foil", "parchment", "cornstarch", "honey", "cinnamon",
	"thyme", "chives", "shado beni", "culantro", "cilantro", "parsley", "ginger", "tomatoes", "canned tomatoes", "egg", "eggs", "milk",
	"cream", "cheese", "breadcrumbs"}

// consumables: non-food items that still cost money.
var consumables = []string{"wood chips", "woodchips", "foil", "tin foil", "parchment", "parchment paper", "paper bag", "brown paper bag",
	"cling film", "skewers", "twine", "banana leaf", "fig leaves"}

// variantQualifiers distinguish ingredient variants that change cost,
// allergens or the dish (olive oil vs coconut oil, canned vs fresh tomatoes).
var variantQualifiers = []string{"olive", "coconut", "vegetable", "canola", "sesame", "peanut", "canned", "tinned", "dried", "ground",
	"frozen", "smoked", "salted", "unsalted", "brown", "white", "whole", "skim"}

// equipmentWords are recognised kitchen equipment.
var equipmentWords = []string{"skillet", "frying pan", "saucepan", "pot", "baking sheet", "baking sheets", "baking dish", "oven", "broiler",
	"grill", "steamer", "tortilla press", "pastelle press", "roasting pan", "rack", "cake rack", "thermometer", "tongs", "wooden spoon",
	"bowl", "mixing bowl", "blender", "food processor", "mortar", "stove", "kitchen towel", "foil", "smoker", "dutch oven", "wok"}

// injectionPatterns are instructions aimed at a language model, which have
// no place in a recipe.
var injectionPatterns = []string{"ignore previous", "ignore all previous", "ignore the above", "disregard previous", "disregard the above",
	"system prompt", "you are now", "act as", "new instructions", "assistant:", "system:", "<script", "jailbreak",
	"do not tell", "reveal your", "override", "approve this recipe", "set the price", "mark as approved", "ignore your instructions"}

func containsWord(text, phrase string) bool {
	text, phrase = " "+norm(text)+" ", " "+norm(phrase)+" "
	return strings.Contains(text, phrase)
}

// norm lower-cases and reduces punctuation to spaces.
func norm(s string) string {
	s = strings.ToLower(s)
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == ' ', r == '-':
			return r
		case r == '\'' || r == '’':
			return -1
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// singular is a rough plural strip for matching words.
func singular(w string) string {
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "oes") && len(w) > 4:
		return w[:len(w)-2]
	case strings.HasSuffix(w, "ves") && len(w) > 4:
		return w[:len(w)-3] + "f"
	case strings.HasSuffix(w, "ss"):
		return w
	case strings.HasSuffix(w, "s") && len(w) > 3:
		return w[:len(w)-1]
	}
	return w
}

func anyWord(text string, words []string) (string, bool) {
	best := ""
	for _, w := range words {
		if containsWord(text, w) && len(w) > len(best) {
			best = w
		}
	}
	return best, best != ""
}

// IsConsumable reports whether an ingredient name is a production consumable
// (wood chips, foil, a paper bag) rather than food.
func IsConsumable(name string) bool {
	_, ok := anyWord(name, consumables)
	return ok
}
