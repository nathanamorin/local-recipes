package recipes

import (
	"errors"
	"math"
	"testing"
)

func TestStockUnitConversion(t *testing.T) {
	db := newTestDB(t)
	const u = "alice"
	flour, _ := FindOrCreateIngredient(db, u, "flour", "", "")
	eggs, _ := FindOrCreateIngredient(db, u, "eggs", "", "")
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.01 }

	SetStock(db, u, flour.ID, 1000, "g")
	// Adjusting in another compatible unit converts, keeps the item's unit.
	s, err := AdjustStock(db, u, flour.ID, -0.5, "kg")
	if err != nil || s.Unit != "g" || !near(s.QuantityOnHand, 500) {
		t.Fatalf("kg adjust: %+v %v", s, err)
	}
	// Incompatible units are rejected instead of relabeling.
	if _, err := AdjustStock(db, u, flour.ID, -2, "cup"); !errors.Is(err, ErrIncompatibleUnit) {
		t.Fatalf("cup vs g: got %v", err)
	}
	// Dozen <-> count.
	SetStock(db, u, eggs.ID, 3, "count")
	if s, _ := AdjustStock(db, u, eggs.ID, 1, "dozen"); !near(s.QuantityOnHand, 15) {
		t.Fatalf("dozen: %+v", s)
	}
	// Change unit: compatible converts quantity + threshold.
	SetLowStockThreshold(db, u, flour.ID, 200)
	ch, err := ChangeIngredientUnit(db, u, flour.ID, "lb", nil, nil, false)
	if err != nil || !ch.Converted || !near(*ch.Quantity, 1.1023) || !near(*ch.Threshold, 0.4409) {
		t.Fatalf("g->lb: %+v %v", ch, err)
	}
	// Incompatible: dry run previews, real change needs a quantity.
	if p, err := ChangeIngredientUnit(db, u, flour.ID, "cup", nil, nil, true); err != nil || p.Converted {
		t.Fatalf("dry run: %+v %v", p, err)
	}
	if _, err := ChangeIngredientUnit(db, u, flour.ID, "cup", nil, nil, false); !errors.Is(err, ErrIncompatibleUnit) {
		t.Fatalf("lb->cup without quantity: %v", err)
	}
	q := 4.0
	if ch, err := ChangeIngredientUnit(db, u, flour.ID, "cup", &q, nil, false); err != nil || *ch.Quantity != 4 {
		t.Fatalf("lb->cup with quantity: %+v %v", ch, err)
	}
	// Cooking now converts recipe amounts into the new unit.
	r, _ := CreateRecipe(db, u, RecipeInput{Title: "Bread", BodyMarkdown: "x", Ingredients: []IngredientInput{{Name: "flour", Quantity: 8, Unit: "tbsp"}}})
	res, err := CookRecipe(db, u, r.ID, 0, false)
	if err != nil || len(res.Changes) != 1 || !near(res.Changes[0].Quantity, 0.5) || res.Changes[0].Unit != "cup" {
		t.Fatalf("cook after unit change: %+v %v", res, err)
	}
	// Another user's ingredient can't be stocked.
	if _, err := SetStock(db, "mallory", flour.ID, 1, "g"); err == nil {
		t.Fatal("cross-user stock write should fail")
	}
}
