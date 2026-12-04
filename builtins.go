package jinja

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// cachedBuiltins is a read-only scope populated once with all built-in
// globals and filters. It is shared across every render — no code path
// writes to the builtins scope (only chained reads through parent
// links and lookupFilter), so a single shared instance is safe and
// avoids ~20 allocations per render.
var cachedBuiltins = func() *scope {
	s := newScope(nil)
	registerGlobals(s)
	registerFilters(s)
	return s
}()

// =============================================================================
// Global functions
// =============================================================================

func registerGlobals(s *scope) {
	s.set("namespace", NewCallable("namespace", builtinNamespace))
	s.set("raise_exception", NewCallable("raise_exception", builtinRaiseException))
	s.set("range", NewCallable("range", builtinRange))
	s.set("joiner", NewCallable("joiner", builtinJoiner))
	s.set("dict", newOrderedCallable("dict", builtinDict))
	s.set("cycler", NewCallable("cycler", builtinCycler))
	s.set("strftime_now", NewCallable("strftime_now", builtinStrftimeNow))
}

func builtinNamespace(args []Value, kwargs map[string]Value) (Value, error) {
	d := NewDict()
	dict := d.AsDict()
	for k, v := range kwargs {
		dict.Set(k, v)
	}
	return d, nil
}

func builtinRaiseException(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return Undefined(), fmt.Errorf("raise_exception: missing message")
	}
	return Undefined(), fmt.Errorf("%s", printValue(args[0]))
}

func builtinRange(args []Value, kwargs map[string]Value) (Value, error) {
	var start, stop, step int64
	switch len(args) {
	case 1:
		start = 0
		stop = toInt64(args[0])
		step = 1
	case 2:
		start = toInt64(args[0])
		stop = toInt64(args[1])
		step = 1
	case 3:
		start = toInt64(args[0])
		stop = toInt64(args[1])
		step = toInt64(args[2])
	default:
		return Undefined(), fmt.Errorf("range: expected 1-3 arguments, got %d", len(args))
	}

	if step == 0 {
		return Undefined(), fmt.Errorf("range: step must not be zero")
	}

	var items []Value
	if step > 0 {
		for i := start; i < stop; i += step {
			items = append(items, NewInt(i))
		}
	} else {
		for i := start; i > stop; i += step {
			items = append(items, NewInt(i))
		}
	}

	return NewList(items), nil
}

func builtinJoiner(args []Value, kwargs map[string]Value) (Value, error) {
	sep := ""
	if len(args) > 0 {
		sep = printValue(args[0])
	}

	first := true
	return NewCallable("joiner", func(args []Value, kwargs map[string]Value) (Value, error) {
		if first {
			first = false
			return NewString(""), nil
		}
		return NewString(sep), nil
	}), nil
}

// builtinDict is Python's dict(): an optional mapping or iterable of key/value
// pairs, shallow-copied, then the keyword arguments, which win on a clash.
// Chat templates copy a message with one field changed this way
// (dict(msg, content=…)); dropping the mapping loses the message's role.
func builtinDict(args []Value, kwargs *Dict) (Value, error) {
	if len(args) > 1 {
		return Undefined(), fmt.Errorf("dict expected at most 1 argument, got %d", len(args))
	}
	d := NewDict()
	dict := d.AsDict()
	if len(args) == 1 {
		switch src := args[0]; {
		case src.IsDict():
			sd := src.AsDict()
			for _, k := range sd.Keys {
				dict.Set(k, sd.Data[k])
			}
		case src.IsList():
			for i, item := range src.AsList().Items {
				if !item.IsList() || len(item.AsList().Items) != 2 {
					return Undefined(), fmt.Errorf("dict: sequence element #%d is not a key/value pair", i)
				}
				pair := item.AsList().Items
				dict.Set(printValue(pair[0]), pair[1])
			}
		default:
			return Undefined(), fmt.Errorf("dict: %s is not a mapping", src.String())
		}
	}
	for _, k := range kwargs.Keys {
		dict.Set(k, kwargs.Data[k])
	}
	return d, nil
}

func builtinStrftimeNow(args []Value, kwargs map[string]Value) (Value, error) {
	format := "%Y-%m-%d"
	if len(args) > 0 {
		format = printValue(args[0])
	}

	// Convert Python strftime format to Go time format.
	now := time.Now()
	goFmt := strftimeToGo(format)
	return NewString(now.Format(goFmt)), nil
}

// strftimeToGo converts a Python strftime format string to a Go time format.
func strftimeToGo(format string) string {
	r := strings.NewReplacer(
		"%Y", "2006",
		"%m", "01",
		"%d", "02",
		"%H", "15",
		"%M", "04",
		"%S", "05",
		"%B", "January",
		"%b", "Jan",
		"%A", "Monday",
		"%a", "Mon",
		"%p", "PM",
		"%I", "03",
		"%Z", "MST",
		"%%", "%",
	)
	return r.Replace(format)
}

func builtinCycler(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return Undefined(), fmt.Errorf("cycler: expected at least one argument")
	}

	idx := 0
	items := make([]Value, len(args))
	copy(items, args)

	d := NewDict()
	dict := d.AsDict()
	dict.Set("current", items[0])
	dict.Set("next", NewCallable("cycler.next", func(a []Value, kw map[string]Value) (Value, error) {
		v := items[idx]
		idx = (idx + 1) % len(items)
		dict.Set("current", items[idx])
		return v, nil
	}))
	dict.Set("reset", NewCallable("cycler.reset", func(a []Value, kw map[string]Value) (Value, error) {
		idx = 0
		dict.Set("current", items[0])
		return None(), nil
	}))

	return d, nil
}

