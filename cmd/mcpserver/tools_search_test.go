package main

import "testing"

func TestSearchRecipesTool(t *testing.T) {
	s := newToolTestServer(t)
	for _, r := range []map[string]any{
		{"title": "Lemon Bars", "body_markdown": "x", "ingredients": []map[string]any{{"name": "all-purpose flour"}, {"name": "lemon"}}},
		{"title": "Pancakes", "body_markdown": "x", "ingredients": []map[string]any{{"name": "all-purpose flour"}, {"name": "eggs"}}},
	} {
		callTool(t, s, "import_recipe", r)
	}
	res := callTool(t, s, "search_recipes", map[string]any{"ingredients": []string{"flour", "egg"}})
	list := res["structuredContent"].(map[string]any)["recipes"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["title"] != "Pancakes" {
		t.Fatalf("all-terms search: %v", list)
	}
	matched := list[0].(map[string]any)["matched_ingredients"].([]any)
	if len(matched) != 2 {
		t.Fatalf("matched_ingredients: %v", matched)
	}
	anyRes := callTool(t, s, "search_recipes", map[string]any{"ingredients": []string{"lemon", "eggs"}, "match": "any"})
	if n := len(anyRes["structuredContent"].(map[string]any)["recipes"].([]any)); n != 2 {
		t.Fatalf("any-terms search returned %d", n)
	}
	if bad := callTool(t, s, "search_recipes", map[string]any{}); bad["isError"] != true {
		t.Fatal("empty search should be an error")
	}
	if bad := callTool(t, s, "search_recipes", map[string]any{"ingredients": []string{"x"}, "match": "most"}); bad["isError"] != true {
		t.Fatal("invalid match should be an error")
	}
}
