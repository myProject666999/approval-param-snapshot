// Package snapshot implements a frozen parameter snapshot for approval
// confirmation requests and a deterministic comparator that adjudicates
// whether an execution-time parameter set matches the approved one.
//
// The package only covers the parameter snapshot and its diff/preview
// rendering; the approval workflow itself is out of scope.
//
// Parameters are the result of encoding/json decoding with
// json.Decoder.UseNumber, so every JSON number arrives as a json.Number that
// preserves the original literal text. All numeric comparison is exact
// decimal arithmetic (math/big.Rat); floating point is never used.
//
// The core entry points are NewSnapshot (freeze the approved parameters
// together with a Policy), (*Snapshot).Check (compare against execution
// parameters and return sorted Diffs) and (*Snapshot).Preview (the
// approver-facing leaf listing).
package snapshot

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// Policy is the set of path-keyed rules that govern a snapshot.
//
// Paths use slash-separated segments. Array indices are decimal segments
// ("items/0/qty"); a segment consisting of a single "*" matches any one
// array index and never matches an object key. A rule at a path applies to
// the whole subtree beneath that path.
type Policy struct {
	// Ignore lists paths that are treated as nonexistent by both comparison
	// and display. Additions and removals of ignored paths are suppressed,
	// and ignored keys inside rendered composite values are omitted.
	Ignore []string

	// Secret lists paths that still participate in comparison (including
	// equality inside set elements) but whose values are never disclosed in
	// display text. A diff whose own path lies in a secret subtree is
	// rendered as a confidential template; secret positions inside a
	// rendered composite are masked as "***".
	Secret []string

	// Set lists paths whose values must be JSON arrays compared as
	// unordered multisets. Elements are paired by structural equality
	// (numbers by exact numeric value, objects independent of key order,
	// no tolerance); positions covered by Ignore are treated as absent when
	// judging element equality, while Secret positions still participate.
	Set []string

	// Tolerance maps a path to a non-negative decimal absolute tolerance
	// (for example "0.01"). It applies only when both compared values are
	// numbers and the absolute exact difference is less than or equal to the
	// tolerance. Wildcard segments are allowed in the path.
	Tolerance map[string]string
}

// pathSeg is one concrete or pattern path segment. For concrete paths, index
// marks an array subscript segment; for pattern segments, wild marks "*".
type pathSeg struct {
	text  string
	index bool
	wild  bool
}

// rulePath is a compiled policy path pattern.
type rulePath struct {
	raw      string
	segments []pathSeg
}

func parseRulePath(raw string) rulePath {
	parts := strings.Split(raw, "/")
	segs := make([]pathSeg, 0, len(parts))
	for _, p := range parts {
		segs = append(segs, pathSeg{text: p, wild: p == "*"})
	}
	return rulePath{raw: raw, segments: segs}
}

// matchSegments matches pattern segments against the leading concrete
// segments. A wildcard pattern segment matches only an array index segment.
func matchSegments(pattern, concrete []pathSeg) bool {
	for i := range pattern {
		ps, cs := pattern[i], concrete[i]
		if ps.wild {
			if !cs.index {
				return false
			}
			continue
		}
		if ps.text != cs.text {
			return false
		}
	}
	return true
}

// matchesPrefix reports whether the rule covers p itself or any descendant
// of p (pattern length <= path length).
func (r rulePath) matchesPrefix(p []pathSeg) bool {
	if len(r.segments) > len(p) {
		return false
	}
	return matchSegments(r.segments, p[:len(r.segments)])
}

// matchesExact reports whether the rule designates exactly p.
func (r rulePath) matchesExact(p []pathSeg) bool {
	if len(r.segments) != len(p) {
		return false
	}
	return matchSegments(r.segments, p)
}

type tolRule struct {
	path rulePath
	tol  *big.Rat
}

// compiledPolicy is the frozen, validated form of a Policy. It contains no
// references to the caller's Policy maps or slices.
type compiledPolicy struct {
	ignore []rulePath
	secret []rulePath
	set    []rulePath
	tol    []tolRule
}

