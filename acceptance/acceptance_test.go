package acceptance_test

// This file encodes every acceptance scenario from the task prompt as exact
// assertions. It is both the executable specification and the verification
// suite for the public API.

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	snap "approval-param-snapshot"
)

const approvedJSON = `{
  "refund": {"amount": 3000, "currency": "CNY", "note": "damaged"},
  "items": [
    {"sku": "A1", "qty": 2},
    {"sku": "B2", "qty": 1}
  ],
  "tags": ["vip", "late", "gift"],
  "memo": null,
  "token": "s3cr3t",
  "trace_id": "t-1"
}`

func basePolicy() snap.Policy {
	return snap.Policy{
		Ignore:    []string{"trace_id"},
		Secret:    []string{"token"},
		Set:       []string{"tags"},
		Tolerance: map[string]string{"refund/amount": "0.01"},
	}
}

func mustDecodeMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("decode JSON %q: %v", raw, err)
	}
	return m
}

func mustDecodeAny(t *testing.T, raw string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode JSON %q: %v", raw, err)
	}
	return v
}

func baseSnapshot(t *testing.T, p snap.Policy) (*snap.Snapshot, map[string]any) {
	t.Helper()
	params := mustDecodeMap(t, approvedJSON)
	s, err := snap.NewSnapshot(params, p)
	if err != nil {
		t.Fatalf("NewSnapshot returned error: %v", err)
	}
	return s, params
}

func mustMap(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", v)
	}
	return m
}

func mustSlice(t *testing.T, v any) []any {
	t.Helper()
	s, ok := v.([]any)
	if !ok {
		t.Fatalf("expected []any, got %T", v)
	}
	return s
}

func assertDiffs(t *testing.T, got, want []snap.Diff) {
	t.Helper()
	// Treat a nil expected slice and an empty result as the same "no diffs".
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diff list mismatch:\n  got (%d):", len(got))
		for i, d := range got {
			t.Errorf("    [%d] path=%q kind=%q text=%q", i, d.Path, d.Kind, d.Text)
		}
		t.Errorf("  want (%d):", len(want))
		for i, d := range want {
			t.Errorf("    [%d] path=%q kind=%q text=%q", i, d.Path, d.Kind, d.Text)
		}
	}
}

func assertLines(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("line list mismatch:\n  got  : %#v\n  want : %#v", got, want)
	}
}

// ---------------------------------------------------------------------------
// Preview: exact ordered leaf listing from the acceptance data.
// ---------------------------------------------------------------------------

func TestPreview_AcceptanceOrderAndFormat(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())

	want := []string{
		"items/0/qty: 2",
		"items/0/sku: A1",
		"items/1/qty: 1",
		"items/1/sku: B2",
		"memo: null",
		"refund/amount: 3000",
		"refund/currency: CNY",
		"refund/note: damaged",
		"tags/0: vip",
		"tags/1: late",
		"tags/2: gift",
		"token: ***",
	}
	assertLines(t, s.Preview(), want)
	assertLines(t, snap.Preview(s), want) // package-level entry point
}

func TestPreview_EmptyContainersAndSecretSubtree(t *testing.T) {
	params := mustDecodeMap(t, `{"a":{},"b":[],"c":{"d":1},"auth":{"user":"u","pw":"p"}}`)
	p := snap.Policy{Secret: []string{"auth"}}
	s, err := snap.NewSnapshot(params, p)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a: {}",
		"auth: ***",
		"b: []",
		"c/d: 1",
	}
	assertLines(t, s.Preview(), want)
}

// ---------------------------------------------------------------------------
// Execution version 1: 3000.0 numeric equivalence, ignored trace change,
// reordered set tags -> no diffs.
// ---------------------------------------------------------------------------

func TestVersionOne_Equivalent(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, `{
		"refund": {"amount": 3000.0, "currency": "CNY", "note": "damaged"},
		"items": [{"sku": "A1", "qty": 2}, {"sku": "B2", "qty": 1}],
		"tags": ["gift", "vip", "late"],
		"memo": null,
		"token": "s3cr3t",
		"trace_id": "t-changed"
	}`)
	assertDiffs(t, s.Check(exec), []snap.Diff{})
	assertDiffs(t, snap.Check(s, exec), []snap.Diff{})
}

