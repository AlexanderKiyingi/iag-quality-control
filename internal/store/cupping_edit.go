package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"iag-quality-control/backend/internal/domain"
)

// CuppingEdit is what a lab trial may change after it is saved. A nil field is
// left as it was, so an edit that only touches the notes cannot blank a score.
// The change log (017) keeps what each field was before.
type CuppingEdit struct {
	Scorers    *[]string
	Notes      *string
	Fragrance  *float64
	Flavor     *float64
	Aftertaste *float64
	Acidity    *float64
	Body       *float64
	Balance    *float64
	Uniformity *float64
	CleanCup   *float64
	Sweetness  *float64
	Overall    *float64
	DefectCat1 *int
	DefectCat2 *int
	// Attrs are merged into the stored ones; a key sent as null is removed.
	Attrs map[string]any
	Actor string
}

// touchesScore reports whether the edit changes any number of the sheet.
func (e CuppingEdit) touchesScore() bool {
	return e.Fragrance != nil || e.Flavor != nil || e.Aftertaste != nil || e.Acidity != nil || e.Body != nil ||
		e.Balance != nil || e.Uniformity != nil || e.CleanCup != nil || e.Sweetness != nil || e.Overall != nil ||
		e.DefectCat1 != nil || e.DefectCat2 != nil
}

