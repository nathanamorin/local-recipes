package main

import (
	"strings"
	"testing"
)

func TestPantryItemTools(t *testing.T) {
	s := newToolTestServer(t)
	sc := func(r map[string]any) map[string]any { return r["structuredContent"].(map[string]any) }
	errText := func(r map[string]any) string { return r["content"].([]any)[0].(map[string]any)["text"].(string) }

	callTool(t, s, "import_recipe", map[string]any{"title": "Omelet", "body_markdown": "x", "ingredients": []map[string]any{{"name": "egg"}}})
	callTool(t, s, "log_ingredient_stock", map[string]any{"ingredient": "eggs", "quantity": 6, "unit": "count"})
	callTool(t, s, "log_ingredient_stock", map[string]any{"ingredient": "sriracha", "quantity": 1, "unit": "bottle"})

	// Rename + category.
	if got := sc(callTool(t, s, "update_pantry_item", map[string]any{"ingredient": "sriracha", "new_name": "Sriracha sauce", "category": "condiments"})); got["name"] != "Sriracha sauce" || got["category"] != "condiments" {
		t.Fatalf("rename: %v", got)
	}
	// Onto an existing name: refused without merge, explains how.
	res := callTool(t, s, "update_pantry_item", map[string]any{"ingredient": "egg", "new_name": "eggs"})
	if res["isError"] != true || !strings.Contains(errText(res), "merge: true") {
		t.Fatalf("rename onto existing: %v", res)
	}
	merged := sc(callTool(t, s, "update_pantry_item", map[string]any{"ingredient": "egg", "new_name": "eggs", "merge": true}))
	if merged["name"] != "eggs" {
		t.Fatalf("merge: %v", merged)
	}
	// Delete protection: eggs is used by Omelet.
	res = callTool(t, s, "delete_pantry_item", map[string]any{"ingredient": "eggs"})
	if res["isError"] != true || !strings.Contains(errText(res), "Omelet") {
		t.Fatalf("referenced delete should fail naming the recipe: %v", res)
	}
	// Unreferenced delete works.
	if got := sc(callTool(t, s, "delete_pantry_item", map[string]any{"ingredient": "sriracha sauce"})); got["deleted"] != "Sriracha sauce" {
		t.Fatalf("unreferenced delete: %v", got)
	}
	if res := callTool(t, s, "delete_pantry_item", map[string]any{"ingredient": "sriracha sauce"}); res["isError"] != true {
		t.Fatal("deleting a missing item should error")
	}
}
