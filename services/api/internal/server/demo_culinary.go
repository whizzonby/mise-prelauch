package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"mise.tt/api/internal/culinary"
	"mise.tt/api/internal/culinaryintel"
	"mise.tt/api/internal/culinaryintel/costing"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/config"
)

// DemoCulinary reports what SeedDemoCulinary loaded.
type DemoCulinary struct {
	Ingredients int
	Estimates   int
	Batch       string
	Policy      string
	Categories  int
}

// workbookPrice is one row of the cost plan workbook's Prices sheet: an
// indicative December 2026 retail price, never an approved one.
type workbookPrice struct {
	name, category, base, unit string
	perQty                     string
	cents                      int64
	basis                      string
	aliases                    []string
}

// The workbook's Prices sheet, with each price's unit mapped to a catalogue
// unit. "Sea salt allowance", "Wood chips + foil" and "Red curry paste
// (house)" are allowances or a sub-recipe, not ingredients, and are left out.
var workbookPrices = []workbookPrice{
	{"Tomatoes", "produce", "g", "lb", "1", 1200, "Market $9-15/lb (POS Central Mkt; TriniTrolley $15)", nil},
	{"Melongene (baigan)", "produce", "g", "lb", "1", 800, "Market $5/lb; online $13/lb", []string{"Eggplant", "Baigan"}},
	{"Onion", "produce", "piece", "piece", "1", 300, "Imported, ~0.4 lb each at ~$7.50/lb", []string{"Onions", "Yellow onion"}},
	{"Garlic", "produce", "clove", "clove", "1", 35, "~$30/lb, ~5 g per clove", nil},
	{"Sweet potato", "produce", "g", "lb", "1", 800, "Market $6-8/lb; online $12/lb", nil},
	{"Bell pepper", "produce", "piece", "piece", "1", 700, "~$18/lb, ~0.4 lb each", []string{"Red bell pepper", "Orange bell pepper", "Yellow bell pepper"}},
	{"Hot red chilli", "produce", "piece", "piece", "1", 100, "Pepper bags ~$14", []string{"Red chilies"}},
	{"Lemongrass", "produce", "stalk", "stalk", "1", 200, "Market bundle", nil},
	{"Ginger, fresh", "produce", "ml", "tbsp", "1", 45, "Market ~$40/lb", []string{"Fresh ginger", "Grated ginger"}},
	{"Turmeric, fresh", "produce", "ml", "tbsp", "1", 40, "Market estimate", []string{"Fresh turmeric"}},
	{"Lime", "produce", "piece", "piece", "1", 150, "Market estimate", nil},
	{"Lemon", "produce", "piece", "piece", "1", 300, "Mostly imported", []string{"Lemons"}},
	{"Chive", "herbs_spices", "bunch", "bunch", "1", 1000, "Market bundle", nil},
	{"Basil, fresh", "herbs_spices", "bunch", "bunch", "1", 1000, "Herb bunch ~$5-10", []string{"Fresh basil"}},
	{"Thyme, fresh", "herbs_spices", "ml", "tbsp", "1", 150, "Herb bunch", []string{"Fresh thyme leaves"}},
	{"Parsley, fresh", "herbs_spices", "bunch", "bunch", "1", 800, "Herb bunch", []string{"Fresh chopped parsley"}},
	{"Celery", "produce", "stalk", "stalk", "1", 350, "Imported heads", nil},
	{"Carrot", "produce", "piece", "piece", "1", 250, "~$12/lb", []string{"Carrots"}},
	{"Orange", "produce", "piece", "piece", "1", 300, "Local, seasonal", []string{"Oranges"}},
	{"Oyster mushrooms", "produce", "g", "lb", "1", 5000, "T&T mushrooms TT$33-55/lb retail", nil},
	{"Fig (banana) leaves", "other", "piece", "piece", "1", 125, "Market bundle", []string{"Fig leaves"}},
	{"Whole fish (red fish/snapper)", "seafood", "g", "lb", "1", 3500, "Red fish $20-35/lb; kingfish/carite $50 in Lent", nil},
	{"Whole turkey (frozen, bone-in)", "poultry", "g", "lb", "1", 3200, "CAD bone-in $24-28/lb (2017-19), inflated", []string{"Whole turkey"}},
	{"Minced beef", "meat", "g", "lb", "1", 3800, "CAD $24-39/lb (2019), inflated", nil},
	{"Minced pork", "meat", "g", "lb", "1", 3200, "CAD $23/lb (2019), inflated", nil},
	{"Eggs", "eggs", "piece", "piece", "1", 250, "$26-35 per dozen", nil},
	{"Butter", "dairy", "g", "lb", "1", 5895, "Anchor salted 454 g $58.95", []string{"Melted butter"}},
	{"Mozzarella (block)", "dairy", "g", "lb", "1", 8000, "Shredded 8 oz $47-53; block cheaper", []string{"Mozzarella cheese"}},
	{"Cheddar", "dairy", "g", "lb", "1", 3200, "NZ/Kerrygold $29-35/lb", []string{"Cheddar cheese"}},
	{"Parmesan, grated", "dairy", "ml", "cup", "1", 1930, "Mainland 200 g $38.61", []string{"Grated Parmesan"}},
	{"Whole milk", "dairy", "ml", "tbsp", "1", 21, "~$14/L", nil},
	{"Sour cream", "dairy", "ml", "cup", "1", 1500, "~$30 per 16 oz", nil},
	{"Coconut oil", "oils_fats", "ml", "tbsp", "1", 90, "~$60/L", nil},
	{"Vegetable/canola oil", "oils_fats", "ml", "cup", "1", 830, "~$35/L", []string{"Vegetable oil", "Canola oil", "Oil"}},
	{"Olive oil", "oils_fats", "ml", "tbsp", "1", 135, "~$90/L", nil},
	{"All-purpose flour", "baking", "ml", "cup", "1", 145, "~$12/kg", nil},
	{"Breadcrumbs", "baking", "ml", "cup", "1", 650, "~$25 per 425 g", nil},
	{"Sugar", "baking", "ml", "tbsp", "1", 12, "~$8/kg", []string{"Granulated sugar", "Brown sugar", "White sugar"}},
	{"Peanut butter", "condiments", "ml", "tbsp", "1", 100, "Jar estimate", nil},
	{"Coconut milk", "packaged", "can", "can", "1", 1800, "Imported 14 oz can", nil},
	{"Fish sauce", "condiments", "ml", "tbsp", "1", 65, "~$30 per 700 ml", nil},
	{"Thai basil", "herbs_spices", "ml", "cup", "1", 2000, "Specialty grower", []string{"Thai basil leaves"}},
	{"Maggi all-purpose seasoning", "condiments", "ml", "tbsp", "1", 80, "~$20 per 200 g", []string{"Maggi All Purpose Seasoning", "All purpose seasoning powder"}},
	{"Mustard (prepared)", "condiments", "ml", "cup", "1", 1500, "~$25 per 400 g", []string{"Mustard"}},
	{"Green seasoning", "condiments", "ml", "tbsp", "1", 80, "Bottled", nil},
	{"Jerk seasoning", "condiments", "ml", "tbsp", "1", 80, "Bottled", nil},
	{"Pepper sauce", "condiments", "ml", "tbsp", "1", 100, "Bottled", []string{"Scotch bonnet pepper sauce"}},
	{"Ketchup", "condiments", "ml", "cup", "1", 600, "Bottled", nil},
	{"Raisins", "packaged", "ml", "cup", "1", 1000, "Christmas staple ~$30/lb", nil},
	{"Capers", "condiments", "ml", "cup", "1", 3600, "Imported jars", nil},
	{"Pimento olives", "condiments", "ml", "cup", "1", 2000, "Imported jars", nil},
	{"Corn flour (Promasa)", "grains", "ml", "cup", "1", 300, "CAD 1 kg $18-21 (2017), inflated", []string{"Corn flour"}},
	{"Chickpeas, canned", "legumes", "can", "can", "1", 900, "Canned (size not stated)", []string{"Chick peas", "Channa"}},
	{"Black pepper", "herbs_spices", "ml", "tsp", "1", 35, "Packaged spices, avg (per tsp)", nil},
	{"Cumin, ground", "herbs_spices", "ml", "tbsp", "1", 100, "Packaged spices, avg (per tbsp)", []string{"Geera"}},
	{"Paprika", "herbs_spices", "ml", "tbsp", "1", 100, "Packaged spices, avg (per tbsp)", nil},
	{"Brown paper bag", "other", "piece", "piece", "1", 200, "Consumable", nil},
}

