package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/nathanamorin/local-recipes/internal/recipes"
)

// withCoverFromURL, when sourceURL is set, downloads it into the recipe's
// image store and makes it the cover. A failed download doesn't undo the
// recipe save; it's reported alongside the result so the caller can retry
// with add_recipe_image_from_url.
func (d deps) withCoverFromURL(ctx context.Context, userID string, recipe *recipes.Recipe, sourceURL string) (*mcp.CallToolResult, error) {
	if strings.TrimSpace(sourceURL) == "" {
		return structuredResult(recipe)
	}
	f, err := recipes.AddRecipeFileFromURL(ctx, d.db, d.files, d.fetcher, userID, recipe.ID, sourceURL)
	if err == nil {
		var updated *recipes.Recipe
		if updated, err = recipes.SetRecipeImage(d.db, userID, recipe.ID, f.ID); err == nil {
			return structuredResult(updated)
		}
	}
	return structuredResult(map[string]any{
		"recipe":        recipe,
		"image_warning": fmt.Sprintf("recipe saved, but the image couldn't be added: %s", err),
	})
}

// --- list_recipe_images ---

type recipeIDArgs struct {
	RecipeID string `json:"recipe_id" jsonschema:"ID of the recipe, from list_recipes"`
}

func listRecipeImagesTool() mcp.Tool {
	return mcp.NewTool("list_recipe_images",
		mcp.WithDescription("List the images attached to a recipe (id, filename, type, size, url). The recipe's cover is the one whose id equals the recipe's image_file_id."),
		mcp.WithInputSchema[recipeIDArgs](),
		readOnly(),
	)
}

func listRecipeImagesHandler(d deps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		userID, err := userIDFromContext(ctx)
		if err != nil {
			return toolError(err)
		}
		var args recipeIDArgs
		if err := request.BindArguments(&args); err != nil {
			return toolError(err)
		}
		files, err := recipes.ListRecipeFiles(d.db, userID, args.RecipeID)
		if err != nil {
			return toolError(err)
		}
		if files == nil {
			files = []recipes.RecipeFile{}
		}
		return structuredResult(map[string]any{"images": files})
	}
}

// --- upload_recipe_image ---

type uploadImageArgs struct {
	RecipeID   string `json:"recipe_id" jsonschema:"ID of the recipe to attach the image to"`
	Filename   string `json:"filename,omitempty" jsonschema:"Original file name, e.g. 'pretzels.jpg'"`
	DataBase64 string `json:"data_base64" jsonschema:"The image bytes, base64-encoded. JPEG, PNG, GIF or WebP, at most 10 MB"`
	SetAsCover bool   `json:"set_as_cover,omitempty" jsonschema:"Also make this the recipe's cover image"`
}

