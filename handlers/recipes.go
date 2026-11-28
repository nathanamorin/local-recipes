package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/nathanamorin/local-recipes/internal/recipes"
	"gorm.io/gorm"
	"k8s.io/klog/v2"
)

type recipeListResponse struct {
	Recipes []recipes.Recipe `json:"recipes"`
}

// ListRecipes godoc
// @Summary      List the current user's recipes
// @Tags         recipes
// @Produce      json
// @Param        archived  query  bool  false  "true lists archived recipes instead"
// @Success      200  {object}  recipeListResponse
// @Router       /recipes [get]
func (h *Handler) ListRecipes(c echo.Context) error {
	list := recipes.ListRecipes
	if c.QueryParam("archived") == "true" {
		list = recipes.ListArchivedRecipes
	}
	result, err := list(h.db, currentUserID(c))
	if err != nil {
		klog.Errorf("error listing recipes: %s", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error listing recipes"})
	}
	if result == nil {
		result = []recipes.Recipe{}
	}
	return c.JSON(http.StatusOK, recipeListResponse{Recipes: result})
}

type recipeRequest struct {
	Title        string `json:"title"`
	Description  string `json:"description"`
	BodyMarkdown string `json:"body_markdown"`
	Servings     int    `json:"servings"`
	PrepMinutes  int    `json:"prep_minutes"`
	CookMinutes  int    `json:"cook_minutes"`
	SourceURL    string `json:"source_url"`
	// ImageFileID sets the cover to one of the recipe's uploaded files
	// (omit to keep it, "" to clear). External image URLs aren't accepted.
	ImageFileID *string `json:"image_file_id"`
	// ImageURL is rejected if set; it's here only to give a clear error.
	ImageURL    string                    `json:"image_url"`
	Ingredients []recipes.IngredientInput `json:"ingredients"`
}

const imageURLRejected = "image_url is no longer accepted: upload the image (POST /api/recipes/{id}/files or /files/from-url) and set image_file_id"

// imageURLError rejects an external image URL unless it's just the
// read-only URL the API itself returned for the current cover.
func (r recipeRequest) imageURLError() bool {
	if r.ImageURL == "" {
		return false
	}
	return r.ImageFileID == nil || r.ImageURL != "/api/files/"+*r.ImageFileID
}

func (r recipeRequest) toInput() recipes.RecipeInput {
	return recipes.RecipeInput{
		Title:        r.Title,
		Description:  r.Description,
		BodyMarkdown: r.BodyMarkdown,
		Servings:     r.Servings,
		PrepMinutes:  r.PrepMinutes,
		CookMinutes:  r.CookMinutes,
		SourceURL:    r.SourceURL,
		ImageFileID:  r.ImageFileID,
		Ingredients:  r.Ingredients,
	}
}

type recipeSearchResponse struct {
	Recipes []recipes.RecipeMatch `json:"recipes"`
}

// SearchRecipes godoc
// @Summary      Search recipes by ingredient (and optionally title/description)
// @Description  A term matches a recipe ingredient whose name contains it ("flour" matches "all-purpose flour"), ignoring case and plural "s". By default every term must match; match=any needs at least one. Results list matched_ingredients and are ranked by terms matched, then rating.
// @Tags         recipes
// @Produce      json
// @Param        ingredient   query  []string  false  "Ingredient term (repeatable)"
// @Param        ingredients  query  string    false  "Comma-separated ingredient terms"
// @Param        match        query  string    false  "all (default) or any"
// @Param        q            query  string    false  "Text to match in title/description"
// @Success      200  {object}  recipeSearchResponse
// @Router       /recipes/search [get]
func (h *Handler) SearchRecipes(c echo.Context) error {
	terms := c.QueryParams()["ingredient"]
	for _, t := range strings.Split(c.QueryParam("ingredients"), ",") {
		if strings.TrimSpace(t) != "" {
			terms = append(terms, t)
		}
	}
	match := strings.ToLower(c.QueryParam("match"))
	if match != "" && match != "all" && match != "any" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "match must be all or any"})
	}
	res, err := recipes.SearchRecipes(h.db, currentUserID(c), recipes.RecipeSearch{
		Query: c.QueryParam("q"), Ingredients: terms, MatchAny: match == "any",
	})
	if err != nil {
		klog.Errorf("error searching recipes: %s", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error searching recipes"})
	}
	if res == nil {
		res = []recipes.RecipeMatch{}
	}
	return c.JSON(http.StatusOK, recipeSearchResponse{Recipes: res})
}

