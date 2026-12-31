# iag-quality-control (Lab & CoA)

Laboratory Information Management System (LIMS) backend for **CUPPA LIMS** — samples, physical/chemical tests, SCA cupping, certification workflow, instruments, compliance, and Certificate of Analysis (CoA). Kafka events unlock traceability QR publish gates.

| Field | Value |
|-------|-------|
| **Port** | `4004` |
| **Gateway prefix** | `/api/v1/quality-control` |
| **Kafka topic** | `iag.quality` |
| **DB schema** | `qc` |
| **UI prototype** | [`CUPPA_LIMS.html`](CUPPA_LIMS.html) |
| **OpenAPI** | [`docs/openapi.yaml`](docs/openapi.yaml) |
| **Remote** | [iag-quality-control](https://github.com/AlexanderKiyingi/iag-quality-control) |

## Role

Owns **lab workflow data** (samples, tests, cupping, certification, CoA, instruments, compliance). Does not own batch/lot master data — **`iag-supply-chain`** owns batches and export lots (optional S2S validation). **`iag-traceability`** consumes `qc.*` events for story composition and blocks QR publish until a CoA is recorded.

## Quick start

```bash
cd services/operations/quality-control
cp .env.example .env
go run ./cmd/server
curl http://localhost:4004/health
```

Open CUPPA LIMS (uses API when `QC_USE_API` is true):

```bash
# Optional: point at gateway
# In browser console before load: window.QC_API_BASE = 'http://localhost:8080/api/v1/quality-control/api/v1';
start CUPPA_LIMS.html
```

## API overview

### Core LIMS (Phase 1)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/dashboard/summary` | Lab KPIs |
| GET/POST | `/api/v1/samples` | Sample log |
| GET/PATCH | `/api/v1/samples/{id}` | Detail / status |
| POST | `/api/v1/samples/{id}/physical-tests` | Physical test |
| POST | `/api/v1/samples/{id}/chemical-tests` | Chemical test |
| POST | `/api/v1/samples/{id}/cupping` | SCA cupping |
| POST | `/api/v1/lab/results` | Batch lab summary shortcut |
| GET | `/api/v1/batches/{batchId}/lab` | Batch lab panel |
| GET/POST | `/api/v1/coa` | CoA list / issue |

### Certification (Phase 2)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/certification/pending` | Awaiting approval |
| POST | `/api/v1/certification/requests` | Start workflow |
| GET | `/api/v1/certification/requests/{id}` | Detail + approvals |
| POST | `/api/v1/certification/requests/{id}/approve` | Stage approve/reject |

Stages: `qc_review` → `ops_approval` → `ceo_signoff` → `coa_issued` → `export_ready`. CEO approval issues CoA and emits `qc.coa.issued`.

### Instruments & compliance (Phase 3)

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/api/v1/instruments` | Instrument registry |
| GET | `/api/v1/instruments/{id}` | Instrument detail |
| GET/POST | `/api/v1/compliance/logs` | HACCP / ISO CCP logs |
| GET/POST | `/api/v1/compliance/capas` | CAPA tracking |

### Lab registers (Phase 5)

Added for the Lab app's own screens. Methods and requests arrived with migration
010 and were never documented here; calibrations and stability studies with 011.

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/api/v1/lab/methods` | Written test procedures (upsert by `business_id`) |
| GET/POST | `/api/v1/lab/requests` | Work asked of the lab (upsert by `business_id`) |
| GET/POST | `/api/v1/calibrations` | Instrument calibration events; `?instrument=&status=&limit=` |
| GET | `/api/v1/calibrations/{id}` | Single calibration |
| GET/POST | `/api/v1/stability-studies` | Stability studies (upsert by `business_id`); `?status=&limit=` |
| GET | `/api/v1/lab/measurements` | Parameterised results; `?sample=&parameter=&limit=` |
| POST | `/api/v1/samples/{id}/measurements` | Record a result for any analyte |

`/lab/measurements` is the one that records an **arbitrary** analyte.
`POST /lab/results` is a six-metric *batch rollup* (it writes
`qc_batch_lab_summary`, one row per batch), and `physical-tests` /
`chemical-tests` have one fixed column per analyte — so before 013 the Lab app
sent every result as `moisture_pct` and read it back labelled "moisture". A
measurement whose parameter is one of the rollup's six is mirrored into it, so
SPC, the dashboard, the CoA PDF and `qc.lab.result_recorded` keep being fed;
anything else is stored as a measurement and nothing more. `value_text` always
keeps what was typed ("<0.1", "pass"), and `value_num` is filled only when it
parses.

A calibration is an event, so there is no update verb and history is read from
the collection filtered by instrument — **not** from a nested route under
`/instruments/{id}`, which would put a second wildcard name in a position that
already has one and make the router panic at startup.

Recording a calibration also mirrors its dates onto the instrument register, so
the calibration calendar and the overdue count keep working off the columns they
already read. Latest event wins, so back-filling history cannot drag a due date
backwards.

### QA registers (Phase 5)

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/api/v1/non-conformances` | Non-conformance register; `?status=&severity=&limit=` |
| GET | `/api/v1/non-conformances/{id}` | Single NC |
| GET/POST | `/api/v1/in-process-checks` | In-process quality checks; `?batch=&status=&limit=` |
| GET/POST | `/api/v1/release-decisions` | Batch release decisions; `?batch=&decision=&limit=` |
| GET/POST | `/api/v1/hold-events` | Hold and release log (append-only); `?batch=&status=&limit=` |
| GET/POST | `/api/v1/incoming-inspections` | Supplier lots checked on arrival; `?lot=&status=&limit=` |

A non-conformance is the finding and a CAPA is the response, linked by
`qc_capas.source_ref` carrying the NC's `business_id`. The hold log is
append-only: re-posting an existing `business_id` is **409**, not an update.

`POST /api/v1/release-decisions` emits `qc.batch.released` (released,
conditional) or `qc.batch.held` (hold, reject, rework) — but **only when the
decision is new or has changed**, since the route is an upsert and a batch is
released once. An unrecognised decision emits nothing rather than guessing.

### Specifications, verdicts and auto actions (016)

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/api/v1/specifications` | Limit master; `?stage=&parameter=&include_inactive=true` |
| GET | `/api/v1/specifications/{id}` | Single spec |

A spec is LSL/USL (either may be absent) for a **stage** (`incoming`,
`in_process`, `finished`, `any`), a **parameter** (canonicalised, so
`Moisture %` = `moisture_pct` = `moisture`) and an optional **grade**. The most
specific active spec wins, stage before grade. Only one active spec may hold a
slot (**409** otherwise) — supersede by deactivating.

Measurements, incoming inspections and in-process checks are judged on every
save and carry `verdict` (`pass`/`fail`/`no_spec`/`not_numeric`) and
`evaluation` (the band used, as it stood). A blank or `pending` result takes
the verdict; a result that **contradicts** it needs `override_reason`, else
**422** `override_required`.

`action_on_fail` decides what a failure does: `none` records it, `flag` also
raises a non-conformance (`auto_source` = the failing record), `hold` also
places a hold on the batch/lot and emits `qc.batch.held`. Once per source
record — a re-save raises nothing new — and nothing is released automatically.
The write response carries `auto_actions`. Seeded: moisture ≤ 12.5 (flag; hold
on `incoming`), water activity ≤ 0.70 (flag).

### Change log (017)

`GET /api/v1/change-log?entity=incoming-inspections&id=IIN-26-0004&actor=` —
every write to the quality record, by database trigger: the new row on insert,
`{col: {old, new}}` on update, the old row on delete. Append-only (UPDATE /
DELETE / TRUNCATE raise). The actor is the verified token's email.

### Cupping panels (018)

`POST /api/v1/samples/{id}/cupping` accepts `scores: [{evaluator, fragrance, …,
defect_cat1, defect_cat2, notes}]`; the session then stores the **panel mean**.
`GET /api/v1/cupping-sessions/{id}/scores?threshold=2` returns the sheets with
per-attribute spread and each evaluator's deviation from the panel median;
beyond the threshold is an outlier, and a panel with outliers notifies.
Each cupper can also file their own sheet on an existing session with
`POST /api/v1/cupping-sessions/{id}/scores` (same evaluator again = a
correction); the session's mean is recomputed. `GET /api/v1/cupping-scores?session=`
lists sheets with each one's deviation and outlier flag.

`GET /api/v1/analytics/spc?metric=<any parameter>` now charts any measured
parameter and takes its limits from the spec unless `usl`/`lsl` are passed;
`GET /api/v1/analytics/spc/parameters` lists what has data.

### Electronic signatures and reasons for change (019)

21 CFR Part 11 / EU Annex 11. A signature needs two credentials: the session,
and a **signature token** from iag-authentication's
`POST /v1/users/me/signature-token {password, audience: "iag.quality"}`, sent
as `X-Signature-Token`. The token is only issued after the person re-enters
their password, lives five minutes, must belong to the caller, and signs one
thing (its `jti` is unique in `qc_signatures`).

| Method | Path | What it signs |
|--------|------|---------------|
| POST | `/api/v1/signatures` `{entity, business_id, meaning, reason}` | `release-decisions` → `approved` (announces `qc.batch.released`), `non-conformances` / `capas` → `closed` |
| GET | `/api/v1/signatures?entity=&id=` | Lists signatures, each with `record_unchanged` (does the record still match its SHA-256?) |
| POST | `/api/v1/specifications` | Every spec save is an `approved` signature |
| POST | `/api/v1/coa` | Issuing a CoA is an `issued` signature; the PDF prints it |
| POST | `/api/v1/certification/requests/{id}/approve` | Each stage is an `approved` / `rejected` signature |

A record signed `approved` (release) or `closed` (NC, CAPA) is **locked**:
further writes are 409 `record_locked`. Closing an NC/CAPA or approving a
release through a plain save is 403 `signature_required`. A Released or
Conditional decision is announced only when signed; a hold takes effect when
saved. Signatures are append-only in the database.

Every change to an existing quality record (specs, samples, incoming
inspections, in-process checks, NCs, CAPAs, release decisions) carries
`change_reason`; without one it is 422 `reason_required`. The change log
stores it beside the before→after diff, and `GET /change-log` takes
`from` / `to` (YYYY-MM-DD) for reviewing a period.

### Cupping tables, blind codes and the SCA CVA (020)

A cupping table is one sitting: several samples, one panel, usually blind.

| Method | Path | Permission | |
|---|---|---|---|
| GET | `/api/v1/cupping-tables?status=` | `qc.view_lab_summary` | list with cup and sheet counts |
| POST | `/api/v1/cupping-tables` | `qc.record_tests` | `{title, form, blind, calibration, reference_evaluator, cups_per_sample, sample_business_ids[]}` |
| GET | `/api/v1/cupping-tables/:id[?reveal=true]` | `qc.view_lab_summary` (+ `qc.change_sample` to reveal) | |
| POST | `/api/v1/cupping-tables/:id/cups/:code/scores` | `qc.record_tests` | one cupper's sheet, by cup code |
| POST | `/api/v1/cupping-tables/:id/close` | `qc.change_sample` | freezes sheets, reveals codes |
| GET | `/api/v1/cupping-tables/:id/results` | `qc.view_lab_summary` | per-cup panel; 403 `table_blind` while hidden |

- Each sample gets a session behind a random three-digit code. On an open blind table, nobody without `qc.change_sample` sees the sample, the batch or a running mean.
- `form` is `sca_cva` (default for new tables) or `sca_2004`. A CVA sheet sends `hedonic` (1–9 for fragrance, aroma, flavor, aftertaste, acidity, sweetness, mouthfeel, overall), optional `intensity` (0–15), `descriptors`, `non_uniform_cups` and `defective_cups`. The score is 0.65625 × Σhedonic + 52.75 − 2 × non-uniform − 4 × defective, and is stored in `total_score` so the mean, SPC and the CoA read one number.
- `client_ref` is the tablet's id for an offline sheet. A re-send of the same sheet is a 200 no-op; the same ref on a different sheet is a 409.
- A closed table refuses sheets (409 `table_closed`).
- On a calibration table, each cupper is measured against `reference_evaluator`, not the panel median.

The blind is procedural, not cryptographic. Anyone who can list cupping sessions can still match a session id to its sample, so a cupper's screen should use only the table routes.

### Green grading (021)

A grading records what a grader counted in a green sample (350 g by default). The service works out the rest.

| Method | Path | Permission | |
|---|---|---|---|
| GET | `/api/v1/green-grading-catalog` | `qc.view_lab_summary` | defect types (category, equivalent), screens, grades |
| GET | `/api/v1/green-gradings?sample_business_id=&batch_business_id=&include_void=` | `qc.view_lab_summary` | |
| GET | `/api/v1/green-gradings/:id` | `qc.view_lab_summary` | |
| POST | `/api/v1/green-gradings` | `qc.record_tests` | `{sample_business_id, sample_grams, defects{type: beans}, screens{"18": g, …, "pan": g}, moisture_pct, water_activity, density_g_l, quakers, color, odor, grade_target, stage}` |
| POST | `/api/v1/green-gradings/:id/void` | `qc.change_sample` | `{reason}`; a grading is voided and redone, never edited |

- **Full defects** follow the SCA Green Arabica Defect Handbook. Each type has an equivalent (5 floaters = 1; 4 floaters = 0). Category 1 and Category 2 are kept apart. The total is normalised to 350 g.
- **SCA grade:**
  - `specialty`: no Category 1, ≤ 5 full defects, no quakers.
  - `premium`: ≤ 8 full defects, ≤ 3 quakers.
  - `exchange`: 9–23 full defects, ≤ 5 quakers.
  - `below_standard`: 24–86 full defects.
  - `off_grade`: more than 86.

  The top three also need moisture of 9–13 %. Anything unmeasured is named in `grade_reasons`, not assumed good.
- **Metrics:** `full_defects`, `category1_full_defects`, `category2_full_defects`, `quakers`, `moisture`, `water_activity`, `density_g_l` and `screen_<n>_plus_pct` are judged against the active specs (016) for the grading's stage (default `incoming`) and `grade_target`. Export grades are configured as specs, e.g. Screen 18 = `screen_18_plus_pct` LSL 90 for grade target "Screen 18". A failing flag/hold spec raises the NC and the hold. The metrics also appear in SPC. Moisture, water activity and full defects feed the batch rollup.

### Control charts, alarms and the quality dashboard (022)

| Method | Path | Permission | |
|---|---|---|---|
| GET | `/api/v1/analytics/spc?metric=&chart=&subgroup=&days=&batch_business_id=` | `qc.view_analytics` | `chart`: `i_mr` (default), `xbar_r`, `xbar_s`, `p`, `c`; `subgroup`: `batch` (default), `sample`, `day`; `metric=failure_rate` is the p chart of every judged record |
| GET | `/api/v1/spc-alerts?status=open&parameter=` | `qc.view_analytics` | |
| POST | `/api/v1/spc-alerts/:id/acknowledge` | `qc.record_tests` | `{note}`, required |
| GET / PUT | `/api/v1/spc-settings/:parameter` | `qc.view_analytics` / `qc.change_specifications` | `{rules, alarms, raise_nc, change_reason}` |
| GET | `/api/v1/analytics/quality-dashboard?days=30` | `qc.view_reports` | daily throughput, failure rate, cup score and cupper spread; incoming verdicts; open NCs by severity; CAPAs by status and overdue; active holds; open alarms; green grades |
| GET | `/api/v1/change-log/pdf?entity=&id=&actor=&from=&to=` | `qc.view_change_log` | the audit trail as a PDF, up to 2000 entries |

- **Limits come from short-term variation:**
  - I-MR: mean ± 2.66 × MR̄.
  - X̄-R and X̄-S: the tabulated A2/D3/D4 and A3/B3/B4 factors, per subgroup size. X̄-S is used past n = 10.
  - p: p̄ ± 3√(p̄(1−p̄)/n) per subgroup.
  - c: c̄ ± 3√c̄.

  Before 022 the I-chart used ±3 × the overall standard deviation, which a drifting process widens.
- **Nelson rules:**
  - 1: beyond 3σ.
  - 2: nine on one side.
  - 3: six rising or falling.
  - 5: two of three beyond 2σ.
  - 6: four of five beyond 1σ.

  Each point lists the rules it completes.
- **Alarms:** every measurement and green grading is checked as it is recorded (I-MR, 30 days, the parameter's rules). Each broken rule files one alarm (unique per reading and rule) and sends `qc.alert`. With `raise_nc`, it also raises a flag-level NC titled "Out of statistical control". The write never fails because of the check.

### Supplier quality (023)

Procurement owns the supplier master and decides each supplier's status. Quality supplies the evidence.

| Method | Path | Permission | |
|---|---|---|---|
| POST / PUT | incoming inspections | as before | now take `supplier_ref`, `po_ref`, `receipt_ref` (procurement's vendor id, PO and GRN) |
| GET | `/api/v1/supplier-scorecards?supplier_ref=&days=365` | `qc.view_compliance` | lots, decided/accepted/rejected, acceptance rate, average moisture and defects, NCs, open/overdue/critical SCARs, monthly trend, recommended status and why |
| GET | `/api/v1/scars?supplier_ref=&status=` | `qc.view_compliance` | `status=active` means not closed or cancelled |
| POST | `/api/v1/scars` | `qc.change_compliance` | `{nc_ref | supplier_ref, title, description, requested_action, severity, due_date}`. From an NC on an inspected lot, the supplier and inspection are filled in. The due date defaults to +30 days |
| PATCH | `/api/v1/scars/:id` | `qc.change_compliance` | the supplier's root cause and action (stamps `response_received_at`), the effectiveness check and `effective`, status short of `closed`. Every edit needs `change_reason` |
| POST | `/api/v1/signatures` `{entity: "scars", meaning: "closed"}` | `qc.change_compliance` | closes and locks the SCAR, only once `effective` is true |

- **Lot decision:** a lot is accepted or rejected by its spec verdict, or else by the inspector's result.
- **Recommendation** (`domain.RecommendSupplierStatus`):
  - **approved:** ≥ 95 % accepted, with no overdue or open critical SCAR.
  - **conditional:** ≥ 85 % accepted, or approved-level but with such a SCAR.
  - **suspended:** below 85 %.
  - **insufficient_data:** fewer than 3 decided lots.
- **`qc.supplier.scorecard`** is published to `iag.quality` when a supplier's recommendation changes, after an inspection or a SCAR change. Procurement consumes it and records the advice next to its own decision.

### AQL sampling and stability (024)

| Method | Path | Permission | |
|---|---|---|---|
| GET | `/api/v1/sampling-plan?lot_size=&level=II&aql=2.5` | `qc.view_samples` | the ISO 2859-1 plan: code letter, sample size, Ac/Re, any arrow followed. With no query, it lists the levels and AQLs |
| POST / PUT | incoming inspections | as before | take `lot_size`, `inspection_level` (default II) and `aql`. The service sets `sample_size`, `accept_number` and `reject_number`, and judges `defect_count` against them as `aql_nonconforming` in the evaluation. Over Ac fails, and an NC is raised |
| POST | `/api/v1/stability-studies/:id/schedule` | `qc.add_sample` | `{timepoints: [0, 30, 90, …]}` gives pull points due on start date + day. A dropped point is cancelled, not deleted |
| GET | `/api/v1/stability-studies/:id/pull-points` | `qc.view_samples` | with results and `overdue` |
| POST | `/api/v1/stability-studies/:id/pull-points/:day/results` | `qc.record_tests` | `{results: [{parameter, value, unit}], notes}` marks the pull tested |
| GET | `/api/v1/stability-studies/:id/shelf-life?parameter=&grade=&lsl=&usl=` | `qc.view_samples` | least-squares fit and an ICH Q1E shelf life against the finished-goods spec, with the projection for a chart |
| GET | `/api/v1/stability-pulls/due?within=14` | `qc.view_samples` | |

- **AQL plans:** single sampling, normal inspection, Table 2-A, percent-nonconforming AQLs 0.010–10. Tightened/reduced inspection and switching aren't implemented. When the sample would cover the lot, every unit is inspected.
- **Shelf life:** the earliest day the one-sided 95 % confidence bound crosses the limit on the side the trend heads. Extrapolation goes to at most twice the data's span, and at least 3 results are needed.
- **Reminders:** an hourly job sends one `qc.alert` per pull, three days before it's due (or when it's found overdue). `next_pull_date` mirrors the earliest pending pull.

### Controlled documents (025)

SOPs, methods, forms, spec sheets, policies and work instructions under version control. The files themselves live in iag-dms's attachment store; QC holds the control record.

| Method | Path | Permission | |
|---|---|---|---|
| GET | `/api/v1/documents?type=&filter=` | `qc.view_compliance` | `filter`: `effective`, `in_review`, `review_due`, `obsolete` |
| POST | `/api/v1/documents` | `qc.change_compliance` | `{business_id (the document number), title, doc_type, owner, reviewers, review_period_months, change_summary, attachment_id, filename}` creates the document and draft v1 |
| GET / PATCH | `/api/v1/documents/:id` | view / change | the header. A PATCH needs `change_reason` |
| POST | `/api/v1/documents/:id/versions` | `qc.change_compliance` | opens the next draft (`change_summary` required). Only one revision is in flight at a time |
| PATCH | `/api/v1/documents/:id/versions/:v` | `qc.change_compliance` | edits a draft only (file, summary) |
| POST | `/api/v1/documents/:id/versions/:v/submit` | `qc.change_compliance` | draft → in review. The file is required |
| POST | `/api/v1/signatures` `{entity: "document-versions", business_id: "<doc>-v<n>", meaning: "approved"/"rejected"}` | `qc.change_compliance` | approves (and locks) the version, or sends it back to draft |
| POST | `/api/v1/documents/:id/versions/:v/effective` | `qc.change_compliance` | `{effective_date}`: an approved version goes into force. The previous one is superseded in the same transaction, and the next review date is set from the review period. Publishes `qc.document.effective` |
| POST | `/api/v1/documents/:id/obsolete` | `qc.change_compliance` | `{reason}` withdraws the document |
| POST | `/api/v1/documents/:id/versions/:v/acknowledge` | `qc.view_compliance` | "read and understood" by the signed-in person, on the effective version only. Publishes `qc.document.acknowledged` |
| GET | `/api/v1/document-acknowledgements?document=&email=` | `qc.view_compliance` | for training records (HR) |

- **Lab methods** take `sop_ref`. A measurement recorded with a method whose SOP has no effective version within its review date is refused with 409 `sop_not_effective`.

### Customer CoA templates, alert routing, validation (026)

| Method | Path | Permission | |
|---|---|---|---|
| GET / POST | `/api/v1/coa-templates` | `qc.view_coa` / `qc.issue_coa` | `{name, customer_ref, is_default, title, header_note, footer_statement, parameters: [{parameter, label, unit, show_spec}], show_signatures}`. One active template per customer, plus one house default. Editing needs `change_reason` |
| GET / PUT | `/api/v1/coa-templates/:id` | as above | |
| GET | `/api/v1/coa-templates/:id/preview?batch_business_id=` | `qc.export_pdf` | the layout filled with the batch's latest results, marked PREVIEW |
| POST | `/api/v1/coa` | as before | also takes `customer_ref` and `template_ref` |
| GET | `/api/v1/alert-routes` | `qc.view_compliance` | one route per alert kind: `out_of_spec`, `spc`, `cupping`, `stability`, `certification`, `supplier` |
| PUT | `/api/v1/alert-routes/:kind` | `qc.change_specifications` | `{audience, channel, recipient, enabled, change_reason}` |

- **Which layout prints:** a CoA uses its own template, else its customer's, else the default, else the legacy layout.
- **Templated results:** each printed result is the batch's latest reading (measurements, green grading, cupping, physical tests). Where asked, it shows the finished-goods spec and the verdict against it. A parameter that wasn't tested prints "not tested".
- **Alerts:** `qc.alert.raised` carries the alert's `kind` and its route's audience. The seeded routes keep the old audience (`approvals.quality`).
- **Validation pack:** see `validation/README.md`. It covers the requirements, the traceability generator and the IQ checklist.

### Qualification to run a method (Phase 5)

HR owns training (iag-erp courses and enrolments). A course names the lab methods it qualifies for (`qualifies_for`, iag-erp 026). Quality decides what counts. A person is qualified for a method when:

- HR shows a completed, unexpired course for that method, and
- when the method names a controlled SOP, they've read the version in force (025).

| Method | Path | Permission | |
|---|---|---|---|
| GET | `/api/v1/qualification-matrix` | `qc.view_technicians` | people × methods: `qualified`, `expiring` (within 30 days), `expired`, `sop_unread`, `not_trained` |
| GET | `/api/v1/qualification-check?method=&email=` | `qc.record_tests` | the answer for one person (the caller by default) |

- **Enforcement:** recording a measurement with a `method_id` checks the recorder (the verified token's email). `QUALIFICATION_ENFORCEMENT` decides the outcome:
  - `block`: 403 `not_qualified`, with reasons.
  - `warn` (default): the result is recorded, the reasons go in `attrs.qualification_warning`, and `qualification` appears on the response.
  - `off`: no check.
- **Configuration:** `UPSTREAM_ERP` points at iag-erp, called with the service token (`/training/qualifications` accepts it). Unset or unreachable, training is reported unchecked rather than failed.

### Deleting

`DELETE` exists on exactly five paths, and only while the row is still planning
data nobody has acted on:

| Path | Deletable while status is |
|---|---|
| `/api/v1/lab/methods/{id}` | `draft` |
| `/api/v1/lab/requests/{id}` | `draft`, `open` |
| `/api/v1/stability-studies/{id}` | `planned` |
| `/api/v1/in-process-checks/{id}` | `open` |
| `/api/v1/incoming-inspections/{id}` | `open` |

Anything further on answers **409** naming the alternative: set the row's status
to void or cancelled, which leaves the history intact. Samples, physical and
chemical tests, cupping sessions, measurements, calibrations, CoAs, certification
requests, custody logs, hold events, release decisions, CAPAs, non-conformances,
compliance logs and external audits have **no** DELETE — a LIMS whose results can
be removed is not evidence of anything. The allow-list is pinned by a test.

### SCM context proxies (read-only)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/batches` | List batches from supply-chain |
| GET | `/api/v1/batches/{id}` | Batch detail from SCM |
| GET | `/api/v1/batches/{id}/pipeline` | SCM batch + QC lab summary + samples |
| GET | `/api/v1/export-lots` | List export lots from SCM |
| GET | `/api/v1/export-lots/{id}` | Export lot + QC CoA if present |
| GET | `/api/v1/farmers` | List farmers from SCM |
| GET | `/api/v1/farmers/{id}` | Farmer detail from SCM |

Requires `UPSTREAM_SUPPLY_CHAIN` and service credentials.

### Technicians, search, exports

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/api/v1/technicians` | Lab technician registry |
| GET | `/api/v1/search?q=` | Global search (samples, CoA, instruments, …) |
| GET | `/api/v1/coa/{coaNumber}` | Single CoA lookup |

### Lab lists, queues, custody, audit pack

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/physical-tests` | Lab-wide physical test list |
| GET | `/api/v1/chemical-tests` | Lab-wide chemical test list |
| GET | `/api/v1/cupping-sessions` | Lab-wide cupping session list |
| GET | `/api/v1/samples/{id}/detail` | Sample + tests + cupping + custody + lab summary |
| GET/POST | `/api/v1/samples/{id}/custody` | Chain-of-custody log |
| GET | `/api/v1/queues/instrument` | Physical test work queue |
| GET | `/api/v1/queues/hplc` | Chemical/HPLC work queue |
| GET | `/api/v1/queues/cupping` | Pending cupping queue |
| GET/POST | `/api/v1/external-audits` | External certification audit schedule |
| GET | `/api/v1/reports/audit-pack` | Bundled compliance + CoA + CAPA export |

Sample status `retest` is supported via `PATCH /samples/{id}`.

### PDF, labels, calendar, analytics

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/coa/{coaNumber}/pdf` | CoA PDF (includes batch lab summary) |
| GET | `/api/v1/samples/{id}/cupping/pdf` | SCA cupping form PDF |
| GET | `/api/v1/reports/day-summary/pdf?date=` | Day report PDF |
| GET | `/api/v1/samples/{id}/label?format=json\|zpl\|svg` | Sample barcode label |
| GET | `/api/v1/calendar?from=&to=` | Certification, calibration, audit calendar |
| GET | `/api/v1/analytics/spc?metric=moisture\|cup_score` | SPC series with UCL/LCL |

### MES integration

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/batches/{id}/pipeline` | SCM + QC + **production runs/CCP** when `UPSTREAM_PRODUCTION` set |
| POST | `/api/v1/instruments/sync` | Pull telemetry from MES for mapped instruments |

Instruments accept `mes_asset_tag` for auto-sync (background job every `INSTRUMENT_SYNC_INTERVAL`).

### Reports (Phase 4)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/reports/day-summary?date=YYYY-MM-DD` | Daily lab report |
| GET | `/api/v1/reports/trends?days=7` | Daily trend points |
| GET | `/api/v1/reports/weekly-summary` | Rolling 7-day rollup |
| GET | `/api/v1/reports/export?type=samples` | CSV export |

### Admin

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/admin/audit-logs` | API audit (Bearer) |
| GET | `/api/v1/admin/monitoring/summary` | Monitoring |

## Configuration

| Variable | Description |
|----------|-------------|
| `DATABASE_URL` | Postgres (required) |
| `KAFKA_BROKERS` | Kafka brokers |
| `KAFKA_REQUIRED` | `true` = reject writes if Kafka down (data still saved until publish step) |
| `UPSTREAM_SUPPLY_CHAIN` | SCM base URL for optional validation |
| `UPSTREAM_FINANCE` | Finance base URL: units of measure and the items on Product Approvals. Unset, `GET /api/v1/product-approvals` answers 503 |
| `UPSTREAM_MES` | MES base URL for instrument telemetry |
| `UPSTREAM_PRODUCTION` | Production base URL for a batch's runs and critical-point readings |
| `INSTRUMENT_SYNC_INTERVAL` | Background MES telemetry sync (default `15m`) |
| `AUTO_VALIDATE_BATCH_SCM` | Validate `batch_business_id` on sample create |
| `AUTO_VALIDATE_EXPORT_LOT_SCM` | Validate `lot_business_id` on CoA / certification |
| `SERVICE_CLIENT_*` | Register `qc.*` permissions with iag-authentication |

## Kafka events

| Event | When |
|-------|------|
| `qc.sample.submitted` | Sample registered |
| `qc.lab.result_recorded` | Test or lab summary update |
| `qc.coa.issued` | CoA issued (direct or via certification) |
| `qc.batch.released` | Release decision of `released` or `conditional`, first time or on change |
| `qc.batch.held` | Release decision of `hold`, `reject` or `rework`, first time or on change; or a failure on a `hold` spec (`automatic: true`) |

The two `qc.batch.*` types have **no consumer yet**. Both `iag-warehouse` and
`iag-traceability` ignore unknown event types (`default: return nil`), so they are
inert until a consumer opts in — safe to ship, but not yet integrated.

## RBAC codenames

Registered at startup (`quality-control` service): `qc.view_samples`, `qc.add_sample`, `qc.record_tests`, `qc.issue_coa`, `qc.approve_certification`, `qc.view_instruments`, `qc.view_compliance`, `qc.view_reports`, `qc.admin.read`, `qc.view_release_decisions`, `qc.decide_release`, etc. Gateway still requires `platform.access_quality_control`.

## Integration

- **Consumers:** `iag-traceability`, `iag-warehouse`
- **Plan:** [TRACEABILITY_AND_SUPPLIER_PLATFORM.md](../../../docs/planning/TRACEABILITY_AND_SUPPLIER_PLATFORM.md)

Registry: [`subrepos.json`](../../../subrepos.json)

### Product approvals (migration 030)

Finance will not activate a stock item with `qc_required` until QC approves it. `GET /api/v1/product-approvals` lists those items (read from Finance with the service token) with QC's last decision; `POST /api/v1/product-decisions` `{code, decision, notes}` records `approved` or `rejected` (a reason is required to reject) and sends `qc.product.approved` / `qc.product.rejected`, which Finance applies to the item's `qc_status`. The row and its event are written in one transaction. With no Kafka broker the decision is refused, because Finance would never hear of it. Permissions: `qc.view_release_decisions` and `qc.decide_release`.

## Unit catalogue follows Finance

Unit labels (`%`, `°C`, …) are canonicalised with the shared `uom` package. Set `UPSTREAM_FINANCE` (Finance's base URL) and the service loads Finance's units and aliases from `GET /v1/units?include_retired=true` at start and every `UNITS_REFRESH_INTERVAL` (default `15m`), using the service token (audience `iag.finance`). A failed load keeps the last good list; unset, only the built-in list is used. Labels still unknown after that are kept as typed (`unit_mismatch` where compared).
