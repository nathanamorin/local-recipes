package recipes

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func normalizeIngredientName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// FindOrCreateIngredient returns the user's existing ingredient matching
// name (case/whitespace-insensitively), creating it if none exists yet.
// Used both when tagging a recipe's ingredients and when logging stock
// from free-text MCP input, so "Flour" and "flour" always resolve to the
// same ingredient/stock row for a given user.
func FindOrCreateIngredient(db *gorm.DB, userID, name, category, defaultUnit string) (*Ingredient, error) {
	normalized := normalizeIngredientName(name)
	if normalized == "" {
		return nil, gorm.ErrInvalidData
	}

	var existing Ingredient
	err := db.Where("user_id = ? AND normalized_name = ?", userID, normalized).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if err != gorm.ErrRecordNotFound {
		return nil, err
	}

	ing := &Ingredient{
		ID:             uuid.NewString(),
		UserID:         userID,
		Name:           strings.TrimSpace(name),
		NormalizedName: normalized,
		Category:       category,
		DefaultUnit:    defaultUnit,
	}
	if err := db.Create(ing).Error; err != nil {
		return nil, err
	}
	return ing, nil
}

// ListIngredients returns every ingredient the user has, each with its
// current stock level (if any) preloaded, ordered alphabetically.
func ListIngredients(db *gorm.DB, userID string) ([]Ingredient, error) {
	var ingredients []Ingredient
	err := db.Where("user_id = ?", userID).
		Preload("Stock").
		Order("name asc").
		Find(&ingredients).Error
	return ingredients, err
}

// ListLowStock returns ingredients whose on-hand quantity is at or below
// their configured low-stock threshold (thresholds of 0 are treated as
// "not tracked for low-stock" and excluded).
func ListLowStock(db *gorm.DB, userID string) ([]Ingredient, error) {
	var ingredients []Ingredient
	err := db.Where("ingredients.user_id = ?", userID).
		Joins("JOIN ingredient_stocks ON ingredient_stocks.ingredient_id = ingredients.id AND ingredient_stocks.user_id = ingredients.user_id").
		Where("ingredient_stocks.low_stock_threshold > 0 AND ingredient_stocks.quantity_on_hand <= ingredient_stocks.low_stock_threshold").
		Preload("Stock").
		Order("name asc").
		Find(&ingredients).Error
	return ingredients, err
}

// DeleteIngredient removes an ingredient and its stock row. Existing
// RecipeIngredient tags referencing it are left in place (recipes keep
// their historical ingredient list even if the catalog entry is removed).
func DeleteIngredient(db *gorm.DB, userID, ingredientID string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND ingredient_id = ?", userID, ingredientID).
			Delete(&IngredientStock{}).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ? AND id = ?", userID, ingredientID).
			Delete(&Ingredient{}).Error
	})
}

// FindIngredientByName looks up one of userID's ingredients by name (same
// normalization as FindOrCreateIngredient) without creating it.
func FindIngredientByName(db *gorm.DB, userID, name string) (*Ingredient, error) {
	var ing Ingredient
	if err := db.Where("user_id = ? AND normalized_name = ?", userID, normalizeIngredientName(name)).Preload("Stock").First(&ing).Error; err != nil {
		return nil, err
	}
	return &ing, nil
}

// ErrIncompatibleUnit is returned when a quantity's unit can't be
// converted to the pantry item's unit (e.g. cups vs grams - converting
// needs the ingredient's density).
var ErrIncompatibleUnit = errors.New("incompatible units")

// SetStock sets an ingredient's absolute on-hand quantity (as opposed to
// AdjustStock's relative delta), e.g. after a shelf/pantry recount.
// unit is the unit of quantity: it's converted into the item's unit (use
// ChangeIngredientUnit to change the unit the item is tracked in).
func SetStock(db *gorm.DB, userID, ingredientID string, quantity float64, unit string) (*IngredientStock, error) {
	return upsertStock(db, userID, ingredientID, quantity, unit, false)
}

// AdjustStock changes an ingredient's on-hand quantity by delta (negative
// to consume/use up, positive to add from a grocery run), clamping the
// result at zero. delta is in unit, which is converted into the item's
// unit ("used 2 cups" against stock tracked in ml works; against grams
// it's ErrIncompatibleUnit rather than a silently relabeled quantity).
func AdjustStock(db *gorm.DB, userID, ingredientID string, delta float64, unit string) (*IngredientStock, error) {
	return upsertStock(db, userID, ingredientID, delta, unit, true)
}

// roundQty trims float noise from unit conversions (2.6455471 lb -> 2.6455).
func roundQty(q float64) float64 {
	return math.Round(q*10000) / 10000
}