func uploadRecipeImageTool() mcp.Tool {
	return mcp.NewTool("upload_recipe_image",
		mcp.WithDescription("Upload an image (base64) to a recipe's image store, optionally setting it as the cover. Prefer add_recipe_image_from_url when the image is on the web."),
		mcp.WithInputSchema[uploadImageArgs](),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func uploadRecipeImageHandler(d deps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		userID, err := userIDFromContext(ctx)
		if err != nil {
			return toolError(err)
		}
		var args uploadImageArgs
		if err := request.BindArguments(&args); err != nil {
			return toolError(err)
		}
		raw := args.DataBase64
		if i := strings.Index(raw, ";base64,"); i >= 0 && strings.HasPrefix(raw, "data:") {
			raw = raw[i+len(";base64,"):] // accept data: URLs too
		}
		if base64.StdEncoding.DecodedLen(len(raw)) > recipes.MaxFileBytes+3 {
			return toolError(recipes.ErrFileTooLarge)
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
		if err != nil {
			return toolError(fmt.Errorf("data_base64 is not valid base64: %w", err))
		}
		f, err := recipes.AddRecipeFile(ctx, d.db, d.files, userID, args.RecipeID, args.Filename, data, "")
		if err != nil {
			return toolError(err)
		}
		return d.fileResult(userID, f, args.SetAsCover)
	}
}

func (d deps) fileResult(userID string, f *recipes.RecipeFile, setAsCover bool) (*mcp.CallToolResult, error) {
	if !setAsCover {
		return structuredResult(f)
	}
	recipe, err := recipes.SetRecipeImage(d.db, userID, f.RecipeID, f.ID)
	if err != nil {
		return toolError(err)
	}
	return structuredResult(map[string]any{"image": f, "recipe": recipe})
}

// --- add_recipe_image_from_url ---

type imageFromURLArgs struct {
	RecipeID   string `json:"recipe_id" jsonschema:"ID of the recipe to attach the image to"`
	URL        string `json:"url" jsonschema:"Public http(s) URL of the image. It is downloaded and stored; the URL itself is only kept as the source"`
	SetAsCover bool   `json:"set_as_cover,omitempty" jsonschema:"Also make this the recipe's cover image"`
}

func addRecipeImageFromURLTool() mcp.Tool {
	return mcp.NewTool("add_recipe_image_from_url",
		mcp.WithDescription("Download an image from a public URL into a recipe's image store, optionally setting it as the cover."),
		mcp.WithInputSchema[imageFromURLArgs](),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(true),
	)
}

func addRecipeImageFromURLHandler(d deps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		userID, err := userIDFromContext(ctx)
		if err != nil {
			return toolError(err)
		}
		var args imageFromURLArgs
		if err := request.BindArguments(&args); err != nil {
			return toolError(err)
		}
		f, err := recipes.AddRecipeFileFromURL(ctx, d.db, d.files, d.fetcher, userID, args.RecipeID, args.URL)
		if err != nil {
			return toolError(err)
		}
		return d.fileResult(userID, f, args.SetAsCover)
	}
}

// --- get_recipe_image ---

type fileIDArgs struct {
	FileID string `json:"file_id" jsonschema:"ID of the image, from list_recipe_images or a recipe's image_file_id"`
}

func getRecipeImageTool() mcp.Tool {
	return mcp.NewTool("get_recipe_image",
		mcp.WithDescription("Fetch a recipe image so you can see it. Returns the image itself plus its metadata."),
		mcp.WithInputSchema[fileIDArgs](),
		readOnly(),
	)
}

func getRecipeImageHandler(d deps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		userID, err := userIDFromContext(ctx)
		if err != nil {
			return toolError(err)
		}
		var args fileIDArgs
		if err := request.BindArguments(&args); err != nil {
			return toolError(err)
		}
		f, err := recipes.GetRecipeFile(d.db, userID, args.FileID)
		if err != nil {
			return toolError(err)
		}
		src, err := d.files.Open(ctx, f.ID)
		if err != nil {
			return toolError(fmt.Errorf("image bytes are missing"))
		}
		defer src.Close()
		data, err := io.ReadAll(io.LimitReader(src, recipes.MaxFileBytes+1))
		if err != nil {
			return toolError(err)
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				mcp.NewTextContent(fmt.Sprintf("%s (%s, %d bytes) on recipe %s", f.Filename, f.ContentType, f.Size, f.RecipeID)),
				mcp.NewImageContent(base64.StdEncoding.EncodeToString(data), f.ContentType),
			},
		}, nil
	}
}

// --- set_recipe_cover ---

type setCoverArgs struct {
	RecipeID string `json:"recipe_id" jsonschema:"ID of the recipe"`
	FileID   string `json:"file_id" jsonschema:"ID of one of this recipe's images. Empty string removes the cover"`
}

func setRecipeCoverTool() mcp.Tool {
	return mcp.NewTool("set_recipe_cover",
		mcp.WithDescription("Set (or, with an empty file_id, remove) a recipe's cover image. The image must already be attached to that recipe."),
		mcp.WithInputSchema[setCoverArgs](),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func setRecipeCoverHandler(d deps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		userID, err := userIDFromContext(ctx)
		if err != nil {
			return toolError(err)
		}
		var args setCoverArgs
		if err := request.BindArguments(&args); err != nil {
			return toolError(err)
		}
		recipe, err := recipes.SetRecipeImage(d.db, userID, args.RecipeID, args.FileID)
		if err != nil {
			return toolError(err)
		}
		return structuredResult(recipe)
	}
}

// --- delete_recipe_image ---

func deleteRecipeImageTool() mcp.Tool {
	return mcp.NewTool("delete_recipe_image",
		mcp.WithDescription("Permanently delete a recipe image. If it was the cover, the recipe is left without one."),
		mcp.WithInputSchema[fileIDArgs](),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func deleteRecipeImageHandler(d deps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		userID, err := userIDFromContext(ctx)
		if err != nil {
			return toolError(err)
		}
		var args fileIDArgs
		if err := request.BindArguments(&args); err != nil {
			return toolError(err)
		}
		if err := recipes.DeleteRecipeFile(ctx, d.db, d.files, userID, args.FileID); err != nil {
			return toolError(err)
		}
		return structuredResult(map[string]any{"deleted": args.FileID})
	}
}