// SeedDemoCulinary loads local demo data for culinary intelligence: the
// workbook's ingredients and indicative prices as UNVERIFIED demo market
// estimates, its assumptions as a TEST-SCENARIO pricing policy, test-scenario
// category criteria, and the supplied recipe document as a submission from
// the given staff account. Nothing is approved. Local only; idempotent for
// ingredients and estimates.
func SeedDemoCulinary(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, email string) (*DemoCulinary, error) {
	if cfg.Env != "local" {
		return nil, errors.New("the culinary demo is only allowed when MISE_ENV=local")
	}
	if cfg.RecipeDocumentDir == "" {
		return nil, errors.New("set RECIPE_DOCUMENT_DIR to a private directory first")
	}
	var userID string
	if err := pool.QueryRow(ctx, `SELECT u.id FROM users u WHERE lower(u.email) = lower($1)`, email).Scan(&userID); err != nil {
		return nil, fmt.Errorf("no staff account %s: %w", email, err)
	}
	p := &identity.Principal{UserID: userID}
	rows, err := pool.Query(ctx, `SELECT DISTINCT rp.permission_key FROM user_roles ur JOIN role_permissions rp ON rp.role_key = ur.role_key WHERE ur.user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		p.Permissions = append(p.Permissions, identity.Permission(k))
	}
	rows.Close()
	if !p.Can(identity.PermRecipeIntelSubmit) || !p.Can(identity.PermIngredientsManage) {
		return nil, errors.New("the account needs recipe_intel.submit and ingredients.manage (for example a super_admin or culinary_director)")
	}
	cul := culinary.NewService(pool)
	ci := culinaryintel.NewService(pool, cul)
	ci.Store = culinaryintel.FSStore{Dir: cfg.RecipeDocumentDir}
	out := &DemoCulinary{}
	today := time.Now().Format(time.DateOnly)
	for _, w := range workbookPrices {
		var id string
		err := pool.QueryRow(ctx, `SELECT id FROM ingredients WHERE lower(name) = lower($1)`, w.name).Scan(&id)
		if err != nil {
			name, cat, base := w.name, w.category, w.base
			aliases := w.aliases
			if aliases == nil {
				aliases = []string{}
			}
			ing, err := cul.CreateIngredient(ctx, userID, culinary.IngredientInput{Name: &name, Category: &cat, BaseUnit: &base, Aliases: &aliases})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", w.name, err)
			}
			id = ing.ID
			out.Ingredients++
		}
		var have bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM market_price_estimates WHERE ingredient_id = $1 AND origin = 'demo_fixture')`, id).Scan(&have); err != nil {
			return nil, err
		}
		if !have {
			retail := true
			if _, err := ci.RecordEstimate(ctx, p, culinaryintel.EstimateInput{IngredientID: id, AmountMinor: w.cents, PerQuantity: w.perQty, Unit: w.unit,
				Source: "Mise Subscription Cost Plan workbook (indicative Dec 2026 retail): " + w.basis, ObservedOn: today, Retail: &retail,
				Note: "Demo fixture: not a supplier quote and not approved."}, "demo_fixture"); err != nil {
				return nil, fmt.Errorf("%s estimate: %w", w.name, err)
			}
			out.Estimates++
		}
	}
	// The workbook's assumptions, as a test scenario (cannot be approved).
	var pol string
	if err := pool.QueryRow(ctx, `SELECT id FROM commercial_pricing_policies WHERE name = 'Cost plan workbook (test scenario)'`).Scan(&pol); err != nil {
		v := func(x int64) *int64 { return &x }
		rec, err := ci.CreatePolicy(ctx, p, culinaryintel.PolicyInput{Name: "Cost plan workbook (test scenario)", TestScenario: true,
			Description: "Workbook assumptions for analysis: 15% buying discount on retail estimates, 8% waste, 42% food + packaging target, TT$5 packaging, prices excl. VAT, rounded to TT$5. Labour, payment fees and delivery per portion are not in the workbook.",
			Policy: costing.Policy{VATTreatment: "excluded", TargetFoodPackagingBps: v(4200), PackagingMinor: v(500), WasteAllowanceBps: v(800), RetailDiscountBps: v(1500), PriceRoundingMinor: v(500)}})
		if err != nil {
			return nil, err
		}
		pol = rec.ID
	}
	out.Policy = pol
	type cat struct {
		key, label string
		c          costing.Criteria
		note       string
	}
	i := func(x int64) *int64 { return &x }
	cats := []cat{
		{"basic", "Basic", costing.Criteria{MaxSellingPriceMinor: i(12000), MaxKitchenPrepMinutes: i(60), RequiresPricedIngredients: true}, "Workbook: TT$120 per meal, chef's choice."},
		{"standard", "Standard", costing.Criteria{MaxSellingPriceMinor: i(11000), RequiresPricedIngredients: true}, "Workbook: TT$110 per meal."},
		{"family", "Family", costing.Criteria{MinBatchServings: i(4), MaxSellingPriceMinor: i(10500)}, "Workbook: family-style trays, TT$105 per meal."},
		{"corporate", "Corporate", costing.Criteria{MinBatchServings: i(10), MaxSellingPriceMinor: i(10000)}, "Workbook: office drops, TT$100 per meal."},
		{"fitness", "Fitness", costing.Criteria{PortionFactorBps: i(13000), RequiresVerifiedNutrition: true, MinProteinG: i(35)}, "Workbook: +30% protein portion, macros on label."},
		{"school_lunch", "School lunch", costing.Criteria{PortionFactorBps: i(6000), ExcludedAllergens: []string{"peanuts", "tree-nuts"}, MaxSellingPriceMinor: i(7000)}, "Workbook: child portion (~60%), nut-free."},
		{"dietary_needs", "Dietary needs", costing.Criteria{RequiredDiet: []string{"vegetarian"}, RequiresVerifiedNutrition: true}, "Workbook: vegetarian/vegan, gluten-free, diabetic-friendly."},
	}
	for _, c := range cats {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM commercial_category_criteria WHERE key = $1)`, c.key).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		if _, err := ci.SaveCriteria(ctx, p, "", culinaryintel.CriteriaInput{Key: c.key, Label: c.label, TestScenario: true, Criteria: c.c,
			Notes: c.note + " Test scenario derived from the cost plan workbook; not approved."}); err != nil {
			return nil, err
		}
		out.Categories++
	}
	b, err := ci.Submit(ctx, p, culinaryintel.SubmissionInput{Title: "Supplied recipe document (demo)",
		Files: []culinaryintel.Upload{{Name: "MISE RECIPES (TO BE COMPLETED).docx", Data: culinaryintel.FixtureRecipesDocx}}})
	if err != nil {
		return nil, err
	}
	out.Batch = strings.TrimSpace(b.Code)
	return out, nil
}