// AddRecipe godoc
// @Summary      Create (or import) a recipe
// @Tags         recipes
// @Accept       json
// @Produce      json
// @Param        recipe  body  recipeRequest  true  "Recipe"
// @Success      200  {object}  recipes.Recipe
// @Router       /recipes [post]
func (h *Handler) AddRecipe(c echo.Context) error {
	var req recipeRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	if req.imageURLError() {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": imageURLRejected})
	}
	recipe, err := recipes.CreateRecipe(h.db, currentUserID(c), req.toInput())
	if err != nil {
		klog.Errorf("error creating recipe: %s", err)
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, recipe)
}

// GetRecipe godoc
// @Summary      Get a single recipe
// @Tags         recipes
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Success      200  {object}  recipes.Recipe
// @Failure      404  {object}  map[string]string
// @Router       /recipes/{recipe_id} [get]
func (h *Handler) GetRecipe(c echo.Context) error {
	recipe, err := recipes.GetRecipe(h.db, currentUserID(c), c.Param("recipe_id"))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "recipe not found"})
	}
	if err != nil {
		klog.Errorf("error getting recipe: %s", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error getting recipe"})
	}
	return c.JSON(http.StatusOK, recipe)
}

// UpdateRecipe godoc
// @Summary      Update a recipe
// @Tags         recipes
// @Accept       json
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Param        recipe  body  recipeRequest  true  "Recipe"
// @Success      200  {object}  recipes.Recipe
// @Router       /recipes/{recipe_id} [put]
func (h *Handler) UpdateRecipe(c echo.Context) error {
	var req recipeRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	if req.imageURLError() {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": imageURLRejected})
	}
	recipe, err := recipes.UpdateRecipe(h.db, currentUserID(c), c.Param("recipe_id"), req.toInput())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "recipe not found"})
	}
	if err != nil {
		klog.Errorf("error updating recipe: %s", err)
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, recipe)
}

// DeleteRecipe godoc
// @Summary      Delete a recipe
// @Tags         recipes
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Success      200  {object}  map[string]string
// @Router       /recipes/{recipe_id} [delete]
func (h *Handler) DeleteRecipe(c echo.Context) error {
	del := func() error { return recipes.DeleteRecipe(h.db, currentUserID(c), c.Param("recipe_id")) }
	if h.files != nil {
		del = func() error {
			return recipes.PurgeRecipe(c.Request().Context(), h.db, h.files, currentUserID(c), c.Param("recipe_id"))
		}
	}
	if err := del(); err != nil {
		klog.Errorf("error deleting recipe: %s", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error deleting recipe"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "success"})
}

// ArchiveRecipe godoc
// @Summary      Archive a recipe (hide it; restorable from Settings)
// @Tags         recipes
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Success      200  {object}  recipes.Recipe
// @Router       /recipes/{recipe_id}/archive [post]
func (h *Handler) ArchiveRecipe(c echo.Context) error {
	return h.setArchived(c, true)
}

// RestoreRecipe godoc
// @Summary      Restore an archived recipe
// @Tags         recipes
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Success      200  {object}  recipes.Recipe
// @Router       /recipes/{recipe_id}/restore [post]
func (h *Handler) RestoreRecipe(c echo.Context) error {
	return h.setArchived(c, false)
}

func (h *Handler) setArchived(c echo.Context, archived bool) error {
	recipe, err := recipes.SetRecipeArchived(h.db, currentUserID(c), c.Param("recipe_id"), archived)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "recipe not found"})
	}
	if err != nil {
		klog.Errorf("error setting recipe archived=%t: %s", archived, err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error updating recipe"})
	}
	return c.JSON(http.StatusOK, recipe)
}

type ratingRequest struct {
	Score int    `json:"score"`
	Notes string `json:"notes"`
}

// RateRecipe godoc
// @Summary      Rate a recipe (1-5)
// @Tags         recipes
// @Accept       json
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Param        rating  body  ratingRequest  true  "Rating"
// @Success      200  {object}  recipes.Rating
// @Router       /recipes/{recipe_id}/rating [put]
func (h *Handler) RateRecipe(c echo.Context) error {
	var req ratingRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	rating, err := recipes.UpsertRating(h.db, currentUserID(c), c.Param("recipe_id"), req.Score, req.Notes)
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, rating)
}

// GetRecipeRating godoc
// @Summary      Get the current user's rating for a recipe
// @Tags         recipes
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Success      200  {object}  recipes.Rating
// @Success      204  "the user hasn't rated this recipe yet"
// @Router       /recipes/{recipe_id}/rating [get]
func (h *Handler) GetRecipeRating(c echo.Context) error {
	rating, err := recipes.GetRating(h.db, currentUserID(c), c.Param("recipe_id"))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Not rated yet is a normal state, not an error.
		return c.NoContent(http.StatusNoContent)
	}
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error getting rating"})
	}
	return c.JSON(http.StatusOK, rating)
}
