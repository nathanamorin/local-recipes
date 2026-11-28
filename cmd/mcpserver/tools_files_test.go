package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"testing"
)

// testFetcher serves a tiny PNG for any URL containing "ok", errors otherwise.
type testFetcher struct{}

func tinyPNG() []byte {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	return buf.Bytes()
}

func (testFetcher) Get(_ context.Context, u string) ([]byte, string, error) {
	if bytes.Contains([]byte(u), []byte("ok")) {
		return append(tinyPNG(), []byte(u)...), u, nil // distinct bytes per URL (no dedup)
	}
	return nil, "", errors.New("404 not found")
}

func TestImageTools(t *testing.T) {
	s := newToolTestServer(t)
	sc := func(res map[string]any) map[string]any { return res["structuredContent"].(map[string]any) }

	// import_recipe with image_source_url stores the image and sets the cover.
	res := callTool(t, s, "import_recipe", map[string]any{
		"title": "Pretzels", "body_markdown": "x", "ingredients": []map[string]any{{"name": "flour"}},
		"image_source_url": "https://img.example.com/ok.png",
	})
	recipe := sc(res)
	recipeID := recipe["id"].(string)
	cover, _ := recipe["image_file_id"].(string)
	if cover == "" || recipe["image_url"] != "/api/files/"+cover {
		t.Fatalf("import with image_source_url didn't set a cover: %v", recipe)
	}

	// A failed download keeps the recipe and reports a warning.
	res = callTool(t, s, "import_recipe", map[string]any{
		"title": "Soup", "body_markdown": "x", "ingredients": []map[string]any{{"name": "leeks"}},
		"image_source_url": "https://img.example.com/missing.png",
	})
	if w, _ := sc(res)["image_warning"].(string); w == "" || sc(res)["recipe"] == nil {
		t.Fatalf("expected recipe + image_warning, got %v", sc(res))
	}

	// upload_recipe_image (data: URL form accepted) + set_as_cover.
	up := callTool(t, s, "upload_recipe_image", map[string]any{
		"recipe_id": recipeID, "filename": "mine.png", "set_as_cover": true,
		"data_base64": "data:image/png;base64," + base64.StdEncoding.EncodeToString(append(tinyPNG(), 0)),
	})
	if up["isError"] == true {
		t.Fatalf("upload failed: %v", up)
	}
	uploaded := sc(up)["image"].(map[string]any)
	if sc(up)["recipe"].(map[string]any)["image_file_id"] != uploaded["id"] {
		t.Fatal("set_as_cover didn't change the cover")
	}
	if bad := callTool(t, s, "upload_recipe_image", map[string]any{"recipe_id": recipeID, "data_base64": base64.StdEncoding.EncodeToString([]byte("<svg/>"))}); bad["isError"] != true {
		t.Fatal("non-image upload should fail")
	}

	// list + get (returns actual image content).
	list := sc(callTool(t, s, "list_recipe_images", map[string]any{"recipe_id": recipeID}))["images"].([]any)
	if len(list) != 2 {
		t.Fatalf("want 2 images, got %d", len(list))
	}
	got := callTool(t, s, "get_recipe_image", map[string]any{"file_id": uploaded["id"]})
	content := got["content"].([]any)
	img := content[1].(map[string]any)
	if img["type"] != "image" || img["mimeType"] != "image/png" || img["data"] == "" {
		t.Fatalf("get_recipe_image should return image content, got %v", content)
	}

	// update_recipe without image_file_id keeps the cover; "" clears it.
	upd := sc(callTool(t, s, "update_recipe", map[string]any{"recipe_id": recipeID, "title": "Pretzels!", "body_markdown": "x", "ingredients": []map[string]any{{"name": "flour"}}}))
	if upd["image_file_id"] != uploaded["id"] {
		t.Fatalf("update without image_file_id lost the cover: %v", upd["image_file_id"])
	}
	upd = sc(callTool(t, s, "update_recipe", map[string]any{"recipe_id": recipeID, "title": "Pretzels!", "body_markdown": "x", "ingredients": []map[string]any{{"name": "flour"}}, "image_file_id": ""}))
	if _, has := upd["image_file_id"]; has {
		t.Fatal(`image_file_id "" should clear the cover`)
	}

	// add from URL, set cover, delete it (cover cleared).
	fromURL := sc(callTool(t, s, "add_recipe_image_from_url", map[string]any{"recipe_id": recipeID, "url": "https://x.example/ok2.png"}))
	if fromURL["source_url"] != "https://x.example/ok2.png" {
		t.Fatalf("from url: %v", fromURL)
	}
	callTool(t, s, "set_recipe_cover", map[string]any{"recipe_id": recipeID, "file_id": cover})
	callTool(t, s, "delete_recipe_image", map[string]any{"file_id": cover})
	after := sc(callTool(t, s, "list_recipes", map[string]any{}))["recipes"].([]any)
	for _, r := range after {
		if m := r.(map[string]any); m["id"] == recipeID && m["image_file_id"] != nil {
			t.Fatal("deleting the cover image should clear the cover")
		}
	}
}
