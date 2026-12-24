package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"

	"github.com/alvor-technologies/iag-platform-go/settings"

	"iag-quality-control/backend/internal/config"
)

// Every variable the service reads is either listed on IAG Admin's Quality
// control page or deliberately hidden. A new variable in config.go or deps.go
// fails this test until it is declared in settings.go.
func TestEverySettingIsDeclaredOrHidden(t *testing.T) {
	declared := map[string]bool{}
	for _, k := range SettingsRegistry(config.Config{}).Keys() {
		declared[k] = true
	}
	for _, k := range hiddenSettings {
		if declared[k] {
			t.Errorf("%s is both declared and hidden", k)
		}
		declared[k] = true
	}
	re := regexp.MustCompile(`(?:getenv|os\.Getenv|os\.LookupEnv)\("([A-Z][A-Z0-9_]+)"`)
	for _, f := range []string{"../config/config.go", "deps.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllSubmatch(src, -1) {
			if !declared[string(m[1])] {
				t.Errorf("%s reads %s, which is neither declared in settings.go nor in hiddenSettings", f, m[1])
			}
		}
	}
}

func TestSettingsReportHidesSecrets(t *testing.T) {
	t.Setenv("SERVICE_CLIENT_SECRET", "very-secret-value-123")
	t.Setenv("UPSTREAM_MES", "http://u:p@iag-mes.railway.internal:4003")
	c := config.Config{ServiceClientSecret: "very-secret-value-123", UpstreamMES: os.Getenv("UPSTREAM_MES"), QualificationEnforcement: "block"}
	w := httptest.NewRecorder()
	SettingsRegistry(c).Handler()(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil))
	var rep settings.Report
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`very-secret|u:p@`).MatchString(w.Body.String()) {
		t.Fatalf("report leaks a secret: %s", w.Body.String())
	}
	for _, v := range rep.Settings {
		if v.Key == "QUALIFICATION_ENFORCEMENT" && v.Value != "block" {
			t.Fatalf("QUALIFICATION_ENFORCEMENT: %+v", v)
		}
		if v.Key == "UPSTREAM_MES" && (v.Value != "http://iag-mes.railway.internal:4003" || v.Source != "deployment") {
			t.Fatalf("UPSTREAM_MES: %+v", v)
		}
	}
}
