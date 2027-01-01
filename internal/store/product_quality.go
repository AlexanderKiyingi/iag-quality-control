package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

// QualityLot is one batch with everything QC knows about it: the last release
// decision, the last hold event, the samples taken and the lab summary. It is a
// read over records that already exist; nothing is kept here.
type QualityLot struct {
	Batch        string     `json:"batch"`
	Product      string     `json:"product"`
	Status       string     `json:"status"`
	StatusSource string     `json:"status_source"`
	Reason       string     `json:"reason"`
	DecidedBy    string     `json:"decided_by"`
	LastActivity *time.Time `json:"last_activity,omitempty"`
	Samples      int        `json:"samples"`
	CupScore     *float64   `json:"cup_score,omitempty"`
	Grade        string     `json:"grade"`
	Moisture     *float64   `json:"moisture,omitempty"`
	Defects      *int       `json:"defects,omitempty"`
	LabDate      string     `json:"lab_date,omitempty"`
}

// Lot statuses, in the words the page shows.
const (
	LotReleased    = "Released"
	LotConditional = "Conditional release"
	LotHold        = "Hold"
	LotRework      = "Rework"
	LotRejected    = "Rejected"
	LotAwaiting    = "Awaiting decision"
	// A release is announced only when someone signs it, so an unsigned one is
	// not shown as released.
	LotUnsigned = "Awaiting signature"
)

// releaseLotStatus maps a stored release decision onto a lot status.
func releaseLotStatus(decision, status string) string {
	signed := strings.EqualFold(strings.TrimSpace(status), "approved")
	switch NormalizeReleaseDecision(decision) {
	case "released":
		if !signed {
			return LotUnsigned
		}
		return LotReleased
	case "conditional":
		if !signed {
			return LotUnsigned
		}
		return LotConditional
	case "hold":
		return LotHold
	case "reject":
		return LotRejected
	case "rework":
		return LotRework
	}
	return ""
}

// holdLotStatus maps a hold-log event onto a lot status. A hold that has been
// cleared says nothing about where the lot stands now.
func holdLotStatus(event, status string) string {
	switch normalizeHoldEvent(event) {
	case "placed_on_hold":
		if normalizeHoldStatus(status) == "cleared" {
			return ""
		}
		return LotHold
	case "released":
		return LotReleased
	case "rejected":
		return LotRejected
	case "reworked":
		return LotRework
	}
	return ""
}

// LotSignal is one record that says where a lot stands.
type LotSignal struct {
	At     time.Time
	Status string
	Source string
	Reason string
	By     string
}

// newestStatus picks between the last release decision and the last hold event:
// whichever was recorded later is where the lot stands.
// NewestLotStatus picks the later of the two.
func NewestLotStatus(release, hold *LotSignal) LotSignal {
	switch {
	case release != nil && release.Status != "" && (hold == nil || hold.Status == "" || !hold.At.After(release.At)):
		return *release
	case hold != nil && hold.Status != "":
		return *hold
	}
	return LotSignal{Status: LotAwaiting}
}

// ProductQuality is the register: one row per batch with quality activity, and
// QC's latest decision on each product.
type ProductQuality struct {
	Lots      []QualityLot      `json:"lots"`
	Products  []ProductDecision `json:"products"`
	Totals    map[string]int    `json:"totals"`
	Truncated bool              `json:"truncated"`
}

const qualityLotLimit = 500

