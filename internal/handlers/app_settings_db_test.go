package handlers

import (
	"context"
	"encoding/json"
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

// The Lab app's settings (031) against a real Postgres: kept, private to
// people who may change them, and never written over a newer version.
func TestAppSettingsAgainstRealPostgres(t *testing.T) {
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
	if _, err := pool.Exec(ctx, `DELETE FROM qc_app_settings WHERE name = 'divisions'`); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	h := &QC{Store: store.New(pool)}
	perms := []string{"qc.change_specifications"}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ctxkeys.UserID, uuid.New())
		c.Set(ctxkeys.Claims, &authclient.Claims{Email: "qa@example.test", Permissions: perms})
		c.Set(ctxkeys.Permissions, perms)
	})
	r.GET("/app-settings", h.ListAppSettings)
	r.GET("/app-settings/:name", h.GetAppSetting)
	r.PUT("/app-settings/:name", middleware.RequirePermission("qc.change_specifications"), h.PutAppSetting)
	call := func(want int, method, path, body string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d (%s)", method, path, w.Code, want, w.Body.String())
		}
		return out
	}

	if got := call(200, "GET", "/app-settings/divisions", ""); got["data"] != nil || got["revision"] != "" {
		t.Fatalf("a setting never saved has no value: %v", got)
	}
	// A revision for a setting nobody saved is stale, not a create.
	call(409, "PUT", "/app-settings/divisions", `{"value":["X"],"expectedRevision":"7"}`)
	if got := call(200, "PUT", "/app-settings/divisions", `{"value":["Roastery"]}`); got["revision"] != "1" {
		t.Fatalf("first save: %v", got)
	}
	if got := call(200, "PUT", "/app-settings/divisions", `{"value":["Roastery","Lab"],"expectedRevision":"1"}`); got["revision"] != "2" {
		t.Fatalf("second save: %v", got)
	}
	got := call(409, "PUT", "/app-settings/divisions", `{"value":["old tab"],"expectedRevision":"1"}`)
	if got["code"] != "REVISION_CONFLICT" || got["revision"] != "2" || len(got["data"].([]any)) != 2 {
		t.Fatalf("a stale save must answer the current value: %v", got)
	}
	if list := call(200, "GET", "/app-settings", "")["data"].(map[string]any); len(list["divisions"].([]any)) != 2 {
		t.Fatalf("list: %v", list)
	}

	call(404, "PUT", "/app-settings/email-settings", `{"value":{"password":"x"}}`)
	call(404, "GET", "/app-settings/users", "")
	call(400, "PUT", "/app-settings/divisions", `{}`)
	call(400, "PUT", "/app-settings/business-logo", `{"value":"`+strings.Repeat("a", store.MaxAppSettingBytes)+`"}`)

	perms = []string{"qc.view_samples"}
	call(200, "GET", "/app-settings", "")
	call(403, "PUT", "/app-settings/divisions", `{"value":[]}`)
}
