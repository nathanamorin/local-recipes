package recipes

import (
	"sort"
	"strings"

	"gorm.io/gorm"
)

// RecipeSearch filters userID's (non-archived) recipes.
type RecipeSearch struct {
	// Query matches the title or description (case-insensitive substring).
	Query string
	// Ingredients are ingredient terms; a term matches a recipe ingredient
	// whose name contains it ("flour" matches "all-purpose flour"),
	// ignoring case and a trailing plural "s".
	Ingredients []string
	// MatchAny returns recipes matching at least one term instead of all.
	MatchAny bool
}

// RecipeMatch is a search hit: the recipe plus which of its ingredients
// matched which search terms.
type RecipeMatch struct {
	Recipe
	MatchedIngredients []string `json:"matched_ingredients,omitempty"`
	MatchedTerms       int      `json:"matched_terms,omitempty"`
}

func singular(s string) string {
	if len(s) > 3 && strings.HasSuffix(s, "s") && !strings.HasSuffix(s, "ss") {
		return strings.TrimSuffix(s, "s")
	}
	return s
}

func ingredientMatches(name, term string) bool {
	n, t := normalizeIngredientName(name), normalizeIngredientName(term)
	if t == "" {
		return false
	}
	return strings.Contains(n, t) || strings.Contains(singular(n), singular(t))
}

// SearchRecipes returns matching recipes, best first: most search terms
// matched, then highest rated, then title.
func SearchRecipes(db *gorm.DB, userID string, s RecipeSearch) ([]RecipeMatch, error) {
	var terms []string
	for _, t := range s.Ingredients {
		if t = strings.TrimSpace(t); t != "" {
			terms = append(terms, t)
		}
	}
	q := strings.ToLower(strings.TrimSpace(s.Query))

	var list []Recipe
	err := db.Where("user_id = ? AND archived_at IS NULL", userID).
		Preload("Ingredients").Preload("Ingredients.Ingredient").
		Find(&list).Error
	if err != nil {
		return nil, err
	}
	ptrs := make([]*Recipe, len(list))
	for i := range list {
		ptrs[i] = &list[i]
	}
	if err := loadRatingSummary(db, userID, ptrs); err != nil {
		return nil, err
	}

	var out []RecipeMatch
	for _, r := range list {
		if q != "" && !strings.Contains(strings.ToLower(r.Title), q) && !strings.Contains(strings.ToLower(r.Description), q) {
			continue
		}
		m := RecipeMatch{Recipe: r}
		seen := map[string]bool{}
		for _, term := range terms {
			hit := false
			for _, ri := range r.Ingredients {
				if ri.Ingredient == nil || !ingredientMatches(ri.Ingredient.Name, term) {
					continue
				}
				hit = true
				if !seen[ri.Ingredient.Name] {
					seen[ri.Ingredient.Name] = true
					m.MatchedIngredients = append(m.MatchedIngredients, ri.Ingredient.Name)
				}
			}
			if hit {
				m.MatchedTerms++
			}
		}
		if len(terms) > 0 {
			if s.MatchAny && m.MatchedTerms == 0 {
				continue
			}
			if !s.MatchAny && m.MatchedTerms < len(terms) {
				continue
			}
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.MatchedTerms != b.MatchedTerms {
			return a.MatchedTerms > b.MatchedTerms
		}
		if a.AverageRating != b.AverageRating {
			return a.AverageRating > b.AverageRating
		}
		return strings.ToLower(a.Title) < strings.ToLower(b.Title)
	})
	return out, nil
}
