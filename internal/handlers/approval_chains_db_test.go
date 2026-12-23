package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alvor-technologies/iag-platform-go/approvalchain/chainstore"
	"github.com/alvor-technologies/iag-platform-go/authclient"
	"iag-quality-control/backend/internal/approvals"
	"iag-quality-control/backend/internal/ctxkeys"
	"iag-quality-control/backend/internal/db"
	"iag-quality-control/backend/internal/migrate"
	"iag-quality-control/backend/internal/store"
)

func chainTestEnv(t *testing.T) (*QC, *chainstore.Store, context.Context, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("QC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("QC_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Up(ctx, pool); err != nil {
		t.Fatal(err)
	}
	clean := func() {
		for _, tbl := range []string{"approval_chain_changes", "approval_chain_desks", "approval_chains"} {
			_, _ = pool.Exec(context.Background(), "DELETE FROM "+tbl+" WHERE service = $1", approvals.ServiceName)
		}
	}
	clean()
	t.Cleanup(clean)
	cs, err := approvals.NewStore(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	return &QC{Store: store.New(pool), Chains: cs}, cs, ctx, pool
}

func callerCtx(email string, perms ...string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Set(ctxkeys.UserID, uuid.New())
	c.Set(ctxkeys.Claims, &authclient.Claims{Email: email, Permissions: perms})
	c.Set(ctxkeys.Permissions, perms)
	return c
}

// walk approves a request stage by stage the way ApproveCertification does
// with the chain on, returning the stages it sat on.
func walk(t *testing.T, h *QC, ctx context.Context, id string, chain bool) []string {
	t.Helper()
	var stages []string
	for i := 0; i < 10; i++ {
		cur, err := h.Store.GetCertificationRequest(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if cur.Status != "pending" {
			return append(stages, cur.Stage+"/"+cur.Status)
		}
		stages = append(stages, cur.Stage)
		in := store.ApproveCertificationInput{RequestBusinessID: id, Approver: "qa@x", Decision: "approved"}
		if chain {
			next, err := h.certificationStep(callerCtx("qa@x", approvals.PermApproveCertification), cur, "qa@x")
			if err != nil {
				t.Fatalf("stage %s: %v", cur.Stage, err)
			}
			in.ExpectStage, in.NextStage = cur.Stage, next
		}
		if _, _, _, err := h.Store.ApproveCertificationStage(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("did not finish")
	return nil
}

func insertCert(t *testing.T, pool *pgxpool.Pool, ctx context.Context, id, chainKey, lot, coa string) {
	t.Helper()
	_, err := pool.Exec(ctx, `INSERT INTO qc_certification_requests
		(business_id, batch_business_id, lot_business_id, coa_number, status, stage, requested_by, chain_key)
		VALUES ($1,'B-'||$1,$2,$3,'pending','qc_review','req@x',$4)`, id, lot, coa, chainKey)
	if err != nil {
		t.Fatal(err)
	}
}

func TestChainsCertification_SeededMatchesCodeAndPinsVersions(t *testing.T) {
	h, cs, ctx, pool := chainTestEnv(t)
	run := strings.ReplaceAll(time.Now().UTC().Format("150405.000"), ".", "")
	cleanup := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM qc_certification_approvals WHERE request_business_id LIKE 'CHN-%' || $1`, run)
		_, _ = pool.Exec(context.Background(), `DELETE FROM qc_certification_requests WHERE business_id LIKE 'CHN-%' || $1`, run)
		_, _ = pool.Exec(context.Background(), `DELETE FROM qc_coa WHERE coa_number LIKE 'CHN-%' || $1`, run)
	}
	cleanup()
	t.Cleanup(cleanup)

	// Seeded chain: the same stages as the built-in order, the CEO stage
	// issues the CoA, the last approval completes the request.
	insertCert(t, pool, ctx, "CHN-A"+run, "", "LOT-A"+run, "CHN-CoA-A"+run)
	insertCert(t, pool, ctx, "CHN-B"+run, "", "LOT-B"+run, "CHN-CoA-B"+run)
	code := walk(t, h, ctx, "CHN-A"+run, false)
	chn := walk(t, h, ctx, "CHN-B"+run, true)
	want := []string{"qc_review", "ops_approval", "ceo_signoff", "coa_issued", "export_ready/approved"}
	if strings.Join(code, ",") != strings.Join(want, ",") || strings.Join(chn, ",") != strings.Join(want, ",") {
		t.Fatalf("code %v, chain %v, want %v", code, chn, want)
	}

	// Missing permission: refused at every desk.
	cur := store.CertificationRequest{BusinessID: "CHN-A" + run, Stage: "qc_review", RequestedBy: "req@x"}
	if _, err := h.certificationStep(callerCtx("rep@x", "qc.view_coa"), cur, "rep@x"); !approvals.IsDenied(err) {
		t.Fatalf("no permission: %v", err)
	}

	// A request pinned to version 1 is not re-routed when the chain changes;
	// a new request takes version 2.
	insertCert(t, pool, ctx, "CHN-C"+run, "certification@1", "LOT-C"+run, "CHN-CoA-C"+run)
	def, _ := cs.ActiveOne(ctx, approvals.ChainCertification)
	extra := chainstore.DeskDef{Key: "qa_head", Label: "Head of QA", RolePatterns: []string{".+"}, RequiredPerm: approvals.PermApproveCertification}
	def.Desks = append(def.Desks[:2], append([]chainstore.DeskDef{extra}, def.Desks[2:]...)...)
	if _, err := cs.Draft(ctx, approvals.ChainCertification, def, "a@x", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Confirm(ctx, approvals.ChainCertification, "a@x", "", false); err != nil {
		t.Fatal(err)
	}
	if got := walk(t, h, ctx, "CHN-C"+run, true); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pinned request re-routed: %v", got)
	}
	key, stage, err := h.certificationStart(callerCtx("req@x"))
	if err != nil || key != "certification@2" || stage != "qc_review" {
		t.Fatalf("new request starts on %q %q (%v)", key, stage, err)
	}
	insertCert(t, pool, ctx, "CHN-D"+run, key, "LOT-D"+run, "CHN-CoA-D"+run)
	wantNew := []string{"qc_review", "ops_approval", "qa_head", "ceo_signoff", "coa_issued", "export_ready/approved"}
	if got := walk(t, h, ctx, "CHN-D"+run, true); strings.Join(got, ",") != strings.Join(wantNew, ",") {
		t.Fatalf("new request: %v, want %v", got, wantNew)
	}
}

func TestChainsRelease_SeededNeedsDecideReleasePermission(t *testing.T) {
	h, _, _, _ := chainTestEnv(t)
	c := callerCtx("qa@x", approvals.PermDecideRelease)
	if h.releaseApprovalDenied(c) {
		t.Fatal("holder refused")
	}
	c = callerCtx("rep@x", "qc.view_coa")
	if !h.releaseApprovalDenied(c) {
		t.Fatal("a caller without qc.decide_release was let through")
	}
}

// The shared chain routes mount beside the existing ones without a gin clash.
func TestChainsRoutesMount(t *testing.T) {
	_, cs, _, pool := chainTestEnv(t)
	registered := map[string]bool{}
	for _, rt := range NewRouter(RouterDeps{Pool: pool, Chains: cs}).Routes() {
		registered[rt.Method+" "+rt.Path] = true
	}
	for _, want := range []string{
		"GET /api/v1/approval-chains", "GET /api/v1/approval-chains/:chain",
		"GET /api/v1/admin/approval-chains", "PUT /api/v1/admin/approval-chains/:chain",
		"POST /api/v1/admin/approval-chains/:chain/confirm", "GET /api/v1/admin/approval-chains/:chain/history",
		"DELETE /api/v1/admin/approval-chains/:chain/draft", "POST /api/v1/admin/approval-chains/reload",
		"GET /api/v1/admin/audit-logs",
	} {
		if !registered[want] {
			t.Errorf("route not registered: %s", want)
		}
	}
	// Off: none of them.
	for _, rt := range NewRouter(RouterDeps{}).Routes() {
		if strings.Contains(rt.Path, "approval-chains") {
			t.Errorf("route mounted with the switch off: %s %s", rt.Method, rt.Path)
		}
	}
}
