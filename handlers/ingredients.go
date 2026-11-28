package handlers

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/nathanamorin/local-recipes/internal/recipes"
	"gorm.io/gorm"
	"k8s.io/klog/v2"
)

type ingredientListResponse struct {
	Ingredients []recipes.Ingredient `json:"ingredients"`
}

// ListIngredients godoc
// @Summary      List the current user's ingredients and stock levels
// @Tags         ingredients
// @Produce      json
// @Success      200  {object}  ingredientListResponse
// @Router       /ingredients [get]
func (h *Handler) ListIngredients(c echo.Context) error {
	list, err := recipes.ListIngredients(h.db, currentUserID(c))
	if err != nil {
		klog.Errorf("error listing ingredients: %s", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error listing ingredients"})
	}
	if list == nil {
		list = []recipes.Ingredient{}
	}
	return c.JSON(http.StatusOK, ingredientListResponse{Ingredients: list})
}

// ListLowStockIngredients godoc
// @Summary      List ingredients at or below their low-stock threshold
// @Tags         ingredients
// @Produce      json
// @Success      200  {object}  ingredientListResponse
// @Router       /ingredients/low-stock [get]
func (h *Handler) ListLowStockIngredients(c echo.Context) error {
	list, err := recipes.ListLowStock(h.db, currentUserID(c))
	if err != nil {
		klog.Errorf("error listing low-stock ingredients: %s", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error listing low-stock ingredients"})
	}
	if list == nil {
		list = []recipes.Ingredient{}
	}
	return c.JSON(http.StatusOK, ingredientListResponse{Ingredients: list})
}

type createIngredientRequest struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	DefaultUnit string `json:"default_unit"`
}

// AddIngredient godoc
// @Summary      Create (or find) an ingredient
// @Tags         ingredients
// @Accept       json
// @Produce      json
// @Param        ingredient  body  createIngredientRequest  true  "Ingredient"
// @Success      200  {object}  recipes.Ingredient
// @Router       /ingredients [post]
func (h *Handler) AddIngredient(c echo.Context) error {
	var req createIngredientRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	ing, err := recipes.FindOrCreateIngredient(h.db, currentUserID(c), req.Name, req.Category, req.DefaultUnit)
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, ing)
}

// DeleteIngredient godoc
// @Summary      Delete an ingredient
// @Tags         ingredients
// @Produce      json
// @Param        ingredient_id  path  string  true  "Ingredient ID"
// @Success      200  {object}  map[string]string
// @Router       /ingredients/{ingredient_id} [delete]
func (h *Handler) DeleteIngredient(c echo.Context) error {
	err := recipes.RemoveIngredient(h.db, currentUserID(c), c.Param("ingredient_id"))
	var inUse *recipes.ErrIngredientInUse
	switch {
	case err == nil:
		return c.JSON(http.StatusOK, map[string]string{"status": "success"})
	case errors.As(err, &inUse):
		return c.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "recipes": inUse.Recipes})
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.JSON(http.StatusNotFound, map[string]string{"error": "ingredient not found"})
	}
	klog.Errorf("error deleting ingredient: %s", err)
	return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error deleting ingredient"})
}

type updateIngredientRequest struct {
	Name     *string `json:"name"`
	Category *string `json:"category"`
	Merge    bool    `json:"merge"`
}

// UpdateIngredient godoc
// @Summary      Rename / recategorize a pantry item (optionally merging into an existing one)
// @Description  Renaming onto another item's name returns 409 with that item's id/name unless merge is true; merging repoints recipe lines and adds the stock together (converted to the target's unit).
// @Tags         ingredients
// @Accept       json
// @Produce      json
// @Param        ingredient_id  path  string                   true  "Ingredient ID"
// @Param        body           body  updateIngredientRequest  true  "Fields to change"
// @Success      200  {object}  recipes.Ingredient
// @Router       /ingredients/{ingredient_id} [patch]
func (h *Handler) UpdateIngredient(c echo.Context) error {
	var req updateIngredientRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	ing, err := recipes.UpdateIngredient(h.db, currentUserID(c), c.Param("ingredient_id"),
		recipes.IngredientUpdate{Name: req.Name, Category: req.Category, Merge: req.Merge})
	var exists *recipes.ErrIngredientExists
	if errors.As(err, &exists) {
		return c.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "existing": map[string]string{"id": exists.ID, "name": exists.Name}})
	}
	if err != nil {
		return stockError(c, err, "error updating ingredient")
	}
	return c.JSON(http.StatusOK, ing)
}

