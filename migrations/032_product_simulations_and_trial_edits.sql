-- 032: product simulations, and room to edit and cancel a lab trial
--
-- Product simulations: the Lab app's simulation page worked out an estimate in
-- the browser and dropped it on close. One row per run, with what was put in,
-- what came out, and where it stands (draft, running, complete, failed). The
-- number is made by the service.
CREATE TABLE IF NOT EXISTS qc_product_simulations (
    business_id  TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    product      TEXT NOT NULL DEFAULT '',
    scenario     TEXT NOT NULL DEFAULT '',
    inputs       JSONB NOT NULL DEFAULT '{}',
    result       JSONB NOT NULL DEFAULT '{}',
    score        DOUBLE PRECISION,
    notes        TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'draft'
                 CHECK (status IN ('draft', 'running', 'complete', 'failed')),
    created_by   TEXT NOT NULL DEFAULT '',
    updated_by   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS qc_product_simulations_updated_idx
    ON qc_product_simulations (updated_at DESC);

-- Lab trials are cupping sessions. updated_by is what the change log (017)
-- reads to say who edited one; cancel_reason is why a trial was cancelled.
-- A cancelled trial is kept, and left out of the averages.
ALTER TABLE qc_cupping_sessions
    ADD COLUMN IF NOT EXISTS updated_by    TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ADD COLUMN IF NOT EXISTS cancel_reason TEXT NOT NULL DEFAULT '';
