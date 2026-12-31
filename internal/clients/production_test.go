package clients

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The shapes are production's: runs and readings under "items".
func TestProductionBatchPipeline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/production-runs":
			if r.URL.Query().Get("batch") != "B 1" {
				t.Errorf("batch filter: %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"items":[
				{"id":"r1","business_id":"RUN-1","batch_business_id":"B 1","status":"completed"},
				{"id":"r2","business_id":"RUN-2","batch_business_id":"OTHER","status":"completed"}]}`))
		case "/api/v1/production-runs/r1/ccp-readings":
			_, _ = w.Write([]byte(`{"items":[{"ccp_code":"CCP1","value":"92","pass":true}]}`))
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	got, err := NewProduction(srv.URL, "", "", "").BatchPipeline(context.Background(), "B 1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 1 || got.Runs[0].BusinessID != "RUN-1" || len(got.CCPReadings["RUN-1"]) != 1 {
		t.Fatalf("pipeline: %+v", got)
	}

	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }))
	defer refused.Close()
	if _, err := NewProduction(refused.URL, "", "", "").BatchPipeline(context.Background(), "B 1"); err == nil {
		t.Fatal("a refusal must not read as a batch with no runs")
	}
}
