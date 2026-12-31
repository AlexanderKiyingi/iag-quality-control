package clients

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Production is iag-production: the runs a batch went through and the
// critical-point readings taken on them. MES served these before the split and
// no longer has the routes.
type Production struct {
	baseClient
}

type ProductionRun struct {
	ID              string         `json:"id"`
	BusinessID      string         `json:"business_id"`
	BatchBusinessID string         `json:"batch_business_id"`
	Process         string         `json:"process"`
	Stage           string         `json:"stage"`
	StageIdx        int            `json:"stage_idx"`
	AssetTag        *string        `json:"asset_tag,omitempty"`
	Status          string         `json:"status"`
	StartedAt       time.Time      `json:"started_at"`
	CompletedAt     *time.Time     `json:"completed_at,omitempty"`
	Attrs           map[string]any `json:"attrs"`
}

type CCPReading struct {
	CCPCode    string    `json:"ccp_code"`
	Value      string    `json:"value"`
	Target     string    `json:"target"`
	Pass       bool      `json:"pass"`
	RecordedAt time.Time `json:"recorded_at"`
}

func NewProduction(baseURL, tokenURL, clientID, clientSecret string) *Production {
	return &Production{baseClient: newBase(baseURL, tokenURL, clientID, clientSecret, "iag.production")}
}

func (c *Production) Enabled() bool { return c != nil && c.enabled() }

// ListRunsByBatch asks production for one batch's runs. The answer is checked
// against the batch as well, so a server that ignores the filter cannot put
// another batch's runs on this one.
func (c *Production) ListRunsByBatch(ctx context.Context, batchID string) ([]ProductionRun, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("production client disabled")
	}
	batchID = strings.TrimSpace(batchID)
	var wrap struct {
		Items []ProductionRun `json:"items"`
	}
	path := "/api/v1/production-runs?limit=200&batch=" + url.QueryEscape(batchID)
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &wrap); err != nil {
		return nil, err
	}
	out := []ProductionRun{}
	for _, r := range wrap.Items {
		if r.BatchBusinessID == batchID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (c *Production) ListCCPReadings(ctx context.Context, runID string) ([]CCPReading, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("production client disabled")
	}
	var wrap struct {
		Items []CCPReading `json:"items"`
	}
	path := fmt.Sprintf("/api/v1/production-runs/%s/ccp-readings", runID)
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &wrap); err != nil {
		return nil, err
	}
	return wrap.Items, nil
}

// PipelineBundle aggregates production context for a batch.
type PipelineBundle struct {
	Runs        []ProductionRun         `json:"runs"`
	CCPReadings map[string][]CCPReading `json:"ccp_readings,omitempty"`
}

func (c *Production) BatchPipeline(ctx context.Context, batchID string) (PipelineBundle, error) {
	runs, err := c.ListRunsByBatch(ctx, batchID)
	if err != nil {
		return PipelineBundle{}, err
	}
	out := PipelineBundle{Runs: runs, CCPReadings: map[string][]CCPReading{}}
	for _, run := range runs {
		if run.Status != "running" && run.Status != "completed" {
			continue
		}
		readings, err := c.ListCCPReadings(ctx, run.ID)
		if err != nil {
			continue
		}
		if len(readings) > 0 {
			out.CCPReadings[run.BusinessID] = readings
		}
	}
	return out, nil
}
