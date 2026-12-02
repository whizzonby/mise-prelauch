package costing

import (
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"
	"testing"

	"mise.tt/api/internal/culinaryintel/extract"
	"mise.tt/api/internal/platform/qty"
)

// The cost plan workbook (brief §25) is reproduced from its explicit
// assumptions through the authoritative engine. Its prices are indicative
// test data only; nothing here is written anywhere.

type identity struct{}

func (identity) Convert(_ string, a qty.Q, from, to string) (qty.Q, bool, error) {
	if from == to {
		return a, false, nil
	}
	return qty.Q{}, false, ErrNoConversion
}

type workbook struct {
	sheets   map[string]map[int]map[string]string
	recipes  []string
	role     map[string]string
	servings map[string]int
}

func loadWorkbook(t *testing.T) *workbook {
	t.Helper()
	b, err := os.ReadFile("../testdata/mise-subscription-cost-plan.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	mt, err := extract.Sniff(b)
	if err != nil || mt != extract.MediaXLSX {
		t.Fatalf("sniff %q %v", mt, err)
	}
	d, err := extract.Read(mt, b)
	if err != nil {
		t.Fatal(err)
	}
	w := &workbook{sheets: map[string]map[int]map[string]string{}, role: map[string]string{}, servings: map[string]int{}}
	for _, s := range d.Sheets {
		rows := map[int]map[string]string{}
		for _, r := range s.Rows {
			rows[r.Number] = r.Cells
		}
		w.sheets[s.Name] = rows
	}
	for n := 2; n <= 8; n++ {
		r := w.sheets["Recipes"][n]
		w.recipes = append(w.recipes, r["A"])
		w.role[r["A"]] = r["B"]
		w.servings[r["A"]], _ = strconv.Atoi(r["D"])
	}
	return w
}

func (w *workbook) num(sheet, cell string) float64 {
	col := strings.TrimRight(cell, "0123456789")
	row, _ := strconv.Atoi(cell[len(col):])
	v, err := strconv.ParseFloat(w.sheets[sheet][row][col], 64)
	if err != nil {
		panic(sheet + "!" + cell + ": " + w.sheets[sheet][row][col])
	}
	return v
}

func dec(t *testing.T, s string) qty.Q {
	t.Helper()
	v, err := qty.Parse(s)
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return v
}

func cents(t *testing.T, s string) int64 {
	t.Helper()
	v := dec(t, s)
	c := v.Mul(qty.Int(100))
	if c.Round(0).Cmp(c) != 0 {
		t.Fatalf("price %s is not a whole number of cents", s)
	}
	f, _ := c.Rat().Float64()
	return int64(math.Round(f))
}

// cost costs every workbook recipe with the given policy; the house curry
// paste ("Red curry paste (house)", priced per batch from the sub-recipe) is
// a sub-recipe use of half a batch, as the workbook's note says.
func (w *workbook) cost(t *testing.T, pol CostPolicy) map[string]*Result {
	out := map[string]*Result{}
	lines := map[string][]Line{}
	subs := map[string][]SubUse{}
	for n := 2; n <= 89; n++ {
		r := w.sheets["Lines"][n]
		if r == nil {
			continue
		}
		name, ing := r["A"], r["B"]
		if ing == "Red curry paste (house)" {
			subs[name] = append(subs[name], SubUse{Name: "Red Curry Paste", Quantity: dec(t, r["C"]), Unit: "batch"})
			continue
		}
		q := dec(t, r["C"])
		lines[name] = append(lines[name], Line{Key: ing, Name: ing, Quantity: &q, Unit: r["D"],
			Price: &Price{Source: "market_estimate", AmountMinor: cents(t, r["E"]), Currency: "TTD", PerQuantity: qty.Int(1), Unit: r["D"], Retail: true}})
	}
	for _, name := range w.recipes { // sub-recipe first (row 2)
		y := w.servings[name]
		in := Input{Name: name, YieldServings: &y, Lines: lines[name], Policy: pol}
		for _, s := range subs[name] {
			s.Sub = out["Red Curry Paste (sub-recipe, 1 batch ~1 cup)"]
			in.Subs = append(in.Subs, s)
		}
		out[name] = Cost(in, identity{})
	}
	return out
}

func near(t *testing.T, label string, got *big.Rat, wantMajor float64) {
	t.Helper()
	g, _ := got.Float64()
	if math.Abs(g/100-wantMajor) > 1e-6 {
		t.Errorf("%s = %.9f, workbook %.9f", label, g/100, wantMajor)
	}
}

func TestWorkbookRecipeCostsMatch(t *testing.T) {
	w := loadWorkbook(t)
	retail := w.cost(t, CostPolicy{})
	for i, name := range w.recipes {
		r := retail[name]
		if !r.Complete && i > 0 {
			t.Errorf("%s incomplete: %v", name, r.Gaps)
		}
		near(t, name+" batch", r.Batch(), w.num("Recipes", "E"+strconv.Itoa(i+2)))
		near(t, name+" per serving", r.PerServing(), w.num("Recipes", "F"+strconv.Itoa(i+2)))
	}
	// Landed: the workbook's 15% buying discount and 8% waste, on retail
	// estimates (every workbook price is a retail market estimate).
	pol := CostPolicy{RetailDiscountBps: i64(1500), WasteAllowanceBps: i64(800)}
	landed := w.cost(t, pol)
	for i, name := range w.recipes {
		near(t, name+" landed per serving", landed[name].PerServing(), w.num("Recipes", "G"+strconv.Itoa(i+2)))
	}
}

func i64(v int64) *int64 { return &v }

// The headline figures of brief §25.
func TestWorkbookHeadlineFigures(t *testing.T) {
	w := loadWorkbook(t)
	avg := func(res map[string]*Result, role string) *big.Rat {
		sum, n := new(big.Rat), int64(0)
		for _, name := range w.recipes {
			if w.role[name] == role {
				sum.Add(sum, res[name].PerServing())
				n++
			}
		}
		return sum.Quo(sum, big.NewRat(n, 1))
	}
	retail := w.cost(t, CostPolicy{})
	mainRetail := avg(retail, "Main")
	mealRetail := new(big.Rat).Add(mainRetail, avg(retail, "Side"))
	near(t, "average main (retail)", mainRetail, w.num("Plans", "B3"))
	near(t, "main + side (retail)", mealRetail, w.num("Plans", "B5"))
	if Minor(mainRetail) != 3685 || Minor(mealRetail) != 4887 {
		t.Errorf("rounded: main %d, meal %d cents; want 3685 and 4887", Minor(mainRetail), Minor(mealRetail))
	}
	landed := w.cost(t, CostPolicy{RetailDiscountBps: i64(1500), WasteAllowanceBps: i64(800)})
	meal := new(big.Rat).Add(avg(landed, "Main"), avg(landed, "Side"))
	near(t, "landed standard meal", meal, w.num("Plans", "B8"))
	t.Logf("average main (retail) %s, main + side %s, landed standard meal %s (TT$, exact to 6 places)",
		new(big.Rat).Quo(mainRetail, big.NewRat(100, 1)).FloatString(6), new(big.Rat).Quo(mealRetail, big.NewRat(100, 1)).FloatString(6),
		new(big.Rat).Quo(meal, big.NewRat(100, 1)).FloatString(6))
	if Minor(meal) != 4487 {
		t.Errorf("landed meal %d cents, want 4487", Minor(meal))
	}
	// Base price: (landed + packaging) ÷ 42%, as a test-scenario policy.
	pol := Policy{Name: "Cost plan workbook (test scenario)", Status: "draft", TestScenario: true, VATTreatment: "excluded",
		TargetFoodPackagingBps: i64(4200), PackagingMinor: i64(500), PriceRoundingMinor: i64(1)}
	c := Evaluate(CommercialInput{FoodCost: meal, Policy: pol})
	rec := c.Recommendations[0]
	if rec.Basis != "target_food_packaging" || rec.ExactMinor == nil || *rec.ExactMinor != 11873 {
		t.Fatalf("base price recommendation = %+v", rec)
	}
	exact := new(big.Rat).Quo(new(big.Rat).Add(meal, big.NewRat(500, 1)), big.NewRat(42, 100))
	near(t, "base price per meal", exact, w.num("Plans", "B11"))
	t.Logf("base price per meal TT$%s (recommendation %d cents)", new(big.Rat).Quo(exact, big.NewRat(100, 1)).FloatString(6), *rec.ExactMinor)
	// The test scenario leaves labour, delivery allocation and payment fees
	// unconfigured: contribution is an upper bound, not profit.
	if c.CoverageComplete || !c.ContributionIsCeiling {
		t.Errorf("coverage should be incomplete: %+v", c.Missing)
	}
	for _, want := range []string{"Direct labour", "Delivery allocation", "Payment processing"} {
		if !strings.Contains(strings.Join(c.Missing, "|"), want) {
			t.Errorf("missing list %v lacks %s", c.Missing, want)
		}
	}

	// Plans: price per meal = ROUND(base × factor × (1 − discount) / 5) × 5.
	type planRow struct {
		row                       int
		factorBps, discountBps    int64
		packaging, drops, fee     int64
		meals                     int64
	}
	rows := []planRow{{18, 10000, 0, 500, 1, 3500, 4}, {19, 10000, 800, 500, 1, 0, 11}, {20, 10000, 1200, 300, 2, 0, 20},
		{21, 10000, 1500, 300, 2, 0, 30}, {22, 13000, 500, 500, 1, 0, 10}, {23, 6000, 500, 400, 1, 3500, 5}, {24, 11000, 800, 500, 1, 0, 10}}
	for _, r := range rows {
		rs := strconv.Itoa(r.row)
		price := TierPrice(exact, r.factorBps, r.discountBps, 500)
		if float64(price)/100 != w.num("Plans", "D"+rs) {
			t.Errorf("plan row %d price %d, workbook %v", r.row, price, w.num("Plans", "D"+rs))
		}
		res := CostPlan(PlanInput{Name: w.sheets["Plans"][r.row]["A"], Meals: r.meals, PricePerMealMinor: &price, DeliveryFeeMinor: r.fee,
			Drops: r.drops, DeliveryCostPerDropMinor: i64(3500), BoxCostPerDropMinor: i64(2000), PackagingPerMealMinor: &r.packaging,
			FoodCostFactorBps: r.factorBps, Mix: []MixItem{MixFromExact("Standard meal (workbook average)", meal, 1)}})
		mix := res.Weeks[0]
		if math.Abs(float64(mix.ContributionMinor)/100-w.num("Plans", "N"+rs)) > 0.006 {
			t.Errorf("%s contribution %d, workbook %v", res.Name, mix.ContributionMinor, w.num("Plans", "N"+rs))
		}
		if math.Abs(float64(*mix.ContributionBps)/10000-w.num("Plans", "P"+rs)) > 0.00006 {
			t.Errorf("%s contribution %% %d bps, workbook %v", res.Name, *mix.ContributionBps, w.num("Plans", "P"+rs))
		}
		if math.Abs(float64(*mix.FoodPackagingOfMealRevenueBps)/10000-w.num("Plans", "O"+rs)) > 0.00006 {
			t.Errorf("%s COGS %% %d bps, workbook %v", res.Name, *mix.FoodPackagingOfMealRevenueBps, w.num("Plans", "O"+rs))
		}
		t.Logf("%-13s TT$%d/meal  weekly TT$%d  contribution TT$%.2f (%.2f%% of net sales)  food+packaging %.2f%% of meal revenue",
			res.Name, price/100, res.WeeklyPriceMinor/100, float64(mix.ContributionMinor)/100, float64(*mix.ContributionBps)/100, float64(*mix.FoodPackagingOfMealRevenueBps)/100)
		// Weekly billing: four- and five-week months, never ×4.33.
		weekly := res.WeeklyPriceMinor + r.fee
		if res.FourWeekMonthMinor != 4*weekly || res.FiveWeekMonthMinor != 5*weekly {
			t.Errorf("%s monthly figures", res.Name)
		}
		if !res.ContributionIsCeiling {
			t.Errorf("%s: payment fees and labour are not configured, contribution must be flagged as an upper bound", res.Name)
		}
	}
}

// Discrepancies in the workbook are measured, not "fixed" (brief §25).
func TestWorkbookDiscrepanciesAreQuantified(t *testing.T) {
	w := loadWorkbook(t)
	// Butter: 2 tbsp is 0.0625 lb in Smoked Fish and 0.125 lb in Pastelles.
	var fish, pastelles string
	for n := 2; n <= 89; n++ {
		r := w.sheets["Lines"][n]
		if r["B"] == "Butter" && r["A"] == "Smoked Whole Fish" {
			fish = r["C"]
		}
		if r["B"] == "Butter" && r["A"] == "Trini Beef and Pork Pastelles" {
			pastelles = r["C"]
		}
	}
	if fish != "0.0625" || pastelles != "0.125" {
		t.Fatalf("butter quantities %s / %s", fish, pastelles)
	}
	over := dec(t, pastelles).Sub(dec(t, fish)).Mul(qty.MustParse("58.95"))
	if over.Round(2).String() != "3.684" && over.Format(2) != "3.68" {
		t.Errorf("butter overstatement %s", over.Format(4))
	}
	// Two denominators: COGS % uses meal revenue, contribution % adds the
	// delivery fee (Basic: 480 vs 515).
	if w.num("Plans", "E18") == w.num("Plans", "E18")+w.num("Plans", "G18") {
		t.Error("expected different denominators on Basic")
	}
	// 4.33 weeks per month.
	if w.num("Plans", "B14") != 4.33 {
		t.Error("workbook weeks per month changed")
	}
}

func TestDiscountIsNeverAppliedTwice(t *testing.T) {
	q := qty.Int(1)
	y := 1
	pol := CostPolicy{RetailDiscountBps: i64(1500)}
	cost := func(p Price) int64 {
		r := Cost(Input{Name: "x", YieldServings: &y, Lines: []Line{{Key: "k", Name: "k", Quantity: &q, Unit: "kg", Price: &p}}, Policy: pol}, identity{})
		return *r.Lines[0].CostMinor
	}
	retail := cost(Price{AmountMinor: 1000, PerQuantity: qty.Int(1), Unit: "kg", Retail: true})
	discounted := cost(Price{AmountMinor: 1000, PerQuantity: qty.Int(1), Unit: "kg", Retail: true, DiscountIncluded: true})
	quote := cost(Price{AmountMinor: 1000, PerQuantity: qty.Int(1), Unit: "kg", Source: "quotation"})
	if retail != 850 || discounted != 1000 || quote != 1000 {
		t.Errorf("retail %d (want 850), already discounted %d (want 1000), supplier quote %d (want 1000)", retail, discounted, quote)
	}
}

func TestTrimYieldAndWasteAllowanceDoNotStack(t *testing.T) {
	y := 1
	q := qty.Int(1)
	pct := qty.Int(80)
	pol := CostPolicy{WasteAllowanceBps: i64(800)}
	p := &Price{AmountMinor: 1000, PerQuantity: qty.Int(1), Unit: "kg"}
	r := Cost(Input{Name: "x", YieldServings: &y, Policy: pol, Lines: []Line{
		{Key: "fish", Name: "Fish (80% usable)", Quantity: &q, Unit: "kg", YieldPercent: &pct, Price: p},
		{Key: "rice", Name: "Rice", Quantity: &q, Unit: "kg", Price: p},
	}}, identity{})
	if *r.Lines[0].CostMinor != 1250 || *r.Lines[0].PurchaseQuantity != "1.25" {
		t.Errorf("trimmed line cost %d purchase %s; want 1250 and 1.25 (no waste uplift on top)", *r.Lines[0].CostMinor, *r.Lines[0].PurchaseQuantity)
	}
	if *r.Lines[1].CostMinor != 1080 {
		t.Errorf("untrimmed line cost %d; want 1080 (8%% waste allowance)", *r.Lines[1].CostMinor)
	}
	if strings.Join(r.Lines[0].Factors, ",") != "trim_yield 80%" {
		t.Errorf("factors %v", r.Lines[0].Factors)
	}
}

func TestMissingPriceAndYieldAreNeverZero(t *testing.T) {
	q := qty.Int(2)
	r := Cost(Input{Name: "x", Lines: []Line{{Key: "a", Name: "Saffron", Quantity: &q, Unit: "g"}}}, identity{})
	if r.Complete || r.PerServingMinor != nil || r.Lines[0].CostMinor != nil || r.Lines[0].Status != "no_price" {
		t.Errorf("incomplete costing reported as %+v", r)
	}
	c := Evaluate(CommercialInput{FoodCost: nil, Policy: Policy{TargetFoodCostBps: i64(3000)}})
	if c.ContributionMinor != nil || c.SellingPriceMinor != nil || c.CoverageComplete {
		t.Errorf("no food cost must give no price and no contribution: %+v", c)
	}
}

func TestSubRecipeShareNeedsAYield(t *testing.T) {
	y := 4
	paste := Cost(Input{Name: "Paste", Lines: nil}, identity{})
	parent := Cost(Input{Name: "Curry", YieldServings: &y, Subs: []SubUse{{Name: "Paste", Quantity: qty.Int(4), Unit: "oz", Sub: paste}}}, identity{})
	if parent.Complete || parent.Subs[0].Status != "no_sub_yield" {
		t.Errorf("sub without yield: %+v", parent.Subs[0])
	}
}

func TestContributionUsesOneDenominatorAndVAT(t *testing.T) {
	food := big.NewRat(4000, 1)
	pol := Policy{VATTreatment: "included", VATBps: i64(1250), PackagingMinor: i64(500), LabourMinor: i64(800),
		DeliveryAllocationMinor: i64(700), PaymentFeeBps: i64(300), PaymentFeeFixedMinor: i64(0)}
	price := int64(11250)
	c := Evaluate(CommercialInput{FoodCost: food, SellingPriceMinor: &price, Policy: pol})
	// net = 11250 / 1.125 = 10000; fee = 3% of 11250 = 337.5; costs = 4000+500+800+700+337.5 = 6337.5
	if *c.NetSalesMinor != 10000 || *c.ContributionMinor != 3663 || *c.ContributionBps != 3663 {
		t.Errorf("net %d contribution %d (%d bps)", *c.NetSalesMinor, *c.ContributionMinor, *c.ContributionBps)
	}
	if !c.CoverageComplete || c.ContributionIsCeiling {
		t.Errorf("all direct costs configured: %v", c.Missing)
	}
	if *c.FoodCostBps != 4000 || *c.GrossMarginMinor != 4700 {
		t.Errorf("food %d bps, gross margin %d", *c.FoodCostBps, *c.GrossMarginMinor)
	}
}

func TestCategoryNeverOnCostAlone(t *testing.T) {
	cost := int64(3000)
	f := Classify("basic", "Basic", "approved", Criteria{MaxFoodCostPerPortionMinor: i64(3500)}, Subject{FoodCostPerPortionMinor: &cost})
	if f.Status != "insufficient_data" {
		t.Errorf("cost-only criteria gave %s", f.Status)
	}
	school := Criteria{MaxFoodCostPerPortionMinor: i64(2500), PortionFactorBps: i64(6000), ExcludedAllergens: []string{"peanuts", "tree-nuts"}}
	f = Classify("school", "School lunch", "approved", school, Subject{FoodCostPerPortionMinor: &cost, PotentialAllergens: []string{"peanuts", "fish"}})
	if f.Status != "ineligible" {
		t.Errorf("peanut recipe for school lunch: %s %+v", f.Status, f.Reasons)
	}
	f = Classify("school", "School lunch", "approved", school, Subject{FoodCostPerPortionMinor: &cost, PotentialAllergens: []string{"milk"}})
	if f.Status != "conditional" {
		t.Errorf("nut-free wording must stay conditional until approved: %s", f.Status)
	}
}
