package recipes

import (
	"database/sql"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DefaultMealsPerWeek/DefaultMealsToCook/DefaultLeftoverDays are used when
// a user hasn't configured MealScheduleConfig yet - a reasonable starting
// point (cook 3 nights, eat leftovers for one day after each, 5 of 7
// nights planned, 2 nights unplanned/eating out) rather than requiring
// setup before the schedule feature can be used at all.
const (
	DefaultMealsPerWeek = 5
	DefaultMealsToCook  = 3
	DefaultLeftoverDays = 1
)

// GetScheduleConfig returns userID's meal-schedule configuration, falling
// back to the package defaults (without persisting them) if the user
// hasn't saved one yet.
func GetScheduleConfig(db *gorm.DB, userID string) (*MealScheduleConfig, error) {
	var cfg MealScheduleConfig
	err := db.Where("user_id = ?", userID).First(&cfg).Error
	if err == gorm.ErrRecordNotFound {
		return &MealScheduleConfig{
			UserID:       userID,
			MealsPerWeek: DefaultMealsPerWeek,
			MealsToCook:  DefaultMealsToCook,
			LeftoverDays: DefaultLeftoverDays,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

// SaveScheduleConfig creates or updates userID's meal-schedule
// configuration.
func SaveScheduleConfig(db *gorm.DB, userID string, mealsPerWeek, mealsToCook, leftoverDays int) (*MealScheduleConfig, error) {
	if mealsPerWeek < 1 || mealsPerWeek > 7 {
		return nil, fmt.Errorf("meals_per_week must be between 1 and 7")
	}
	if mealsToCook < 1 || mealsToCook > mealsPerWeek {
		return nil, fmt.Errorf("meals_to_cook must be between 1 and meals_per_week")
	}
	if leftoverDays < 0 {
		return nil, fmt.Errorf("leftover_days must be >= 0")
	}

	cfg := MealScheduleConfig{
		UserID:       userID,
		MealsPerWeek: mealsPerWeek,
		MealsToCook:  mealsToCook,
		LeftoverDays: leftoverDays,
		UpdatedAt:    time.Now(),
	}
	err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"meals_per_week", "meals_to_cook", "leftover_days", "updated_at"}),
	}).Create(&cfg).Error
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

// spreadIndices returns count indices spread as evenly as possible across
// [0, total), e.g. spreadIndices(7, 3) -> [0, 2, 4] and spreadIndices(7, 5)
// -> [0, 1, 3, 4, 6]. Used both to pick which days of the week have a
// planned meal at all, and (recursively) which of those meal days are
// cook-from-scratch days, so meals/cook days are never all clustered at
// the start of the week.
func spreadIndices(total, count int) []int {
	if count <= 0 || total <= 0 {
		return nil
	}
	if count >= total {
		out := make([]int, total)
		for i := range out {
			out[i] = i
		}
		return out
	}
	out := make([]int, count)
	for i := 0; i < count; i++ {
		out[i] = (i * total) / count
	}
	return out
}

// ListScheduledMeals returns every scheduled meal for userID whose Date
// falls within [from, to], ordered chronologically, with each meal's
// Recipe preloaded.
func ListScheduledMeals(db *gorm.DB, userID string, from, to time.Time) ([]ScheduledMeal, error) {
	var meals []ScheduledMeal
	err := db.Where("user_id = ? AND date >= ? AND date <= ?", userID, from, to).
		Preload("Recipe").
		Order("date asc").
		Find(&meals).Error
	return meals, err
}

// GenerateWeek (re)generates userID's meal schedule for the 7-day week
// starting on weekStart (any existing scheduled meals for that week are
// replaced), per their MealScheduleConfig:
//
//  1. MealsPerWeek days of the week are chosen (evenly spread, via
//     spreadIndices) to have a planned meal at all - the rest are left
//     unplanned (eating out, skipping, etc).
//  2. Of those meal days, MealsToCook are chosen (again evenly spread) as
//     "cook days", each filled with the most overdue recipe (see
//     pickRecipe): higher-rated recipes have shorter rotation intervals so
//     they come around more often, and 1-star recipes are never planned.
//  3. Each other meal day is filled with leftovers from the most recent
//     preceding cook day, up to LeftoverDays days after it. A meal day
//     that precedes every cook day this week (e.g. Monday, if the first
//     cook day is Tuesday) instead carries over leftovers from the most
//     recently cooked recipe overall (including prior weeks); if there's
//     no cooking history at all yet, that day is simply left unplanned.
func GenerateWeek(db *gorm.DB, userID string, weekStart time.Time) ([]ScheduledMeal, error) {
	weekStart = time.Date(weekStart.Year(), weekStart.Month(), weekStart.Day(), 0, 0, 0, 0, time.UTC)

	cfg, err := GetScheduleConfig(db, userID)
	if err != nil {
		return nil, err
	}

	pool, err := recipeCandidates(db, userID, weekStart)
	if err != nil {
		return nil, err
	}
	if len(pool) == 0 {
		return nil, fmt.Errorf("no recipes to schedule - add some recipes first (archived and 1-star recipes are never planned)")
	}

	mealDayIdx := spreadIndices(7, cfg.MealsPerWeek)
	cookPositions := spreadIndices(len(mealDayIdx), cfg.MealsToCook)
	isCookDay := make(map[int]bool, len(cookPositions))
	for _, p := range cookPositions {
		isCookDay[mealDayIdx[p]] = true
	}

	fallbackRecipeID, _ := mostRecentlyCookedRecipeID(db, userID, weekStart)

	var created []ScheduledMeal
	err = db.Transaction(func(tx *gorm.DB) error {
		weekEnd := weekStart.AddDate(0, 0, 6)
		if err := tx.Where("user_id = ? AND date >= ? AND date <= ?", userID, weekStart, weekEnd).
			Delete(&ScheduledMeal{}).Error; err != nil {
			return err
		}

		var lastCookMealID *string
		var lastCookDayOffset = -1 // how many days ago (within this loop) the last cook day was
		usedThisWeek := map[string]bool{}

		for _, dayIdx := range mealDayIdx {
			date := weekStart.AddDate(0, 0, dayIdx)

			if isCookDay[dayIdx] {
				recipeID := pickRecipe(pool, date, usedThisWeek)
				meal := ScheduledMeal{
					ID:        uuid.NewString(),
					UserID:    userID,
					WeekStart: weekStart,
					Date:      date,
					RecipeID:  recipeID,
					CreatedAt: time.Now(),
				}
				if err := tx.Create(&meal).Error; err != nil {
					return err
				}
				created = append(created, meal)
				lastCookMealID = &meal.ID
				lastCookDayOffset = 0
				continue
			}

			// Leftover day: use the most recent cook day's meal if it's
			// still within LeftoverDays, otherwise fall back to the most
			// recently cooked recipe from history (or skip if neither is
			// available).
			if lastCookMealID != nil && lastCookDayOffset < cfg.LeftoverDays {
				var cookedMeal ScheduledMeal
				if err := tx.First(&cookedMeal, "id = ?", *lastCookMealID).Error; err != nil {
					return err
				}
				meal := ScheduledMeal{
					ID:           uuid.NewString(),
					UserID:       userID,
					WeekStart:    weekStart,
					Date:         date,
					RecipeID:     cookedMeal.RecipeID,
					IsLeftover:   true,
					CookedFromID: lastCookMealID,
					CreatedAt:    time.Now(),
				}
				if err := tx.Create(&meal).Error; err != nil {
					return err
				}
				created = append(created, meal)
			} else if fallbackRecipeID != "" {
				meal := ScheduledMeal{
					ID:         uuid.NewString(),
					UserID:     userID,
					WeekStart:  weekStart,
					Date:       date,
					RecipeID:   fallbackRecipeID,
					IsLeftover: true,
					CreatedAt:  time.Now(),
				}
				if err := tx.Create(&meal).Error; err != nil {
					return err
				}
				created = append(created, meal)
			}
			// else: no cook day has happened yet and there's no history -
			// leave this meal day unplanned.

			if lastCookDayOffset >= 0 {
				lastCookDayOffset++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// Rotation intervals by (rounded) average rating: how long after cooking
// a recipe it's due again. Shorter intervals mean favorites come around
// more often; unrated recipes sit in the middle so new ones get tried.
var rotationDays = map[int]float64{
	5: 14,
	4: 21,
	3: 35,
	2: 56,
	0: 28, // unrated
}

// neverCookedDays is how "overdue" a never-cooked recipe counts as - well
// past any interval, so untried recipes get scheduled soon.
const neverCookedDays = 365

type recipeCandidate struct {
	ID         string
	AvgRating  float64
	LastCooked *time.Time
}

func (c recipeCandidate) stars() int {
	return int(math.Round(c.AvgRating))
}

// priority is how overdue c is on date, in multiples of its rotation
// interval (>= 1 means due).
func (c recipeCandidate) priority(date time.Time) float64 {
	interval := rotationDays[c.stars()]
	since := float64(neverCookedDays)
	if c.LastCooked != nil {
		since = date.Sub(*c.LastCooked).Hours() / 24
	}
	return since / interval
}

// pickRecipe returns the most overdue candidate for a cook day on date
// (ties go to the higher-rated, then lower ID for determinism) and marks
// it cooked on date, so later picks in the same week rotate onward.
// Recipes in used (already planned this week) are skipped unless every
// candidate has been used.
func pickRecipe(pool []recipeCandidate, date time.Time, used map[string]bool) string {
	allUsed := true
	for _, c := range pool {
		if !used[c.ID] {
			allUsed = false
			break
		}
	}
	best := -1
	var bestPriority float64
	for i, c := range pool {
		if used[c.ID] && !allUsed {
			continue
		}
		p := c.priority(date)
		if best == -1 || p > bestPriority+1e-9 ||
			(math.Abs(p-bestPriority) <= 1e-9 && (c.AvgRating > pool[best].AvgRating ||
				(c.AvgRating == pool[best].AvgRating && c.ID < pool[best].ID))) {
			best, bestPriority = i, p
		}
	}
	d := date
	pool[best].LastCooked = &d
	used[pool[best].ID] = true
	return pool[best].ID
}

// recipeCandidates returns userID's schedulable recipes - not archived and
// not rated 1 star - with their average rating and the last date each was
// cooked (non-leftover) before weekStart. Meals in or after the week being
// generated are ignored so regenerating a week doesn't count the meals it
// is replacing (or later planned weeks) as recent history.
func recipeCandidates(db *gorm.DB, userID string, weekStart time.Time) ([]recipeCandidate, error) {
	var rows []struct {
		ID string
		// LastCooked is MAX(date) cast to text and parsed in Go: GORM
		// won't scan the aggregate into an interface{} field (it silently
		// stays nil), and drivers disagree on its native type (Postgres
		// returns a date, the SQLite test driver a string). See
		// parseFlexibleTime for the accepted formats.
		LastCooked sql.NullString
		AvgRating  float64
	}
	err := db.Table("recipes").
		Select("recipes.id as id, CAST(last_cooked.max_date AS TEXT) as last_cooked, COALESCE(avg(ratings.score), 0) as avg_rating").
		Joins("LEFT JOIN ratings ON ratings.recipe_id = recipes.id AND ratings.user_id = recipes.user_id").
		Joins(`LEFT JOIN (
			SELECT recipe_id, max(date) as max_date FROM scheduled_meals
			WHERE user_id = ? AND is_leftover = false AND date < ? GROUP BY recipe_id
		) as last_cooked ON last_cooked.recipe_id = recipes.id`, userID, weekStart).
		Where("recipes.user_id = ? AND recipes.archived_at IS NULL", userID).
		Group("recipes.id, last_cooked.max_date").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	pool := make([]recipeCandidate, 0, len(rows))
	for _, r := range rows {
		c := recipeCandidate{ID: r.ID, AvgRating: r.AvgRating}
		if c.AvgRating > 0 && c.stars() <= 1 {
			continue // 1-star recipes are never planned
		}
		if r.LastCooked.Valid {
			if t, ok := parseFlexibleTime(r.LastCooked.String); ok {
				c.LastCooked = &t
			}
		}
		pool = append(pool, c)
	}
	return pool, nil
}

// flexibleTimeLayouts covers the datetime string formats this package
// might encounter from a non-Postgres database/sql driver (notably
// SQLite in tests), tried in order until one parses successfully.
var flexibleTimeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

func parseFlexibleTime(s string) (time.Time, bool) {
	for _, layout := range flexibleTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// mostRecentlyCookedRecipeID returns the recipe ID most recently cooked
// (non-leftover) strictly before weekStart, if any - used as a fallback
// for a leftover day that precedes every cook day in the week being
// generated.
func mostRecentlyCookedRecipeID(db *gorm.DB, userID string, weekStart time.Time) (string, error) {
	var meal ScheduledMeal
	err := db.Where("user_id = ? AND is_leftover = false AND date < ?", userID, weekStart).
		Order("date desc").
		First(&meal).Error
	if err == gorm.ErrRecordNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return meal.RecipeID, nil
}