func upsertStock(db *gorm.DB, userID, ingredientID string, amount float64, unit string, relative bool) (*IngredientStock, error) {
	var ing Ingredient
	if err := db.Where("user_id = ? AND id = ?", userID, ingredientID).First(&ing).Error; err != nil {
		return nil, err
	}
	unit = strings.TrimSpace(unit)
	var stock IngredientStock
	err := db.Where("user_id = ? AND ingredient_id = ?", userID, ingredientID).First(&stock).Error
	switch err {
	case nil:
		current := stock.Unit
		if current == "" {
			current = ing.DefaultUnit
		}
		switch {
		case unit == "" || sameUnit(unit, current):
			// already in the item's unit
		case stock.QuantityOnHand == 0 && stock.LowStockThreshold == 0 && stock.Unit == "":
			// Nothing tracked yet: adopt the caller's unit.
			current = unit
		default:
			converted, ok := convertQuantity(amount, unit, current)
			if !ok {
				return nil, fmt.Errorf("%w: can't convert %s to %s (the unit %s is tracked in)", ErrIncompatibleUnit, unitLabel(unit), unitLabel(current), ing.Name)
			}
			amount = converted
		}
		if relative {
			stock.QuantityOnHand += amount
		} else {
			stock.QuantityOnHand = amount
		}
		stock.QuantityOnHand = roundQty(stock.QuantityOnHand)
		if stock.QuantityOnHand < 0 {
			stock.QuantityOnHand = 0
		}
		stock.Unit = current
		stock.UpdatedAt = time.Now()
		if err := db.Save(&stock).Error; err != nil {
			return nil, err
		}
		return &stock, nil
	case gorm.ErrRecordNotFound:
		qty := amount
		if relative && qty < 0 {
			qty = 0
		}
		if unit == "" {
			unit = ing.DefaultUnit
		}
		stock = IngredientStock{
			ID:             uuid.NewString(),
			UserID:         userID,
			IngredientID:   ingredientID,
			QuantityOnHand: roundQty(qty),
			Unit:           unit,
			UpdatedAt:      time.Now(),
		}
		if err := db.Create(&stock).Error; err != nil {
			return nil, err
		}
		return &stock, nil
	default:
		return nil, err
	}
}

// UnitChange describes (or, for a dry run, previews) changing the unit a
// pantry item is tracked in.
type UnitChange struct {
	IngredientID string `json:"ingredient_id"`
	FromUnit     string `json:"from_unit"`
	ToUnit       string `json:"to_unit"`
	// Converted is false when the old quantity couldn't be converted
	// exactly (cups <-> grams); the caller then has to supply it.
	Converted bool     `json:"converted"`
	Quantity  *float64 `json:"quantity,omitempty"`
	Threshold *float64 `json:"threshold,omitempty"`
	Tracked   bool     `json:"tracked"`
}

// ChangeIngredientUnit switches the unit an ingredient is tracked in. Its
// on-hand quantity and low-stock threshold are converted when the units
// are compatible; otherwise quantity must be supplied (threshold defaults
// to 0). quantity/threshold, when given, are taken as-is in the new unit.
// With dryRun nothing is written - use it to preview the conversion.
func ChangeIngredientUnit(db *gorm.DB, userID, ingredientID, newUnit string, quantity, threshold *float64, dryRun bool) (*UnitChange, error) {
	newUnit = strings.TrimSpace(newUnit)
	if len(newUnit) > 32 {
		return nil, fmt.Errorf("unit is too long")
	}
	var ing Ingredient
	if err := db.Where("user_id = ? AND id = ?", userID, ingredientID).First(&ing).Error; err != nil {
		return nil, err
	}
	var stock IngredientStock
	err := db.Where("user_id = ? AND ingredient_id = ?", userID, ingredientID).First(&stock).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	hasStock := err == nil
	from := ing.DefaultUnit
	if hasStock && stock.Unit != "" {
		from = stock.Unit
	}
	change := &UnitChange{IngredientID: ing.ID, FromUnit: from, ToUnit: newUnit, Tracked: hasStock, Converted: true}

	if hasStock {
		q, qok := convertQuantity(stock.QuantityOnHand, from, newUnit)
		t, tok := convertQuantity(stock.LowStockThreshold, from, newUnit)
		change.Converted = qok && tok
		if quantity != nil {
			q = *quantity
		} else if !qok {
			if !dryRun {
				return nil, fmt.Errorf("%w: can't convert %s to %s - give the amount you have in %s", ErrIncompatibleUnit, unitLabel(from), unitLabel(newUnit), unitLabel(newUnit))
			}
			q = 0
		}
		if threshold != nil {
			t = *threshold
		} else if !tok {
			t = 0
		}
		if q < 0 || t < 0 {
			return nil, fmt.Errorf("quantities can't be negative")
		}
		q, t = roundQty(q), roundQty(t)
		if change.Converted || quantity != nil {
			change.Quantity = &q
		}
		change.Threshold = &t
		if dryRun {
			return change, nil
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&IngredientStock{}).Where("id = ?", stock.ID).Updates(map[string]interface{}{
				"unit": newUnit, "quantity_on_hand": q, "low_stock_threshold": t, "updated_at": time.Now(),
			}).Error; err != nil {
				return err
			}
			return tx.Model(&Ingredient{}).Where("id = ?", ing.ID).Update("default_unit", newUnit).Error
		})
		if err != nil {
			return nil, err
		}
		return change, nil
	}

	if dryRun {
		return change, nil
	}
	if err := db.Model(&Ingredient{}).Where("id = ?", ing.ID).Update("default_unit", newUnit).Error; err != nil {
		return nil, err
	}
	return change, nil
}

// SetLowStockThreshold sets the quantity at or below which an ingredient
// is surfaced by ListLowStock. Creates the stock row (at zero on-hand) if
// the ingredient has no stock history yet.
func SetLowStockThreshold(db *gorm.DB, userID, ingredientID string, threshold float64) error {
	var n int64
	if err := db.Model(&Ingredient{}).Where("user_id = ? AND id = ?", userID, ingredientID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return gorm.ErrRecordNotFound
	}
	var stock IngredientStock
	err := db.Where("user_id = ? AND ingredient_id = ?", userID, ingredientID).First(&stock).Error
	if err == gorm.ErrRecordNotFound {
		stock = IngredientStock{
			ID:           uuid.NewString(),
			UserID:       userID,
			IngredientID: ingredientID,
		}
	} else if err != nil {
		return err
	}
	stock.LowStockThreshold = threshold
	stock.UpdatedAt = time.Now()
	return db.Save(&stock).Error
}
