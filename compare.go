package snapshot

import (
	"sort"
	"strconv"
)

// Diff kinds.
const (
	KindAdded       = "added"
	KindRemoved     = "removed"
	KindChanged     = "changed"
	KindTypeChanged = "type_changed"
)

// Diff is one sorted difference between the frozen approved snapshot and an
// execution parameter set.
//
// Path is the slash-separated concrete path where the difference occurs
// (array indices are decimal segments). Kind is one of the Kind* constants.
// Text is the fixed-format, policy-aware display line.
type Diff struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type diffRec struct {
	path []pathSeg
	d    Diff
}

type comparer struct {
	pol  *compiledPolicy
	recs []diffRec
}

func (c *comparer) run(oldRoot, newRoot any) []Diff {
	c.compare(nil, oldRoot, newRoot)
	sort.SliceStable(c.recs, func(i, j int) bool {
		if cmp := comparePaths(c.recs[i].path, c.recs[j].path); cmp != 0 {
			return cmp < 0
		}
		return kindOrder(c.recs[i].d.Kind) < kindOrder(c.recs[j].d.Kind)
	})
	out := make([]Diff, len(c.recs))
	for i, r := range c.recs {
		out[i] = r.d
	}
	return out
}

// kindOrder gives the tie-break at one identical path: the spec mandates
// removed before added. Other kinds cannot share a path in a single run but
// receive a deterministic order anyway.
func kindOrder(kind string) int {
	switch kind {
	case KindRemoved:
		return 0
	case KindAdded:
		return 1
	case KindChanged:
		return 2
	case KindTypeChanged:
		return 3
	default:
		return 4
	}
}

func (c *comparer) emit(path []pathSeg, kind, text string) {
	c.recs = append(c.recs, diffRec{
		path: clonePath(path),
		d:    Diff{Path: pathString(path), Kind: kind, Text: text},
	})
}

// confidentialText rewrites a diff on a path inside a secret subtree. It
// returns the template text and true when rewriting applies. Both changed
// and type_changed map to the "已变更" template; only added/removed have
// their own forms. The templates use the full-width colon and parentheses
// mandated by the spec and disclose neither values nor lengths.
func (c *comparer) confidentialText(path []pathSeg, kind string) (string, bool) {
	if !c.pol.isSecret(path) {
		return "", false
	}
	p := pathString(path)
	switch kind {
	case KindAdded:
		return p + "：已新增（保密）", true
	case KindRemoved:
		return p + "：已删除（保密）", true
	default:
		return p + "：已变更（保密）", true
	}
}

// emitValueDiff builds the fixed-format line for a value-level difference.
// For added/removed the missing side is the half-width "(无)" token.
func (c *comparer) emitValueDiff(path []pathSeg, kind string, oldV, newV any) {
	if text, ok := c.confidentialText(path, kind); ok {
		c.emit(path, kind, text)
		return
	}
	var oldText, newText string
	switch kind {
	case KindAdded:
		oldText = "(无)"
		newText = renderDiffValue(newV, path, c.pol)
	case KindRemoved:
		oldText = renderDiffValue(oldV, path, c.pol)
		newText = "(无)"
	default: // KindChanged, KindTypeChanged
		oldText = renderDiffValue(oldV, path, c.pol)
		newText = renderDiffValue(newV, path, c.pol)
	}
	c.emit(path, kind, pathString(path)+": "+oldText+" -> "+newText)
}

// compare is the single recursive entry point. Ignore rules win over every
// other rule at the same position (an ignored path is never visited as a
// difference). Set paths are intercepted for multiset comparison; when the
// execution-side value at a set path is not an array, ordinary comparison
// applies and produces a type change.
func (c *comparer) compare(path []pathSeg, oldV, newV any) {
	if c.pol.isIgnored(path) {
		return
	}
	if c.pol.setRuleAt(path) {
		oldArr, oldIsArr := asArray(oldV)
		newArr, newIsArr := asArray(newV)
		if oldIsArr && newIsArr {
			c.compareSet(path, oldArr, newArr)
			return
		}
	}
	c.compareOrdinary(path, oldV, newV)
}

func (c *comparer) compareOrdinary(path []pathSeg, oldV, newV any) {
	if isMissing(oldV) || isMissing(newV) {
		if isMissing(oldV) && isMissing(newV) {
			return
		}
		if isMissing(newV) {
			c.emitValueDiff(path, KindRemoved, oldV, nil)
		} else {
			c.emitValueDiff(path, KindAdded, nil, newV)
		}
		return
	}

	oldType, newType := valueType(oldV), valueType(newV)
	if oldType != newType {
		c.emitValueDiff(path, KindTypeChanged, oldV, newV)
		return
	}

	switch oldType {
	case typeNull:
		// Both sides are null; equal.
	case typeBool:
		if oldV.(bool) != newV.(bool) {
			c.emitValueDiff(path, KindChanged, oldV, newV)
		}
	case typeString:
		if oldV.(string) != newV.(string) {
			c.emitValueDiff(path, KindChanged, oldV, newV)
		}
	case typeNumber:
		if !numbersEqual(oldV, newV, c.pol.toleranceAt(path)) {
			c.emitValueDiff(path, KindChanged, oldV, newV)
		}
	case typeObject:
		c.compareObject(path, oldV.(map[string]any), newV.(map[string]any))
	case typeArray:
		c.compareArray(path, oldV.([]any), newV.([]any))
	default:
		// Outside the JSON contract: fall back to exact textual comparison.
		if renderDiffValue(oldV, path, c.pol) != renderDiffValue(newV, path, c.pol) {
			c.emitValueDiff(path, KindChanged, oldV, newV)
		}
	}
}

