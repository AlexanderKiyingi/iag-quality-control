package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"iag-quality-control/backend/internal/db"
	"iag-quality-control/backend/internal/migrate"
)

// Units of measure (028) against a real Postgres; env-gated like
// TestSpecificationsAgainstRealPostgres.
func TestUnitsAgainstRealPostgres(t *testing.T) {
	dsn := os.Getenv("QC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("QC_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrate.Up(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	s := New(pool)
	run := time.Now().UTC().Format("150405.000")
	str := func(v string) *string { return &v }
	num := func(v float64) *float64 { return &v }
	param := "uomtest-" + run

	spec, err := s.UpsertSpecification(ctx, UpsertSpecificationInput{
		BusinessID: "SPEC-UOM-" + run, Parameter: param, Stage: str("any"),
		USL: str("12.5"), Unit: str("%"), ActionOnFail: str("flag"), Actor: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Unit != "pct" {
		t.Fatalf("spec unit stored as %q, want pct", spec.Unit)
	}
	// A save that leaves the unit out must not blank it.
	again, err := s.UpsertSpecification(ctx, UpsertSpecificationInput{
		BusinessID: spec.BusinessID, Parameter: param, USL: str("12.5"), Actor: "test", ChangeReason: "touch",
	})
	if err != nil || again.Unit != "pct" {
		t.Fatalf("unit after a save that omits it: %q, %v", again.Unit, err)
	}

	for _, c := range []struct {
		val     float64
		unit    string
		verdict string
	}{
		{0.115, "fraction", "pass"},
		{0.135, "fraction", "fail"},
		{11, "", "pass"},
		{5, "pH", "unit_mismatch"},
		{5, "kg", "unit_mismatch"},
	} {
		v := c.val
		ev, err := s.Evaluate(ctx, "any", "", []Reading{{Parameter: param, Raw: fmt.Sprint(v), Value: num(v), Unit: c.unit}})
		if err != nil {
			t.Fatal(err)
		}
		if ev.Verdict != c.verdict {
			t.Errorf("%v %q: verdict %q, want %q", c.val, c.unit, ev.Verdict, c.verdict)
		}
		if c.verdict == "unit_mismatch" && ev.Action != "" {
			t.Errorf("a unit mismatch must not trigger an action, got %q", ev.Action)
		}
	}

	t.Run("028 is alias-only and re-runnable", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `UPDATE qc_specifications SET unit = ' KGS ' WHERE business_id = $1`, spec.BusinessID); err != nil {
			t.Fatal(err)
		}
		var weird string
		_ = pool.QueryRow(ctx, `SELECT 'x'`).Scan(&weird)
		if _, err := pool.Exec(ctx, `UPDATE qc_specifications SET unit = 'free text' WHERE business_id = $1`, "SPEC-SEED-0002"); err != nil {
			t.Fatal(err)
		}
		sql, err := readMigration("028_units_of_measure.sql")
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, sql); err != nil {
				t.Fatalf("run %d: %v", i+1, err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		var u1, u2 string
		_ = pool.QueryRow(ctx, `SELECT unit FROM qc_specifications WHERE business_id = $1`, spec.BusinessID).Scan(&u1)
		_ = pool.QueryRow(ctx, `SELECT unit FROM qc_specifications WHERE business_id = 'SPEC-SEED-0002'`).Scan(&u2)
		if u1 != "kg" || u2 != "free text" {
			t.Fatalf("got %q and %q, want kg and free text", u1, u2)
		}
	})
}