// =============================================================================
// Filter functions
// =============================================================================

func registerFilters(s *scope) {
	filters := map[string]func([]Value, map[string]Value) (Value, error){
		"tojson":     filterTojson,
		"from_json":  filterFromjson,
		"fromjson":   filterFromjson,
		"items":      filterItems,
		"join":       filterJoin,
		"default":    filterDefault,
		"d":          filterDefault,
		"trim":       filterTrim,
		"lower":      filterLower,
		"upper":      filterUpper,
		"title":      filterTitle,
		"capitalize": filterCapitalize,
		"first":      filterFirst,
		"last":       filterLast,
		"length":     filterLength,
		"count":      filterLength,
		"reverse":    filterReverse,
		"sort":       filterSort,
		"unique":     filterUnique,
		"list":       filterList,
		"int":        filterInt,
		"float":      filterFloatConv,
		"string":     filterString,
		"safe":       filterSafe,
		"replace":    filterReplace,
		"format":     filterFormat,
		"round":      filterRound,
		"abs":        filterAbs,
		"map":        filterMap,
		"select":     filterSelect,
		"reject":     filterReject,
		"selectattr": filterSelectattr,
		"rejectattr": filterRejectattr,
		"indent":     filterIndent,
		"wordcount":  filterWordcount,
		"escape":     filterEscape,
		"e":          filterEscape,
		"dictsort":   filterDictsort,
		"max":        filterMax,
		"min":        filterMin,
		"sum":        filterSum,
		"batch":      filterBatch,
	}

	for name, fn := range filters {
		s.set("__filter_"+name, NewCallable(name, fn))
	}
}

// lookupFilter retrieves a filter callable from the scope chain.
func lookupFilter(s *scope, name string) (Value, bool) {
	return s.get("__filter_" + name)
}

// =============================================================================
// Test evaluation
// =============================================================================

func evalTest(name string, val Value, args []Value) (bool, error) {
	switch name {
	case "defined":
		return !val.IsUndefined(), nil
	case "undefined":
		return val.IsUndefined(), nil
	case "none":
		return val.IsNone(), nil
	case "boolean":
		return val.IsBool(), nil
	case "integer":
		return val.IsInt(), nil
	case "float":
		return val.IsFloat(), nil
	case "number":
		return val.IsNumber(), nil
	case "string":
		return val.IsString(), nil
	case "mapping":
		return val.IsDict(), nil
	case "iterable":
		return val.IsList() || val.IsDict() || val.IsString(), nil
	case "sequence":
		return val.IsList(), nil
	case "callable":
		return val.IsCallable(), nil
	case "true":
		return val.IsBool() && val.AsBool(), nil
	case "false":
		return val.IsBool() && !val.AsBool(), nil
	case "eq", "equalto", "==":
		if len(args) < 1 {
			return false, fmt.Errorf("test %q requires an argument", name)
		}
		return val.Equals(args[0]), nil
	case "ne", "!=":
		if len(args) < 1 {
			return false, fmt.Errorf("test %q requires an argument", name)
		}
		return !val.Equals(args[0]), nil
	case "gt", "greaterthan", ">":
		if len(args) < 1 {
			return false, nil
		}
		return compareValues(val, args[0]) > 0, nil
	case "ge", ">=":
		if len(args) < 1 {
			return false, nil
		}
		return compareValues(val, args[0]) >= 0, nil
	case "lt", "lessthan", "<":
		if len(args) < 1 {
			return false, nil
		}
		return compareValues(val, args[0]) < 0, nil
	case "le", "<=":
		if len(args) < 1 {
			return false, nil
		}
		return compareValues(val, args[0]) <= 0, nil
	case "in":
		if len(args) < 1 {
			return false, nil
		}
		return containsValue(args[0], val), nil
	case "odd":
		if val.IsInt() {
			return val.AsInt()%2 != 0, nil
		}
		return false, nil
	case "even":
		if val.IsInt() {
			return val.AsInt()%2 == 0, nil
		}
		return false, nil
	case "upper":
		if val.IsString() {
			s := val.AsString()
			return s == strings.ToUpper(s), nil
		}
		return false, nil
	case "lower":
		if val.IsString() {
			s := val.AsString()
			return s == strings.ToLower(s), nil
		}
		return false, nil
	case "sameas":
		if len(args) < 1 {
			return false, nil
		}
		return val.Equals(args[0]), nil
	}

	return false, fmt.Errorf("unknown test %q", name)
}

// =============================================================================
// Filter implementations
// =============================================================================

func filterTojson(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}

	// indent < 0 is the compact form; indent >= 0 is Python's indented form,
	// where indent=0 still breaks lines but indents nothing.
	indent := -1
	if v, ok := kwargs["indent"]; ok && !v.IsNone() && !v.IsUndefined() {
		indent = max(int(toInt64(v)), 0)
	}

	// Direct Value-tree encoder. Bypasses an intermediate map[string]any/[]any
	// tree and json.Marshal's reflection path, and walks Dict.Keys so a dict's
	// insertion order survives, as it does in Python.
	var sb strings.Builder
	if err := encodeValueJSON(&sb, args[0], indent, 0); err != nil {
		return NewString(""), nil
	}
	return NewString(sb.String()), nil
}

