package recipes

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

func mealsByDay(t *testing.T, db *gorm.DB, user string, from time.Time) map[string]ScheduledMeal {
	t.Helper()
	meals, err := ListScheduledMeals(db, user, from, from.AddDate(0, 0, 6))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]ScheduledMeal{}
	for _, m := range meals {
		out[m.Date.Format("Mon")] = m
	}
	return out
}

func TestManualScheduleEdits(t *testing.T) {
	db := newTestDB(t)
	const user = "alice"
	tacos, _ := CreateRecipe(db, user, RecipeInput{Title: "Tacos", BodyMarkdown: "x"})
	soup, _ := CreateRecipe(db, user, RecipeInput{Title: "Soup", BodyMarkdown: "x"})
	pasta, _ := CreateRecipe(db, user, RecipeInput{Title: "Pasta", BodyMarkdown: "x"})
	mon := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	day := func(n int) time.Time { return mon.AddDate(0, 0, n) }

	// Add: Monday tacos, Tuesday leftovers of Monday.
	m1, err := SetMeal(db, user, MealInput{Date: day(0), RecipeID: tacos.ID})
	if err != nil || m1.Recipe == nil || m1.Recipe.Title != "Tacos" || !m1.WeekStart.Equal(mon) {
		t.Fatalf("add: %+v %v", m1, err)
	}
	m2, err := SetMeal(db, user, MealInput{Date: day(1), CookedFromID: m1.ID})
	if err != nil || !m2.IsLeftover || m2.RecipeID != tacos.ID {
		t.Fatalf("add leftovers: %+v %v", m2, err)
	}

	// Swap Monday to soup: Tuesday's leftovers follow.
	if _, err := SetMeal(db, user, MealInput{Date: day(0), RecipeID: soup.ID}); err != nil {
		t.Fatal(err)
	}
	got := mealsByDay(t, db, user, mon)
	if got["Mon"].RecipeID != soup.ID || got["Tue"].RecipeID != soup.ID || !got["Tue"].IsLeftover {
		t.Fatalf("swap didn't carry leftovers: %+v", got)
	}

	// Swapping a leftover night to a recipe makes it a cooked meal.
	m3, _ := SetMeal(db, user, MealInput{Date: day(2), CookedFromID: m1.ID})
	if _, err := SetMeal(db, user, MealInput{Date: day(2), RecipeID: pasta.ID}); err != nil {
		t.Fatal(err)
	}
	got = mealsByDay(t, db, user, mon)
	if w := got["Wed"]; w.ID != m3.ID || w.IsLeftover || w.CookedFromID != nil || w.RecipeID != pasta.ID {
		t.Fatalf("leftover->cook swap: %+v", w)
	}

	// Invalid edits.
	for name, in := range map[string]MealInput{
		"unknown recipe":            {Date: day(3), RecipeID: "nope"},
		"neither recipe nor source": {Date: day(3)},
		"leftovers from the future": {Date: day(0), CookedFromID: got["Wed"].ID},
		"leftovers of a leftover":   {Date: day(4), CookedFromID: got["Tue"].ID},
		"leftovers from last week":  {Date: day(7), CookedFromID: m1.ID},
		"leftovers of itself":       {Date: day(0), CookedFromID: m1.ID},
	} {
		if _, err := SetMeal(db, user, in); !errors.Is(err, ErrInvalidMeal) {
			t.Errorf("%s: got %v, want ErrInvalidMeal", name, err)
		}
	}
	if _, err := SetMeal(db, "mallory", MealInput{Date: day(3), RecipeID: tacos.ID}); !errors.Is(err, ErrInvalidMeal) {
		t.Errorf("another user's recipe: got %v", err)
	}

	// Remove Monday: its leftover Tuesday goes too; Wednesday stays.
	removed, err := RemoveMeal(db, user, m1.ID)
	if err != nil || len(removed) != 2 {
		t.Fatalf("remove: %d meals, %v", len(removed), err)
	}
	got = mealsByDay(t, db, user, mon)
	if len(got) != 1 || got["Wed"].RecipeID != pasta.ID {
		t.Fatalf("after remove: %+v", got)
	}
	if _, err := RemoveMeal(db, "mallory", got["Wed"].ID); err == nil {
		t.Fatal("another user removed a meal")
	}
}
