package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"

	"iag-quality-control/backend/internal/auditlog"
	"iag-quality-control/backend/internal/clients"
	"iag-quality-control/backend/internal/config"
	"iag-quality-control/backend/internal/db"
	"iag-quality-control/backend/internal/events"
	"iag-quality-control/backend/internal/middleware"
	"iag-quality-control/backend/internal/outbox"
	"iag-quality-control/backend/internal/store"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alvor-technologies/iag-platform-go/approvalchain/chainstore"
)

type RouterDeps struct {
	// JobsContext, when set, starts the background reminders (stability pulls)
	// for the life of that context. Tests leave it nil.
	JobsContext  context.Context
	Cfg          config.Config
	Pool         *pgxpool.Pool
	Pub          *events.Publisher
	Outbox       *outbox.Store
	Audit        *auditlog.Store
	SCM          *clients.SCM
	MES          *clients.MES
	Production   *clients.Production
	ERP          *clients.ERP
	Finance      *clients.Finance
	PlatformAuth *middleware.PlatformAuth
	StrictRBAC   bool
	// Chains is the approval chain store when APPROVAL_CHAINS_FROM_DB is on.
	Chains *chainstore.Store
}

func NewRouter(deps RouterDeps) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(otelgin.Middleware(deps.Cfg.ServiceName))
	r.Use(gin.Recovery())
	if deps.PlatformAuth != nil {
		r.Use(deps.PlatformAuth.AttachPrincipal())
	}
	r.Use(middleware.RequestAudit(deps.Audit))

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": deps.Cfg.ServiceName})
	})
	r.GET("/ready", func(c *gin.Context) {
		if err := db.Ping(c.Request.Context(), deps.Pool); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "degraded", "database": false})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"status":     "ready",
			"database":   true,
			"kafka":      deps.Pub.Enabled(),
			"scm":        deps.SCM != nil && deps.SCM.Enabled(),
			"mes":        deps.MES != nil && deps.MES.Enabled(),
			"production": deps.Production.Enabled(),
			"finance":    deps.Finance != nil && deps.Finance.Enabled(),
		})
	})

	qc := &QC{
		Cfg:        deps.Cfg,
		Store:      store.New(deps.Pool),
		Pub:        deps.Pub,
		Outbox:     deps.Outbox,
		SCM:        deps.SCM,
		MES:        deps.MES,
		Production: deps.Production,
		ERP:        deps.ERP,
		Finance:    deps.Finance,
		Chains:     deps.Chains,
	}
	if deps.PlatformAuth != nil {
		qc.SignatureVerifier = deps.PlatformAuth
	}
	if deps.JobsContext != nil {
		go qc.stabilityReminderLoop(deps.JobsContext, time.Hour)
	}
	admin := &Admin{Cfg: deps.Cfg, Audit: deps.Audit}

	// 027: buyer links. No bearer — the token is the credential, checked
	// against the database on every request.
	public := r.Group("/public")
	{
		public.GET("/coa/:token", qc.PublicCoA)
		public.GET("/coa/:token/pdf", qc.PublicCoAPDF)
	}

	v1 := r.Group("/api/v1")
	if deps.PlatformAuth != nil {
		v1.Use(deps.PlatformAuth.RequireAuth())
	}
	if deps.StrictRBAC {
		v1.Use(middleware.StrictRBAC())
	}
	qc.MountApprovalChains(v1)
	{
		v1.GET("/dashboard/summary", middleware.RequirePermission("qc.view_reports"), qc.DashboardSummary)
		v1.GET("/search", middleware.RequirePermission("qc.search"), qc.Search)
		v1.GET("/calendar", middleware.RequirePermission("qc.view_calendar"), qc.Calendar)
		v1.GET("/analytics/spc", middleware.RequirePermission("qc.view_analytics"), qc.SPCAnalytics)
		v1.GET("/analytics/spc/parameters", middleware.RequirePermission("qc.view_analytics"), qc.SPCParameters)
		// Phase 5: qualification to run a method (training in iag-erp + SOP read).
		v1.GET("/qualification-matrix", middleware.RequirePermission("qc.view_technicians"), qc.QualificationMatrix)
		v1.GET("/qualification-check", middleware.RequirePermission("qc.record_tests"), qc.QualificationCheckFor)
		// 026: customer CoA templates; alert routing.
		v1.GET("/coa-templates", middleware.RequirePermission("qc.view_coa"), qc.ListCoATemplates)
		v1.POST("/coa-templates", middleware.RequirePermission("qc.issue_coa"), qc.PutCoATemplate)
		v1.GET("/coa-templates/:id", middleware.RequirePermission("qc.view_coa"), qc.GetCoATemplate)
		v1.PUT("/coa-templates/:id", middleware.RequirePermission("qc.issue_coa"), qc.PutCoATemplate)
		v1.GET("/coa-templates/:id/preview", middleware.RequirePermission("qc.export_pdf"), qc.PreviewCoATemplate)
		v1.GET("/alert-routes", middleware.RequirePermission("qc.view_compliance"), qc.ListAlertRoutes)
		v1.PUT("/alert-routes/:kind", middleware.RequirePermission("qc.change_specifications"), qc.UpdateAlertRoute)
		// 025: controlled documents. Approval is a signature (POST /signatures,
		// entity document-versions, meaning approved / rejected).
		v1.GET("/documents", middleware.RequirePermission("qc.view_compliance"), qc.ListDocuments)
		v1.POST("/documents", middleware.RequirePermission("qc.change_compliance"), qc.CreateDocument)
		v1.GET("/documents/:id", middleware.RequirePermission("qc.view_compliance"), qc.GetDocument)
		v1.PATCH("/documents/:id", middleware.RequirePermission("qc.change_compliance"), qc.UpdateDocument)
		v1.POST("/documents/:id/obsolete", middleware.RequirePermission("qc.change_compliance"), qc.ObsoleteDocument)
		v1.POST("/documents/:id/versions", middleware.RequirePermission("qc.change_compliance"), qc.NewDocumentVersion)
		v1.PATCH("/documents/:id/versions/:v", middleware.RequirePermission("qc.change_compliance"), qc.UpdateDraft)
		v1.POST("/documents/:id/versions/:v/submit", middleware.RequirePermission("qc.change_compliance"), qc.SubmitForReview)
		v1.POST("/documents/:id/versions/:v/effective", middleware.RequirePermission("qc.change_compliance"), qc.MakeEffective)
		v1.POST("/documents/:id/versions/:v/acknowledge", middleware.RequirePermission("qc.view_compliance"), qc.AcknowledgeDocument)
		v1.GET("/document-acknowledgements", middleware.RequirePermission("qc.view_compliance"), qc.ListAcknowledgements)
		// 023: supplier quality — scorecards from inspections, SCARs.
		v1.GET("/supplier-scorecards", middleware.RequirePermission("qc.view_compliance"), qc.SupplierScorecards)
		v1.GET("/scars", middleware.RequirePermission("qc.view_compliance"), qc.ListSCARs)
		v1.GET("/scars/:id", middleware.RequirePermission("qc.view_compliance"), qc.GetSCAR)
		v1.POST("/scars", middleware.RequirePermission("qc.change_compliance"), qc.CreateSCAR)
		v1.PATCH("/scars/:id", middleware.RequirePermission("qc.change_compliance"), qc.UpdateSCAR)
		// 022: control-chart alarms, per-parameter rules, the quality dashboard.
		v1.GET("/analytics/quality-dashboard", middleware.RequirePermission("qc.view_reports"), qc.QualityDashboard)
		v1.GET("/spc-alerts", middleware.RequirePermission("qc.view_analytics"), qc.ListSPCAlerts)
		v1.POST("/spc-alerts/:id/acknowledge", middleware.RequirePermission("qc.record_tests"), qc.AcknowledgeSPCAlert)
		v1.GET("/spc-settings/:parameter", middleware.RequirePermission("qc.view_analytics"), qc.GetSPCSettings)
		v1.PUT("/spc-settings/:parameter", middleware.RequirePermission("qc.change_specifications"), qc.PutSPCSettings)

		// 031: the Lab app's Settings page. Read by anyone signed in.
		v1.GET("/app-settings", qc.ListAppSettings)
		v1.GET("/app-settings/:name", qc.GetAppSetting)
		v1.PUT("/app-settings/:name", middleware.RequirePermission("qc.change_specifications"), qc.PutAppSetting)

		v1.GET("/reports/day-summary", middleware.RequirePermission("qc.view_reports"), qc.DayReport)
		v1.GET("/reports/day-summary/pdf", middleware.RequirePermission("qc.export_pdf"), qc.DayReportPDF)
		v1.GET("/reports/trends", middleware.RequirePermission("qc.view_reports"), qc.TrendsReport)
		v1.GET("/reports/weekly-summary", middleware.RequirePermission("qc.view_reports"), qc.WeeklySummary)
		v1.GET("/reports/export", middleware.RequirePermission("qc.export_pdf"), qc.ExportReport)
		v1.GET("/reports/audit-pack", middleware.RequirePermission("qc.export_audit_pack"), qc.AuditPack)

		v1.GET("/batches", middleware.RequirePermission("qc.view_scm_context"), qc.ListBatches)
		// Same wildcard name as the sibling routes: gin panics at boot on
		// "/batches/:batchId/lab" next to "/batches/:businessId/pipeline".
		v1.GET("/batches/:businessId/lab", middleware.RequirePermission("qc.view_lab_summary"), qc.GetBatchLab)
		v1.GET("/batches/:businessId/pipeline", middleware.RequirePermission("qc.view_lab_summary"), qc.GetBatchPipeline)
		v1.GET("/batches/:businessId", middleware.RequirePermission("qc.view_scm_context"), qc.GetBatch)
		v1.GET("/export-lots", middleware.RequirePermission("qc.view_scm_context"), qc.ListExportLots)
		v1.GET("/export-lots/:businessId", middleware.RequirePermission("qc.view_scm_context"), qc.GetExportLot)
		v1.GET("/farmers", middleware.RequirePermission("qc.view_scm_context"), qc.ListFarmers)
		v1.GET("/farmers/:businessId", middleware.RequirePermission("qc.view_scm_context"), qc.GetFarmer)

		v1.GET("/technicians", middleware.RequirePermission("qc.view_technicians"), qc.ListTechnicians)
		v1.POST("/technicians", middleware.RequirePermission("qc.change_technicians"), qc.UpsertTechnician)
		v1.GET("/technicians/:id", middleware.RequirePermission("qc.view_technicians"), qc.GetTechnician)

		v1.GET("/physical-tests", middleware.RequirePermission("qc.view_lab_summary"), qc.ListPhysicalTests)
		v1.GET("/chemical-tests", middleware.RequirePermission("qc.view_lab_summary"), qc.ListChemicalTests)
		v1.GET("/cupping-sessions", middleware.RequirePermission("qc.view_lab_summary"), qc.ListCuppingSessions)
		v1.GET("/cupping-sessions/:id/scores", middleware.RequirePermission("qc.view_lab_summary"), qc.GetCuppingPanel)
		v1.POST("/cupping-sessions/:id/scores", middleware.RequirePermission("qc.record_tests"), qc.SaveCuppingScore)
		// 032: edit and cancel a lab trial; the trial is the session.
		v1.PATCH("/cupping-sessions/:id", middleware.RequirePermission("qc.record_tests"), qc.PatchCuppingSession)
		v1.POST("/cupping-sessions/:id/cancel", middleware.RequirePermission("qc.record_tests"), qc.CancelCuppingSession)
		v1.GET("/cupping-scores", middleware.RequirePermission("qc.view_lab_summary"), qc.ListCuppingScores)
		// 021: green grading — defects by type, screens, SCA grade, judged by specs.
		v1.GET("/green-grading-catalog", middleware.RequirePermission("qc.view_lab_summary"), qc.GreenGradingCatalog)
		v1.GET("/green-gradings", middleware.RequirePermission("qc.view_lab_summary"), qc.ListGreenGradings)
		v1.GET("/green-gradings/:id", middleware.RequirePermission("qc.view_lab_summary"), qc.GetGreenGrading)
		v1.POST("/green-gradings", middleware.RequirePermission("qc.record_tests"), qc.CreateGreenGrading)
		v1.POST("/green-gradings/:id/void", middleware.RequirePermission("qc.change_sample"), qc.VoidGreenGrading)
		// 020: cupping tables — blind sittings, CVA or 2004, scored by cup code.
		v1.GET("/cupping-tables", middleware.RequirePermission("qc.view_lab_summary"), qc.ListCuppingTables)
		v1.POST("/cupping-tables", middleware.RequirePermission("qc.record_tests"), qc.CreateCuppingTable)
		v1.GET("/cupping-tables/:id", middleware.RequirePermission("qc.view_lab_summary"), qc.GetCuppingTable)
		v1.POST("/cupping-tables/:id/close", middleware.RequirePermission(revealPermission), qc.CloseCuppingTable)
		v1.GET("/cupping-tables/:id/results", middleware.RequirePermission("qc.view_lab_summary"), qc.CuppingTableResults)
		v1.POST("/cupping-tables/:id/cups/:code/scores", middleware.RequirePermission("qc.record_tests"), qc.SaveTableCupScore)

		v1.GET("/queues/instrument", middleware.RequirePermission("qc.view_queues"), qc.InstrumentQueue)
		v1.GET("/queues/hplc", middleware.RequirePermission("qc.view_queues"), qc.HPLCQueue)
		v1.GET("/queues/cupping", middleware.RequirePermission("qc.view_queues"), qc.CuppingQueue)

		v1.GET("/external-audits", middleware.RequirePermission("qc.view_external_audits"), qc.ListExternalAudits)
		v1.POST("/external-audits", middleware.RequirePermission("qc.change_external_audits"), qc.UpsertExternalAudit)

		v1.GET("/samples", middleware.RequirePermission("qc.view_samples"), qc.ListSamples)
		// Production and Maintenance send the sample for a batch with their own
		// service login.
		v1.POST("/samples", middleware.RequireServiceOrPermission("qc.add_sample", "iag-production", "iag-mes"), qc.PostSample)
		v1.GET("/samples/:id/detail", middleware.RequirePermission("qc.view_samples"), qc.GetSampleDetail)
		v1.GET("/samples/:id/label", middleware.RequirePermission("qc.print_labels"), qc.SampleLabel)
		v1.GET("/samples/:id/cupping", middleware.RequirePermission("qc.view_samples"), qc.ListSampleCupping)
		v1.GET("/samples/:id/cupping/pdf", middleware.RequirePermission("qc.export_pdf"), qc.CuppingPDF)
		v1.GET("/samples/:id/custody", middleware.RequirePermission("qc.view_custody"), qc.ListCustodyLogs)
		v1.POST("/samples/:id/custody", middleware.RequirePermission("qc.change_custody"), qc.CreateCustodyLog)
		v1.GET("/samples/:id", middleware.RequirePermission("qc.view_samples"), qc.GetSample)
		v1.PATCH("/samples/:id", middleware.RequirePermission("qc.change_sample"), qc.PatchSample)
		v1.POST("/samples/:id/physical-tests", middleware.RequirePermission("qc.record_tests"), qc.PostPhysicalTest)
		v1.POST("/samples/:id/chemical-tests", middleware.RequirePermission("qc.record_tests"), qc.PostChemicalTest)
		v1.POST("/samples/:id/cupping", middleware.RequirePermission("qc.record_tests"), qc.PostCupping)

		v1.POST("/lab/results", middleware.RequirePermission("qc.record_tests"), qc.PostLabResult)

		// Parameterised measurements (013). /lab/results above is a six-metric
		// batch rollup, not a generic result endpoint; this is the one that can
		// record an arbitrary analyte. Recording is nested under the sample like
		// the other test routes, so it reuses the same ":id" wildcard name.
		v1.GET("/lab/measurements", middleware.RequirePermission("qc.view_lab_summary"), qc.ListLabMeasurements)
		v1.POST("/samples/:id/measurements", middleware.RequirePermission("qc.record_tests"), qc.PostLabMeasurement)

		v1.GET("/certification/pending", middleware.RequirePermission("qc.approve_certification"), qc.ListPendingCertifications)
		v1.POST("/certification/requests", middleware.RequirePermission("qc.request_certification"), qc.CreateCertificationRequest)
		v1.GET("/certification/requests/:id", middleware.RequirePermission("qc.request_certification"), qc.GetCertificationRequest)
		v1.POST("/certification/requests/:id/approve", middleware.RequirePermission("qc.approve_certification"), qc.ApproveCertification)

		v1.GET("/coa", middleware.RequirePermission("qc.view_coa"), qc.ListCoA)
		v1.GET("/coa/:coaNumber/pdf", middleware.RequirePermission("qc.export_pdf"), qc.CoAPDF)
		v1.GET("/coa/:coaNumber", middleware.RequirePermission("qc.view_coa"), qc.GetCoAByNumber)
		v1.POST("/coa", middleware.RequirePermission("qc.issue_coa"), qc.PostCoA)
		v1.GET("/coa/:coaNumber/buyer-links", middleware.RequirePermission("qc.view_coa"), qc.ListBuyerLinks)
		v1.POST("/coa/:coaNumber/buyer-links", middleware.RequirePermission("qc.issue_coa"), qc.CreateBuyerLink)
		v1.GET("/buyer-links/:id/views", middleware.RequirePermission("qc.view_coa"), qc.ListBuyerLinkViews)
		v1.POST("/buyer-links/:id/revoke", middleware.RequirePermission("qc.issue_coa"), qc.RevokeBuyerLink)

		// Lab methods and requests (010). Reuse the instrument permissions: the
		// people who keep the instrument register keep the method register.
		v1.GET("/lab/methods", middleware.RequirePermission("qc.view_instruments"), qc.ListLabMethods)
		v1.POST("/lab/methods", middleware.RequirePermission("qc.change_instruments"), qc.UpsertLabMethod)
		v1.GET("/lab/requests", middleware.RequirePermission("qc.view_samples"), qc.ListLabRequests)
		v1.POST("/lab/requests", middleware.RequirePermission("qc.add_sample"), qc.UpsertLabRequest)
		// Calibrations and stability studies (011). Each is its own top-level
		// collection so its ":id" sits in a fresh position: a second wildcard
		// NAME under /instruments (e.g. /instruments/:instrumentId/calibrations
		// beside the existing /instruments/:id) is what makes gin panic, which
		// is what TestNewRouterBuilds guards. History is read as
		// GET /calibrations?instrument=INS-26-0001.
		//
		// Permissions are reused rather than added: whoever keeps the instrument
		// register records its calibrations, and a stability study is lab work
		// planning like a lab request.
		v1.GET("/calibrations", middleware.RequirePermission("qc.view_instruments"), qc.ListCalibrations)
		v1.POST("/calibrations", middleware.RequirePermission("qc.change_instruments"), qc.CreateCalibration)
		v1.GET("/calibrations/:id", middleware.RequirePermission("qc.view_instruments"), qc.GetCalibration)
		v1.GET("/stability-studies", middleware.RequirePermission("qc.view_samples"), qc.ListStabilityStudies)
		v1.POST("/stability-studies", middleware.RequirePermission("qc.add_sample"), qc.UpsertStabilityStudy)

		// QA registers (012). Same reasoning as above: fresh top-level segments,
		// one wildcard name (":id") per position.
		//
		// Non-conformances and in-process checks reuse the compliance
		// permissions — they are the compliance officer's registers. Release
		// decisions and the hold log get the one new pair, because releasing or
		// holding a batch emits events other services act on and must be
		// grantable apart from data entry.
		v1.GET("/non-conformances", middleware.RequirePermission("qc.view_compliance"), qc.ListNonConformances)
		v1.POST("/non-conformances", middleware.RequirePermission("qc.change_compliance"), qc.UpsertNonConformance)
		v1.GET("/non-conformances/:id", middleware.RequirePermission("qc.view_compliance"), qc.GetNonConformance)
		// Deletes exist only for planning data that has not been acted on; the
		// store refuses anything else with a 409 naming the alternative. The
		// quality record — samples, tests, cupping, measurements, calibrations,
		// CoAs, custody, holds, release decisions, CAPAs, NCs — has no DELETE
		// on purpose.
		v1.DELETE("/lab/methods/:id", middleware.RequirePermission("qc.change_instruments"), qc.deleteFrom("qc_lab_methods"))
		v1.DELETE("/lab/requests/:id", middleware.RequirePermission("qc.add_sample"), qc.deleteFrom("qc_lab_requests"))
		v1.DELETE("/stability-studies/:id", middleware.RequirePermission("qc.add_sample"), qc.deleteFrom("qc_stability_studies"))
		// 024: stability timepoints, results, shelf life; AQL sampling plans.
		v1.POST("/stability-studies/:id/schedule", middleware.RequirePermission("qc.add_sample"), qc.ScheduleStabilityPulls)
		v1.GET("/stability-studies/:id/pull-points", middleware.RequirePermission("qc.view_samples"), qc.ListStabilityPulls)
		v1.POST("/stability-studies/:id/pull-points/:day/results", middleware.RequirePermission("qc.record_tests"), qc.RecordStabilityResults)
		v1.GET("/stability-studies/:id/shelf-life", middleware.RequirePermission("qc.view_samples"), qc.StabilityShelfLife)
		v1.GET("/stability-pulls/due", middleware.RequirePermission("qc.view_samples"), qc.DueStabilityPulls)
		v1.GET("/sampling-plan", middleware.RequirePermission("qc.view_samples"), qc.SamplingPlan)
		v1.DELETE("/in-process-checks/:id", middleware.RequirePermission("qc.change_compliance"), qc.deleteFrom("qc_in_process_checks"))
		v1.DELETE("/incoming-inspections/:id", middleware.RequirePermission("qc.change_compliance"), qc.deleteFrom("qc_incoming_inspections"))
		v1.GET("/incoming-inspections", middleware.RequirePermission("qc.view_compliance"), qc.ListIncomingInspections)
		v1.POST("/incoming-inspections", middleware.RequirePermission("qc.change_compliance"), qc.UpsertIncomingInspection)
		v1.GET("/in-process-checks", middleware.RequirePermission("qc.view_compliance"), qc.ListInProcessChecks)
		v1.POST("/in-process-checks", middleware.RequirePermission("qc.change_compliance"), qc.UpsertInProcessCheck)
		v1.GET("/release-decisions", middleware.RequirePermission("qc.view_release_decisions"), qc.ListReleaseDecisions)
		v1.POST("/release-decisions", middleware.RequirePermission("qc.decide_release"), qc.UpsertReleaseDecision)
		// 030: approving a finance item is the same authority as releasing a
		// batch, so it uses the same pair of permissions.
		v1.GET("/product-approvals", middleware.RequirePermission("qc.view_release_decisions"), qc.ListProductApprovals)
		v1.GET("/product-decisions", middleware.RequirePermission("qc.view_release_decisions"), qc.ListProductDecisions)
		v1.POST("/product-decisions", middleware.RequirePermission("qc.decide_release"), qc.CreateProductDecision)
		// 032: the product quality register, read from samples, release decisions,
		// hold events and product decisions; and saved product simulations.
		v1.GET("/product-quality", middleware.RequirePermission("qc.view_release_decisions"), qc.ProductQuality)
		v1.GET("/product-simulations", middleware.RequirePermission("qc.view_lab_summary"), qc.ListProductSimulations)
		v1.POST("/product-simulations", middleware.RequirePermission("qc.record_tests"), qc.CreateProductSimulation)
		v1.GET("/product-simulations/:id", middleware.RequirePermission("qc.view_lab_summary"), qc.GetProductSimulation)
		v1.PATCH("/product-simulations/:id", middleware.RequirePermission("qc.record_tests"), qc.PatchProductSimulation)
		v1.GET("/hold-events", middleware.RequirePermission("qc.view_release_decisions"), qc.ListHoldEvents)
		v1.POST("/hold-events", middleware.RequirePermission("qc.decide_release"), qc.CreateHoldEvent)
		// Specification limits (016). Changing one gets its own permission: a
		// spec decides what is automatically raised as a non-conformance and
		// held, so it must be grantable apart from recording results.
		v1.GET("/specifications", middleware.RequirePermission("qc.view_specifications"), qc.ListSpecifications)
		v1.POST("/specifications", middleware.RequirePermission("qc.change_specifications"), qc.UpsertSpecification)
		v1.GET("/specifications/:id", middleware.RequirePermission("qc.view_specifications"), qc.GetSpecification)
		// Before/after history of the quality record (017). Read-only: the log
		// is append-only in the database itself.
		v1.GET("/change-log", middleware.RequirePermission("qc.view_change_log"), qc.ListChangeLog)
		v1.GET("/change-log/pdf", middleware.RequirePermission("qc.view_change_log"), qc.ChangeLogPDF)
		// Electronic signatures (019). POST checks the register's own
		// permission in the handler; the signature token is the second factor.
		v1.GET("/signatures", middleware.RequirePermission("qc.view_change_log"), qc.ListSignatures)
		v1.POST("/signatures", qc.SignRecord)
		v1.GET("/instruments", middleware.RequirePermission("qc.view_instruments"), qc.ListInstruments)
		v1.POST("/instruments", middleware.RequirePermission("qc.change_instruments"), qc.UpsertInstrument)
		v1.POST("/instruments/sync", middleware.RequirePermission("qc.sync_instruments"), qc.SyncInstruments)
		v1.GET("/instruments/:id", middleware.RequirePermission("qc.view_instruments"), qc.GetInstrument)

		v1.GET("/compliance/logs", middleware.RequirePermission("qc.view_compliance"), qc.ListComplianceLogs)
		v1.POST("/compliance/logs", middleware.RequirePermission("qc.change_compliance"), qc.CreateComplianceLog)
		v1.GET("/compliance/capas", middleware.RequirePermission("qc.view_compliance"), qc.ListCAPAs)
		v1.POST("/compliance/capas", middleware.RequirePermission("qc.change_compliance"), qc.UpsertCAPA)

		adm := v1.Group("/admin", middleware.RequireStaff(), middleware.RequirePermission("qc.admin.read"))
		{
			adm.GET("/audit-logs", admin.ListAPIAuditLogs)
			adm.GET("/monitoring/summary", admin.MonitoringSummary)
			adm.GET("/monitoring/activity", admin.MonitoringActivity)
			adm.GET("/settings", gin.WrapF(SettingsRegistry(deps.Cfg).Handler()))
		}
	}
	return r
}