// ---------------------------------------------------------------------------
// Amount adjudication: exact decimals, tolerance boundary, type change.
// ---------------------------------------------------------------------------

func TestAmount_ExactDecimalAndTolerance(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())

	cases := []struct {
		name   string
		amount any // assigned as the decoded value of refund.amount
		want   []snap.Diff
	}{
		{"integer literal", json.Number("3000"), nil},
		{"trailing zero", json.Number("3000.0"), nil},
		{"many trailing zeros", json.Number("3000.0000"), nil},
		{"exponent", json.Number("3e3"), nil},
		{"tolerance boundary equal", json.Number("3000.01"), nil},
		{"tolerance boundary below", json.Number("2999.99"), nil},
		{"within tolerance", json.Number("3000.005"), nil},
		{"just over tolerance", json.Number("3000.011"), []snap.Diff{
			{Path: "refund/amount", Kind: snap.KindChanged, Text: "refund/amount: 3000 -> 3000.011"},
		}},
		{"high precision over tolerance", json.Number("3000.010000000000000001"), []snap.Diff{
			{Path: "refund/amount", Kind: snap.KindChanged, Text: "refund/amount: 3000 -> 3000.010000000000000001"},
		}},
		{"string looks like number", "3000", []snap.Diff{
			{Path: "refund/amount", Kind: snap.KindTypeChanged, Text: `refund/amount: 3000 -> "3000"`},
		}},
		{"null vs number", nil, []snap.Diff{
			{Path: "refund/amount", Kind: snap.KindTypeChanged, Text: "refund/amount: 3000 -> null"},
		}},
		{"boolean", true, []snap.Diff{
			{Path: "refund/amount", Kind: snap.KindTypeChanged, Text: "refund/amount: 3000 -> true"},
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := mustDecodeMap(t, approvedJSON)
			refund := mustMap(t, params["refund"])
			if tc.amount == nil {
				refund["amount"] = nil
			} else {
				refund["amount"] = tc.amount
			}
			got := s.Check(params)
			assertDiffs(t, got, tc.want)
		})
	}
}

// ---------------------------------------------------------------------------
// Execution version 3: nested changed qty plus appended object rendered with
// sorted keys and exact compact JSON.
// ---------------------------------------------------------------------------

func TestVersionThree_ItemChangeAndAppend(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	items := mustSlice(t, exec["items"])
	mustMap(t, items[1])["qty"] = json.Number("10")
	items = append(items, map[string]any{
		"sku": "C3",
		"qty": json.Number("1"),
	})
	exec["items"] = items

	want := []snap.Diff{
		{Path: "items/1/qty", Kind: snap.KindChanged, Text: "items/1/qty: 1 -> 10"},
		{Path: "items/2", Kind: snap.KindAdded, Text: `items/2: (无) -> {"qty":1,"sku":"C3"}`},
	}
	assertDiffs(t, s.Check(exec), want)
}

// ---------------------------------------------------------------------------
// Execution version 4: set tags with duplicate values; smallest-index
// pairing leaves tags/1 removed late and tags/1 added vip, removed first.
// ---------------------------------------------------------------------------

func TestVersionFour_SetDuplicatePairing(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	exec["tags"] = []any{"vip", "vip", "gift"}

	want := []snap.Diff{
		{Path: "tags/1", Kind: snap.KindRemoved, Text: `tags/1: "late" -> (无)`},
		{Path: "tags/1", Kind: snap.KindAdded, Text: `tags/1: (无) -> "vip"`},
	}
	assertDiffs(t, s.Check(exec), want)
}

// Reordered set without duplicates (and with an ignored trace change) is
// already covered by TestVersionOne_Equivalent.

// ---------------------------------------------------------------------------
// Execution version 5: secret change is a single confidential line with no
// value leak; memo key removal distinguishes present-null from absent.
// ---------------------------------------------------------------------------

