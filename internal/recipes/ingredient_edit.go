package recipes

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

// ErrIngredientExists is returned when renaming onto another ingredient's
// name without asking to merge.
type ErrIngredientExists struct {
	ID   string
	Name string
}

func (e *ErrIngredientExists) Error() string {
	return fmt.Sprintf("another pantry item is already named %q - merge into it instead", e.Name)
}

// ErrIngredientInUse is returned when deleting an ingredient that recipes
// still list: deleting it would leave those recipes with nameless lines.
type ErrIngredientInUse struct {
	Recipes []string
}

func (e *ErrIngredientInUse) Error() string {
	return fmt.Sprintf("can't delete: used by %d recipe(s) (%s). Remove it from those recipes first, or rename/merge it",
		len(e.Recipes), strings.Join(e.Recipes, ", "))
}

// IngredientUpdate changes a pantry item. Nil fields are left unchanged.
type IngredientUpdate struct {
	Name     *string
	Category *string
	// Merge, when Name matches another of the user's ingredients, folds this
	// one into it: recipe lines are repointed and stock is combined (in the
	// target's unit). Without it, that rename fails with ErrIngredientExists.
	Merge bool
}

// UpdateIngredient renames and/or recategorizes an ingredient, returning
// the resulting ingredient (the merge target, after a merge).
func UpdateIngredient(db *gorm.DB, userID, ingredientID string, u IngredientUpdate) (*Ingredient, error) {
	var ing Ingredient
	if err := db.Where("user_id = ? AND id = ?", userID, ingredientID).First(&ing).Error; err != nil {
		return nil, err
	}

	resultID := ing.ID
	err := db.Transaction(func(tx *gorm.DB) error {
		if u.Category != nil {
			if err := tx.Model(&Ingredient{}).Where("id = ?", ing.ID).Update("category", strings.TrimSpace(*u.Category)).Error; err != nil {
				return err
			}
		}
		if u.Name == nil {
			return nil
		}
		name := strings.TrimSpace(*u.Name)
		norm := normalizeIngredientName(name)
		if norm == "" {
			return fmt.Errorf("name can't be empty")
		}
		if len(name) > 100 {
			return fmt.Errorf("name is too long")
		}
		var other Ingredient
		err := tx.Where("user_id = ? AND normalized_name = ? AND id <> ?", userID, norm, ing.ID).First(&other).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			return tx.Model(&Ingredient{}).Where("id = ?", ing.ID).
				Updates(map[string]interface{}{"name": name, "normalized_name": norm}).Error
		case err != nil:
			return err
		case !u.Merge:
			return &ErrIngredientExists{ID: other.ID, Name: other.Name}
		}
		if err := mergeIngredient(tx, userID, &ing, &other); err != nil {
			return err
		}
		resultID = other.ID
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out Ingredient
	if err := db.Preload("Stock").First(&out, "id = ?", resultID).Error; err != nil {
		return nil, err
	}
	return &out, nil
}

// mergeIngredient folds src into dst: recipe lines move to dst and src's
// stock is added to dst's (converted to dst's unit; incompatible units are
// an error rather than a guess). src is then deleted.
func mergeIngredient(tx *gorm.DB, userID string, src, dst *Ingredient) error {
	var srcStock, dstStock IngredientStock
	srcErr := tx.Where("user_id = ? AND ingredient_id = ?", userID, src.ID).First(&srcStock).Error
	dstErr := tx.Where("user_id = ? AND ingredient_id = ?", userID, dst.ID).First(&dstStock).Error
	if srcErr != nil && !errors.Is(srcErr, gorm.ErrRecordNotFound) {
		return srcErr
	}
	if dstErr != nil && !errors.Is(dstErr, gorm.ErrRecordNotFound) {
		return dstErr
	}
	switch {
	case srcErr == nil && dstErr == nil:
		from, to := srcStock.Unit, dstStock.Unit
		if from == "" {
			from = src.DefaultUnit
		}
		if to == "" {
			to = dst.DefaultUnit
		}
		q, ok := convertQuantity(srcStock.QuantityOnHand, from, to)
		if !ok {
			return fmt.Errorf("%w: can't merge %s tracked in %s into %s tracked in %s - change one item's unit first",
				ErrIncompatibleUnit, src.Name, unitLabel(from), dst.Name, unitLabel(to))
		}
		if err := tx.Model(&IngredientStock{}).Where("id = ?", dstStock.ID).Updates(map[string]interface{}{
			"quantity_on_hand": roundQty(dstStock.QuantityOnHand + q), "updated_at": time.Now(),
		}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&IngredientStock{}, "id = ?", srcStock.ID).Error; err != nil {
			return err
		}
	case srcErr == nil:
		// Only the source is tracked: its stock row moves over.
		if err := tx.Model(&IngredientStock{}).Where("id = ?", srcStock.ID).Update("ingredient_id", dst.ID).Error; err != nil {
			return err
		}
	}
	if err := tx.Model(&RecipeIngredient{}).Where("ingredient_id = ?", src.ID).Update("ingredient_id", dst.ID).Error; err != nil {
		return err
	}
	if dst.Category == "" && src.Category != "" {
		if err := tx.Model(&Ingredient{}).Where("id = ?", dst.ID).Update("category", src.Category).Error; err != nil {
			return err
		}
	}
	return tx.Delete(&Ingredient{}, "id = ?", src.ID).Error
}

// recipesUsing lists the titles of userID's recipes (including archived
// ones) that use ingredientID.
func recipesUsing(db *gorm.DB, userID, ingredientID string) ([]string, error) {
	var titles []string
	err := db.Model(&Recipe{}).
		Joins("JOIN recipe_ingredients ON recipe_ingredients.recipe_id = recipes.id").
		Where("recipes.user_id = ? AND recipe_ingredients.ingredient_id = ?", userID, ingredientID).
		Distinct().Pluck("recipes.title", &titles).Error
	sort.Strings(titles)
	return titles, err
}

// RemoveIngredient deletes a pantry item that no recipe references. An
// item still used by any recipe (archived ones included) is refused with
// ErrIngredientInUse, listing those recipes.
func RemoveIngredient(db *gorm.DB, userID, ingredientID string) error {
	var n int64
	if err := db.Model(&Ingredient{}).Where("user_id = ? AND id = ?", userID, ingredientID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return gorm.ErrRecordNotFound
	}
	used, err := recipesUsing(db, userID, ingredientID)
	if err != nil {
		return err
	}
	if len(used) > 0 {
		return &ErrIngredientInUse{Recipes: used}
	}
	return DeleteIngredient(db, userID, ingredientID)
}
