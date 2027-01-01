package store

import (
	"context"
	"strings"
	"time"
)

// SimulationStatuses are the states a run can be in (migration 032).
var SimulationStatuses = []string{"draft", "running", "complete", "failed"}

// ProductSimulation is one saved run of the Lab app's simulator.
type ProductSimulation struct {
	BusinessID string         `json:"business_id"`
	Name       string         `json:"name"`
	Product    string         `json:"product"`
	Scenario   string         `json:"scenario"`
	Inputs     map[string]any `json:"inputs"`
	Result     map[string]any `json:"result"`
	Score      *float64       `json:"score"`
	Notes      string         `json:"notes"`
	Status     string         `json:"status"`
	CreatedBy  string         `json:"created_by"`
	UpdatedBy  string         `json:"updated_by"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

// SimulationInput is the write shape. A nil field is "not sent": an edit leaves
// it as it was, so a form that only changes the notes cannot blank the result.
type SimulationInput struct {
	Name     *string
	Product  *string
	Scenario *string
	Inputs   map[string]any
	Result   map[string]any
	Score    *float64
	Notes    *string
	Status   *string
	Actor    string
}

const simulationCols = `business_id, name, product, scenario, inputs, result, score, notes, status,
	created_by, updated_by, created_at, updated_at`

func scanSimulation(row interface{ Scan(...any) error }) (ProductSimulation, error) {
	var p ProductSimulation
	var inputs, result []byte
	err := row.Scan(&p.BusinessID, &p.Name, &p.Product, &p.Scenario, &inputs, &result, &p.Score, &p.Notes,
		&p.Status, &p.CreatedBy, &p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return p, err
	}
	p.Inputs, p.Result = attrsMap(inputs), attrsMap(result)
	return p, nil
}

func validSimulationStatus(v string) bool {
	for _, s := range SimulationStatuses {
		if v == s {
			return true
		}
	}
	return false
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	return &v
}

// CreateProductSimulation saves a new run. The code is made here.
func (s *Store) CreateProductSimulation(ctx context.Context, in SimulationInput) (ProductSimulation, error) {
	if in.Name == nil || strings.TrimSpace(*in.Name) == "" {
		return ProductSimulation{}, ErrBadInput
	}
	status := "draft"
	if in.Status != nil && strings.TrimSpace(*in.Status) != "" {
		status = strings.ToLower(strings.TrimSpace(*in.Status))
	}
	if !validSimulationStatus(status) {
		return ProductSimulation{}, ErrBadInput
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}
	var out ProductSimulation
	_, err := s.saveWithBusinessID(ctx, "", "qc_product_simulations", "SIM", func(q dbtx, id string, _ bool) error {
		var err error
		out, err = scanSimulation(q.QueryRow(ctx, `
			INSERT INTO qc_product_simulations (business_id, name, product, scenario, inputs, result, score,
				notes, status, created_by, updated_by)
			VALUES ($1,$2,$3,$4,COALESCE($5::jsonb,'{}'::jsonb),COALESCE($6::jsonb,'{}'::jsonb),$7,$8,$9,$10,$10)
			RETURNING `+simulationCols,
			id, strings.TrimSpace(*in.Name), str(in.Product), str(in.Scenario),
			attrsOptional(in.Inputs), attrsOptional(in.Result), in.Score, str(in.Notes), status, in.Actor))
		return err
	})
	return out, err
}

// PatchProductSimulation changes only what was sent.
func (s *Store) PatchProductSimulation(ctx context.Context, id string, in SimulationInput) (ProductSimulation, error) {
	var status *string
	if in.Status != nil && strings.TrimSpace(*in.Status) != "" {
		v := strings.ToLower(strings.TrimSpace(*in.Status))
		if !validSimulationStatus(v) {
			return ProductSimulation{}, ErrBadInput
		}
		status = &v
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		return ProductSimulation{}, ErrBadInput
	}
	out, err := scanSimulation(s.pool.QueryRow(ctx, `
		UPDATE qc_product_simulations SET
			name     = COALESCE($2, name),
			product  = COALESCE($3, product),
			scenario = COALESCE($4, scenario),
			inputs   = COALESCE($5::jsonb, inputs),
			result   = COALESCE($6::jsonb, result),
			score    = COALESCE($7, score),
			notes    = COALESCE($8, notes),
			status   = COALESCE($9, status),
			updated_by = $10,
			updated_at = NOW()
		WHERE business_id = $1
		RETURNING `+simulationCols,
		strings.TrimSpace(id), trimPtr(in.Name), trimPtr(in.Product), trimPtr(in.Scenario),
		attrsOptional(in.Inputs), attrsOptional(in.Result), in.Score, trimPtr(in.Notes), status, in.Actor))
	return out, notFoundIfNoRows(err)
}

func (s *Store) GetProductSimulation(ctx context.Context, id string) (ProductSimulation, error) {
	out, err := scanSimulation(s.pool.QueryRow(ctx,
		`SELECT `+simulationCols+` FROM qc_product_simulations WHERE business_id = $1`, strings.TrimSpace(id)))
	return out, notFoundIfNoRows(err)
}

// ListProductSimulations answers newest first. q matches the code, name,
// product and scenario; status narrows to one state.
func (s *Store) ListProductSimulations(ctx context.Context, q, status string, limit int) ([]ProductSimulation, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `SELECT `+simulationCols+` FROM qc_product_simulations
		WHERE ($1 = '' OR status = $1)
		  AND ($2 = '' OR business_id ILIKE '%'||$2||'%' OR name ILIKE '%'||$2||'%'
		       OR product ILIKE '%'||$2||'%' OR scenario ILIKE '%'||$2||'%')
		ORDER BY updated_at DESC, business_id DESC LIMIT $3`,
		strings.ToLower(strings.TrimSpace(status)), strings.TrimSpace(q), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProductSimulation{}
	for rows.Next() {
		p, err := scanSimulation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