type stockAdjustRequest struct {
	// Delta is a relative change (e.g. -2 after using 2 cups, +12 after a
	// grocery run). Mutually exclusive with Quantity.
	Delta *float64 `json:"delta,omitempty"`
	// Quantity sets the absolute on-hand amount (e.g. after a pantry
	// recount). Mutually exclusive with Delta.
	Quantity *float64 `json:"quantity,omitempty"`
	Unit     string   `json:"unit"`
}

// UpdateIngredientStock godoc
// @Summary      Adjust or set an ingredient's on-hand stock level
// @Tags         ingredients
// @Accept       json
// @Produce      json
// @Param        ingredient_id  path  string  true  "Ingredient ID"
// @Param        stock  body  stockAdjustRequest  true  "Stock change"
// @Success      200  {object}  recipes.IngredientStock
// @Router       /ingredients/{ingredient_id}/stock [put]
func (h *Handler) UpdateIngredientStock(c echo.Context) error {
	var req stockAdjustRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	userID := currentUserID(c)
	ingredientID := c.Param("ingredient_id")

	var stock *recipes.IngredientStock
	var err error
	switch {
	case req.Quantity != nil:
		stock, err = recipes.SetStock(h.db, userID, ingredientID, *req.Quantity, req.Unit)
	case req.Delta != nil:
		stock, err = recipes.AdjustStock(h.db, userID, ingredientID, *req.Delta, req.Unit)
	default:
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "either delta or quantity is required"})
	}
	if err != nil {
		return stockError(c, err, "error updating stock")
	}
	return c.JSON(http.StatusOK, stock)
}

// stockError maps pantry errors to HTTP responses.
func stockError(c echo.Context, err error, logMsg string) error {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.JSON(http.StatusNotFound, map[string]string{"error": "ingredient not found"})
	case errors.Is(err, recipes.ErrIncompatibleUnit):
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	klog.Errorf("%s: %s", logMsg, err)
	return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
}

type changeUnitRequest struct {
	Unit      string   `json:"unit"`
	Quantity  *float64 `json:"quantity"`
	Threshold *float64 `json:"threshold"`
	DryRun    bool     `json:"dry_run"`
}

// ChangeIngredientUnit godoc
// @Summary      Change the unit a pantry item is tracked in
// @Description  On-hand quantity and low-stock threshold are converted when the units are compatible (g <-> lb, cup <-> ml, count <-> dozen). Otherwise quantity is required. dry_run previews the conversion without saving.
// @Tags         ingredients
// @Accept       json
// @Produce      json
// @Param        ingredient_id  path  string             true  "Ingredient ID"
// @Param        body           body  changeUnitRequest  true  "New unit (plus optional quantity/threshold in it)"
// @Success      200  {object}  recipes.UnitChange
// @Router       /ingredients/{ingredient_id}/unit [put]
func (h *Handler) ChangeIngredientUnit(c echo.Context) error {
	var req changeUnitRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	change, err := recipes.ChangeIngredientUnit(h.db, currentUserID(c), c.Param("ingredient_id"), req.Unit, req.Quantity, req.Threshold, req.DryRun)
	if err != nil {
		return stockError(c, err, "error changing unit")
	}
	return c.JSON(http.StatusOK, change)
}

type lowStockThresholdRequest struct {
	Threshold float64 `json:"threshold"`
}

// SetLowStockThreshold godoc
// @Summary      Set the quantity at/below which an ingredient is "low stock"
// @Tags         ingredients
// @Accept       json
// @Produce      json
// @Param        ingredient_id  path  string  true  "Ingredient ID"
// @Param        threshold  body  lowStockThresholdRequest  true  "Threshold"
// @Success      200  {object}  map[string]string
// @Router       /ingredients/{ingredient_id}/low-stock-threshold [put]
func (h *Handler) SetLowStockThreshold(c echo.Context) error {
	var req lowStockThresholdRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	if err := recipes.SetLowStockThreshold(h.db, currentUserID(c), c.Param("ingredient_id"), req.Threshold); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "success"})
}
