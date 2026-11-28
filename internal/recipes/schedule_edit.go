package recipes

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ErrInvalidMeal is returned for a manual schedule edit that doesn't make
// sense (unknown recipe, leftovers from a meal that isn't a cooked one
// earlier in the same week, ...).
var ErrInvalidMeal = errors.New("invalid meal")

// MealInput describes a manual change to one day's dinner: either cook
// RecipeID, or eat leftovers of the cooked meal CookedFromID.
type MealInput struct {
	Date         time.Time
	RecipeID     string
	CookedFromID string
}

func weekStartOf(d time.Time) time.Time {
	d = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

// SetMeal sets userID's dinner on in.Date, replacing whatever was planned.
// Swapping a cooked meal's recipe also swaps its leftover nights (they're
// the same dish); turning a cooked meal into leftovers removes its own
// leftover nights.
func SetMeal(db *gorm.DB, userID string, in MealInput) (*ScheduledMeal, error) {
	date := time.Date(in.Date.Year(), in.Date.Month(), in.Date.Day(), 0, 0, 0, 0, time.UTC)
	if (in.RecipeID == "") == (in.CookedFromID == "") {
		return nil, ErrInvalidMeal
	}

	var result ScheduledMeal
	err := db.Transaction(func(tx *gorm.DB) error {
		meal := ScheduledMeal{RecipeID: in.RecipeID}
		if in.CookedFromID != "" {
			var src ScheduledMeal
			err := tx.Where("user_id = ? AND id = ? AND is_leftover = ?", userID, in.CookedFromID, false).First(&src).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (!src.Date.Before(date) || !weekStartOf(src.Date).Equal(weekStartOf(date)))) {
				return ErrInvalidMeal
			}
			if err != nil {
				return err
			}
			meal.RecipeID = src.RecipeID
			meal.IsLeftover = true
			meal.CookedFromID = &src.ID
		} else {
			var n int64
			if err := tx.Model(&Recipe{}).Where("user_id = ? AND id = ?", userID, in.RecipeID).Count(&n).Error; err != nil {
				return err
			}
			if n == 0 {
				return ErrInvalidMeal
			}
		}

		var existing ScheduledMeal
		err := tx.Where("user_id = ? AND date = ?", userID, date).First(&existing).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			meal.ID = uuid.NewString()
			meal.UserID = userID
			meal.Date = date
			meal.WeekStart = weekStartOf(date)
			meal.CreatedAt = time.Now()
			if err := tx.Create(&meal).Error; err != nil {
				return err
			}
			result = meal
			return nil
		case err != nil:
			return err
		}

		if meal.IsLeftover && *meal.CookedFromID == existing.ID {
			return ErrInvalidMeal
		}
		if !existing.IsLeftover {
			if meal.IsLeftover {
				// No longer cooked here, so its leftover nights go too.
				if err := tx.Where("user_id = ? AND cooked_from_id = ?", userID, existing.ID).Delete(&ScheduledMeal{}).Error; err != nil {
					return err
				}
			} else if err := tx.Model(&ScheduledMeal{}).
				Where("user_id = ? AND cooked_from_id = ?", userID, existing.ID).
				Update("recipe_id", meal.RecipeID).Error; err != nil {
				return err
			}
		}
		existing.RecipeID = meal.RecipeID
		existing.IsLeftover = meal.IsLeftover
		existing.CookedFromID = meal.CookedFromID
		if err := tx.Select("recipe_id", "is_leftover", "cooked_from_id").Save(&existing).Error; err != nil {
			return err
		}
		result = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := db.Preload("Recipe").First(&result, "id = ?", result.ID).Error; err != nil {
		return nil, err
	}
	return &result, nil
}

// RemoveMeal deletes one planned meal - and, for a cooked meal, the
// leftover nights that depend on it - returning everything removed so
// the caller can offer an undo.
func RemoveMeal(db *gorm.DB, userID, mealID string) ([]ScheduledMeal, error) {
	var removed []ScheduledMeal
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND (id = ? OR cooked_from_id = ?)", userID, mealID, mealID).
			Order("date asc").Find(&removed).Error; err != nil {
			return err
		}
		if len(removed) == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.Where("user_id = ? AND (id = ? OR cooked_from_id = ?)", userID, mealID, mealID).Delete(&ScheduledMeal{}).Error
	})
	return removed, err
}
