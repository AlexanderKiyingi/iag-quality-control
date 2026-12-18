package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"iag-quality-control/backend/internal/db"
	"iag-quality-control/backend/internal/migrate"
)

func TestBusinessIDYearIsKampalaLocal(t *testing.T) {
	cases := []struct {
		utc  string
		want string
	}{
		{"2026-12-31T20:59:59Z", "26"}, // 23:59:59 in Kampala
		{"2026-12-31T21:00:00Z", "27"}, // 00:00:00 on 1 January in Kampala, UTC still in 2026
		{"2027-01-01T00:00:00Z", "27"},
	}
	for _, c := range cases {
		at, _ := time.Parse(time.RFC3339, c.utc)
		if got := businessIDYear(at); got != c.want {
			t.Errorf("%s: year %q, want %q", c.utc, got, c.want)
		}
	}
}

/*
Numbering against a real Postgres: concurrent saves of the same series get
distinct numbers and none overwrites another; the year in the id follows the
Kampala calendar; and a freshly numbered save that collides with someone
else's row is refused rather than written over it. Env-gated; see
TestUpsertGuardsAgainstRealPostgres.
*/
func TestBusinessIDsAgainstRealPostgres(t *testing.T) {
	dsn := os.Getenv("QC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("QC_TEST_DATABASE_URL not set — see TestUpsertGuardsAgainstRealPostgres")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()
	if err := migrate.Up(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	s := New(pool)
	run := time.Now().UTC().Format("150405.000")
	yy := businessIDYear(time.Now())
	const n = 20

	// concurrently runs save n times at once and returns the ids it got.
	concurrently := func(t *testing.T, save func(i int) (string, error)) []string {
		t.Helper()
		ids := make([]string, n)
		errs := make([]error, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				ids[i], errs[i] = save(i)
			}(i)
		}
		close(start)
		wg.Wait()
		seen := map[string]int{}
		for i, id := range ids {
			if errs[i] != nil {
				t.Fatalf("save %d: %v", i, errs[i])
			}
			if prev, dup := seen[id]; dup {
				t.Fatalf("saves %d and %d both got %s", prev, i, id)
			}
			seen[id] = i
		}
		return ids
	}

	t.Run("concurrent samples get distinct SMP numbers and keep their own data", func(t *testing.T) {
		ids := concurrently(t, func(i int) (string, error) {
			out, err := s.CreateSample(ctx, CreateSampleInput{
				BatchBusinessID: fmt.Sprintf("B-%s-%02d", run, i), SampleType: "green"})
			return out.BusinessID, err
		})
		for i, id := range ids {
			if !strings.HasPrefix(id, "SMP-"+yy+"-") {
				t.Fatalf("format: %s", id)
			}
			got, err := s.GetSample(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf("B-%s-%02d", run, i); got.BatchBusinessID != want {
				t.Fatalf("%s holds batch %s, want %s — overwritten", id, got.BatchBusinessID, want)
			}
		}
	})

	t.Run("concurrent NCs (an upsert) get distinct NCR numbers and none is overwritten", func(t *testing.T) {
		ids := concurrently(t, func(i int) (string, error) {
			out, err := s.UpsertNonConformance(ctx, UpsertNonConformanceInput{
				Title: fmt.Sprintf("Race %s #%02d", run, i), Actor: "ana@iag"})
			return out.BusinessID, err
		})
		for i, id := range ids {
			got, err := s.GetNonConformance(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf("Race %s #%02d", run, i); got.Title != want {
				t.Fatalf("%s titled %q, want %q — overwritten", id, got.Title, want)
			}
		}
	})

	t.Run("concurrent lab requests get distinct LR numbers", func(t *testing.T) {
		ids := concurrently(t, func(i int) (string, error) {
			out, err := s.UpsertLabRequest(ctx, UpsertLabRequestInput{Product: fmt.Sprintf("P-%s-%02d", run, i)})
			return out.BusinessID, err
		})
		for _, id := range ids {
			if !strings.HasPrefix(id, "LR-"+yy+"-") {
				t.Fatalf("format: %s", id)
			}
		}
	})

	t.Run("the year in the number is the Kampala year, and each year restarts at 0001", func(t *testing.T) {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE ids_probe (business_id text) ON COMMIT DROP`); err != nil {
			t.Fatal(err)
		}
		// A hand-typed id that is not a number, and a five-digit one, must not
		// break the series or be read as text ("10000" < "9999").
		if _, err := tx.Exec(ctx, `INSERT INTO ids_probe VALUES ('TST-26-0041'), ('TST-26-OLD'), ('TST-25-9999'), ('TST-25-10000')`); err != nil {
			t.Fatal(err)
		}
		at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
		cases := []struct{ at, want string }{
			{"2026-12-31T20:59:59Z", "TST-26-0042"}, // last second of 2026 in Kampala
			{"2026-12-31T21:00:00Z", "TST-27-0001"}, // first second of 2027 in Kampala, still 2026 in UTC
			{"2025-06-01T09:00:00Z", "TST-25-10001"},
		}
		for _, c := range cases {
			got, err := allocBusinessID(ctx, tx, "ids_probe", "TST", at(c.at))
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("at %s: %s, want %s", c.at, got, c.want)
			}
		}
		ids, err := allocBusinessIDs(ctx, tx, "ids_probe", "TST", at("2026-12-31T20:00:00Z"), 3)
		if err != nil || strings.Join(ids, ",") != "TST-26-0042,TST-26-0043,TST-26-0044" {
			t.Fatalf("block: %v %v", ids, err)
		}
	})

	t.Run("a fresh number that collides with someone else's row is refused, not written over it", func(t *testing.T) {
		// Someone types the next NCR number by hand and their save is still
		// in flight (uncommitted) when a server-numbered save reads MAX.
		var last int
		if err := pool.QueryRow(ctx, `
			SELECT COALESCE(MAX(CAST(substr(business_id, 8) AS INT)), 0) FROM qc_non_conformances
			WHERE business_id ~ ('^NCR-' || $1 || '-[0-9]+$')`, yy).Scan(&last); err != nil {
			t.Fatal(err)
		}
		taken := fmt.Sprintf("NCR-%s-%04d", yy, last+1)
		hand, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = hand.Rollback(ctx) }()
		if _, err := hand.Exec(ctx, `INSERT INTO qc_non_conformances (business_id, title) VALUES ($1, 'typed by hand')`, taken); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := s.UpsertNonConformance(ctx, UpsertNonConformanceInput{Title: "server numbered " + run, Actor: "ana@iag"})
			done <- err
		}()
		time.Sleep(500 * time.Millisecond) // let it read MAX and block on the hand-typed row
		if err := hand.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, ErrConflict) {
			t.Fatalf("want ErrConflict, got %v", err)
		}
		got, err := s.GetNonConformance(ctx, taken)
		if err != nil {
			t.Fatal(err)
		}
		if got.Title != "typed by hand" {
			t.Fatalf("%s was overwritten: %q", taken, got.Title)
		}
	})
}
