package store

import (
	"log"
	"strings"

	"github.com/alvor-technologies/iag-platform-go/uom"
)

// canonicalUnit turns a unit label into its catalogue code ("KGS" → "kg",
// "%" → "pct"). QC labels are often free text, so a label the catalogue does
// not know is kept as typed (and logged) rather than refused.
func canonicalUnit(label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	if code, ok := uom.Default().Canonical(label); ok {
		return code
	}
	log.Printf("qc: unit %q is not in the unit catalogue; kept as typed", label)
	return label
}

// canonicalUnitPtr is canonicalUnit for optional fields: nil and blank stay
// nil, so a save that leaves the unit alone never blanks it.
func canonicalUnitPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := trimOptional(p)
	if v == nil {
		return nil
	}
	c := canonicalUnit(*v)
	return &c
}

// ReadingInSpecUnit expresses a reading in the spec's unit.
//
//   - converted is true when a conversion was needed and done;
//   - ok is false when the two units cannot be compared (different families,
//     or a label the catalogue does not know that differs from the spec's).
//
// A blank reading unit, a blank spec unit, or the same unit on both sides
// leaves the value as it is.
func ReadingInSpecUnit(v *float64, readingUnit, specUnit string) (judged *float64, converted, ok bool) {
	if v == nil {
		return nil, false, true
	}
	ru, su := strings.TrimSpace(readingUnit), strings.TrimSpace(specUnit)
	if ru == "" || su == "" {
		return v, false, true
	}
	cat := uom.Default()
	if cat.Same(ru, su) {
		return v, false, true
	}
	out, err := cat.ConvertValue(*v, ru, su)
	if err != nil {
		return v, false, false
	}
	return &out, true, true
}

// UnitSymbol is how a unit is printed for people: the catalogue symbol for a
// known unit (pct → %, degC → °C), the label as typed otherwise.
func UnitSymbol(label string) string {
	label = strings.TrimSpace(label)
	if u, ok := uom.Default().Lookup(label); ok {
		return u.Symbol
	}
	return label
}
