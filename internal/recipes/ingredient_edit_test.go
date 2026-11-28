package recipes

import (
	"errors"
	"math"
	"testing"

	"gorm.io/gorm"
)

func TestUpdateAndRemoveIngredient(t *testing.T) {
	db := newTestDB(t)
	const u = "alice"
	str := func(s string) *string { return &s }

	r, _ := CreateRecipe(db, u, RecipeInput{Title: "Bread", BodyMarkdown: "x", Ingredients: []IngredientInput{{Name: "AP flour", Quantity: 500, Unit: "g"}}})
	ap, _ := FindIngredientByName(db, u, "AP flour")
	flour, _ := FindOrCreateIngredient(db, u, "flour", "pantry", "kg")
	SetStock(db, u, ap.ID, 500, "g")
	SetStock(db, u, flour.ID, 1, "kg")

	// Plain rename + category; case-only rename of itself is fine.
	got, err := UpdateIngredient(db, u, ap.ID, IngredientUpdate{Name: str("All-purpose flour"), Category: str("baking")})
	if err != nil || got.Name != "All-purpose flour" || got.Category != "baking" {
		t.Fatalf("rename: %+v %v", got, err)
	}
	if _, err := UpdateIngredient(db, u, ap.ID, IngredientUpdate{Name: str("ALL-PURPOSE FLOUR")}); err != nil {
		t.Fatalf("case-only rename: %v", err)
	}
	if _, err := UpdateIngredient(db, u, ap.ID, IngredientUpdate{Name: str("  ")}); err == nil {
		t.Fatal("empty name should fail")
	}

	// Renaming onto an existing name needs merge.
	var exists *ErrIngredientExists
	if _, err := UpdateIngredient(db, u, ap.ID, IngredientUpdate{Name: str("Flour")}); !errors.As(err, &exists) || exists.ID != flour.ID {
		t.Fatalf("rename onto existing: %v", err)
	}
	merged, err := UpdateIngredient(db, u, ap.ID, IngredientUpdate{Name: str("Flour"), Merge: true})
	if err != nil || merged.ID != flour.ID || merged.Stock == nil || math.Abs(merged.Stock.QuantityOnHand-1.5) > 0.001 || merged.Stock.Unit != "kg" {
		t.Fatalf("merge: %+v %v", merged, err)
	}
	if got, _ := GetRecipe(db, u, r.ID); got.Ingredients[0].IngredientID != flour.ID || got.Ingredients[0].Ingredient.Name != "flour" {
		t.Fatalf("recipe line not repointed: %+v", got.Ingredients[0])
	}
	if _, err := FindIngredientByName(db, u, "all-purpose flour"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("merged source should be gone")
	}

	// Merge with incompatible units is refused, nothing changes.
	milk, _ := FindOrCreateIngredient(db, u, "milk", "", "cup")
	SetStock(db, u, milk.ID, 2, "cup")
	if _, err := UpdateIngredient(db, u, milk.ID, IngredientUpdate{Name: str("flour"), Merge: true}); !errors.Is(err, ErrIncompatibleUnit) {
		t.Fatalf("incompatible merge: %v", err)
	}
	if m, err := FindIngredientByName(db, u, "milk"); err != nil || m.Stock.QuantityOnHand != 2 {
		t.Fatal("failed merge should leave the source intact")
	}

	// Source tracked, target untracked: the stock moves over.
	eggs, _ := FindOrCreateIngredient(db, u, "eggs", "", "")
	egg, _ := FindOrCreateIngredient(db, u, "egg", "", "")
	SetStock(db, u, egg.ID, 6, "count")
	if m, err := UpdateIngredient(db, u, egg.ID, IngredientUpdate{Name: str("eggs"), Merge: true}); err != nil || m.ID != eggs.ID || m.Stock == nil || m.Stock.QuantityOnHand != 6 {
		t.Fatalf("stock move merge: %+v %v", m, err)
	}

	// Delete protection: referenced (even by an archived recipe) is refused.
	var inUse *ErrIngredientInUse
	if err := RemoveIngredient(db, u, flour.ID); !errors.As(err, &inUse) || len(inUse.Recipes) != 1 || inUse.Recipes[0] != "Bread" {
		t.Fatalf("referenced delete: %v", err)
	}
	SetRecipeArchived(db, u, r.ID, true)
	if err := RemoveIngredient(db, u, flour.ID); !errors.As(err, &inUse) {
		t.Fatal("archived recipes still protect their ingredients")
	}
	// Unreferenced deletes (with its stock).
	if err := RemoveIngredient(db, u, milk.ID); err != nil {
		t.Fatalf("unreferenced delete: %v", err)
	}
	var n int64
	db.Model(&IngredientStock{}).Where("ingredient_id = ?", milk.ID).Count(&n)
	if n != 0 {
		t.Fatal("stock row left behind")
	}
	if err := RemoveIngredient(db, "mallory", eggs.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("cross-user delete: %v", err)
	}
	if _, err := UpdateIngredient(db, "mallory", eggs.ID, IngredientUpdate{Name: str("x")}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("cross-user update: %v", err)
	}
}
