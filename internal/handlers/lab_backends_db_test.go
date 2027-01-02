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

	"iag-quality-control/backend/internal/ctxkeys"
	"iag-quality-control/backend/internal/db"
	"iag-quality-control/backend/internal/middleware"
	"iag-quality-control/backend/internal/migrate"
	"iag-quality-control/backend/internal/store"
)

// Product simulations, lab trial edits and the product quality register (032)
// against a real Postgres.
func TestLabBackendsAgainstRealPostgres(t *testing.T) {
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

	gin.SetMode(gin.TestMode)
	st := store.New(pool)
	h := &QC{Store: st}
	perms := []string{"qc.view_lab_summary", "qc.record_tests", "qc.view_release_decisions"}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ctxkeys.UserID, uuid.New())
		c.Set(ctxkeys.Claims, &authclient.Claims{Email: "lab@example.test", Permissions: perms})
		c.Set(ctxkeys.Permissions, perms)
	})
	r.GET("/product-quality", middleware.RequirePermission("qc.view_release_decisions"), h.ProductQuality)
	r.GET("/product-simulations", middleware.RequirePermission("qc.view_lab_summary"), h.ListProductSimulations)
	r.POST("/product-simulations", middleware.RequirePermission("qc.record_tests"), h.CreateProductSimulation)
	r.GET("/product-simulations/:id", middleware.RequirePermission("qc.view_lab_summary"), h.GetProductSimulation)
	r.PATCH("/product-simulations/:id", middleware.RequirePermission("qc.record_tests"), h.PatchProductSimulation)
	r.PATCH("/cupping-sessions/:id", middleware.RequirePermission("qc.record_tests"), h.PatchCuppingSession)
	r.POST("/cupping-sessions/:id/cancel", middleware.RequirePermission("qc.record_tests"), h.CancelCuppingSession)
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
	expect := func(what string, got, want int, body map[string]any) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: got %d, want %d (%v)", what, got, want, body)
		}
	}
	get := func(m map[string]any, key string) map[string]any {
		t.Helper()
		v, _ := m[key].(map[string]any)
		if v == nil {
			t.Fatalf("no %q in %v", key, m)
		}
		return v
	}

	// ── product simulations ──
	code, body := call("POST", "/product-simulations", map[string]any{"product": "Blend"})
	expect("a simulation needs a name", code, 400, body)
	code, body = call("POST", "/product-simulations", map[string]any{
		"name": "Darker roast " + run, "product": "House blend", "scenario": "roast_profile",
		"inputs": map[string]any{"roast": 7}, "result": map[string]any{"estimate": 81.5}, "score": 81.5, "status": "running",
	})
	expect("create", code, 201, body)
	sim := get(body, "simulation")
	id, _ := sim["business_id"].(string)
	if !strings.HasPrefix(id, "SIM-") || sim["status"] != "running" || sim["created_by"] != "lab@example.test" {
		t.Fatalf("created simulation: %v", sim)
	}
	code, body = call("POST", "/product-simulations", map[string]any{"name": "Second " + run})
	expect("second", code, 201, body)
	if get(body, "simulation")["status"] != "draft" || get(body, "simulation")["business_id"] == id {
		t.Fatalf("second simulation: %v", body)
	}
	// An edit that sends only the notes leaves the run as it was.
	code, body = call("PATCH", "/product-simulations/"+id, map[string]any{"notes": "Retry with less roast"})
	expect("patch notes", code, 200, body)
	sim = get(body, "simulation")
	if sim["notes"] != "Retry with less roast" || sim["score"] != 81.5 || sim["product"] != "House blend" ||
		sim["inputs"].(map[string]any)["roast"] != float64(7) || sim["result"].(map[string]any)["estimate"] != 81.5 {
		t.Fatalf("a notes edit blanked the run: %v", sim)
	}
	code, body = call("PATCH", "/product-simulations/"+id, map[string]any{"status": "Complete"})
	expect("complete", code, 200, body)
	code, body = call("PATCH", "/product-simulations/"+id, map[string]any{"status": "sideways"})
	expect("bad status", code, 400, body)
	code, body = call("PATCH", "/product-simulations/SIM-00-9999", map[string]any{"notes": "x"})
	expect("unknown", code, 404, body)
	code, body = call("GET", "/product-simulations?q=darker+roast+"+run+"&status=complete", nil)
	expect("search", code, 200, body)
	if items := body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["business_id"] != id {
		t.Fatalf("search: %v", body)
	}
	code, body = call("GET", "/product-simulations/"+id, nil)
	expect("re-open", code, 200, body)
	if get(body, "simulation")["status"] != "complete" {
		t.Fatalf("re-open: %v", body)
	}
	perms = []string{"qc.view_lab_summary"}
	code, body = call("POST", "/product-simulations", map[string]any{"name": "Nope"})
	expect("a reader may not save", code, 403, body)
	perms = []string{"qc.view_lab_summary", "qc.record_tests", "qc.view_release_decisions"}

	// ── lab trials: edit and cancel ──
	batch := "BAT-LT-" + run
	sample, err := st.CreateSample(ctx, store.CreateSampleInput{BatchBusinessID: batch})
	if err != nil {
		t.Fatal(err)
	}
	first, err := st.CreateCupping(ctx, store.CreateCuppingInput{SampleBusinessID: sample.BusinessID, Overall: 80,
		Attrs: map[string]any{"hypothesis": "Longer drying helps", "variable": "Drying days", "yieldPercent": 82}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateCupping(ctx, store.CreateCuppingInput{SampleBusinessID: sample.BusinessID, Overall: 70,
		Attrs: map[string]any{"hypothesis": "Shorter"}})
	if err != nil {
		t.Fatal(err)
	}
	summary := func() float64 {
		s, err := st.GetBatchLabSummary(ctx, batch)
		if err != nil || s.CupScore == nil {
			t.Fatalf("summary: %v %v", s, err)
		}
		return *s.CupScore
	}
	if summary() != 70 {
		t.Fatalf("summary before edit = %v", summary())
	}
	code, body = call("PATCH", "/cupping-sessions/"+first.BusinessID, map[string]any{
		"notes": "Rechecked", "attrs": map[string]any{"control": "Standard drying", "controlScore": 78, "variable": nil},
	})
	expect("edit attrs", code, 200, body)
	sess := get(body, "session")
	attrs := sess["attrs"].(map[string]any)
	if sess["total_score"] != float64(80) || sess["notes"] != "Rechecked" || attrs["hypothesis"] != "Longer drying helps" ||
		attrs["control"] != "Standard drying" || attrs["yieldPercent"] != float64(82) {
		t.Fatalf("edit lost or blanked fields: %v", sess)
	}
	if _, has := attrs["variable"]; has {
		t.Fatalf("a key sent as null should be removed: %v", attrs)
	}
	code, body = call("PATCH", "/cupping-sessions/"+second.BusinessID, map[string]any{"overall": 75})
	expect("edit score", code, 200, body)
	if get(body, "session")["total_score"] != float64(75) || summary() != 75 {
		t.Fatalf("score edit: %v summary %v", body, summary())
	}
	// The change log says who and what it was.
	var logged int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM qc_change_log WHERE table_name = 'qc_cupping_sessions'
		AND business_id = $1 AND op = 'UPDATE' AND actor = 'lab@example.test'
		AND changes -> 'total_score' ->> 'old' = '70'`, second.BusinessID).Scan(&logged); err != nil || logged != 1 {
		t.Fatalf("change log entries for the score edit = %d (%v)", logged, err)
	}
	code, body = call("POST", "/cupping-sessions/"+second.BusinessID+"/cancel", map[string]any{})
	expect("cancel needs a reason", code, 422, body)
	code, body = call("POST", "/cupping-sessions/"+second.BusinessID+"/cancel", map[string]any{"reason": "Wrong sample"})
	expect("cancel", code, 200, body)
	if get(body, "session")["status"] != "cancelled" {
		t.Fatalf("cancel: %v", body)
	}
	if summary() != 80 {
		t.Fatalf("a cancelled trial should leave the batch summary; got %v", summary())
	}
	code, body = call("PATCH", "/cupping-sessions/"+second.BusinessID, map[string]any{"notes": "again"})
	expect("edit cancelled", code, 409, body)
	code, body = call("POST", "/cupping-sessions/"+second.BusinessID+"/cancel", map[string]any{"reason": "again"})
	expect("cancel twice", code, 409, body)
	code, body = call("PATCH", "/cupping-sessions/CUP-00-9999", map[string]any{"notes": "x"})
	expect("unknown trial", code, 404, body)

	// ── product quality ──
	rel, held, awaiting := "BAT-REL-"+run, "BAT-HOLD-"+run, "BAT-NEW-"+run
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO qc_release_decisions (business_id, decision_date, batch_ref, product, decided_by, decision, status)
		VALUES ($1, CURRENT_DATE - 2, $2, 'Export grade', 'QA lead', 'released', 'approved')`, "REL-A-"+run, rel)
	mustExec(`INSERT INTO qc_release_decisions (business_id, decision_date, batch_ref, product, decided_by, decision, status)
		VALUES ($1, CURRENT_DATE - 2, $2, 'Export grade', 'QA lead', 'released', 'draft')`, "REL-B-"+run, awaiting)
	mustExec(`INSERT INTO qc_release_decisions (business_id, decision_date, batch_ref, product, decided_by, decision, status)
		VALUES ($1, CURRENT_DATE - 3, $2, 'Export grade', 'QA lead', 'released', 'approved')`, "REL-C-"+run, held)
	mustExec(`INSERT INTO qc_hold_events (business_id, event_date, batch_ref, event, reason, recorded_by, status)
		VALUES ($1, CURRENT_DATE, $2, 'placed_on_hold', 'Moisture high', 'Inspector', 'active_hold')`, "HLD-"+run, held)
	code, body = call("GET", "/product-quality", nil)
	expect("product quality", code, 200, body)
	byBatch := map[string]map[string]any{}
	for _, l := range body["lots"].([]any) {
		m := l.(map[string]any)
		byBatch[m["batch"].(string)] = m
	}
	if byBatch[rel]["status"] != "Released" || byBatch[rel]["product"] != "Export grade" {
		t.Fatalf("released lot: %v", byBatch[rel])
	}
	if byBatch[held]["status"] != "Hold" || byBatch[held]["reason"] != "Moisture high" {
		t.Fatalf("a newer hold must win over an older release: %v", byBatch[held])
	}
	if byBatch[awaiting]["status"] != "Awaiting signature" {
		t.Fatalf("an unsigned release is not a release: %v", byBatch[awaiting])
	}
	lab := byBatch[batch]
	if lab == nil || lab["status"] != "Awaiting decision" || lab["samples"] != float64(1) || lab["cup_score"] != float64(80) {
		t.Fatalf("a lot with samples and no decision: %v", lab)
	}
	perms = []string{"qc.view_lab_summary"}
	code, body = call("GET", "/product-quality", nil)
	expect("product quality needs the release permission", code, 403, body)
	_ = http.StatusOK
}

func TestLotStatus(t *testing.T) {
	older, newer := time.Now().Add(-time.Hour), time.Now()
	for name, c := range map[string]struct {
		release, hold *store.LotSignal
		want          string
	}{
		"nothing":              {nil, nil, store.LotAwaiting},
		"release only":         {&store.LotSignal{At: older, Status: store.LotReleased}, nil, store.LotReleased},
		"hold after release":   {&store.LotSignal{At: older, Status: store.LotReleased}, &store.LotSignal{At: newer, Status: store.LotHold}, store.LotHold},
		"release after hold":   {&store.LotSignal{At: newer, Status: store.LotReleased}, &store.LotSignal{At: older, Status: store.LotHold}, store.LotReleased},
		"cleared hold ignored": {&store.LotSignal{At: older, Status: store.LotReleased}, &store.LotSignal{At: newer}, store.LotReleased},
	} {
		if got := store.NewestLotStatus(c.release, c.hold).Status; got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
