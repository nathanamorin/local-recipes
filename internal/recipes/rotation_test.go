package recipes

import (
	"testing"
	"time"
)

func TestGenerateWeekWeightsByRating(t *testing.T) {
	db := newTestDB(t)
	const user = "alice"
	ids := map[string]string{}
	for title, score := range map[string]int{"Five": 5, "FiveB": 5, "Three": 3, "ThreeB": 3, "Two": 2, "Unrated": 0, "UnratedB": 0, "One": 1} {
		r, err := CreateRecipe(db, user, RecipeInput{Title: title, BodyMarkdown: "x"})
		if err != nil {
			t.Fatal(err)
		}
		ids[r.ID] = title
		if score > 0 {
			if _, err := UpsertRating(db, user, r.ID, score, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := SaveScheduleConfig(db, user, 7, 4, 1); err != nil {
		t.Fatal(err)
	}

	counts := map[string]int{}
	monday := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	const weeks = 16
	for w := 0; w < weeks; w++ {
		meals, err := GenerateWeek(db, user, monday.AddDate(0, 0, 7*w))
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, m := range meals {
			if m.IsLeftover {
				continue
			}
			if seen[m.RecipeID] {
				t.Fatalf("week %d schedules %s twice", w, ids[m.RecipeID])
			}
			seen[m.RecipeID] = true
			counts[ids[m.RecipeID]]++
		}
	}
	t.Logf("cook counts over %d weeks: %v", weeks, counts)

	if counts["One"] != 0 {
		t.Fatalf("1-star recipe was scheduled %d times", counts["One"])
	}
	five := counts["Five"] + counts["FiveB"]
	three := counts["Three"] + counts["ThreeB"]
	unrated := counts["Unrated"] + counts["UnratedB"]
	if !(five > unrated && unrated > three && three > 0 && three/2 >= counts["Two"] && counts["Two"] > 0) {
		t.Fatalf("expected 5★ > unrated > 3★ > 2★ > 0 per recipe, got %v", counts)
	}
}

func TestRegenerateWeekIsStable(t *testing.T) {
	db := newTestDB(t)
	const user = "alice"
	for _, title := range []string{"A", "B", "C", "D", "E", "F"} {
		if _, err := CreateRecipe(db, user, RecipeInput{Title: title, BodyMarkdown: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	SaveScheduleConfig(db, user, 7, 3, 1)
	monday := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	cooked := func(meals []ScheduledMeal) (ids []string) {
		for _, m := range meals {
			if !m.IsLeftover {
				ids = append(ids, m.RecipeID)
			}
		}
		return
	}
	first, _ := GenerateWeek(db, user, monday)
	// Plan next week too, then regenerate this week: neither this week's
	// own meals nor next week's should count as history.
	GenerateWeek(db, user, monday.AddDate(0, 0, 7))
	again, _ := GenerateWeek(db, user, monday)
	a, b := cooked(first), cooked(again)
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("regenerating changed the plan: %v -> %v", a, b)
		}
	}
}

func TestGenerateWeekAllOneStar(t *testing.T) {
	db := newTestDB(t)
	r, _ := CreateRecipe(db, "alice", RecipeInput{Title: "Bad", BodyMarkdown: "x"})
	UpsertRating(db, "alice", r.ID, 1, "")
	SaveScheduleConfig(db, "alice", 7, 3, 1)
	if _, err := GenerateWeek(db, "alice", time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("expected an error when only 1-star recipes exist")
	}
}