func compilePolicy(p Policy) (*compiledPolicy, error) {
	cp := &compiledPolicy{
		ignore: make([]rulePath, 0, len(p.Ignore)),
		secret: make([]rulePath, 0, len(p.Secret)),
		set:    make([]rulePath, 0, len(p.Set)),
		tol:    make([]tolRule, 0, len(p.Tolerance)),
	}
	for _, raw := range p.Ignore {
		cp.ignore = append(cp.ignore, parseRulePath(raw))
	}
	for _, raw := range p.Secret {
		cp.secret = append(cp.secret, parseRulePath(raw))
	}
	for _, raw := range p.Set {
		cp.set = append(cp.set, parseRulePath(raw))
	}

	// Sort tolerance keys so overlapping rules resolve deterministically
	// (first matching rule wins).
	tolPaths := make([]string, 0, len(p.Tolerance))
	for pathRaw := range p.Tolerance {
		tolPaths = append(tolPaths, pathRaw)
	}
	sort.Strings(tolPaths)
	for _, pathRaw := range tolPaths {
		tolRaw := p.Tolerance[pathRaw]
		r, err := parseDecimalTolerance(tolRaw)
		if err != nil {
			return nil, fmt.Errorf("snapshot: policy tolerance at %q is invalid: %w", pathRaw, err)
		}
		cp.tol = append(cp.tol, tolRule{path: parseRulePath(pathRaw), tol: r})
	}
	return cp, nil
}

// parseDecimalTolerance parses a strict base-10 decimal literal with an
// optional sign and exponent. Negative values are rejected.
func parseDecimalTolerance(s string) (*big.Rat, error) {
	if s == "" {
		return nil, errors.New("empty tolerance")
	}
	i := 0
	if s[i] == '+' || s[i] == '-' {
		i++
	}
	hasDigit := false
	for i < len(s) && isASCIIDigit(s[i]) {
		hasDigit = true
		i++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && isASCIIDigit(s[i]) {
			hasDigit = true
			i++
		}
	}
	if !hasDigit {
		return nil, errors.New("not a decimal number")
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		hasExpDigit := false
		for i < len(s) && isASCIIDigit(s[i]) {
			hasExpDigit = true
			i++
		}
		if !hasExpDigit {
			return nil, errors.New("malformed exponent")
		}
	}
	if i != len(s) {
		return nil, errors.New("not a decimal number")
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r == nil {
		return nil, errors.New("cannot parse decimal")
	}
	if r.Sign() < 0 {
		return nil, errors.New("tolerance must not be negative")
	}
	return r, nil
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

func (p *compiledPolicy) isIgnored(path []pathSeg) bool {
	for i := range p.ignore {
		if p.ignore[i].matchesPrefix(path) {
			return true
		}
	}
	return false
}

func (p *compiledPolicy) isSecret(path []pathSeg) bool {
	for i := range p.secret {
		if p.secret[i].matchesPrefix(path) {
			return true
		}
	}
	return false
}

func (p *compiledPolicy) setRuleAt(path []pathSeg) bool {
	for i := range p.set {
		if p.set[i].matchesExact(path) {
			return true
		}
	}
	return false
}

func (p *compiledPolicy) toleranceAt(path []pathSeg) *big.Rat {
	for i := range p.tol {
		if p.tol[i].path.matchesExact(path) {
			return p.tol[i].tol
		}
	}
	return nil
}

// joinSeg returns a new path with seg appended; the input slice is never
// reused as backing storage.
func joinSeg(path []pathSeg, seg pathSeg) []pathSeg {
	out := make([]pathSeg, len(path)+1)
	copy(out, path)
	out[len(path)] = seg
	return out
}

func clonePath(path []pathSeg) []pathSeg {
	out := make([]pathSeg, len(path))
	copy(out, path)
	return out
}

func pathString(path []pathSeg) string {
	parts := make([]string, len(path))
	for i, s := range path {
		parts[i] = s.text
	}
	return strings.Join(parts, "/")
}

// comparePaths orders paths segment by segment. When both segments are pure
// decimal digits they compare by numeric value; otherwise by byte order.
// Shorter prefix paths sort first.
func comparePaths(a, b []pathSeg) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		ca, cb := a[i].text, b[i].text
		if isAllDigits(ca) && isAllDigits(cb) {
			if c := compareDigitStrings(ca, cb); c != 0 {
				return c
			}
			// Numerically equal (e.g. "0" vs "00"): fall back to bytes for
			// a total, deterministic order.
		}
		if c := strings.Compare(ca, cb); c != 0 {
			return c
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}

// compareDigitStrings compares two non-empty all-digit strings by numeric
// value without converting to an integer.
func compareDigitStrings(a, b string) int {
	ai := strings.TrimLeft(a, "0")
	bi := strings.TrimLeft(b, "0")
	if ai == "" {
		ai = "0"
	}
	if bi == "" {
		bi = "0"
	}
	if len(ai) != len(bi) {
		if len(ai) < len(bi) {
			return -1
		}
		return 1
	}
	return strings.Compare(ai, bi)
}
