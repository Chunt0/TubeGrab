package meta

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
)

// ReadJSONNumbers is ReadJSON keeping numbers as json.Number, so an integer
// stays an integer when it is written or shown again (as Python keeps it).
func ReadJSONNumbers(path string, v any) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	_ = dec.Decode(v)
}

// Text: a metadata value as SQLite stores it in a TEXT column when Python
// inserts it (strings as they are, numbers as Python writes them, True as 1).
// nil for a missing value or JSON null.
func Text(v any) *string {
	var s string
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		s = x
	case json.Number:
		s = PyNumber(x)
	case float64:
		s = strconv.FormatFloat(x, 'g', -1, 64)
	case int:
		s = strconv.Itoa(x)
	case int64:
		s = strconv.FormatInt(x, 10)
	case bool:
		s = "0"
		if x {
			s = "1"
		}
	default:
		b, _ := json.Marshal(x)
		s = string(b)
	}
	return &s
}

// Str: a value that should be text ("" if it isn't).
func Str(v any) string {
	if s := Text(v); s != nil {
		return *s
	}
	return ""
}

// PyNumber: a JSON number the way Python shows it once loaded (an int as is,
// a float with its ".0").
func PyNumber(n json.Number) string {
	s := n.String()
	if !strings.ContainsAny(s, ".eE") {
		return s
	}
	f, err := n.Float64()
	if err != nil {
		return s
	}
	out := strconv.FormatFloat(f, 'g', -1, 64)
	if e := strings.IndexByte(out, 'e'); e >= 0 { // Python: 1e+16, 1e-05
		mant, exp := out[:e], out[e+1:]
		sign := "+"
		if exp[0] == '-' || exp[0] == '+' {
			if exp[0] == '-' {
				sign = "-"
			}
			exp = exp[1:]
		}
		if len(exp) < 2 {
			exp = "0" + exp
		}
		return mant + "e" + sign + exp
	}
	if !strings.Contains(out, ".") {
		out += ".0"
	}
	return out
}

// Float: a number value (nil if it isn't one).
func Float(v any) *float64 {
	switch x := v.(type) {
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return &f
		}
	case float64:
		return &x
	case int:
		f := float64(x)
		return &f
	case int64:
		f := float64(x)
		return &f
	}
	return nil
}

// Or returns the first truthy value (Python's `a or b or c`), nil if none.
func Or(vs ...any) any {
	for _, v := range vs {
		if Truthy(v) {
			return v
		}
	}
	if len(vs) > 0 {
		return vs[len(vs)-1]
	}
	return nil
}

// Sum adds floats as Python 3.12's sum() does: Neumaier's compensated
// summation, the compensation added at the end. A plain loop can differ in
// the last bits (3711.7 vs 3711.7000000000007), and the indexer's records are
// compared as text with Python's.
func Sum(xs []float64) float64 {
	total, c := 0.0, 0.0
	for _, x := range xs {
		t := total + x
		if math.Abs(total) >= math.Abs(x) {
			c += (total - t) + x
		} else {
			c += (x - t) + total
		}
		total = t
	}
	if c != 0 && !math.IsInf(c, 0) && !math.IsNaN(c) {
		total += c
	}
	return total
}

// DecodeInto decodes JSON keeping numbers as json.Number.
func DecodeInto(raw []byte, v any) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(v)
}
