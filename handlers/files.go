package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/nathanamorin/local-recipes/internal/recipes"
	"github.com/nathanamorin/local-recipes/internal/safefetch"
	"gorm.io/gorm"
	"k8s.io/klog/v2"
)

type recipeFileListResponse struct {
	Files []recipes.RecipeFile `json:"files"`
}

// fileError maps file API errors to HTTP responses.
func fileError(c echo.Context, err error, what string) error {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.JSON(http.StatusNotFound, map[string]string{"error": what + " not found"})
	case errors.Is(err, recipes.ErrFileTooLarge), errors.Is(err, safefetch.ErrTooLarge):
		return c.JSON(http.StatusRequestEntityTooLarge, map[string]string{"error": recipes.ErrFileTooLarge.Error()})
	case errors.Is(err, recipes.ErrUnsupportedImage), errors.Is(err, recipes.ErrInvalidImage):
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	klog.Errorf("file API error: %s", err)
	return c.JSON(http.StatusInternalServerError, map[string]string{"error": "error handling file"})
}

// ListRecipeFiles godoc
// @Summary      List a recipe's images
// @Tags         files
// @Produce      json
// @Param        recipe_id  path  string  true  "Recipe ID"
// @Success      200  {object}  recipeFileListResponse
// @Router       /recipes/{recipe_id}/files [get]
func (h *Handler) ListRecipeFiles(c echo.Context) error {
	files, err := recipes.ListRecipeFiles(h.db, currentUserID(c), c.Param("recipe_id"))
	if err != nil {
		return fileError(c, err, "recipe")
	}
	if files == nil {
		files = []recipes.RecipeFile{}
	}
	return c.JSON(http.StatusOK, recipeFileListResponse{Files: files})
}

// UploadRecipeFile godoc
// @Summary      Upload an image to a recipe (multipart field "file", max 10 MB; JPEG, PNG, GIF or WebP)
// @Tags         files
// @Accept       multipart/form-data
// @Produce      json
// @Param        recipe_id  path      string  true  "Recipe ID"
// @Param        file       formData  file    true  "Image"
// @Success      201  {object}  recipes.RecipeFile
// @Router       /recipes/{recipe_id}/files [post]
func (h *Handler) UploadRecipeFile(c echo.Context) error {
	// Cap the whole request (file + multipart overhead) before parsing.
	req := c.Request()
	req.Body = http.MaxBytesReader(c.Response(), req.Body, recipes.MaxFileBytes+1<<20)
	fh, err := c.FormFile("file")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return fileError(c, recipes.ErrFileTooLarge, "")
		}
		return c.JSON(http.StatusBadRequest, map[string]string{"error": `send the image as multipart form field "file"`})
	}
	if fh.Size > recipes.MaxFileBytes {
		return fileError(c, recipes.ErrFileTooLarge, "")
	}
	src, err := fh.Open()
	if err != nil {
		return fileError(c, err, "")
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, recipes.MaxFileBytes+1))
	if err != nil {
		return fileError(c, err, "")
	}
	f, err := recipes.AddRecipeFile(c.Request().Context(), h.db, h.files, currentUserID(c), c.Param("recipe_id"), fh.Filename, data, "")
	if err != nil {
		return fileError(c, err, "recipe")
	}
	return c.JSON(http.StatusCreated, f)
}

type fromURLRequest struct {
	URL string `json:"url"`
}

// AddRecipeFileFromURL godoc
// @Summary      Download an image from a URL and attach it to a recipe
// @Tags         files
// @Accept       json
// @Produce      json
// @Param        recipe_id  path  string          true  "Recipe ID"
// @Param        body       body  fromURLRequest  true  "Public http(s) image URL"
// @Success      201  {object}  recipes.RecipeFile
// @Router       /recipes/{recipe_id}/files/from-url [post]
func (h *Handler) AddRecipeFileFromURL(c echo.Context) error {
	var req fromURLRequest
	if err := c.Bind(&req); err != nil || req.URL == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "url is required"})
	}
	f, err := recipes.AddRecipeFileFromURL(c.Request().Context(), h.db, h.files, h.fetcher, currentUserID(c), c.Param("recipe_id"), req.URL)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, recipes.ErrUnsupportedImage) ||
			errors.Is(err, recipes.ErrFileTooLarge) || errors.Is(err, safefetch.ErrTooLarge) {
			return fileError(c, err, "recipe")
		}
		// Fetch failures (bad URL, blocked address, 404, timeout) are the
		// caller's to fix, not server errors.
		return c.JSON(http.StatusUnprocessableEntity, map[string]string{"error": friendlyFetchError(err)})
	}
	return c.JSON(http.StatusCreated, f)
}

