package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/labstack/echo/v4"
	"github.com/nathanamorin/local-recipes/internal/recipes"
	"gorm.io/gorm"
)

func TestSearchRecipesEndpoint(t *testing.T) {
	db, _ := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	recipes.AutoMigrate(db)
	e := echo.New()
	New(db).Register(e)
	recipes.CreateRecipe(db, "alice", recipes.RecipeInput{Title: "Tikka", BodyMarkdown: "x", Ingredients: []recipes.IngredientInput{{Name: "chicken thighs"}, {Name: "lemon"}}})
	recipes.CreateRecipe(db, "alice", recipes.RecipeInput{Title: "Lemon Bars", BodyMarkdown: "x", Ingredients: []recipes.IngredientInput{{Name: "lemon"}, {Name: "flour"}}})

	get := func(q string) (int, []string) {
		rec := do(e, "alice", http.MethodGet, APIPrefix+"/recipes/search?"+q, nil, "")
		var body struct {
			Recipes []struct{ Title string } `json:"recipes"`
		}
		json.Unmarshal(rec.Body.Bytes(), &body)
		var titles []string
		for _, r := range body.Recipes {
			titles = append(titles, r.Title)
		}
		return rec.Code, titles
	}
	if code, got := get("ingredient=chicken&ingredient=lemon"); code != 200 || len(got) != 1 || got[0] != "Tikka" {
		t.Errorf("repeated params: %d %v", code, got)
	}
	if code, got := get("ingredients=lemon"); code != 200 || len(got) != 2 {
		t.Errorf("comma param: %d %v", code, got)
	}
	if code, got := get("ingredients=chicken,flour&match=any"); code != 200 || len(got) != 2 {
		t.Errorf("match=any: %d %v", code, got)
	}
	if code, _ := get("ingredient=x&match=most"); code != http.StatusBadRequest {
		t.Errorf("bad match: %d", code)
	}
	if code, _ := get("ingredient=lemon"); code != 200 {
		t.Errorf("search shouldn't be shadowed by /recipes/:id: %d", code)
	}
}