// encodeValueJSON writes the JSON encoding of v directly into sb without
// going through an intermediate Go-typed tree. indent < 0 selects the compact
// form; otherwise each nesting level is indented by indent spaces, and depth is
// the current nesting level.
//
// The output matches Python json.dumps's defaults so that prompts rendered by
// this engine are byte-for-byte identical to those produced by HuggingFace's
// reference Jinja2 implementation:
//
//   - Dict keys are emitted in insertion order, never sorted (sort_keys=False).
//   - Compact: item separator ", " (with a trailing space), key/value
//     separator ": ".
//   - Indented (indent=N): item separator "," followed by a newline, key/value
//     separator ": ", every item on its own line indented N spaces per level,
//     the closing bracket on its own line at the parent's level, and an empty
//     list/dict still written "[]" / "{}".
//   - HTML metacharacters '&', '<', '>' are NOT escaped to \u0026 / \u003c /
//     \u003e (Go's encoding/json escapes these by default; Python does not).
//
// Any of these differences would otherwise change the tokenization of every
// tool definition that ends up in a chat prompt.
func encodeValueJSON(sb *strings.Builder, v Value, indent, depth int) error {
	switch v.kind {
	case KindUndefined, KindNone, KindCallable:
		sb.WriteString("null")
		return nil

	case KindBool:
		if v.AsBool() {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
		return nil

	case KindInt:
		var buf [20]byte
		sb.Write(strconv.AppendInt(buf[:0], v.AsInt(), 10))
		return nil

	case KindFloat:
		f := v.AsFloat()
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return fmt.Errorf("tojson: cannot encode %v", f)
		}
		var buf [32]byte
		sb.Write(strconv.AppendFloat(buf[:0], f, 'g', -1, 64))
		return nil

	case KindString:
		return encodeJSONString(sb, v.AsString())

	case KindList:
		items := v.AsList().Items
		if len(items) == 0 {
			sb.WriteString("[]")
			return nil
		}
		sb.WriteByte('[')
		for i, item := range items {
			writeJSONItemSeparator(sb, i, indent, depth+1)
			if err := encodeValueJSON(sb, item, indent, depth+1); err != nil {
				return err
			}
		}
		writeJSONClose(sb, indent, depth)
		sb.WriteByte(']')
		return nil

	case KindDict:
		d := v.AsDict()
		if len(d.Keys) == 0 {
			sb.WriteString("{}")
			return nil
		}
		sb.WriteByte('{')
		for i, key := range d.Keys {
			writeJSONItemSeparator(sb, i, indent, depth+1)
			if err := encodeJSONString(sb, key); err != nil {
				return err
			}
			sb.WriteString(": ")
			if err := encodeValueJSON(sb, d.Data[key], indent, depth+1); err != nil {
				return err
			}
		}
		writeJSONClose(sb, indent, depth)
		sb.WriteByte('}')
		return nil
	}

	sb.WriteString("null")
	return nil
}

// writeJSONItemSeparator writes what precedes the i-th item of a list or dict
// whose items sit at nesting level depth: ", " between compact items, or, when
// indented, a "," after the previous item and then a newline and the item's
// indentation.
func writeJSONItemSeparator(sb *strings.Builder, i, indent, depth int) {
	if indent < 0 {
		if i > 0 {
			sb.WriteString(", ")
		}
		return
	}
	if i > 0 {
		sb.WriteByte(',')
	}
	sb.WriteByte('\n')
	writeJSONIndent(sb, indent*depth)
}

// writeJSONClose writes the newline and indentation that precede the closing
// bracket of a non-empty list or dict at nesting level depth. Compact output
// has none.
func writeJSONClose(sb *strings.Builder, indent, depth int) {
	if indent < 0 {
		return
	}
	sb.WriteByte('\n')
	writeJSONIndent(sb, indent*depth)
}

func writeJSONIndent(sb *strings.Builder, n int) {
	for range n {
		sb.WriteByte(' ')
	}
}

// encodeJSONString writes the JSON encoding of s without HTML-escaping (no
// \u0026 / \u003c / \u003e), matching Python json.dumps's default behaviour.
func encodeJSONString(sb *strings.Builder, s string) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	// json.Encoder.Encode appends a trailing newline; strip it.
	out := buf.Bytes()
	if n := len(out); n > 0 && out[n-1] == '\n' {
		out = out[:n-1]
	}
	sb.Write(out)
	return nil
}

func filterFromjson(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsString() {
		return Undefined(), nil
	}

	var result any
	if err := json.Unmarshal([]byte(args[0].AsString()), &result); err != nil {
		return Undefined(), fmt.Errorf("fromjson: %w", err)
	}

	return FromGoValue(result), nil
}

func filterItems(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || args[0].IsUndefined() {
		return NewList(nil), nil
	}

	// Python jinja2's |items filter raises TemplateError when applied to
	// anything that isn't a mapping, and several chat templates rely on
	// that error to bail out of an unsupported branch (e.g. when a
	// tool_call's `arguments` is a JSON string instead of an object).
	// Silently returning an empty list here let those templates render
	// invalid prompts. The wording deliberately matches Python jinja2 so
	// templates that surface this string get an identical message.
	if !args[0].IsDict() {
		//lint:ignore ST1005 message text mirrors Python jinja2 verbatim
		return Undefined(), fmt.Errorf("Can only get item pairs from a mapping.")
	}

	d := args[0].AsDict()
	items := make([]Value, 0, d.Len())
	for _, key := range d.Keys {
		pair := NewList([]Value{NewString(key), d.Data[key]})
		items = append(items, pair)
	}

	return NewList(items), nil
}

