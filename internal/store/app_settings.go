package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// appSettingNames are the Lab app's settings kept here (migration 031).
// Anything else is refused: users, roles and sessions belong to auth,
// per-browser preferences to the browser, and the SMTP details (with their
// password) must not reach every signed-in reader.
var appSettingNames = map[string]bool{
	"manager-settings":        true,
	"iag-lab-enabled-tabs-v1": true,
	"foreign-currencies":      true,
	"custom-fields":           true,
	"divisions":               true,
	"request-email-contacts":  true,
	"business-logo":           true,
	"business-profile":        true,
	"business-records":        true,
	"document-templates":      true,
	"document-terms":          true,
}

// MaxAppSettingBytes bounds one setting; a logo is the largest expected.
const MaxAppSettingBytes = 2 << 20

// ErrRevisionConflict is a write against a revision that is no longer current.
var ErrRevisionConflict = errors.New("setting changed since it was read")

// AppSetting is one stored setting.
type AppSetting struct {
	Name     string
	Value    json.RawMessage
	Revision int64
}

// RevisionText is the revision as the app carries it, "" when never saved.
func (s AppSetting) RevisionText() string {
	if s.Revision == 0 {
		return ""
	}
	return strconv.FormatInt(s.Revision, 10)
}

// ListAppSettings returns every stored setting by name.
func (s *Store) ListAppSettings(ctx context.Context) (map[string]json.RawMessage, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, value FROM qc_app_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var name string
		var value []byte
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, rows.Err()
}

// GetAppSetting returns one setting. One never saved has no value.
func (s *Store) GetAppSetting(ctx context.Context, name string) (AppSetting, error) {
	out := AppSetting{Name: name}
	if !appSettingNames[name] {
		return out, ErrNotFound
	}
	var value []byte
	err := s.pool.QueryRow(ctx, `SELECT value, revision FROM qc_app_settings WHERE name = $1`, name).Scan(&value, &out.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	out.Value = value
	return out, err
}

// PutAppSetting saves a setting. With expected set, the write only lands on
// that revision; otherwise ErrRevisionConflict comes back with the setting as
// it now stands.
func (s *Store) PutAppSetting(ctx context.Context, name string, value json.RawMessage, expected, by string) (AppSetting, error) {
	if !appSettingNames[name] {
		return AppSetting{Name: name}, ErrNotFound
	}
	if len(value) == 0 || len(value) > MaxAppSettingBytes || !json.Valid(value) {
		return AppSetting{Name: name}, ErrBadInput
	}
	var want *int64
	if e := strings.TrimSpace(expected); e != "" {
		n, err := strconv.ParseInt(e, 10, 64)
		if err != nil {
			n = -1 // not a revision this service gave out: a conflict, not a match
		}
		want = &n
	}
	saved := AppSetting{Name: name}
	var stored []byte
	// One statement, so two people saving at once cannot both match a revision.
	err := s.pool.QueryRow(ctx, `
		INSERT INTO qc_app_settings AS s (name, value, updated_by)
		SELECT $1, $2::jsonb, $3
		WHERE $4::bigint IS NULL OR EXISTS (SELECT 1 FROM qc_app_settings WHERE name = $1)
		ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value, revision = s.revision + 1,
			updated_by = EXCLUDED.updated_by, updated_at = NOW()
		WHERE $4::bigint IS NULL OR s.revision = $4
		RETURNING value, revision`, name, []byte(value), strings.TrimSpace(by), want).Scan(&stored, &saved.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		current, err := s.GetAppSetting(ctx, name)
		if err != nil {
			return current, err
		}
		return current, ErrRevisionConflict
	}
	saved.Value = stored
	return saved, err
}
