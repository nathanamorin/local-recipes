package main

import (
	"math"
	"testing"
)

func TestUnitTools(t *testing.T) {
	s := newToolTestServer(t)
	sc := func(r map[string]any) map[string]any { return r["structuredContent"].(map[string]any) }

	callTool(t, s, "log_ingredient_stock", map[string]any{"ingredient": "flour", "quantity": 1000, "unit": "g"})
	got := sc(callTool(t, s, "log_ingredient_stock", map[string]any{"ingredient": "flour", "delta": -0.5, "unit": "kg"}))
	if got["unit"] != "g" || math.Abs(got["quantity_on_hand"].(float64)-500) > 0.01 {
		t.Fatalf("kg delta should convert into g: %v", got)
	}
	if bad := callTool(t, s, "log_ingredient_stock", map[string]any{"ingredient": "flour", "delta": -2, "unit": "cup"}); bad["isError"] != true {
		t.Fatal("cups against grams should be rejected")
	}
	ch := sc(callTool(t, s, "change_ingredient_unit", map[string]any{"ingredient": "Flour", "unit": "lb"}))
	if ch["converted"] != true || math.Abs(ch["quantity"].(float64)-1.1023) > 0.001 {
		t.Fatalf("g -> lb: %v", ch)
	}
	if bad := callTool(t, s, "change_ingredient_unit", map[string]any{"ingredient": "flour", "unit": "cup"}); bad["isError"] != true {
		t.Fatal("lb -> cup without a quantity should be rejected")
	}
	if bad := callTool(t, s, "change_ingredient_unit", map[string]any{"ingredient": "unobtainium", "unit": "g"}); bad["isError"] != true {
		t.Fatal("unknown ingredient should error")
	}
}
