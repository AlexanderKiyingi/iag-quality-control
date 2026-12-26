-- 030: product decisions
--
-- Finance owns the item master and will not activate an item that needs QC
-- until QC approves it. Finance has listened for qc.product.approved and
-- qc.product.rejected since the item master went live, but nothing here sent
-- them, so a new finished good stayed a draft for good.
--
-- One row per decision, append-only like qc_hold_events: changing a decision
-- is a new row. The item itself stays in Finance; product_name is kept as it
-- read when the decision was made. The row and its event are written in one
-- transaction.
CREATE TABLE IF NOT EXISTS qc_product_decisions (
    id            BIGSERIAL PRIMARY KEY,
    business_id   TEXT NOT NULL UNIQUE,
    product_code  TEXT NOT NULL,
    product_name  TEXT NOT NULL DEFAULT '',
    decision      TEXT NOT NULL CHECK (decision IN ('approved', 'rejected')),
    notes         TEXT NOT NULL DEFAULT '',
    decided_by    TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS qc_product_decisions_code_idx
    ON qc_product_decisions (lower(product_code), id DESC);
