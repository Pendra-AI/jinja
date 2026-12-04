package jinja_test

import (
	"testing"

	"github.com/ardanlabs/jinja"
)

func sortData() map[string]any {
	return map[string]any{
		"people": []any{
			map[string]any{"name": "bob", "age": 30, "tags": []any{"x", "b"}},
			map[string]any{"name": "Alice", "age": 25, "tags": []any{"a"}},
			map[string]any{"name": "carol", "age": 30, "tags": []any{"c", "a"}},
			map[string]any{"name": "alice", "age": 40, "tags": []any{"b"}},
		},
		"nested": []any{
			map[string]any{"meta": map[string]any{"rank": 2}, "id": "a"},
			map[string]any{"meta": map[string]any{"rank": 1}, "id": "b"},
			map[string]any{"meta": map[string]any{"rank": 2}, "id": "c"},
		},
		"words":    []any{"banana", "Apple", "cherry", "apple"},
		"nums":     []any{3, 1.5, 2, true, 10},
		"numstrs":  []any{"10", "9", "100"},
		"d":        map[string]any{"b": 1, "a": 2, "C": 3},
		"s":        "dcBa",
		"pairs":    []any{[]any{2, "b"}, []any{1, "z"}, []any{2, "a"}},
		"mixed":    []any{3, "a", 1},
		"withnone": []any{2, nil, 1},
		"partial": []any{
			map[string]any{"p": 2, "id": "x"},
			map[string]any{"q": 1, "id": "y"},
			map[string]any{"p": 1, "id": "z"},
		},
	}
}

// TestSortFilterParity pins the sort filter to Jinja2. Every expected value is
// what Jinja2 3.1.6 renders for the same template and context, in the
// environment scripts/render_python.py sets up.
func TestSortFilterParity(t *testing.T) {
	tests := []struct {
		name string
		tmpl string
		want string
	}{
		{"case-insensitive by default, stable", `{{ words | sort | join(',') }}`, "Apple,apple,banana,cherry"},
		{"case-insensitive keeps input order of equal keys", `{{ ['b', 'A', 'a', 'B'] | sort | join(',') }}`, "A,a,b,B"},
		{"case_sensitive", `{{ ['b', 'A', 'a', 'B'] | sort(case_sensitive=true) | join(',') }}`, "A,B,a,b"},
		{"reverse and case_sensitive", `{{ ['b', 'A', 'a', 'B'] | sort(reverse=true, case_sensitive=true) | join(',') }}`, "b,a,B,A"},
		{"reverse is stable", `{{ words | sort(reverse=true) | join(',') }}`, "cherry,banana,Apple,apple"},
		{"positional reverse", `{{ words | sort(true) | join(',') }}`, "cherry,banana,Apple,apple"},
		{"positional case_sensitive", `{{ words | sort(false, true) | join(',') }}`, "Apple,apple,banana,cherry"},
		{"positional attribute", `{{ people | sort(false, false, 'age') | map(attribute='name') | join(',') }}`, "Alice,bob,carol,alice"},
		{"attribute", `{{ people | sort(attribute='age') | map(attribute='name') | join(',') }}`, "Alice,bob,carol,alice"},
		{"attribute is case-insensitive by default", `{{ people | sort(attribute='name') | map(attribute='name') | join(',') }}`, "Alice,alice,bob,carol"},
		{"attribute with case_sensitive", `{{ people | sort(attribute='name', case_sensitive=true) | map(attribute='name') | join(',') }}`, "Alice,alice,bob,carol"},
		{"attribute with reverse is stable", `{{ people | sort(attribute='age', reverse=true) | map(attribute='name') | join(',') }}`, "alice,bob,carol,Alice"},
		{"several attributes", `{{ people | sort(attribute='age,name') | map(attribute='name') | join(',') }}`, "Alice,bob,carol,alice"},
		{"dotted attribute", `{{ nested | sort(attribute='meta.rank') | map(attribute='id') | join(',') }}`, "b,a,c"},
		{"dotted attribute with an index", `{{ people | sort(attribute='tags.0') | map(attribute='name') | join(',') }}`, "Alice,alice,carol,bob"},
		{"attribute naming a list", `{{ people | sort(attribute='tags') | map(attribute='name') | join(',') }}`, "Alice,alice,carol,bob"},
		{"digit attribute indexes", `{% for p in pairs | sort(attribute='1') %}{{ p[0] }}{{ p[1] }},{% endfor %}`, "2a,2b,1z,"},
		{"integer attribute indexes", `{% for p in pairs | sort(attribute=0) %}{{ p[0] }}{{ p[1] }},{% endfor %}`, "1z,2b,2a,"},
		{"attribute every item lacks keeps the order", `{{ people | sort(attribute='missing') | map(attribute='name') | join(',') }}`, "bob,Alice,carol,alice"},
		{"lists compare element by element", `{% for p in pairs | sort %}{{ p[0] }}{{ p[1] }},{% endfor %}`, "1z,2a,2b,"},
		{"numeric strings sort as strings", `{{ numstrs | sort | join(',') }}`, "10,100,9"},
		{"bools, ints and floats sort together", `{{ nums | sort | join(',') }}`, "True,1.5,2,3,10"},
		{"a dict sorts its keys", `{{ d | sort | join(',') }}`, "a,b,C"},
		{"a string sorts its characters", `{{ s | sort | join(',') }}`, "a,B,c,d"},
		{"positional case_sensitive changes the order", `{{ ['b', 'A', 'a', 'B'] | sort(false, true) | join(',') }}`, "A,B,a,b"},
		{"attribute with case_sensitive changes the order", `{{ [{'n': 'b'}, {'n': 'A'}, {'n': 'a'}, {'n': 'B'}] | sort(attribute='n', case_sensitive=true) | map(attribute='n') | join(',') }}`, "A,B,a,b"},
		{"second attribute breaks ties", `{% for p in pairs | sort(attribute='0,1') %}{{ p[0] }}{{ p[1] }},{% endfor %}`, "1z,2a,2b,"},
		{"truthy reverse", `{{ words | sort(reverse=1) | join(',') }}`, "cherry,banana,Apple,apple"},
		{"a shorter list sorts first", `{% for p in [[1, 2], [1]] | sort %}{{ p | length }},{% endfor %}`, "1,2,"},
		{"integer attribute indexes a string", `{{ words | sort(attribute=1) | join(',') }}`, "banana,cherry,Apple,apple"},
		{"bool attribute indexes", `{{ words | sort(attribute=true) | join(',') }}`, "banana,cherry,Apple,apple"},
		{"negative attribute indexes from the end", `{% for p in pairs | sort(attribute=-1) %}{{ p[0] }}{{ p[1] }},{% endfor %}`, "2a,2b,1z,"},
		{"undefined attribute keeps the order", `{{ words | sort(attribute=nothing) | join(',') }}`, "banana,Apple,cherry,apple"},
		{"ints and floats compare exactly past 2^53", `{% for n in [9007199254740993, 9007199254740992.0, 9007199254740992] | sort %}{{ 'f' if n is float else n - 9007199254740992 }},{% endfor %}`, "f,0,1,"},
		{"empty list", `{{ [] | sort | length }}`, "0"},
		{"undefined", `{{ nothing | sort | length }}`, "0"},
		{
			"tool results back into call order (Qwen4)",
			`{% set order = namespace(pending=[]) %}{% for p in [2, 0, 1] %}{% set order.pending = order.pending + [{'position': p, 'message': 'm' ~ p}] %}{% endfor %}{% for item in order.pending | sort(attribute='position') %}{{ item.message }}{% endfor %}`,
			"m0m1m2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			renderSortCase(t, tt.tmpl, tt.want)
		})
	}
}

