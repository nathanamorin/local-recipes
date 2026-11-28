package recipes

import "testing"

func titlesOf(ms []RecipeMatch) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Title
	}
	return out
}

func TestSearchRecipes(t *testing.T) {
	db := newTestDB(t)
	const u = "alice"
	mk := func(title string, ings ...string) *Recipe {
		in := RecipeInput{Title: title, BodyMarkdown: "x", Description: title + " dish"}
		for _, n := range ings {
			in.Ingredients = append(in.Ingredients, IngredientInput{Name: n, Quantity: 1})
		}
		r, err := CreateRecipe(db, u, in)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	tikka := mk("Chicken Tikka", "chicken thighs", "yogurt", "lemon")
	mk("Lemon Bars", "all-purpose flour", "lemon", "eggs")
	mk("Pancakes", "all-purpose flour", "eggs", "buttermilk")
	old := mk("Old Chicken Soup", "chicken thighs", "leeks")
	SetRecipeArchived(db, u, old.ID, true)
	UpsertRating(db, u, tikka.ID, 5, "")
	mk("Not mine", "chicken thighs") // belongs to alice too; bob's recipe below
	CreateRecipe(db, "bob", RecipeInput{Title: "Bob's Chicken", BodyMarkdown: "x", Ingredients: []IngredientInput{{Name: "chicken", Quantity: 1}}})

	cases := []struct {
		name string
		s    RecipeSearch
		want []string
	}{
		{"partial name", RecipeSearch{Ingredients: []string{"flour"}}, []string{"Lemon Bars", "Pancakes"}},
		{"plural-insensitive", RecipeSearch{Ingredients: []string{"egg"}}, []string{"Lemon Bars", "Pancakes"}},
		{"case-insensitive, archived and other users excluded", RecipeSearch{Ingredients: []string{"CHICKEN"}}, []string{"Chicken Tikka", "Not mine"}},
		{"all terms (default)", RecipeSearch{Ingredients: []string{"lemon", "flour"}}, []string{"Lemon Bars"}},
		{"any term, best match first", RecipeSearch{Ingredients: []string{"lemon", "flour"}, MatchAny: true}, []string{"Lemon Bars", "Chicken Tikka", "Pancakes"}},
		{"with text query", RecipeSearch{Query: "pan", Ingredients: []string{"eggs"}}, []string{"Pancakes"}},
		{"no matches", RecipeSearch{Ingredients: []string{"saffron"}}, nil},
	}
	for _, c := range cases {
		got, err := SearchRecipes(db, u, c.s)
		if err != nil {
			t.Fatal(err)
		}
		g := titlesOf(got)
		if len(g) != len(c.want) {
			t.Errorf("%s: got %v, want %v", c.name, g, c.want)
			continue
		}
		for i := range g {
			if g[i] != c.want[i] {
				t.Errorf("%s: got %v, want %v", c.name, g, c.want)
				break
			}
		}
	}
	res, _ := SearchRecipes(db, u, RecipeSearch{Ingredients: []string{"flour", "egg"}})
	if len(res) == 0 || res[0].MatchedTerms != 2 || len(res[0].MatchedIngredients) != 2 {
		t.Fatalf("matched details: %+v", res)
	}
}
