package clients

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type MES struct {
	baseClient
}

type TelemetryPoint struct {
	AssetTag   string    `json:"asset_tag"`
	Metric     string    `json:"metric"`
	Value      float64   `json:"value"`
	Unit       string    `json:"unit"`
	RecordedAt time.Time `json:"recorded_at"`
}

func NewMES(baseURL, tokenURL, clientID, clientSecret string) *MES {
	return &MES{baseClient: newBase(baseURL, tokenURL, clientID, clientSecret, "iag.mes")}
}

func (c *MES) Enabled() bool { return c != nil && c.enabled() }

func (c *MES) ListAssetTelemetry(ctx context.Context, assetTag string) ([]TelemetryPoint, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("mes client disabled")
	}
	assetTag = strings.TrimSpace(assetTag)
	if assetTag == "" {
		return nil, fmt.Errorf("asset tag required")
	}
	var wrap struct {
		Items []TelemetryPoint `json:"items"`
	}
	path := fmt.Sprintf("/api/v1/assets/%s/telemetry", assetTag)
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &wrap); err != nil {
		return nil, err
	}
	return wrap.Items, nil
}

func (c *MES) ListAllTelemetry(ctx context.Context) ([]TelemetryPoint, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("mes client disabled")
	}
	var wrap struct {
		Items []TelemetryPoint `json:"items"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/v1/telemetry/history?since="+time.Now().UTC().Add(-24*time.Hour).Format(time.RFC3339), nil, &wrap); err != nil {
		return nil, err
	}
	return wrap.Items, nil
}
