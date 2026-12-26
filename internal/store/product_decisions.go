package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// What QC may decide about a product, and the event each sends. Finance
// consumes both from iag.quality and reads data.code.
const (
	ProductApproved = "approved"
	ProductRejected = "rejected"
)

// ProductEventType is the event a decision sends, "" for an unknown decision.
func ProductEventType(decision string) string {
	switch decision {
	case ProductApproved:
		return "qc.product.approved"
	case ProductRejected:
		return "qc.product.rejected"
	}
	return ""
}

// ProductDecision is one QC decision on a finance stock item (migration 030).
// Append-only: a change of mind is a new row.
type ProductDecision struct {
	BusinessID  string    `json:"business_id"`
	ProductCode string    `json:"product_code"`
	ProductName string    `json:"product_name"`
	Decision    string    `json:"decision"`
	Notes       string    `json:"notes"`
	DecidedBy   string    `json:"decided_by"`
	CreatedAt   time.Time `json:"created_at"`
}

const productDecisionCols = `business_id, product_code, product_name, decision, notes, decided_by, created_at`

func scanProductDecision(row interface{ Scan(...any) error }) (ProductDecision, error) {
	var d ProductDecision
	err := row.Scan(&d.BusinessID, &d.ProductCode, &d.ProductName, &d.Decision, &d.Notes, &d.DecidedBy, &d.CreatedAt)
	return d, err
}

// RecordProductDecision appends a decision and enqueues its event in the same
// transaction, so neither can exist without the other.
func (s *Store) RecordProductDecision(ctx context.Context, in ProductDecision) (ProductDecision, error) {
	in.ProductCode = strings.TrimSpace(in.ProductCode)
	in.Notes = strings.TrimSpace(in.Notes)
	in.DecidedBy = strings.TrimSpace(in.DecidedBy)
	eventType := ProductEventType(in.Decision)
	if in.ProductCode == "" || in.DecidedBy == "" || eventType == "" {
		return ProductDecision{}, ErrBadInput
	}
	if in.Decision == ProductRejected && in.Notes == "" {
		return ProductDecision{}, ErrReasonRequired
	}
	var out ProductDecision
	_, err := s.saveWithBusinessID(ctx, "", "qc_product_decisions", "PRD", func(q dbtx, id string, _ bool) error {
		var err error
		if out, err = scanProductDecision(q.QueryRow(ctx, `
			INSERT INTO qc_product_decisions (business_id, product_code, product_name, decision, notes, decided_by)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING `+productDecisionCols,
			id, in.ProductCode, strings.TrimSpace(in.ProductName), in.Decision, in.Notes, in.DecidedBy)); err != nil {
			return err
		}
		body, err := json.Marshal(map[string]any{
			"code":        out.ProductCode,
			"name":        out.ProductName,
			"decision":    out.Decision,
			"decision_id": out.BusinessID,
			"decided_by":  out.DecidedBy,
			"decided_at":  out.CreatedAt.UTC().Format(time.RFC3339),
			"notes":       out.Notes,
		})
		if err != nil {
			return fmt.Errorf("marshal product decision: %w", err)
		}
		_, err = q.Exec(ctx, `INSERT INTO qc_event_outbox (event_type, payload) VALUES ($1, $2::jsonb)`, eventType, body)
		return err
	})
	if err != nil {
		return ProductDecision{}, err
	}
	return out, nil
}

// LatestProductDecisions returns each product's newest decision, keyed by the
// code in lower case (finance treats codes as case-insensitive).
func (s *Store) LatestProductDecisions(ctx context.Context) (map[string]ProductDecision, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (lower(product_code)) `+productDecisionCols+`
		FROM qc_product_decisions
		ORDER BY lower(product_code), id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ProductDecision{}
	for rows.Next() {
		d, err := scanProductDecision(rows)
		if err != nil {
			return nil, err
		}
		out[strings.ToLower(d.ProductCode)] = d
	}
	return out, rows.Err()
}

// ListProductDecisions is the decision history, newest first; code "" lists
// every product.
func (s *Store) ListProductDecisions(ctx context.Context, code string, limit int) ([]ProductDecision, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+productDecisionCols+`
		FROM qc_product_decisions
		WHERE ($1 = '' OR lower(product_code) = lower($1))
		ORDER BY id DESC LIMIT $2`, strings.TrimSpace(code), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProductDecision{}
	for rows.Next() {
		d, err := scanProductDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