func TestVersionFive_SecretChange(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	exec["token"] = "rotated-token-value"

	got := s.Check(exec)
	want := []snap.Diff{
		{Path: "token", Kind: snap.KindChanged, Text: "token：已变更（保密）"},
	}
	assertDiffs(t, got, want)
	for _, d := range got {
		if strings.Contains(d.Text, "s3cr3t") || strings.Contains(d.Text, "rotated-token-value") {
			t.Fatalf("secret value leaked into text: %q", d.Text)
		}
	}
}

func TestVersionFive_MemoKeyRemoved(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	delete(exec, "memo")

	want := []snap.Diff{
		{Path: "memo", Kind: snap.KindRemoved, Text: "memo: null -> (无)"},
	}
	assertDiffs(t, s.Check(exec), want)
}

func TestSecretSubtree_DiffPathIsActualPosition(t *testing.T) {
	params := mustDecodeMap(t, `{"auth":{"user":"u","pw":"p"}}`)
	s, err := snap.NewSnapshot(params, snap.Policy{Secret: []string{"auth"}})
	if err != nil {
		t.Fatal(err)
	}
	exec := mustDecodeMap(t, `{"auth":{"user":"u","pw":"p2"}}`)
	want := []snap.Diff{
		{Path: "auth/pw", Kind: snap.KindChanged, Text: "auth/pw：已变更（保密）"},
	}
	assertDiffs(t, s.Check(exec), want)
}

func TestSecretAddAndRemoveTemplates(t *testing.T) {
	s, err := snap.NewSnapshot(mustDecodeMap(t, `{"a":1}`), snap.Policy{Secret: []string{"sec"}})
	if err != nil {
		t.Fatal(err)
	}
	assertDiffs(t, s.Check(mustDecodeMap(t, `{"a":1,"sec":"x"}`)), []snap.Diff{
		{Path: "sec", Kind: snap.KindAdded, Text: "sec：已新增（保密）"},
	})
	s2, err := snap.NewSnapshot(mustDecodeMap(t, `{"a":1,"sec":"x"}`), snap.Policy{Secret: []string{"sec"}})
	if err != nil {
		t.Fatal(err)
	}
	assertDiffs(t, s2.Check(mustDecodeMap(t, `{"a":1}`)), []snap.Diff{
		{Path: "sec", Kind: snap.KindRemoved, Text: "sec：已删除（保密）"},
	})
}

// ---------------------------------------------------------------------------
// Ordinary array of eleven integers: numeric segment ordering puts
// lines/2 before lines/10 (byte order would reverse them).
// ---------------------------------------------------------------------------