func filterJoin(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}

	if !args[0].IsList() {
		return NewString(printValue(args[0])), nil
	}

	sep := ""
	if len(args) > 1 {
		sep = printValue(args[1])
	}
	if s, ok := kwargs["d"]; ok {
		sep = printValue(s)
	}

	attr := ""
	if a, ok := kwargs["attribute"]; ok {
		attr = printValue(a)
	}

	list := args[0].AsList()
	parts := make([]string, list.Len())
	for i, item := range list.Items {
		if attr != "" && item.IsDict() {
			v, ok := item.AsDict().Get(attr)
			if ok {
				item = v
			}
		}
		parts[i] = printValue(item)
	}

	return NewString(strings.Join(parts, sep)), nil
}

func filterDefault(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return Undefined(), nil
	}

	val := args[0]
	defVal := NewString("")
	if len(args) > 1 {
		defVal = args[1]
	}

	boolean := false
	if b, ok := kwargs["boolean"]; ok && b.IsBool() {
		boolean = b.AsBool()
	}

	if val.IsUndefined() {
		return defVal, nil
	}

	if boolean && !val.IsTruthy() {
		return defVal, nil
	}

	return val, nil
}

func filterTrim(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}
	s := printValue(args[0])
	if len(args) > 1 {
		chars := printValue(args[1])
		s = strings.Trim(s, chars)
	} else {
		s = strings.TrimSpace(s)
	}
	return NewString(s), nil
}

func filterLower(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}
	return NewString(strings.ToLower(printValue(args[0]))), nil
}

func filterUpper(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}
	return NewString(strings.ToUpper(printValue(args[0]))), nil
}

func filterTitle(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}

	s := printValue(args[0])
	runes := []rune(s)
	inWord := false
	for i, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if !inWord {
				runes[i] = unicode.ToUpper(r)
				inWord = true
			} else {
				runes[i] = unicode.ToLower(r)
			}
		} else {
			inWord = false
		}
	}
	return NewString(string(runes)), nil
}

func filterCapitalize(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}
	s := printValue(args[0])
	if len(s) == 0 {
		return NewString(""), nil
	}
	runes := []rune(s)
	runes[0] = unicode.ToUpper(runes[0])
	for i := 1; i < len(runes); i++ {
		runes[i] = unicode.ToLower(runes[i])
	}
	return NewString(string(runes)), nil
}

func filterFirst(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return Undefined(), nil
	}
	l := args[0].AsList()
	if l.Len() == 0 {
		return Undefined(), nil
	}
	return l.Get(0), nil
}

func filterLast(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return Undefined(), nil
	}
	l := args[0].AsList()
	if l.Len() == 0 {
		return Undefined(), nil
	}
	return l.Get(l.Len() - 1), nil
}

func filterLength(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewInt(0), nil
	}

	v := args[0]
	switch {
	case v.IsList():
		return NewInt(int64(v.AsList().Len())), nil
	case v.IsDict():
		return NewInt(int64(v.AsDict().Len())), nil
	case v.IsString():
		return NewInt(int64(len([]rune(v.AsString())))), nil
	}

	return NewInt(0), nil
}

func filterReverse(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewList(nil), nil
	}

	v := args[0]
	if v.IsString() {
		runes := []rune(v.AsString())
		for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
			runes[i], runes[j] = runes[j], runes[i]
		}
		return NewString(string(runes)), nil
	}

	if v.IsList() {
		src := v.AsList().Items
		items := make([]Value, len(src))
		for i, item := range src {
			items[len(src)-1-i] = item
		}
		return NewList(items), nil
	}

	return v, nil
}

// filterSort is Jinja2's sort(value, reverse=False, case_sensitive=False,
// attribute=None). The arguments may be passed by position or keyword. A string
// sorts its characters and a dict its keys, as Python's sorted() does. The sort
// is stable in both directions: items with equal keys keep their input order.
//
// attribute names what to sort by. A dot walks into the item ("a.b", "args.0":
// a part made only of digits is a list index), and a comma gives several keys,
// compared in turn ("role,name"). Unless case_sensitive is true, string keys are
// compared lowercased.
//
// Where Jinja2 raises because Python cannot order two keys (a number against a
// string, None, a missing attribute), this sorts them by type instead, so a
// template that rendered before keeps rendering. See sortCompare.
func filterSort(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewList(nil), nil
	}

	var items []Value
	switch v := args[0]; {
	case v.IsList():
		items = v.AsList().Items // only read: the sort permutes idx
	case v.IsString():
		for _, r := range v.AsString() {
			items = append(items, NewString(string(r)))
		}
	case v.IsDict():
		for _, k := range v.AsDict().Keys {
			items = append(items, NewString(k))
		}
	default:
		return NewList(nil), nil
	}

	param := func(pos int, name string) (Value, bool) {
		if v, ok := kwargs[name]; ok {
			return v, true
		}
		if len(args) > pos {
			return args[pos], true
		}
		return Undefined(), false
	}

	reverse := false
	if v, ok := param(1, "reverse"); ok {
		reverse = v.IsTruthy()
	}
	caseSensitive := false
	if v, ok := param(2, "case_sensitive"); ok {
		caseSensitive = v.IsTruthy()
	}
	var paths [][]Value
	if v, ok := param(3, "attribute"); ok {
		paths = attributePaths(v)
	}

	keys := make([][]Value, len(items))
	for i, item := range items {
		keys[i] = sortKey(item, paths, caseSensitive)
	}

	idx := make([]int, len(items))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool {
		c := compareKeyLists(keys[idx[i]], keys[idx[j]])
		if reverse {
			return c > 0
		}
		return c < 0
	})

	sorted := make([]Value, len(items))
	for i, k := range idx {
		sorted[i] = items[k]
	}
	return NewList(sorted), nil
}