func (s *Store) ProductQuality(ctx context.Context) (ProductQuality, error) {
	lots := map[string]*QualityLot{}
	lot := func(batch string) *QualityLot {
		batch = strings.TrimSpace(batch)
		if batch == "" {
			return nil
		}
		if l, ok := lots[batch]; ok {
			return l
		}
		l := &QualityLot{Batch: batch}
		lots[batch] = l
		return l
	}
	touch := func(l *QualityLot, at time.Time) {
		if l.LastActivity == nil || at.After(*l.LastActivity) {
			t := at
			l.LastActivity = &t
		}
	}
	releases, holds := map[string]*LotSignal{}, map[string]*LotSignal{}

	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (batch_ref) batch_ref, product, decision, status, decided_by, notes, updated_at
		FROM qc_release_decisions WHERE batch_ref <> ''
		ORDER BY batch_ref, COALESCE(decision_date, created_at::date) DESC, updated_at DESC`)
	if err != nil {
		return ProductQuality{}, err
	}
	for rows.Next() {
		var batch, product, decision, status, by, notes string
		var at time.Time
		if err := rows.Scan(&batch, &product, &decision, &status, &by, &notes, &at); err != nil {
			rows.Close()
			return ProductQuality{}, err
		}
		l := lot(batch)
		l.Product = product
		touch(l, at)
		releases[l.Batch] = &LotSignal{At: at, Status: releaseLotStatus(decision, status), Source: "release decision", Reason: notes, By: by}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProductQuality{}, err
	}

	rows, err = s.pool.Query(ctx, `
		SELECT DISTINCT ON (batch_ref) batch_ref, event, status, reason, recorded_by, created_at
		FROM qc_hold_events WHERE batch_ref <> ''
		ORDER BY batch_ref, created_at DESC`)
	if err != nil {
		return ProductQuality{}, err
	}
	for rows.Next() {
		var batch, event, status, reason, by string
		var at time.Time
		if err := rows.Scan(&batch, &event, &status, &reason, &by, &at); err != nil {
			rows.Close()
			return ProductQuality{}, err
		}
		l := lot(batch)
		touch(l, at)
		holds[l.Batch] = &LotSignal{At: at, Status: holdLotStatus(event, status), Source: "hold log", Reason: reason, By: by}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProductQuality{}, err
	}

	rows, err = s.pool.Query(ctx, `SELECT batch_business_id, COUNT(*)::int, MAX(received_at)
		FROM qc_samples WHERE batch_business_id <> '' GROUP BY batch_business_id`)
	if err != nil {
		return ProductQuality{}, err
	}
	for rows.Next() {
		var batch string
		var n int
		var at time.Time
		if err := rows.Scan(&batch, &n, &at); err != nil {
			rows.Close()
			return ProductQuality{}, err
		}
		l := lot(batch)
		l.Samples = n
		touch(l, at)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProductQuality{}, err
	}

	rows, err = s.pool.Query(ctx, `SELECT batch_business_id, cup_score, grade, moisture, defects, lab_date::text, updated_at
		FROM qc_batch_lab_summary`)
	if err != nil {
		return ProductQuality{}, err
	}
	for rows.Next() {
		var batch, grade string
		var cup, moisture *float64
		var defects *int
		var labDate *string
		var at time.Time
		if err := rows.Scan(&batch, &cup, &grade, &moisture, &defects, &labDate, &at); err != nil {
			rows.Close()
			return ProductQuality{}, err
		}
		l := lot(batch)
		l.CupScore, l.Grade, l.Moisture, l.Defects = cup, grade, moisture, defects
		if labDate != nil {
			l.LabDate = *labDate
		}
		touch(l, at)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProductQuality{}, err
	}

	out := ProductQuality{Lots: make([]QualityLot, 0, len(lots)), Totals: map[string]int{}}
	for batch, l := range lots {
		sig := NewestLotStatus(releases[batch], holds[batch])
		l.Status, l.StatusSource, l.Reason, l.DecidedBy = sig.Status, sig.Source, sig.Reason, sig.By
		out.Totals[l.Status]++
		out.Lots = append(out.Lots, *l)
	}
	sort.Slice(out.Lots, func(i, j int) bool {
		a, b := out.Lots[i].LastActivity, out.Lots[j].LastActivity
		switch {
		case a == nil && b == nil:
			return out.Lots[i].Batch < out.Lots[j].Batch
		case a == nil:
			return false
		case b == nil:
			return true
		}
		return a.After(*b)
	})
	if len(out.Lots) > qualityLotLimit {
		out.Lots, out.Truncated = out.Lots[:qualityLotLimit], true
	}

	latest, err := s.LatestProductDecisions(ctx)
	if err != nil {
		return ProductQuality{}, err
	}
	out.Products = make([]ProductDecision, 0, len(latest))
	for _, d := range latest {
		out.Products = append(out.Products, d)
	}
	sort.Slice(out.Products, func(i, j int) bool { return out.Products[i].CreatedAt.After(out.Products[j].CreatedAt) })
	return out, nil
}