// UpdateCuppingSession edits a session that has not been cancelled. Sessions
// that belong to a cupping table, or that carry a panel's sheets, are scored
// there and are not edited here.
func (s *Store) UpdateCuppingSession(ctx context.Context, id string, in CuppingEdit) (CuppingSession, error) {
	id = strings.TrimSpace(id)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CuppingSession{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, table, err := lockCupping(ctx, tx, id)
	if err != nil {
		return CuppingSession{}, err
	}
	if cur.Status == "cancelled" {
		return CuppingSession{}, fmt.Errorf("%w: this trial was cancelled, so it can't be edited", ErrConflict)
	}
	if table != "" {
		return CuppingSession{}, fmt.Errorf("%w: this session belongs to a cupping table; change it there", ErrConflict)
	}
	if in.touchesScore() {
		var sheets int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM qc_cupping_scores WHERE session_business_id = $1`, id).Scan(&sheets); err != nil {
			return CuppingSession{}, err
		}
		if sheets > 0 {
			return CuppingSession{}, fmt.Errorf("%w: this session's score is the mean of its panel's sheets; change the sheets instead", ErrConflict)
		}
	}
	setF := func(dst *float64, v *float64) {
		if v != nil {
			*dst = *v
		}
	}
	setF(&cur.Fragrance, in.Fragrance)
	setF(&cur.Flavor, in.Flavor)
	setF(&cur.Aftertaste, in.Aftertaste)
	setF(&cur.Acidity, in.Acidity)
	setF(&cur.Body, in.Body)
	setF(&cur.Balance, in.Balance)
	setF(&cur.Uniformity, in.Uniformity)
	setF(&cur.CleanCup, in.CleanCup)
	setF(&cur.Sweetness, in.Sweetness)
	setF(&cur.Overall, in.Overall)
	if in.DefectCat1 != nil {
		cur.DefectCat1 = *in.DefectCat1
	}
	if in.DefectCat2 != nil {
		cur.DefectCat2 = *in.DefectCat2
	}
	if in.Notes != nil {
		cur.Notes = strings.TrimSpace(*in.Notes)
	}
	if in.Scorers != nil {
		cur.Scorers = *in.Scorers
	}
	if cur.Scorers == nil {
		cur.Scorers = []string{}
	}
	total := cur.TotalScore
	if in.touchesScore() {
		total = domain.CalcSCATotal(map[string]float64{
			"fragrance": cur.Fragrance, "flavor": cur.Flavor, "aftertaste": cur.Aftertaste, "acidity": cur.Acidity,
			"body": cur.Body, "balance": cur.Balance, "uniformity": cur.Uniformity, "cleancup": cur.CleanCup,
			"sweetness": cur.Sweetness, "overall": cur.Overall,
		}, cur.DefectCat1, cur.DefectCat2)
	}
	scorers, _ := json.Marshal(cur.Scorers)
	patch, _ := json.Marshal(in.Attrs)
	if in.Attrs == nil {
		patch = []byte(`{}`)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE qc_cupping_sessions SET scorers = $2, fragrance = $3, flavor = $4, aftertaste = $5, acidity = $6,
			body = $7, balance = $8, uniformity = $9, cleancup = $10, sweetness = $11, overall = $12,
			defect_cat1 = $13, defect_cat2 = $14, total_score = $15, notes = $16,
			attrs = jsonb_strip_nulls(attrs || $17::jsonb), updated_by = $18, updated_at = NOW()
		WHERE business_id = $1`,
		id, scorers, cur.Fragrance, cur.Flavor, cur.Aftertaste, cur.Acidity, cur.Body, cur.Balance, cur.Uniformity,
		cur.CleanCup, cur.Sweetness, cur.Overall, cur.DefectCat1, cur.DefectCat2, total, cur.Notes, patch, in.Actor); err != nil {
		return CuppingSession{}, err
	}
	if err := refreshCupSummary(ctx, tx, cur.BatchBusinessID); err != nil {
		return CuppingSession{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CuppingSession{}, err
	}
	return s.getCupping(ctx, id)
}

// CancelCuppingSession cancels a trial and keeps it, with the reason. It drops
// out of the batch's lab summary and the averages.
func (s *Store) CancelCuppingSession(ctx context.Context, id, reason, actor string) (CuppingSession, error) {
	id, reason = strings.TrimSpace(id), strings.TrimSpace(reason)
	if reason == "" {
		return CuppingSession{}, ErrReasonRequired
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CuppingSession{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, table, err := lockCupping(ctx, tx, id)
	if err != nil {
		return CuppingSession{}, err
	}
	if cur.Status == "cancelled" {
		return CuppingSession{}, fmt.Errorf("%w: this trial is already cancelled", ErrConflict)
	}
	if table != "" {
		return CuppingSession{}, fmt.Errorf("%w: this session belongs to a cupping table; change it there", ErrConflict)
	}
	if _, err := tx.Exec(ctx, `UPDATE qc_cupping_sessions SET status = 'cancelled', cancel_reason = $2,
		updated_by = $3, updated_at = NOW() WHERE business_id = $1`, id, reason, actor); err != nil {
		return CuppingSession{}, err
	}
	if err := refreshCupSummary(ctx, tx, cur.BatchBusinessID); err != nil {
		return CuppingSession{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CuppingSession{}, err
	}
	return s.getCupping(ctx, id)
}

// lockCupping reads a session and holds its row until the transaction ends.
func lockCupping(ctx context.Context, tx pgx.Tx, id string) (CuppingSession, string, error) {
	var out CuppingSession
	var scorers, attrs []byte
	var table *string
	err := tx.QueryRow(ctx, `
		SELECT business_id, sample_business_id, batch_business_id, session_date::text, scorers,
		       fragrance, flavor, aftertaste, acidity, body, balance, uniformity, cleancup, sweetness, overall,
		       defect_cat1, defect_cat2, total_score, notes, status, attrs, table_business_id
		FROM qc_cupping_sessions WHERE business_id = $1 FOR UPDATE`, id).Scan(
		&out.BusinessID, &out.SampleBusinessID, &out.BatchBusinessID, &out.SessionDate, &scorers,
		&out.Fragrance, &out.Flavor, &out.Aftertaste, &out.Acidity, &out.Body, &out.Balance, &out.Uniformity,
		&out.CleanCup, &out.Sweetness, &out.Overall, &out.DefectCat1, &out.DefectCat2, &out.TotalScore,
		&out.Notes, &out.Status, &attrs, &table)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, "", ErrNotFound
	}
	if err != nil {
		return out, "", err
	}
	_ = json.Unmarshal(scorers, &out.Scorers)
	out.Attrs = attrsMap(attrs)
	if table != nil {
		return out, *table, nil
	}
	return out, "", nil
}

func (s *Store) getCupping(ctx context.Context, id string) (CuppingSession, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT business_id, sample_business_id, batch_business_id, session_date::text, scorers,
		       fragrance, flavor, aftertaste, acidity, body, balance, uniformity, cleancup, sweetness, overall,
		       defect_cat1, defect_cat2, total_score, notes, status, attrs
		FROM qc_cupping_sessions WHERE business_id = $1`, id)
	if err != nil {
		return CuppingSession{}, err
	}
	defer rows.Close()
	list, err := scanCuppingRows(rows)
	if err != nil {
		return CuppingSession{}, err
	}
	if len(list) == 0 {
		return CuppingSession{}, ErrNotFound
	}
	return list[0], nil
}

// refreshCupSummary points the batch's lab summary at its newest trial that
// was not cancelled. With none left the summary is left as it is: it is a
// rollup of more than cupping.
func refreshCupSummary(ctx context.Context, tx pgx.Tx, batch string) error {
	if strings.TrimSpace(batch) == "" {
		return nil
	}
	var total float64
	var defects int
	err := tx.QueryRow(ctx, `SELECT total_score, defect_cat2 FROM qc_cupping_sessions
		WHERE batch_business_id = $1 AND status <> 'cancelled'
		ORDER BY created_at DESC, id DESC LIMIT 1`, batch).Scan(&total, &defects)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE qc_batch_lab_summary SET cup_score = $2, grade = $3, defects = $4, updated_at = NOW()
		WHERE batch_business_id = $1`, batch, total, domain.SCATier(total), defects)
	return err
}