// attributePaths parses a sort attribute as Jinja2's make_multi_attrgetter
// does: commas separate keys, dots separate the steps of one key, and a step
// made only of digits is an integer. No attribute (none or undefined) is one
// key with no steps, the item itself. Only none means no attribute: an
// undefined one is a step that finds nothing, so every key is undefined and the
// input order stands, as in Jinja2.
func attributePaths(attr Value) [][]Value {
	switch {
	case attr.IsNone():
		return nil
	case !attr.IsString():
		return [][]Value{{attr}}
	}

	var paths [][]Value
	for key := range strings.SplitSeq(attr.AsString(), ",") {
		var path []Value
		for part := range strings.SplitSeq(key, ".") {
			step := NewString(part)
			if isASCIIDigits(part) {
				if n, err := strconv.ParseInt(part, 10, 64); err == nil {
					step = NewInt(n)
				}
			}
			path = append(path, step)
		}
		paths = append(paths, path)
	}
	return paths
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// sortKey is the list of values item sorts by: the item itself when there is
// no attribute, otherwise one value per attribute path. Strings are lowercased
// unless caseSensitive, as Jinja2's ignore_case does (only the key itself, not
// strings nested inside it).
func sortKey(item Value, paths [][]Value, caseSensitive bool) []Value {
	if len(paths) == 0 {
		paths = [][]Value{nil}
	}
	key := make([]Value, len(paths))
	for i, path := range paths {
		v := item
		for _, step := range path {
			v = sortGetItem(v, step)
		}
		if !caseSensitive && v.IsString() {
			v = NewString(strings.ToLower(v.AsString()))
		}
		key[i] = v
	}
	return key
}

// sortGetItem is one step of an attribute path, following Python's obj[step]:
// a string step looks up a dict key, and an integer (or bool) step indexes a
// list or a string, from the end when negative. Anything else is undefined.
func sortGetItem(obj, step Value) Value {
	if obj.IsDict() && step.IsString() {
		if v, ok := obj.AsDict().Get(step.AsString()); ok {
			return v
		}
		return Undefined()
	}
	if !step.IsInt() && !step.IsBool() {
		return Undefined()
	}
	i := toInt64(step)
	switch {
	case obj.IsList():
		items := obj.AsList().Items
		if i < 0 {
			i += int64(len(items))
		}
		if i >= 0 && i < int64(len(items)) {
			return items[i]
		}
	case obj.IsString():
		runes := []rune(obj.AsString())
		if i < 0 {
			i += int64(len(runes))
		}
		if i >= 0 && i < int64(len(runes)) {
			return NewString(string(runes[i]))
		}
	}
	return Undefined()
}

// compareKeyLists orders two sort keys element by element, as Python orders
// lists: the first unequal pair decides, and a key that runs out first sorts
// first.
func compareKeyLists(a, b []Value) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := sortCompare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a), len(b))
}

// sortRank groups values that Python can order against each other. Values of
// different ranks are ones Python refuses to compare; sortCompare orders them
// by rank so the sort stays a consistent total order instead of failing.
func sortRank(v Value) int {
	switch {
	case v.IsUndefined() || v.IsNone():
		return 0
	case v.IsBool() || v.IsNumber():
		return 1
	case v.IsString():
		return 2
	case v.IsList():
		return 3
	case v.IsDict():
		return 4
	}
	return 5
}

// compareIntFloat compares an int with a float exactly, as Python does. Going
// through float64 alone would round ints above 2^53, and the sort would stop
// being a consistent order. NaN sorts first, as cmp.Compare puts it.
func compareIntFloat(i int64, f float64) int {
	switch {
	case math.IsNaN(f):
		return 1
	case f >= math.MaxInt64: // 2^63, past every int64
		return -1
	case f < math.MinInt64:
		return 1
	}
	if fi := float64(i); fi != f {
		return cmp.Compare(fi, f)
	}
	// f is a whole number within int64 range, so the conversion is exact.
	return cmp.Compare(i, int64(f))
}

// sortCompare orders two sort keys. Numbers (bool, int and float together)
// compare by value, strings by code point and lists element by element, as in
// Python. Values Python cannot order against each other sort by type: none and
// undefined, then numbers, strings, lists, dicts and anything else. Two dicts,
// or two none-or-undefined values, compare equal.
func sortCompare(a, b Value) int {
	ra, rb := sortRank(a), sortRank(b)
	if ra != rb {
		return cmp.Compare(ra, rb)
	}
	switch ra {
	case 1:
		switch {
		case a.IsFloat() && b.IsFloat():
			return cmp.Compare(a.AsFloat(), b.AsFloat())
		case a.IsFloat():
			return -compareIntFloat(toInt64(b), a.AsFloat())
		case b.IsFloat():
			return compareIntFloat(toInt64(a), b.AsFloat())
		}
		return cmp.Compare(toInt64(a), toInt64(b))
	case 2:
		return strings.Compare(a.AsString(), b.AsString())
	case 3:
		return compareKeyLists(a.AsList().Items, b.AsList().Items)
	}
	return 0
}

func filterUnique(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return NewList(nil), nil
	}

	src := args[0].AsList().Items
	seen := make(map[string]bool)
	var items []Value
	for _, item := range src {
		key := printValue(item)
		if !seen[key] {
			seen[key] = true
			items = append(items, item)
		}
	}

	return NewList(items), nil
}