// TestSortFilterTolerance covers keys Python cannot order, where Jinja2 raises
// (TypeError, or UndefinedError for an attribute only some items have). A
// render error would cost a chat request its template, so these sort by type
// instead: none and undefined, then numbers, strings, lists and dicts.
func TestSortFilterTolerance(t *testing.T) {
	tests := []struct {
		name string
		tmpl string
		want string
	}{
		{"numbers before strings", `{{ mixed | sort | join(',') }}`, "1,3,a"},
		{"none first", `{{ withnone | sort | join(',') }}`, ",1,2"},
		{"missing attribute first", `{{ partial | sort(attribute='p') | map(attribute='id') | join(',') }}`, "y,z,x"},
		{"missing attribute last when reversed", `{{ partial | sort(attribute='p', reverse=true) | map(attribute='id') | join(',') }}`, "x,z,y"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			renderSortCase(t, tt.tmpl, tt.want)
		})
	}
}

// TestSortFilterLeavesInputUnchanged checks that sort returns a new list.
func TestSortFilterLeavesInputUnchanged(t *testing.T) {
	renderSortCase(t, `{% set s = words | sort %}{{ words | join(',') }}`, "banana,Apple,cherry,apple")
}

func renderSortCase(t *testing.T, src, want string) {
	t.Helper()
	tmpl, err := jinja.Compile(src)
	if err != nil {
		t.Fatalf("compile %q: %v", src, err)
	}
	got, err := tmpl.Render(sortData())
	if err != nil {
		t.Fatalf("render %q: %v", src, err)
	}
	if got != want {
		t.Errorf("%q = %q, want %q", src, got, want)
	}
}
