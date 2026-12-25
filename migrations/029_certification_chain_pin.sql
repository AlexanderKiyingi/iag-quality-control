-- 029: a certification request remembers the approval chain version it began on.
--
-- With APPROVAL_CHAINS_FROM_DB on, each stage of a certification is a desk of
-- the stored "certification" chain. A request pins that chain's version here
-- ("certification@2") when it is created, so editing the chain later does not
-- re-route a request that is part way through. Blank means the request began
-- before chains were stored (or with the switch off); it follows the active
-- chain, whose desk keys are the stage names it already carries.
--
-- Additive and safe with the switch off: nothing reads the column then.
ALTER TABLE qc_certification_requests
    ADD COLUMN IF NOT EXISTS chain_key TEXT NOT NULL DEFAULT '';