func filterList(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewList(nil), nil
	}

	v := args[0]
	if v.IsList() {
		return v, nil
	}
	if v.IsString() {
		runes := []rune(v.AsString())
		items := make([]Value, len(runes))
		for i, r := range runes {
			items[i] = NewString(string(r))
		}
		return NewList(items), nil
	}

	return NewList([]Value{v}), nil
}

func filterInt(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewInt(0), nil
	}
	return NewInt(toInt64(args[0])), nil
}

func filterFloatConv(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewFloat(0), nil
	}
	return NewFloat(toFloat64(args[0])), nil
}

func filterString(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}
	return NewString(printValue(args[0])), nil
}

func filterSafe(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}
	return args[0], nil
}

func filterReplace(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) < 3 {
		return NewString(""), fmt.Errorf("replace: expected at least 3 arguments")
	}
	s := printValue(args[0])
	old := printValue(args[1])
	newStr := printValue(args[2])

	count := -1
	if len(args) > 3 {
		count = int(toInt64(args[3]))
	}
	if c, ok := kwargs["count"]; ok {
		count = int(toInt64(c))
	}

	return NewString(strings.Replace(s, old, newStr, count)), nil
}

// filterFormat implements the Jinja2/Python `format` filter: it applies
// printf-style `%` formatting to the piped string. Positional call arguments
// fill `%s`, `%d`, ... in order; keyword arguments fill mapping keys such as
// `%(name)s`. It mirrors CPython's str.__mod__ closely enough for chat-template
// use:
//
//	"%s - %s" | format("Hello?", "Foo!")   -> "Hello? - Foo!"
//	"%03d"    | format(7)                  -> "007"
//	"%c"      | format(65)                 -> "A"          (codepoint -> rune)
//	"%(x)d"   | format(x=42)               -> "42"
//
// %s stringifies any value (Python str()), %d/%i/%u take integers,
// %o/%x/%X format integers in the given base, %e/%E/%f/%F/%g/%G take floats,
// %c takes an int codepoint or a string, and %r/%a produce a Python-style repr.
// Flags, width and precision — including the `*` forms that consume an argument —
// are honoured, and `%%` emits a literal percent.
func filterFormat(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), fmt.Errorf("format: missing value")
	}

	format := printValue(args[0])
	pos := args[1:]
	argi := 0
	nextPos := func() (Value, error) {
		if argi >= len(pos) {
			return Undefined(), fmt.Errorf("format: not enough arguments for format string")
		}
		v := pos[argi]
		argi++
		return v, nil
	}

	var b strings.Builder
	i, n := 0, len(format)
	for i < n {
		if format[i] != '%' {
			b.WriteByte(format[i])
			i++
			continue
		}

		j := i + 1
		if j < n && format[j] == '%' {
			b.WriteByte('%')
			i = j + 1
			continue
		}

		// Optional (mapping key).
		mapKey, haveMapKey := "", false
		if j < n && format[j] == '(' {
			k := strings.IndexByte(format[j:], ')')
			if k < 0 {
				return NewString(""), fmt.Errorf("format: incomplete mapping key")
			}
			mapKey, haveMapKey = format[j+1:j+k], true
			j += k + 1
		}

		// Flags.
		flagStart := j
		for j < n && strings.IndexByte("#0- +", format[j]) >= 0 {
			j++
		}
		flags := format[flagStart:j]

		// Width (digits or `*`).
		width := ""
		if j < n && format[j] == '*' {
			w, err := nextPos()
			if err != nil {
				return NewString(""), err
			}
			width = strconv.FormatInt(toInt64(w), 10)
			j++
		} else {
			ws := j
			for j < n && format[j] >= '0' && format[j] <= '9' {
				j++
			}
			width = format[ws:j]
		}

		// Precision (`.` then digits or `*`).
		prec := ""
		if j < n && format[j] == '.' {
			j++
			if j < n && format[j] == '*' {
				p, err := nextPos()
				if err != nil {
					return NewString(""), err
				}
				prec = "." + strconv.FormatInt(toInt64(p), 10)
				j++
			} else {
				ps := j
				for j < n && format[j] >= '0' && format[j] <= '9' {
					j++
				}
				prec = "." + format[ps:j]
			}
		}

		// Length modifiers are meaningless in Python — skip them.
		for j < n && (format[j] == 'h' || format[j] == 'l' || format[j] == 'L') {
			j++
		}

		if j >= n {
			return NewString(""), fmt.Errorf("format: incomplete format specifier")
		}
		verb := format[j]
		j++

		// Resolve the argument for this conversion.
		var arg Value
		if haveMapKey {
			v, ok := kwargs[mapKey]
			if !ok {
				return NewString(""), fmt.Errorf("format: no argument for key %q", mapKey)
			}
			arg = v
		} else {
			v, err := nextPos()
			if err != nil {
				return NewString(""), err
			}
			arg = v
		}

		spec := "%" + flags + width + prec
		switch verb {
		case 'd', 'i', 'u':
			b.WriteString(fmt.Sprintf(spec+"d", toInt64(arg)))
		case 'o', 'x', 'X':
			b.WriteString(fmt.Sprintf(spec+string(verb), toInt64(arg)))
		case 'e', 'E', 'f', 'F', 'g', 'G':
			// Go's default precision for %g/%G is "shortest round-trip"; C and
			// Python default to 6 significant digits.
			if prec == "" && (verb == 'g' || verb == 'G') {
				spec += ".6"
			}
			b.WriteString(fmt.Sprintf(spec+string(verb), toFloat64(arg)))
		case 'c':
			if arg.IsString() {
				b.WriteString(fmt.Sprintf(spec+"s", arg.AsString()))
			} else {
				b.WriteString(fmt.Sprintf(spec+"c", rune(toInt64(arg))))
			}
		case 's':
			b.WriteString(fmt.Sprintf(spec+"s", printValue(arg)))
		case 'r', 'a':
			b.WriteString(fmt.Sprintf(spec+"s", pyRepr(arg)))
		default:
			return NewString(""), fmt.Errorf("format: unsupported format character %q", string(verb))
		}
		i = j
	}

	return NewString(b.String()), nil
}