// friendlyFetchError explains a failed "from URL" download without
// leaking resolver/dialer internals.
func friendlyFetchError(err error) string {
	var status *safefetch.StatusError
	switch {
	case errors.Is(err, safefetch.ErrBlockedAddress):
		return "That URL points to a private or internal address, which isn't allowed. Use a public image URL."
	case errors.As(err, &status):
		return fmt.Sprintf("Couldn't download that image: the site returned %d.", status.Code)
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		return "Couldn't download that image: the site took too long to respond."
	case strings.Contains(err.Error(), "unsupported URL scheme") || strings.Contains(err.Error(), "invalid URL") ||
		strings.Contains(err.Error(), "no host") || strings.Contains(err.Error(), "credentials"):
		return "That isn't a valid http(s) image URL."
	}
	return "Couldn't download that image. Check that the URL links directly to a public image."
}

type setImageRequest struct {
	FileID string `json:"file_id"`
}

// SetRecipeImage godoc
// @Summary      Set (or clear with "") a recipe's cover image
// @Tags         files
// @Accept       json
// @Produce      json
// @Param        recipe_id  path  string           true  "Recipe ID"
// @Param        body       body  setImageRequest  true  "file_id of one of the recipe's files"
// @Success      200  {object}  recipes.Recipe
// @Router       /recipes/{recipe_id}/image [put]
func (h *Handler) SetRecipeImage(c echo.Context) error {
	var req setImageRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	recipe, err := recipes.SetRecipeImage(h.db, currentUserID(c), c.Param("recipe_id"), req.FileID)
	if err != nil {
		return fileError(c, err, "recipe")
	}
	return c.JSON(http.StatusOK, recipe)
}

// GetFile godoc
// @Summary      Fetch an image
// @Tags         files
// @Produce      image/jpeg,image/png,image/gif,image/webp
// @Param        file_id  path  string  true  "File ID"
// @Success      200
// @Router       /files/{file_id} [get]
func (h *Handler) GetFile(c echo.Context) error {
	f, err := recipes.GetRecipeFile(h.db, currentUserID(c), c.Param("file_id"))
	if err != nil {
		return fileError(c, err, "file")
	}
	src, err := h.files.Open(c.Request().Context(), f.ID)
	if err != nil {
		klog.Errorf("file %s has metadata but no bytes: %s", f.ID, err)
		return c.JSON(http.StatusNotFound, map[string]string{"error": "file not found"})
	}
	defer src.Close()

	hdr := c.Response().Header()
	hdr.Set("Content-Type", f.ContentType)
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// IDs are never reused and content never changes, but responses are
	// per-user (behind SSO), so cacheable only by the browser.
	hdr.Set("Cache-Control", "private, max-age=31536000, immutable")
	hdr.Set("ETag", fmt.Sprintf(`"%s"`, f.SHA256))
	hdr.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": f.Filename}))
	http.ServeContent(c.Response(), c.Request(), "", f.CreatedAt, src)
	return nil
}

// DeleteFile godoc
// @Summary      Delete an image (clears the cover if it was the recipe's cover)
// @Tags         files
// @Param        file_id  path  string  true  "File ID"
// @Success      204
// @Router       /files/{file_id} [delete]
func (h *Handler) DeleteFile(c echo.Context) error {
	if err := recipes.DeleteRecipeFile(c.Request().Context(), h.db, h.files, currentUserID(c), c.Param("file_id")); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fileError(c, err, "file")
		}
		// Metadata is deleted; the object may be orphaned. Log, don't fail.
		klog.Warningf("deleting file object %s: %s", c.Param("file_id"), err)
	}
	return c.NoContent(http.StatusNoContent)
}
