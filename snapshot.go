package snapshot

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
)

// Snapshot is a frozen, policy-compiled view of the approved parameter set.
// Instances are created with NewSnapshot (or New). A Snapshot is safe to
// reuse for repeated Check and Preview calls; neither method mutates the
// snapshot or the caller-supplied execution parameters.
type Snapshot struct {
	root   any
	policy *compiledPolicy
}

// NewSnapshot freezes params (a JSON-decoded value, typically
// map[string]any produced with json.Decoder.UseNumber) together with
// policy. The parameter tree and the policy rules are deep-copied /
// compiled at construction time: later mutations of the caller's maps,
// slices or tolerance values do not affect the snapshot or any result
// derived from it.
//
// It returns a policy error when a Set rule hits a position in the approved
// parameters that is not a JSON array, or when a Tolerance value is negative
// or not a decimal number.
func NewSnapshot(params any, policy Policy) (*Snapshot, error) {
	cp, err := compilePolicy(policy)
	if err != nil {
		return nil, err
	}
	root := deepCopy(params)
	if err := validateSetPaths(root, cp); err != nil {
		return nil, err
	}
	return &Snapshot{root: root, policy: cp}, nil
}

// New is a short alias for NewSnapshot.
func New(params any, policy Policy) (*Snapshot, error) {
	return NewSnapshot(params, policy)
}

// Check compares the frozen approved snapshot against the execution-time
// parameters and returns the sorted difference list. An empty list means the
// execution parameters are the approved version under the policy. Check
// does not modify the snapshot or exec, and repeated calls with the same
// input return verbatim-identical lists.
func (s *Snapshot) Check(exec any) []Diff {
	c := &comparer{pol: s.policy}
	return c.run(s.root, exec)
}

// Check is the package-level form of (*Snapshot).Check.
func Check(snap *Snapshot, exec any) []Diff {
	if snap == nil {
		return []Diff{}
	}
	return snap.Check(exec)
}

type previewEntry struct {
	path  []pathSeg
	value string
}

// Preview returns the approver-facing leaf listing of the approved snapshot
// in the same segment-wise path order used by Check. Each line is
// "path: value". String leaves are printed raw; numbers keep their original
// literal; null is "null"; empty objects/arrays are printed as {} and [];
// ignore paths are skipped; secret paths are printed as "***" without
// descending.
func (s *Snapshot) Preview() []string {
	entries := make([]previewEntry, 0)
	collectPreview(&entries, nil, s.root, s.policy)
	sort.SliceStable(entries, func(i, j int) bool {
		return comparePaths(entries[i].path, entries[j].path) < 0
	})
	lines := make([]string, len(entries))
	for i, e := range entries {
		lines[i] = pathString(e.path) + ": " + e.value
	}
	return lines
}

// Preview is the package-level form of (*Snapshot).Preview.
func Preview(snap *Snapshot) []string {
	if snap == nil {
		return []string{}
	}
	return snap.Preview()
}

func collectPreview(out *[]previewEntry, path []pathSeg, v any, pol *compiledPolicy) {
	if pol.isIgnored(path) {
		return
	}
	if pol.isSecret(path) {
		*out = append(*out, previewEntry{path: clonePath(path), value: "***"})
		return
	}
	switch x := v.(type) {
	case nil:
		*out = append(*out, previewEntry{path: clonePath(path), value: "null"})
	case bool:
		*out = append(*out, previewEntry{path: clonePath(path), value: previewScalar(x)})
	case json.Number:
		*out = append(*out, previewEntry{path: clonePath(path), value: previewScalar(x)})
	case string:
		*out = append(*out, previewEntry{path: clonePath(path), value: x})
	case map[string]any:
		if len(x) == 0 {
			*out = append(*out, previewEntry{path: clonePath(path), value: "{}"})
			return
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			collectPreview(out, joinSeg(path, pathSeg{text: k}), x[k], pol)
		}
	case []any:
		if len(x) == 0 {
			*out = append(*out, previewEntry{path: clonePath(path), value: "[]"})
			return
		}
		for i, elem := range x {
			collectPreview(out, joinSeg(path, pathSeg{text: strconv.Itoa(i), index: true}), elem, pol)
		}
	default:
		*out = append(*out, previewEntry{path: clonePath(path), value: previewScalar(v)})
	}
}

// validateSetPaths resolves every Set pattern against the frozen approved
// tree and requires every matched position to be a JSON array. A pattern
// that matches no position is not a policy error; comparison then follows
// the ordinary rules.
func validateSetPaths(root any, cp *compiledPolicy) error {
	for i := range cp.set {
		rule := cp.set[i]
		var badPath []pathSeg
		var badValue any
		walkTree(root, nil, func(p []pathSeg, v any) bool {
			if rule.matchesExact(p) {
				if _, ok := v.([]any); !ok {
					badPath = clonePath(p)
					badValue = v
					return false
				}
			}
			return true
		})
		if badPath != nil {
			return fmt.Errorf("snapshot: set path %q must point to a JSON array in the approved parameters, got %s at %s",
				rule.raw, valueTypeName(badValue), pathString(badPath))
		}
	}
	return nil
}

func valueTypeName(v any) string {
	t := valueType(v)
	if t == typeUnknown {
		return fmt.Sprintf("%T", v)
	}
	return t
}

// walkTree visits every node of a decoded JSON tree. The callback returns
// false to stop the walk.
func walkTree(v any, path []pathSeg, visit func(path []pathSeg, v any) bool) {
	if !visit(path, v) {
		return
	}
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			child := joinSeg(path, pathSeg{text: k})
			walkTree(x[k], child, visit)
		}
	case []any:
		for i, elem := range x {
			child := joinSeg(path, pathSeg{text: strconv.Itoa(i), index: true})
			walkTree(elem, child, visit)
		}
	}
}