// pyRepr renders a Python-style repr for the `%r`/`%a` conversions. Strings are
// quoted and escaped (single quotes preferred, matching CPython); every other
// kind falls back to its plain string form.
func pyRepr(v Value) string {
	if !v.IsString() {
		return printValue(v)
	}

	s := v.AsString()
	quote := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = '"'
	}

	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case rune(quote):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

func filterRound(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewFloat(0), nil
	}

	precision := int64(0)
	if len(args) > 1 {
		precision = toInt64(args[1])
	}
	if p, ok := kwargs["precision"]; ok {
		precision = toInt64(p)
	}

	f := toFloat64(args[0])
	pow := math.Pow(10, float64(precision))
	rounded := math.Round(f*pow) / pow

	if precision == 0 {
		return NewFloat(rounded), nil
	}
	return NewFloat(rounded), nil
}

func filterAbs(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewInt(0), nil
	}

	v := args[0]
	if v.IsInt() {
		n := v.AsInt()
		if n < 0 {
			n = -n
		}
		return NewInt(n), nil
	}
	if v.IsFloat() {
		return NewFloat(math.Abs(v.AsFloat())), nil
	}

	return NewInt(0), nil
}

func filterMap(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return NewList(nil), nil
	}

	list := args[0].AsList()

	// map(attribute="name") form
	if attr, ok := kwargs["attribute"]; ok {
		attrName := printValue(attr)
		defVal := Undefined()
		if d, ok := kwargs["default"]; ok {
			defVal = d
		}

		items := make([]Value, list.Len())
		for i, item := range list.Items {
			if item.IsDict() {
				v, found := item.AsDict().Get(attrName)
				if found {
					items[i] = v
				} else {
					items[i] = defVal
				}
			} else {
				items[i] = defVal
			}
		}
		return NewList(items), nil
	}

	return NewList(list.Items), nil
}

func filterSelect(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return NewList(nil), nil
	}

	list := args[0].AsList()
	testName := ""
	if len(args) > 1 && args[1].IsString() {
		testName = args[1].AsString()
	}

	testArgs := args[2:]

	var items []Value
	for _, item := range list.Items {
		if testName == "" {
			if item.IsTruthy() {
				items = append(items, item)
			}
		} else {
			result, err := evalTest(testName, item, testArgs)
			if err != nil {
				return Undefined(), err
			}
			if result {
				items = append(items, item)
			}
		}
	}

	return NewList(items), nil
}

func filterReject(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return NewList(nil), nil
	}

	list := args[0].AsList()
	testName := ""
	if len(args) > 1 && args[1].IsString() {
		testName = args[1].AsString()
	}

	testArgs := args[2:]

	var items []Value
	for _, item := range list.Items {
		if testName == "" {
			if !item.IsTruthy() {
				items = append(items, item)
			}
		} else {
			result, err := evalTest(testName, item, testArgs)
			if err != nil {
				return Undefined(), err
			}
			if !result {
				items = append(items, item)
			}
		}
	}

	return NewList(items), nil
}

func filterSelectattr(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) < 2 || !args[0].IsList() {
		return NewList(nil), nil
	}

	list := args[0].AsList()
	attrName := printValue(args[1])
	testName := "truthy"
	if len(args) > 2 {
		testName = printValue(args[2])
	}

	testArgs := args[3:]

	var items []Value
	for _, item := range list.Items {
		attrVal := Undefined()
		if item.IsDict() {
			if v, ok := item.AsDict().Get(attrName); ok {
				attrVal = v
			}
		}

		if testName == "truthy" {
			if attrVal.IsTruthy() {
				items = append(items, item)
			}
		} else {
			result, err := evalTest(testName, attrVal, testArgs)
			if err != nil {
				return Undefined(), err
			}
			if result {
				items = append(items, item)
			}
		}
	}

	return NewList(items), nil
}

func filterRejectattr(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) < 2 || !args[0].IsList() {
		return NewList(nil), nil
	}

	list := args[0].AsList()
	attrName := printValue(args[1])
	testName := "truthy"
	if len(args) > 2 {
		testName = printValue(args[2])
	}

	testArgs := args[3:]

	var items []Value
	for _, item := range list.Items {
		attrVal := Undefined()
		if item.IsDict() {
			if v, ok := item.AsDict().Get(attrName); ok {
				attrVal = v
			}
		}

		if testName == "truthy" {
			if !attrVal.IsTruthy() {
				items = append(items, item)
			}
		} else {
			result, err := evalTest(testName, attrVal, testArgs)
			if err != nil {
				return Undefined(), err
			}
			if !result {
				items = append(items, item)
			}
		}
	}

	return NewList(items), nil
}

