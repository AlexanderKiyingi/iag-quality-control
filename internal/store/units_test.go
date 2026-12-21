package store

import (
	"iag-quality-control/backend/migrations"
	"math"
	"testing"

	"iag-quality-control/backend/internal/domain"
)

func f(v float64) *float64 { return &v }

func TestJudgeAgainstSpecUnits(t *testing.T) {
	cases := []struct {
		name     string
		val      float64
		unit     string
		spec     Specification
		verdict  string
		converts *float64
	}{
		{"same unit passes", 11.5, "pct", Specification{Unit: "pct", USL: f(12.5)}, "pass", nil},
		{"alias of same unit", 13, "%", Specification{Unit: "pct", USL: f(12.5)}, "fail", nil},
		{"fraction passes as pct", 0.115, "fraction", Specification{Unit: "pct", USL: f(12.5)}, "pass", f(11.5)},
		{"fraction fails as pct", 0.135, "fraction", Specification{Unit: "%", USL: f(12.5)}, "fail", f(13.5)},
		{"degF within degC band", 176, "degF", Specification{Unit: "degC", LSL: f(75), USL: f(85)}, "pass", f(80)},
		{"degF outside degC band", 212, "degF", Specification{Unit: "°C", USL: f(85)}, "fail", f(100)},
		{"g against kg", 500, "g", Specification{Unit: "kg", LSL: f(0.4), USL: f(0.6)}, "pass", f(0.5)},
		{"g against kg fails", 50, "g", Specification{Unit: "kg", LSL: f(0.4)}, "fail", f(0.05)},
		{"pH against pH", 5.2, "pH", Specification{Unit: "pH", LSL: f(4.5), USL: f(5.5)}, "pass", nil},
		{"pH against pct", 5.2, "pH", Specification{Unit: "pct", USL: f(12.5)}, "unit_mismatch", nil},
		{"mass against pct", 5, "kg", Specification{Unit: "pct", USL: f(12.5)}, "unit_mismatch", nil},
		{"unknown reading unit against pct", 5, "wobbles", Specification{Unit: "pct", USL: f(12.5)}, "unit_mismatch", nil},
		{"unknown on both sides, different", 5, "wobbles", Specification{Unit: "bumps", USL: f(12.5)}, "unit_mismatch", nil},
		{"unknown on both sides, same", 5, "Wobbles", Specification{Unit: "wobbles", USL: f(12.5)}, "pass", nil},
		{"blank reading unit is the spec's unit", 13, "", Specification{Unit: "pct", USL: f(12.5)}, "fail", nil},
		{"blank spec unit compares as today", 11, "pct", Specification{USL: f(12.5)}, "pass", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var e EvaluationEntry
			v := c.val
			judgeAgainstSpec(&e, Reading{Value: &v, Unit: c.unit}, c.spec)
			if e.Verdict != c.verdict {
				t.Fatalf("verdict = %q, want %q (%+v)", e.Verdict, c.verdict, e)
			}
			if (c.converts == nil) != (e.ConvertedValue == nil) {
				t.Fatalf("converted = %v, want %v", e.ConvertedValue, c.converts)
			}
			if c.converts != nil && math.Abs(*e.ConvertedValue-*c.converts) > 1e-9 {
				t.Fatalf("converted = %v, want %v", *e.ConvertedValue, *c.converts)
			}
		})
	}
}

func TestUnitMismatchCombines(t *testing.T) {
	if got := domain.CombineVerdicts([]string{"pass", "unit_mismatch"}); got != "unit_mismatch" {
		t.Fatalf("pass + mismatch = %q", got)
	}
	if got := domain.CombineVerdicts([]string{"fail", "unit_mismatch"}); got != "fail" {
		t.Fatalf("fail + mismatch = %q", got)
	}
}

func TestCanonicalUnitAndSymbol(t *testing.T) {
	for in, want := range map[string]string{"%": "pct", " KGS ": "kg", "°C": "degC", "": "", "free text": "free text"} {
		if got := canonicalUnit(in); got != want {
			t.Errorf("canonicalUnit(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"pct": "%", "degC": "°C", "kg": "kg", "": "", "free text": "free text"} {
		if got := UnitSymbol(in); got != want {
			t.Errorf("UnitSymbol(%q) = %q, want %q", in, got, want)
		}
	}
	if p := canonicalUnitPtr(nil); p != nil {
		t.Error("nil must stay nil")
	}
}

func readMigration(name string) (string, error) {
	b, err := migrations.FS.ReadFile(name)
	return string(b), err
}