func TestOrdinaryArray_NumericSegmentSort(t *testing.T) {
	approved := mustDecodeMap(t, `{"lines":[0,1,2,3,4,5,6,7,8,9,10]}`)
	s, err := snap.NewSnapshot(approved, snap.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	exec := mustDecodeMap(t, `{"lines":[0,1,20,3,4,5,6,7,8,9,100]}`)
	want := []snap.Diff{
		{Path: "lines/2", Kind: snap.KindChanged, Text: "lines/2: 2 -> 20"},
		{Path: "lines/10", Kind: snap.KindChanged, Text: "lines/10: 10 -> 100"},
	}
	assertDiffs(t, s.Check(exec), want)
}

// ---------------------------------------------------------------------------
// Wildcard tolerance path items/*/qty with tolerance 1.
// ---------------------------------------------------------------------------

func TestWildcardTolerance_ItemsQty(t *testing.T) {
	p := basePolicy()
	p.Tolerance = map[string]string{"items/*/qty": "1"}
	s, _ := baseSnapshot(t, p)

	within := mustDecodeMap(t, approvedJSON)
	items := mustSlice(t, within["items"])
	mustMap(t, items[0])["qty"] = json.Number("3") // 2 -> 3, diff exactly 1
	assertDiffs(t, s.Check(within), []snap.Diff{})

	over := mustDecodeMap(t, approvedJSON)
	items2 := mustSlice(t, over["items"])
	mustMap(t, items2[0])["qty"] = json.Number("4") // 2 -> 4, diff 2
	want := []snap.Diff{
		{Path: "items/0/qty", Kind: snap.KindChanged, Text: "items/0/qty: 2 -> 4"},
	}
	assertDiffs(t, s.Check(over), want)

	// The old refund/amount tolerance is gone with the replaced map, so a
	// real amount drift is reported again (numeric equivalence still holds).
	amountDrift := mustDecodeMap(t, approvedJSON)
	mustMap(t, amountDrift["refund"])["amount"] = json.Number("3000.011")
	assertDiffs(t, s.Check(amountDrift), []snap.Diff{
		{Path: "refund/amount", Kind: snap.KindChanged, Text: "refund/amount: 3000 -> 3000.011"},
	})
}

// ---------------------------------------------------------------------------
// Set of objects with wildcard ignore (note) and secret (card) rules;
// reorder + note edits/removal are equivalent; card change yields a remove
// and add with masked, key-sorted JSON.
// ---------------------------------------------------------------------------

const linesSetApproved = `{
  "lines": [
    {"sku": "A", "card": "c1", "note": "x"},
    {"sku": "B", "card": "c2", "note": "y"}
  ]
}`

func linesSetPolicy() snap.Policy {
	return snap.Policy{
		Set:    []string{"lines"},
		Ignore: []string{"lines/*/note"},
		Secret: []string{"lines/*/card"},
	}
}

func TestSetOfObjects_IgnoreAndSecretInEquality(t *testing.T) {
	s, err := snap.NewSnapshot(mustDecodeMap(t, linesSetApproved), linesSetPolicy())
	if err != nil {
		t.Fatal(err)
	}

	// Swapped order, one note changed, the other note removed: all elements
	// pair because note is ignored and card participates unchanged.
	equiv := mustDecodeMap(t, `{
	  "lines": [
	    {"sku": "B", "card": "c2", "note": "y-changed"},
	    {"sku": "A", "card": "c1"}
	  ]
	}`)
	assertDiffs(t, s.Check(equiv), []snap.Diff{})

	// B's card changes c2 -> c9 after the swap: approved B (index 1) is
	// removed at lines/1; executed B (index 0) is added at lines/0.
	cardChanged := mustDecodeMap(t, `{
	  "lines": [
	    {"sku": "B", "card": "c9", "note": "y"},
	    {"sku": "A", "card": "c1", "note": "x"}
	  ]
	}`)
	want := []snap.Diff{
		{Path: "lines/0", Kind: snap.KindAdded, Text: `lines/0: (无) -> {"card":"***","sku":"B"}`},
		{Path: "lines/1", Kind: snap.KindRemoved, Text: `lines/1: {"card":"***","sku":"B"} -> (无)`},
	}
	assertDiffs(t, s.Check(cardChanged), want)
}

// ---------------------------------------------------------------------------
// Duplicate set elements pair at smallest indices: nums [1,1,2] vs
// [1,2,2] -> removed nums/1 (1), added nums/2 (2).
// ---------------------------------------------------------------------------

func TestSetDuplicateNumericPairing(t *testing.T) {
	s, err := snap.NewSnapshot(
		mustDecodeMap(t, `{"nums":[1,1,2]}`),
		snap.Policy{Set: []string{"nums"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	exec := mustDecodeMap(t, `{"nums":[1,2,2]}`)
	want := []snap.Diff{
		{Path: "nums/1", Kind: snap.KindRemoved, Text: "nums/1: 1 -> (无)"},
		{Path: "nums/2", Kind: snap.KindAdded, Text: "nums/2: (无) -> 2"},
	}
	assertDiffs(t, s.Check(exec), want)
}

// ---------------------------------------------------------------------------
// Structural replacements under the base policy.
// ---------------------------------------------------------------------------

func TestStructural_ItemsRemovedWholeArray(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	delete(exec, "items")

	want := []snap.Diff{
		{Path: "items", Kind: snap.KindRemoved,
			Text: `items: [{"qty":2,"sku":"A1"},{"qty":1,"sku":"B2"}] -> (无)`},
	}
	assertDiffs(t, s.Check(exec), want)
}

func TestStructural_RefundBecomesArray(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	exec["refund"] = []any{json.Number("1"), json.Number("2")}

	got := s.Check(exec)
	want := []snap.Diff{
		{Path: "refund", Kind: snap.KindTypeChanged,
			Text: `refund: {"amount":3000,"currency":"CNY","note":"damaged"} -> [1,2]`},
	}
	assertDiffs(t, got, want)
}

func TestStructural_TagsBecomesStringAtSetPath(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	exec["tags"] = "vip"

	want := []snap.Diff{
		{Path: "tags", Kind: snap.KindTypeChanged, Text: `tags: ["vip","late","gift"] -> "vip"`},
	}
	assertDiffs(t, s.Check(exec), want)
}

// ---------------------------------------------------------------------------
// Policy validation errors.
// ---------------------------------------------------------------------------

func TestPolicyError_SetPathHitsNonArray(t *testing.T) {
	params := mustDecodeMap(t, approvedJSON)
	_, err := snap.NewSnapshot(params, snap.Policy{Set: []string{"refund/amount"}})
	if err == nil {
		t.Fatal("expected policy error for set path refund/amount (number), got nil")
	}
	t.Logf("policy error: %v", err)
}

func TestPolicyError_BadTolerances(t *testing.T) {
	for _, raw := range []string{"-1", "-0.01", "abc", "1.2.3", "", "NaN", "1/2"} {
		t.Run("tol="+raw, func(t *testing.T) {
			_, err := snap.NewSnapshot(mustDecodeMap(t, approvedJSON), snap.Policy{
				Tolerance: map[string]string{"refund/amount": raw},
			})
			if err == nil {
				t.Fatalf("expected policy error for tolerance %q", raw)
			}
		})
	}
}

func TestPolicy_ValidToleranceForms(t *testing.T) {
	for _, raw := range []string{"0.01", "1", "0", "1e-2", ".5", "5."} {
		_, err := snap.NewSnapshot(mustDecodeMap(t, approvedJSON), snap.Policy{
			Tolerance: map[string]string{"refund/amount": raw},
		})
		if err != nil {
			t.Fatalf("tolerance %q rejected: %v", raw, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Independence: mutating the caller's parameters and policy after
// NewSnapshot cannot change Preview or Check results.
// ---------------------------------------------------------------------------

func TestSnapshotIndependence_FromCallerMutation(t *testing.T) {
	params := mustDecodeMap(t, approvedJSON)
	pol := basePolicy()
	s, err := snap.NewSnapshot(params, pol)
	if err != nil {
		t.Fatal(err)
	}

	previewBefore := s.Preview()
	exec1 := mustDecodeMap(t, `{
		"refund": {"amount": 3000.011, "currency": "CNY", "note": "damaged"},
		"items": [{"sku": "A1", "qty": 2}, {"sku": "B2", "qty": 10}, {"sku": "C3", "qty": 1}],
		"tags": ["vip", "vip", "gift"],
		"memo": null,
		"token": "rotated",
		"trace_id": "whatever"
	}`)
	exec2 := mustDecodeMap(t, approvedJSON)
	check1Before := s.Check(exec1)
	check2Before := s.Check(exec2)

	// Mutate the original approved parameter tree in place.
	params["trace_id"] = "mutated-trace"
	mustMap(t, params["refund"])["amount"] = json.Number("9999")
	mustMap(t, params["refund"])["currency"] = "USD"
	mustSlice(t, params["items"])[0].(map[string]any)["qty"] = json.Number("99")
	mustSlice(t, params["tags"])[0] = "MUTATED"
	params["memo"] = "not-null-anymore"
	params["token"] = "mutated-secret"
	delete(params, "refund") // drastic

	// Mutate the policy, including the tolerance map the spec calls out.
	pol.Tolerance["refund/amount"] = "9999"
	pol.Ignore[0] = "mutated-ignore"
	pol.Secret[0] = "mutated-secret"
	pol.Set[0] = "mutated-set"

	// Repeated calls must be verbatim identical to the pre-mutation results.
	if got := s.Preview(); !reflect.DeepEqual(got, previewBefore) {
		t.Fatalf("Preview changed after caller mutation:\n got=%#v\nwant=%#v", got, previewBefore)
	}
	if got := s.Check(exec1); !reflect.DeepEqual(got, check1Before) {
		t.Fatalf("Check(exec1) changed after caller mutation:\n got=%#v\nwant=%#v", got, check1Before)
	}
	if got := s.Check(exec2); !reflect.DeepEqual(got, check2Before) {
		t.Fatalf("Check(exec2) changed after caller mutation:\n got=%#v\nwant=%#v", got, check2Before)
	}

	// Repeated calls on the same inputs are identical too.
	if !reflect.DeepEqual(s.Check(exec1), s.Check(exec1)) {
		t.Fatal("repeated Check calls differ")
	}
	if !reflect.DeepEqual(s.Preview(), s.Preview()) {
		t.Fatal("repeated Preview calls differ")
	}
}

// ---------------------------------------------------------------------------
// Check must not mutate its execution argument.
// ---------------------------------------------------------------------------

func TestCheck_DoesNotMutateExec(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	before := mustDecodeMap(t, approvedJSON)

	_ = s.Check(exec)
	if !reflect.DeepEqual(exec, before) {
		t.Fatalf("Check mutated exec parameters:\n got=%#v\nwant=%#v", exec, before)
	}
}

// ---------------------------------------------------------------------------
// null present-as-key vs absent key, and null vs number are distinct types.
// ---------------------------------------------------------------------------

func TestNullPresenceAndTypeDistinctions(t *testing.T) {
	s, err := snap.NewSnapshot(mustDecodeMap(t, `{"present":null,"num":1,"str":"1"}`), snap.Policy{})
	if err != nil {
		t.Fatal(err)
	}

	// present stays null; the missing key "absent" appears as added null.
	got := s.Check(mustDecodeMap(t, `{"present":null,"num":1,"str":"1","absent":null}`))
	assertDiffs(t, got, []snap.Diff{
		{Path: "absent", Kind: snap.KindAdded, Text: "absent: (无) -> null"},
	})

	got = s.Check(mustDecodeMap(t, `{"present":0,"num":1,"str":"1"}`))
	assertDiffs(t, got, []snap.Diff{
		{Path: "present", Kind: snap.KindTypeChanged, Text: "present: null -> 0"},
	})

	got = s.Check(mustDecodeMap(t, `{"present":null,"num":"1","str":"1"}`))
	assertDiffs(t, got, []snap.Diff{
		{Path: "num", Kind: snap.KindTypeChanged, Text: `num: 1 -> "1"`},
	})
}

// ---------------------------------------------------------------------------
// Ignore suppresses added/removed paths entirely, including subtrees.
// ---------------------------------------------------------------------------

func TestIgnore_SuppressesAddRemoveAndSubtree(t *testing.T) {
	s, err := snap.NewSnapshot(
		mustDecodeMap(t, `{"keep":1,"ignored":{"a":1}}`),
		snap.Policy{Ignore: []string{"ignored"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	// ignored subtree removed and a new ignored sibling added: no diffs.
	assertDiffs(t, s.Check(mustDecodeMap(t, `{"keep":1,"ignored2":{"b":2}}`)), []snap.Diff{
		{Path: "ignored2", Kind: snap.KindAdded, Text: `ignored2: (无) -> {"b":2}`},
	})

	s2, err := snap.NewSnapshot(
		mustDecodeMap(t, `{"keep":1,"ignored":{"a":1}}`),
		snap.Policy{Ignore: []string{"ignored"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	assertDiffs(t, s2.Check(mustDecodeMap(t, `{"keep":1}`)), []snap.Diff{})
}

// ---------------------------------------------------------------------------
// Same-path tie order is removed-before-added even if collection order
// differed; sort stability and path sorting are covered above. A direct
// check of the public Diff JSON tags is trivial but useful for consumers.
// ---------------------------------------------------------------------------

func TestDiff_JSONShape(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	mustMap(t, exec["refund"])["amount"] = json.Number("3000.011")
	d := s.Check(exec)[0]
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		t.Fatal(err)
	}
	b := buf.String()
	if !strings.Contains(b, `"path":"refund/amount"`) ||
		!strings.Contains(b, `"kind":"changed"`) ||
		!strings.Contains(b, `"text":"refund/amount: 3000 -> 3000.011"`) {
		t.Fatalf("unexpected JSON shape: %s", b)
	}
}