func (c *comparer) compareObject(path []pathSeg, oldM, newM map[string]any) {
	keys := make(map[string]struct{}, len(oldM)+len(newM))
	for k := range oldM {
		keys[k] = struct{}{}
	}
	for k := range newM {
		keys[k] = struct{}{}
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		childPath := joinSeg(path, pathSeg{text: k})
		oldV, oldOK := oldM[k]
		newV, newOK := newM[k]
		if !oldOK {
			oldV = missing
		}
		if !newOK {
			newV = missing
		}
		c.compare(childPath, oldV, newV)
	}
}

func (c *comparer) compareArray(path []pathSeg, oldArr, newArr []any) {
	n := len(oldArr)
	if len(newArr) > n {
		n = len(newArr)
	}
	for i := 0; i < n; i++ {
		childPath := joinSeg(path, pathSeg{text: strconv.Itoa(i), index: true})
		var oldV, newV any = missing, missing
		if i < len(oldArr) {
			oldV = oldArr[i]
		}
		if i < len(newArr) {
			newV = newArr[i]
		}
		c.compare(childPath, oldV, newV)
	}
}

// compareSet compares two arrays as multisets. Pairing is deterministic:
// approved elements are considered in ascending index order, and each
// unpaired approved element is paired with the smallest-index unpaired
// execution element that is equal under set-element equality. This pairs
// equal classes rank-by-rank at the smallest available indices. Unpaired
// approved elements are removed at their approved index; unpaired execution
// elements are added at their execution index.
func (c *comparer) compareSet(path []pathSeg, oldArr, newArr []any) {
	oldPaired := make([]bool, len(oldArr))
	newUsed := make([]bool, len(newArr))

	elemPath := func(base []pathSeg, i int) []pathSeg {
		return joinSeg(base, pathSeg{text: strconv.Itoa(i), index: true})
	}

	for oi := 0; oi < len(oldArr); oi++ {
		oldPath := elemPath(path, oi)
		if c.pol.isIgnored(oldPath) {
			// Ignored element positions do not participate in the multiset.
			oldPaired[oi] = true
			continue
		}
		for nj := 0; nj < len(newArr); nj++ {
			if newUsed[nj] {
				continue
			}
			newPath := elemPath(path, nj)
			if c.pol.isIgnored(newPath) {
				continue
			}
			if setElementsEqual(c.pol, oldPath, oldArr[oi], newPath, newArr[nj]) {
				oldPaired[oi] = true
				newUsed[nj] = true
				break
			}
		}
	}

	for oi := 0; oi < len(oldArr); oi++ {
		if oldPaired[oi] || c.pol.isIgnored(elemPath(path, oi)) {
			continue
		}
		c.emitValueDiff(elemPath(path, oi), KindRemoved, oldArr[oi], nil)
	}
	for nj := 0; nj < len(newArr); nj++ {
		if newUsed[nj] || c.pol.isIgnored(elemPath(path, nj)) {
			continue
		}
		c.emitValueDiff(elemPath(path, nj), KindAdded, nil, newArr[nj])
	}
}

// setElementsEqual judges equality of two set elements. Ignore-covered
// positions are stripped (treated as nonexistent); secret positions are kept
// and participate. Numbers compare by exact numeric value (no tolerance),
// objects ignore key order, and nested arrays compare index by index.
func setElementsEqual(pol *compiledPolicy, oldPath []pathSeg, oldV any, newPath []pathSeg, newV any) bool {
	oldView := stripIgnored(oldV, oldPath, pol)
	newView := stripIgnored(newV, newPath, pol)
	return deepEqualSet(oldView, newView)
}

// stripIgnored returns a copy of v with every ignore-covered position
// removed. The input tree is never modified.
func stripIgnored(v any, path []pathSeg, pol *compiledPolicy) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			childPath := joinSeg(path, pathSeg{text: k})
			if pol.isIgnored(childPath) {
				continue
			}
			out[k] = stripIgnored(val, childPath, pol)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for i, val := range x {
			childPath := joinSeg(path, pathSeg{text: strconv.Itoa(i), index: true})
			if pol.isIgnored(childPath) {
				continue
			}
			out = append(out, stripIgnored(val, childPath, pol))
		}
		return out
	default:
		return v
	}
}

// deepEqualSet is the structural equality used for set element pairing.
func deepEqualSet(oldV, newV any) bool {
	if isMissing(oldV) || isMissing(newV) {
		return isMissing(oldV) && isMissing(newV)
	}
	oldType, newType := valueType(oldV), valueType(newV)
	if oldType != newType {
		return false
	}
	switch oldType {
	case typeNull:
		return true
	case typeBool:
		return oldV.(bool) == newV.(bool)
	case typeString:
		return oldV.(string) == newV.(string)
	case typeNumber:
		a, okA := exactRat(oldV)
		b, okB := exactRat(newV)
		if okA && okB {
			return a.Cmp(b) == 0
		}
		return renderDiffValue(oldV, nil, nil) == renderDiffValue(newV, nil, nil)
	case typeObject:
		oldM, newM := oldV.(map[string]any), newV.(map[string]any)
		if len(oldM) != len(newM) {
			return false
		}
		for k, ov := range oldM {
			nv, ok := newM[k]
			if !ok || !deepEqualSet(ov, nv) {
				return false
			}
		}
		return true
	case typeArray:
		oldA, newA := oldV.([]any), newV.([]any)
		if len(oldA) != len(newA) {
			return false
		}
		for i := range oldA {
			if !deepEqualSet(oldA[i], newA[i]) {
				return false
			}
		}
		return true
	default:
		return renderDiffValue(oldV, nil, nil) == renderDiffValue(newV, nil, nil)
	}
}
