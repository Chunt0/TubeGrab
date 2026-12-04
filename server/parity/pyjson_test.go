package parity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// JSON values as the goldens hold them (written once by Python's json.dumps,
// so they are written the same way here: sorted keys, indent 1, floats with
// their ".0"): map[string]any, []any, string, json.Number, bool, nil.

func decodeJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	err := dec.Decode(&v)
	return v, err
}

// roundTrip: v as the goldens would give it back.
func roundTrip(v any) any {
	out, err := decodeJSON([]byte(dumps(v)))
	if err != nil {
		panic(err)
	}
	return out
}

func pyFloat(f float64) string {
	if a := math.Abs(f); a != 0 && (a < 1e-4 || a >= 1e16) {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		mant, exp, _ := strings.Cut(s, "e")
		digits := strings.TrimLeft(exp[1:], "0")
		for len(digits) < 2 {
			digits = "0" + digits
		}
		return mant + "e" + exp[:1] + digits
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

func isFloat(n json.Number) bool { return strings.ContainsAny(string(n), ".eE") }

func numText(n json.Number) string {
	if !isFloat(n) {
		return string(n)
	}
	f, _ := n.Float64()
	return pyFloat(f)
}

// dumps: json.dumps(v, ensure_ascii=False, indent=1, sort_keys=True).
func dumps(v any) string {
	var b strings.Builder
	write(&b, v, 0)
	return b.String()
}

func write(b *strings.Builder, v any, depth int) {
	pad := func(d int) { b.WriteByte('\n'); b.WriteString(strings.Repeat(" ", d)) }
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case string:
		writeString(b, x)
	case json.Number:
		b.WriteString(numText(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case float64:
		b.WriteString(pyFloat(x))
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			pad(depth + 1)
			write(b, e, depth+1)
		}
		pad(depth)
		b.WriteByte(']')
	case map[string]any:
		if len(x) == 0 {
			b.WriteString("{}")
			return
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			pad(depth + 1)
			writeString(b, k)
			b.WriteString(": ")
			write(b, x[k], depth+1)
		}
		pad(depth)
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("dumps: %T", v))
	}
}

func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// equal: Python's ==, for JSON values (3 == 3.0).
func equal(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		fx, _ := x.Float64()
		fy, _ := y.Float64()
		return fx == fy
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equal(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !equal(v, w) {
				return false
			}
		}
		return true
	}
	return a == b
}

// sameType: Python's type(a) is type(b) (int and float differ).
func sameType(a, b any) bool {
	x, ok1 := a.(json.Number)
	y, ok2 := b.(json.Number)
	if ok1 || ok2 {
		return ok1 && ok2 && isFloat(x) == isFloat(y)
	}
	return fmt.Sprintf("%T", a) == fmt.Sprintf("%T", b)
}

// repr: Python's repr of a JSON value, for messages.
func repr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		q := "'"
		if strings.Contains(x, "'") && !strings.Contains(x, `"`) {
			q = `"`
		}
		r := strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\t", `\t`, q, `\`+q).Replace(x)
		return q + r + q
	case json.Number:
		return numText(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = repr(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = repr(k) + ": " + repr(x[k])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprint(v)
}

func jsonDiff(a, b any, path string) string {
	_, an := a.(json.Number)
	_, bn := b.(json.Number)
	if fmt.Sprintf("%T", a) != fmt.Sprintf("%T", b) && !(an && bn) {
		return fmt.Sprintf("  %s: %s vs %s\n", path, repr(a), repr(b))
	}
	switch x := a.(type) {
	case map[string]any:
		y := b.(map[string]any)
		keys := map[string]bool{}
		for k := range x {
			keys[k] = true
		}
		for k := range y {
			keys[k] = true
		}
		var sorted []string
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		var out strings.Builder
		for _, k := range sorted {
			va, inA := x[k]
			vb, inB := y[k]
			switch {
			case !inA:
				out.WriteString(fmt.Sprintf("  %s.%s: missing in the goldens (%.120s)\n", path, k, repr(vb)))
			case !inB:
				out.WriteString(fmt.Sprintf("  %s.%s: missing in the answer (%.120s)\n", path, k, repr(va)))
			case !equal(va, vb):
				out.WriteString(jsonDiff(va, vb, path+"."+k))
			}
		}
		return out.String()
	case []any:
		y := b.([]any)
		var out strings.Builder
		if len(x) != len(y) {
			out.WriteString(fmt.Sprintf("  %s: %d items vs %d\n", path, len(x), len(y)))
		}
		for i := 0; i < len(x) && i < len(y); i++ {
			if !equal(x[i], y[i]) {
				out.WriteString(jsonDiff(x[i], y[i], fmt.Sprintf("%s[%d]", path, i)))
			}
		}
		return out.String()
	}
	if !equal(a, b) {
		return fmt.Sprintf("  %s: %s vs %s\n", path, repr(a), repr(b))
	}
	return ""
}
