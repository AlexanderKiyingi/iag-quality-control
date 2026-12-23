package store

import (
	"math"
	"testing"

	"github.com/alvor-technologies/iag-platform-go/uom"
)

// A unit Finance adds after this service was built must be understood without
// a redeploy: its label canonicalises and converts.
func TestFinanceUnitCanonicalisesAndConverts(t *testing.T) {
	t.Cleanup(func() { uom.Apply(nil, nil) })

	// Before Finance lists it, the label is kept as typed and cannot be compared.
	if got := canonicalUnit("ppb"); got != "ppb" {
		t.Fatalf("before apply: %q", got)
	}
	var e EvaluationEntry
	v := 50.0
	judgeAgainstSpec(&e, Reading{Value: &v, Unit: "ppb"}, Specification{Unit: "ppm", USL: f(0.1)})
	if e.ConvertedValue != nil {
		t.Fatalf("converted before apply: %v", *e.ConvertedValue)
	}

	uom.Apply(
		[]uom.Unit{{Code: "ppb", Name: "Parts per billion", Symbol: "ppb", Family: uom.Ratio, ToRef: 0.0000001, Decimals: 2, Active: true}},
		map[string]string{"parts per billion": "ppb"},
	)
	if got := canonicalUnit("Parts per Billion"); got != "ppb" {
		t.Fatalf("alias: canonicalUnit = %q", got)
	}
	if got := UnitSymbol("ppb"); got != "ppb" {
		t.Fatalf("symbol = %q", got)
	}
	e = EvaluationEntry{}
	judgeAgainstSpec(&e, Reading{Value: &v, Unit: "parts per billion"}, Specification{Unit: "ppm", USL: f(0.1)})
	// 50 ppb = 0.05 ppm, inside the 0.1 ppm limit.
	if e.ConvertedValue == nil || math.Abs(*e.ConvertedValue-0.05) > 1e-9 || e.Verdict != "pass" {
		t.Fatalf("after apply: verdict %q converted %v", e.Verdict, e.ConvertedValue)
	}
	hi := 500.0
	e = EvaluationEntry{}
	judgeAgainstSpec(&e, Reading{Value: &hi, Unit: "ppb"}, Specification{Unit: "ppm", USL: f(0.1)})
	if e.Verdict != "fail" {
		t.Fatalf("500 ppb against 0.1 ppm: %q", e.Verdict)
	}

	// A new alias for a built-in unit also resolves.
	uom.Apply(nil, map[string]string{"deg c": "degC"})
	if got := canonicalUnit("deg C"); got != "degC" {
		t.Fatalf("deg C -> %q", got)
	}
}
