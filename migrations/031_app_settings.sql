-- 031: Lab app settings
--
-- The Lab app's Settings page saved to the old Go API, which refuses a
-- platform session, so every change was gone after a reload. Each setting is
-- kept here instead; the service accepts only the names it knows.
CREATE TABLE IF NOT EXISTS qc_app_settings (
    name        TEXT PRIMARY KEY,
    value       JSONB NOT NULL,
    revision    BIGINT NOT NULL DEFAULT 1,
    updated_by  TEXT NOT NULL DEFAULT '',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
