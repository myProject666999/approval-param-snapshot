package acceptance_test

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	snap "approval-param-snapshot"
)

// JSON string rendering uses standard escapes for quotes/control chars and
// keeps printable UTF-8 literal; object keys stay sorted.
func TestRendering_SpecialStrings(t *testing.T) {
	s, err := snap.NewSnapshot(mustDecodeMap(t, `{"k":"he\"llo","u":"中文<>&"}`), snap.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	got := s.Check(mustDecodeMap(t, `{"k":"world","u":"中文<>&"}`))
	want := []snap.Diff{
		{Path: "k", Kind: snap.KindChanged, Text: `k: "he\"llo" -> "world"`},
	}
	assertDiffs(t, got, want)

	lines := s.Preview()
	assertLines(t, lines, []string{
		`k: he"llo`,
		`u: 中文<>&`,
	})
}

// A snapshot is immutable after construction and safe for concurrent use:
// many goroutines calling Check/Preview against varied exec maps must all
// agree with the sequential result.
func TestSnapshot_ConcurrentReads(t *testing.T) {
	s, _ := baseSnapshot(t, basePolicy())
	execs := []map[string]any{
		mustDecodeMap(t, approvedJSON),
		mustDecodeMap(t, `{"refund":{"amount":3000.011,"currency":"CNY","note":"damaged"},"items":[{"sku":"A1","qty":2},{"sku":"B2","qty":1}],"tags":["vip","late","gift"],"memo":null,"token":"s3cr3t","trace_id":"t-1"}`),
		mustDecodeMap(t, approvedJSON),
	}
	want0 := s.Check(execs[0])
	want1 := s.Check(execs[1])
	wantPreview := s.Preview()

	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for r := 0; r < 20; r++ {
				switch g % 3 {
				case 0:
					if !reflect.DeepEqual(s.Check(execs[0]), want0) {
						t.Errorf("concurrent Check(0) mismatch")
						return
					}
				case 1:
					if !reflect.DeepEqual(s.Check(execs[1]), want1) {
						t.Errorf("concurrent Check(1) mismatch")
						return
					}
				default:
					if !reflect.DeepEqual(s.Preview(), wantPreview) {
						t.Errorf("concurrent Preview mismatch")
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

// Package-level helpers tolerate a nil snapshot and match methods.
func TestPackageHelpers_NilAndEquivalence(t *testing.T) {
	if got := snap.Check(nil, map[string]any{}); len(got) != 0 {
		t.Fatalf("nil Check = %v, want empty", got)
	}
	if got := snap.Preview(nil); len(got) != 0 {
		t.Fatalf("nil Preview = %v, want empty", got)
	}

	s, _ := baseSnapshot(t, basePolicy())
	exec := mustDecodeMap(t, approvedJSON)
	if !reflect.DeepEqual(snap.Check(s, exec), s.Check(exec)) {
		t.Fatal("package Check differs from method Check")
	}
	if !reflect.DeepEqual(snap.Preview(s), s.Preview()) {
		t.Fatal("package Preview differs from method Preview")
	}
}

// Numbers inside set elements compare by exact numeric value across literals
// and do not use tolerance.
func TestSetEquality_NumericLiteralsNoTolerance(t *testing.T) {
	s, err := snap.NewSnapshot(
		mustDecodeMap(t, `{"nums":[100,100.0,"x"]}`),
		snap.Policy{Set: []string{"nums"}, Tolerance: map[string]string{"nums/*": "0"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	// 100 == 100.0 exact; the string "x" pairs with "x"; no diffs.
	assertDiffs(t, s.Check(mustDecodeMap(t, `{"nums":[1e2,100,"x"]}`)), []snap.Diff{})

	// 100 vs 100.001 inside a set: set equality has no tolerance, so the
	// elements do not pair -> remove/add at the element indices.
	got := s.Check(mustDecodeMap(t, `{"nums":[100.001,100,"x"]}`))
	if len(got) != 2 {
		t.Fatalf("want 2 set leftovers, got %d: %#v", len(got), got)
	}
}

// When the same position hits both ignore and secret, ignore wins: the path
// is absent from comparison and from Preview.
func TestIgnoreAndSecretOverlap_IgnoreWins(t *testing.T) {
	p := snap.Policy{Ignore: []string{"a"}, Secret: []string{"a"}}
	s, err := snap.NewSnapshot(mustDecodeMap(t, `{"a":{"x":1},"b":2}`), p)
	if err != nil {
		t.Fatal(err)
	}
	assertDiffs(t, s.Check(mustDecodeMap(t, `{"a":{"x":999},"b":2}`)), []snap.Diff{})
	assertLines(t, s.Preview(), []string{"b: 2"})

	// Same rule at a leaf listed in both.
	s2, err := snap.NewSnapshot(mustDecodeMap(t, `{"secret":"v"}`), snap.Policy{
		Ignore: []string{"secret"}, Secret: []string{"secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertDiffs(t, s2.Check(mustDecodeMap(t, `{"secret":"changed"}`)), []snap.Diff{})
	assertLines(t, s2.Preview(), []string{})
}

// Decoding through UseNumber is the documented input path; ensure a JSON
// number with many digits survives the full freeze/check/preview round trip
// verbatim.
func TestUseNumberLiteralPreservedThroughFreeze(t *testing.T) {
	raw := `{"big":3000.010000000000000001}`
	params := mustDecodeMap(t, raw)
	s, err := snap.NewSnapshot(params, snap.Policy{Tolerance: map[string]string{"big": "0.01"}})
	if err != nil {
		t.Fatal(err)
	}
	lines := s.Preview()
	if len(lines) != 1 || lines[0] != "big: 3000.010000000000000001" {
		t.Fatalf("number literal not preserved: %#v", lines)
	}
	got := s.Check(mustDecodeMap(t, `{"big":3000}`))
	if len(got) != 1 || got[0].Text != "big: 3000.010000000000000001 -> 3000" {
		t.Fatalf("unexpected diff: %#v", got)
	}
	// The frozen snapshot must not share mutable state with the decoded map
	// in a way that matters: replace the number in the original map.
	params["big"] = json.Number("1")
	if lines := s.Preview(); lines[0] != "big: 3000.010000000000000001" {
		t.Fatalf("snapshot affected by caller mutation: %#v", lines)
	}
}
