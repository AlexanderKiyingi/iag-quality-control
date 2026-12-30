package store

import (
	"context"
	"os"
	"regexp"
	"sync"
	"testing"
	"time"

	"iag-quality-control/backend/internal/db"
	"iag-quality-control/backend/internal/migrate"
)

// Certificates issued without a number at the same moment each get their own,
// and a certification that never had a number keeps the one its CoA got.
func TestCertificatesAreNumberedAgainstRealPostgres(t *testing.T) {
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
	lot := "LOT-NUM-" + time.Now().Format("150405.000000")

	const n = 8
	numbers := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			coa, err := s.CreateCoA(ctx, CreateCoAInput{LotBusinessID: lot})
			numbers[i], errs[i] = coa.CoaNumber, err
		}()
	}
	wg.Wait()
	shape := regexp.MustCompile(`^COA-\d{2}-\d{4,}$`)
	seen := map[string]bool{}
	for i := range n {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if !shape.MatchString(numbers[i]) || seen[numbers[i]] {
			t.Fatalf("number %q is repeated or has the wrong shape: %v", numbers[i], numbers)
		}
		seen[numbers[i]] = true
	}
	if _, err := s.CreateCoA(ctx, CreateCoAInput{LotBusinessID: lot, CoaNumber: numbers[0]}); err != ErrConflict {
		t.Fatalf("a taken number must be refused: %v", err)
	}

	id := "CERT-NUM-" + lot
	if _, err := pool.Exec(ctx, `
		INSERT INTO qc_certification_requests (business_id, batch_business_id, lot_business_id, coa_number, document_ref, status, stage, requested_by, notes, chain_key)
		VALUES ($1, 'BATCH-NUM', $2, '', '', 'pending', $3, 'tester', '', '')`, id, lot, CertStageCEOSignoff); err != nil {
		t.Fatal(err)
	}
	req, coa, issued, err := s.ApproveCertificationStage(ctx, ApproveCertificationInput{RequestBusinessID: id, Approver: "tester", Decision: "approved"})
	if err != nil || !issued || !shape.MatchString(coa.CoaNumber) || req.CoaNumber != coa.CoaNumber {
		t.Fatalf("issued %v, certificate %q, request %q, err %v", issued, coa.CoaNumber, req.CoaNumber, err)
	}
}
