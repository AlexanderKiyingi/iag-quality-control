package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alvor-technologies/iag-platform-go/authclient"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"iag-quality-control/backend/internal/clients"
	"iag-quality-control/backend/internal/ctxkeys"
	"iag-quality-control/backend/internal/db"
	"iag-quality-control/backend/internal/events"
	"iag-quality-control/backend/internal/middleware"
	"iag-quality-control/backend/internal/migrate"
	"iag-quality-control/backend/internal/store"
)

// Product decisions (030) against a real Postgres and a stand-in finance: who
// may decide, what is refused, and that every saved decision has its event.
func TestProductDecisionsAgainstRealPostgres(t *testing.T) {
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
		t.Fatal(err)
	}

	run := strings.ReplaceAll(time.Now().UTC().Format("150405.000"), ".", "")
	code := "SIPI/500-" + run // finance allows "/" in a code
	items := []clients.StockItem{
		{Code: code, Name: "Arabica Sipi 500g", UOM: "pack", Status: "draft", QCRequired: true, QCStatus: "pending"},
		{Code: "NOQC-" + run, Name: "Cups", Status: "active", QCStatus: "not_required"},
		{Code: "OLD-" + run, Name: "Old blend", Status: "retired", QCRequired: true, QCStatus: "pending"},
	}
	financeDown := false
	finance := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if financeDown {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		out := []clients.StockItem{}
		want := r.URL.Query().Get("codes")
		for _, it := range items {
			if want == "" || strings.EqualFold(it.Code, want) {
				out = append(out, it)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out})
	}))
	defer finance.Close()

	gin.SetMode(gin.TestMode)
	h := &QC{
		Store:   store.New(pool),
		Pub:     events.NewPublisher([]string{"127.0.0.1:1"}, "iag.quality", "test"),
		Finance: clients.NewFinance(finance.URL, "", "", ""),
	}
	perms := []string{"qc.view_release_decisions", "qc.decide_release"}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ctxkeys.UserID, uuid.New())
		c.Set(ctxkeys.Claims, &authclient.Claims{Email: "qa@example.test", Permissions: perms})
		c.Set(ctxkeys.Permissions, perms)
	})
	r.GET("/product-approvals", middleware.RequirePermission("qc.view_release_decisions"), h.ListProductApprovals)
	r.GET("/product-decisions", middleware.RequirePermission("qc.view_release_decisions"), h.ListProductDecisions)
	r.POST("/product-decisions", middleware.RequirePermission("qc.decide_release"), h.CreateProductDecision)
	call := func(method, path string, body any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	decide := func(code, decision, notes string) (int, map[string]any) {
		return call("POST", "/product-decisions", map[string]any{"code": code, "decision": decision, "notes": notes})
	}
	counts := func() (decisions, sent int) {
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM qc_product_decisions WHERE product_code = $1),
			(SELECT count(*) FROM qc_event_outbox WHERE payload->>'code' = $1)`, code).Scan(&decisions, &sent); err != nil {
			t.Fatal(err)
		}
		return
	}
	expect := func(what string, got, want int, body map[string]any) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: got %d, want %d (%v)", what, got, want, body)
		}
	}

	st, body := call("GET", "/product-approvals", nil)
	expect("list", st, 200, body)
	rows := body["items"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["code"] != code || body["can_decide"] != true {
		t.Fatalf("only the item that needs QC should be listed, with can_decide: %v", body)
	}

	st, body = decide("NOPE-"+run, "approved", "")
	expect("unknown item", st, 404, body)
	st, body = decide("NOQC-"+run, "approved", "")
	expect("item without QC", st, 409, body)
	st, body = decide("OLD-"+run, "approved", "")
	expect("retired item", st, 409, body)
	st, body = decide(code, "maybe", "")
	expect("unknown decision", st, 400, body)
	st, body = decide(code, "rejected", "  ")
	expect("rejection without a reason", st, 422, body)

	perms = []string{"qc.view_release_decisions"}
	st, body = decide(code, "approved", "")
	expect("a viewer may not decide", st, 403, body)
	if _, body = call("GET", "/product-approvals", nil); body["can_decide"] != false {
		t.Fatalf("a viewer must not be offered the buttons: %v", body)
	}
	perms = []string{"qc.view_release_decisions", "qc.decide_release"}

	financeDown = true
	st, body = decide(code, "approved", "")
	expect("finance down", st, 502, body)
	financeDown = false

	live := h.Pub
	h.Pub = events.NewPublisher(nil, "", "")
	st, body = decide(code, "approved", "")
	expect("no broker", st, 503, body)
	h.Pub = live
	if d, sent := counts(); d != 0 || sent != 0 {
		t.Fatalf("a refused decision must leave nothing: %d decisions, %d events", d, sent)
	}

	st, body = decide(strings.ToLower(code), "Approved", "")
	expect("approve", st, 200, body)
	if d, sent := counts(); d != 1 || sent != 1 {
		t.Fatalf("want one decision and one event under finance's own code, got %d and %d", d, sent)
	}
	var eventType, by string
	if err := pool.QueryRow(ctx, `SELECT event_type, payload->>'decided_by' FROM qc_event_outbox WHERE payload->>'code' = $1`, code).Scan(&eventType, &by); err != nil {
		t.Fatal(err)
	}
	if eventType != "qc.product.approved" || by != "qa@example.test" {
		t.Fatalf("event %q by %q", eventType, by)
	}

	awaiting := func() bool {
		_, body := call("GET", "/product-approvals", nil)
		return body["items"].([]any)[0].(map[string]any)["awaiting_finance"].(bool)
	}
	if !awaiting() {
		t.Fatal("finance still says pending, so the row should be waiting")
	}
	st, body = decide(code, "approved", "")
	expect("send again while finance waits", st, 200, body)

	items[0].QCStatus = "approved"
	if awaiting() {
		t.Fatal("finance has the decision, so nothing is waiting")
	}
	st, body = decide(code, "approved", "")
	expect("repeat once finance has it", st, 409, body)
	st, body = decide(code, "rejected", "Moisture too high")
	expect("change of mind", st, 200, body)

	_, body = call("GET", "/product-decisions?code="+strings.ToLower(code), nil)
	hist := body["items"].([]any)
	if len(hist) != 3 || hist[0].(map[string]any)["decision"] != "rejected" {
		t.Fatalf("history should be newest first with all three: %v", body)
	}

	h.Finance = nil
	st, body = call("GET", "/product-approvals", nil)
	expect("finance not configured", st, 503, body)
}