func filterIndent(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}

	s := printValue(args[0])
	width := 4
	if len(args) > 1 {
		width = int(toInt64(args[1]))
	}
	if w, ok := kwargs["width"]; ok {
		width = int(toInt64(w))
	}

	indentFirst := false
	if len(args) > 2 {
		indentFirst = args[2].IsTruthy()
	}
	if f, ok := kwargs["first"]; ok {
		indentFirst = f.IsTruthy()
	}

	pad := strings.Repeat(" ", width)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if i == 0 && !indentFirst {
			continue
		}
		if line != "" {
			lines[i] = pad + line
		}
	}

	return NewString(strings.Join(lines, "\n")), nil
}

func filterWordcount(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewInt(0), nil
	}
	words := strings.Fields(printValue(args[0]))
	return NewInt(int64(len(words))), nil
}

func filterEscape(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 {
		return NewString(""), nil
	}
	s := printValue(args[0])
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	s = strings.ReplaceAll(s, "'", "&#39;")
	return NewString(s), nil
}

func filterDictsort(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsDict() {
		return NewList(nil), nil
	}

	d := args[0].AsDict()
	reverse := false
	if r, ok := kwargs["reverse"]; ok && r.IsBool() {
		reverse = r.AsBool()
	}

	keys := make([]string, len(d.Keys))
	copy(keys, d.Keys)

	sort.SliceStable(keys, func(i, j int) bool {
		if reverse {
			return keys[i] > keys[j]
		}
		return keys[i] < keys[j]
	})

	items := make([]Value, len(keys))
	for i, key := range keys {
		items[i] = NewList([]Value{NewString(key), d.Data[key]})
	}

	return NewList(items), nil
}

func filterMax(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return Undefined(), nil
	}

	list := args[0].AsList()
	if list.Len() == 0 {
		return Undefined(), nil
	}

	maxVal := list.Items[0]
	for _, item := range list.Items[1:] {
		if compareValues(item, maxVal) > 0 {
			maxVal = item
		}
	}

	return maxVal, nil
}

func filterMin(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return Undefined(), nil
	}

	list := args[0].AsList()
	if list.Len() == 0 {
		return Undefined(), nil
	}

	minVal := list.Items[0]
	for _, item := range list.Items[1:] {
		if compareValues(item, minVal) < 0 {
			minVal = item
		}
	}

	return minVal, nil
}

func filterSum(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) == 0 || !args[0].IsList() {
		return NewInt(0), nil
	}

	list := args[0].AsList()
	var sumF float64
	isFloat := false

	for _, item := range list.Items {
		if item.IsFloat() {
			isFloat = true
			sumF += item.AsFloat()
		} else if item.IsInt() {
			sumF += float64(item.AsInt())
		}
	}

	if isFloat {
		return NewFloat(sumF), nil
	}
	return NewInt(int64(sumF)), nil
}

func filterBatch(args []Value, kwargs map[string]Value) (Value, error) {
	if len(args) < 2 || !args[0].IsList() {
		return NewList(nil), nil
	}

	list := args[0].AsList()
	linecount := int(toInt64(args[1]))
	if linecount <= 0 {
		return NewList(nil), nil
	}

	var batches []Value
	for i := 0; i < list.Len(); i += linecount {
		end := min(i+linecount, list.Len())
		batch := make([]Value, end-i)
		copy(batch, list.Items[i:end])
		batches = append(batches, NewList(batch))
	}

	return NewList(batches), nil
}

// =============================================================================
// Helpers
// =============================================================================

func toInt64(v Value) int64 {
	switch {
	case v.IsInt():
		return v.AsInt()
	case v.IsFloat():
		return int64(v.AsFloat())
	case v.IsBool():
		if v.AsBool() {
			return 1
		}
		return 0
	case v.IsString():
		s := v.AsString()
		var n int64
		fmt.Sscanf(s, "%d", &n)
		return n
	}
	return 0
}

func toFloat64(v Value) float64 {
	switch {
	case v.IsFloat():
		return v.AsFloat()
	case v.IsInt():
		return float64(v.AsInt())
	case v.IsBool():
		if v.AsBool() {
			return 1
		}
		return 0
	case v.IsString():
		s := v.AsString()
		var f float64
		fmt.Sscanf(s, "%f", &f)
		return f
	}
	return 0
}

func compareValues(a, b Value) int {
	af := toFloat64(a)
	bf := toFloat64(b)
	if af < bf {
		return -1
	}
	if af > bf {
		return 1
	}
	if a.IsString() && b.IsString() {
		return strings.Compare(a.AsString(), b.AsString())
	}
	return 0
}

func containsValue(container, item Value) bool {
	if container.IsList() {
		for _, v := range container.AsList().Items {
			if v.Equals(item) {
				return true
			}
		}
		return false
	}
	if container.IsDict() && item.IsString() {
		return container.AsDict().Has(item.AsString())
	}
	if container.IsString() && item.IsString() {
		return strings.Contains(container.AsString(), item.AsString())
	}
	return false
}

// printValue converts a Value to its template output string. Unlike
// String() which returns a Python-style repr, printValue returns the
// raw text for template rendering (no quotes around strings, empty
// string for None/Undefined).
func printValue(v Value) string {
	switch v.kind {
	case KindUndefined:
		return ""
	case KindNone:
		return ""
	case KindBool:
		if v.AsBool() {
			return "True"
		}
		return "False"
	case KindInt:
		return fmt.Sprintf("%d", v.AsInt())
	case KindFloat:
		f := v.AsFloat()
		s := fmt.Sprintf("%g", f)
		return s
	case KindString:
		return v.AsString()
	case KindList:
		return v.String()
	case KindDict:
		return v.String()
	case KindCallable:
		return ""
	}
	return ""
}
