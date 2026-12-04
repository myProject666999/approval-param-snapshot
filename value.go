package snapshot

import (
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// JSON value type tags. The spec defines exactly six value types.
const (
	typeNull    = "null"
	typeBool    = "bool"
	typeNumber  = "number"
	typeString  = "string"
	typeArray   = "array"
	typeObject  = "object"
	typeUnknown = "unknown"
)

// missingSentinel marks a value that is absent (a missing object key or an
// out-of-range array index) during comparison. It is never produced by JSON
// decoding or deepCopy.
type missingSentinel struct{}

var missing = any(missingSentinel{})

func isMissing(v any) bool {
	_, ok := v.(missingSentinel)
	return ok
}

// valueType classifies a decoded JSON value into one of the six types.
// Hand-built numeric Go values (outside the UseNumber contract) are treated
// as numbers for robustness.
func valueType(v any) string {
	switch v.(type) {
	case nil:
		return typeNull
	case bool:
		return typeBool
	case json.Number:
		return typeNumber
	case string:
		return typeString
	case map[string]any:
		return typeObject
	case []any:
		return typeArray
	default:
		if isGoNumber(v) {
			return typeNumber
		}
		return typeUnknown
	}
}

func isGoNumber(v any) bool {
	switch v.(type) {
	case int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64:
		return true
	default:
		return false
	}
}

func asArray(v any) ([]any, bool) {
	a, ok := v.([]any)
	return a, ok
}

// deepCopy returns a deep, independent copy of a JSON-decoded value tree.
// json.Number is a string-backed immutable value, so sharing it is safe.
func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			m[k] = deepCopy(val)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i := range x {
			s[i] = deepCopy(x[i])
		}
		return s
	case json.Number:
		return x
	case nil, bool, string:
		return v
	default:
		// Immutable scalars and anything outside the JSON contract are
		// returned as-is; the comparator only reads them.
		return v
	}
}

// exactRat converts a numeric value to an exact rational. json.Number
// literals (including exponents and arbitrary decimal precision) parse
// exactly.
func exactRat(v any) (*big.Rat, bool) {
	switch n := v.(type) {
	case json.Number:
		r, ok := new(big.Rat).SetString(string(n))
		if !ok || r == nil {
			return nil, false
		}
		return r, true
	case int:
		return big.NewRat(int64(n), 1), true
	case int8:
		return big.NewRat(int64(n), 1), true
	case int16:
		return big.NewRat(int64(n), 1), true
	case int32:
		return big.NewRat(int64(n), 1), true
	case int64:
		return big.NewRat(n, 1), true
	case uint:
		return new(big.Rat).SetUint64(uint64(n)), true
	case uint8:
		return new(big.Rat).SetUint64(uint64(n)), true
	case uint16:
		return new(big.Rat).SetUint64(uint64(n)), true
	case uint32:
		return new(big.Rat).SetUint64(uint64(n)), true
	case uint64:
		return new(big.Rat).SetUint64(n), true
	case uintptr:
		return new(big.Rat).SetUint64(uint64(n)), true
	case float64:
		return new(big.Rat).SetFloat64(n), true
	case float32:
		return new(big.Rat).SetFloat64(float64(n)), true
	default:
		return nil, false
	}
}

// numbersEqual compares two numbers by exact decimal value. When tol is
// non-nil, equality holds iff the absolute exact difference is <= tol.
func numbersEqual(oldV, newV any, tol *big.Rat) bool {
	a, okA := exactRat(oldV)
	b, okB := exactRat(newV)
	if !okA || !okB {
		// Defensive fallback for values outside the JSON contract.
		return fmt.Sprint(oldV) == fmt.Sprint(newV)
	}
	if tol == nil {
		return a.Cmp(b) == 0
	}
	diff := new(big.Rat).Sub(a, b)
	if diff.Sign() < 0 {
		diff.Neg(diff)
	}
	return diff.Cmp(tol) <= 0
}

// renderDiffValue renders a value as the compact JSON text used inside Diff
// lines. Numbers keep their original literal text; object keys are sorted
// byte-wise and output compactly; ignored positions below path are omitted;
// secret positions below path are rendered as the JSON string "***".
func renderDiffValue(v any, path []pathSeg, pol *compiledPolicy) string {
	var b strings.Builder
	writeJSONValue(&b, v, path, pol)
	return b.String()
}

func writeJSONValue(b *strings.Builder, v any, path []pathSeg, pol *compiledPolicy) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case json.Number:
		b.WriteString(string(x))
	case string:
		writeJSONString(b, x)
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		first := true
		for _, k := range keys {
			childPath := joinSeg(path, pathSeg{text: k})
			if pol != nil && pol.isIgnored(childPath) {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			writeJSONString(b, k)
			b.WriteByte(':')
			if pol != nil && pol.isSecret(childPath) {
				b.WriteString(`"***"`)
				continue
			}
			writeJSONValue(b, x[k], childPath, pol)
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		first := true
		for i, elem := range x {
			childPath := joinSeg(path, pathSeg{text: strconv.Itoa(i), index: true})
			if pol != nil && pol.isIgnored(childPath) {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			if pol != nil && pol.isSecret(childPath) {
				b.WriteString(`"***"`)
				continue
			}
			writeJSONValue(b, elem, childPath, pol)
		}
		b.WriteByte(']')
	default:
		// Fallback for non-JSON-contract scalars.
		switch n := v.(type) {
		case int:
			b.WriteString(strconv.Itoa(n))
		case int64:
			b.WriteString(strconv.FormatInt(n, 10))
		case float64:
			b.WriteString(strconv.FormatFloat(n, 'g', -1, 64))
		case float32:
			b.WriteString(strconv.FormatFloat(float64(n), 'g', -1, 32))
		default:
			writeJSONString(b, fmt.Sprint(v))
		}
	}
}

// writeJSONString appends a valid compact JSON string. Printable UTF-8 is
// kept literally (no HTML escaping); control characters use JSON escapes.
func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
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

// previewScalar renders a leaf value for a Preview line. Unlike Diff text,
// plain strings are printed raw (the approver-facing listing uses
// "path: value"); numbers keep their original literal; null is "null";
// booleans use true/false. Secret leaves are handled by the caller as "***".
func previewScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return string(x)
	case string:
		return x
	default:
		if r, ok := exactRat(v); ok {
			// Exact integer-ish values print without exponent noise; this
			// branch only covers hand-built non-json.Number inputs.
			return r.String()
		}
		return fmt.Sprint(v)
	}
}
