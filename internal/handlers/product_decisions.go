package handlers

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"iag-quality-control/backend/internal/clients"
	"iag-quality-control/backend/internal/middleware"
	"iag-quality-control/backend/internal/store"
)

// productApproval is one finance item that needs QC, with QC's last decision.
type productApproval struct {
	clients.StockItem
	Decision *store.ProductDecision `json:"decision"`
	// AwaitingFinance: QC has decided, and finance does not show it yet.
	AwaitingFinance bool `json:"awaiting_finance"`
}

// financeUnavailable answers when finance's item master cannot be used.
func (h *QC) financeUnavailable(c *gin.Context) bool {
	if h.Finance == nil || !h.Finance.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "Quality control is not connected to Finance yet, so products cannot be listed.",
			"code":  "finance_not_configured",
		})
		return true
	}
	return false
}

func respondFinanceErr(c *gin.Context, err error) {
	slog.ErrorContext(c.Request.Context(), "finance stock items", "error", err)
	c.JSON(http.StatusBadGateway, gin.H{
		"error": "Finance could not be reached. Try again in a moment.",
		"code":  "finance_unreachable",
	})
}

// mayDecideProducts tells the screen whether to offer the buttons; the POST
// route checks the permission itself.
func mayDecideProducts(c *gin.Context) bool {
	claims, ok := middleware.PlatformClaims(c)
	return ok && claims != nil && (claims.IsSuperuser || claims.IsStaff || claims.HasPermission("qc.decide_release"))
}

// ListProductApprovals answers GET /product-approvals: the finance items that
// need QC, each with QC's last decision.
func (h *QC) ListProductApprovals(c *gin.Context) {
	if h.financeUnavailable(c) {
		return
	}
	ctx := c.Request.Context()
	items, err := h.Finance.QCItems(ctx)
	if err != nil {
		respondFinanceErr(c, err)
		return
	}
	latest, err := h.Store.LatestProductDecisions(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read product decisions"})
		return
	}
	out := make([]productApproval, 0, len(items))
	for _, it := range items {
		row := productApproval{StockItem: it}
		if d, ok := latest[strings.ToLower(it.Code)]; ok {
			row.Decision = &d
			row.AwaitingFinance = d.Decision != it.QCStatus
		}
		out = append(out, row)
	}
	c.JSON(http.StatusOK, gin.H{"items": out, "total": len(out), "can_decide": mayDecideProducts(c)})
}

// ListProductDecisions answers GET /product-decisions?code=: the history.
func (h *QC) ListProductDecisions(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "200"))
	items, err := h.Store.ListProductDecisions(c.Request.Context(), c.Query("code"), limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not list product decisions"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": len(items)})
}

// CreateProductDecision answers POST /product-decisions {code, decision,
// notes}: approve or reject a product and tell finance. The item is read from
// finance first, so a decision always names a real item that needs one.
//
// Repeating a decision finance already shows is refused; repeating one finance
// does not show yet is allowed and sends it again.
func (h *QC) CreateProductDecision(c *gin.Context) {
	var body struct {
		Code     string `json:"code"`
		Decision string `json:"decision"`
		Notes    string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "body must be a JSON product decision"})
		return
	}
	code := strings.TrimSpace(body.Code)
	decision := strings.ToLower(strings.TrimSpace(body.Decision))
	if code == "" || store.ProductEventType(decision) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "code is required, and decision must be approved or rejected"})
		return
	}
	if decision == store.ProductRejected && strings.TrimSpace(body.Notes) == "" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "Say why the product is rejected.", "code": "reason_required"})
		return
	}
	// With no broker the relay does not run and finance would never hear of
	// the decision. Refuse it instead of recording an approval that does nothing.
	if h.Pub == nil || !h.Pub.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "Decisions cannot be sent to Finance right now, so nothing was saved.",
			"code":  "events_unavailable",
		})
		return
	}
	actor := actorOf(c)
	if actor == "" {
		c.JSON(http.StatusForbidden, gin.H{"error": "a product decision needs a signed-in person"})
		return
	}
	if h.financeUnavailable(c) {
		return
	}
	ctx := c.Request.Context()
	item, err := h.Finance.StockItem(ctx, code)
	if err != nil {
		respondFinanceErr(c, err)
		return
	}
	switch {
	case item == nil:
		c.JSON(http.StatusNotFound, gin.H{"error": "Finance has no item with that code."})
		return
	case !item.QCRequired:
		c.JSON(http.StatusConflict, gin.H{"error": "This item does not need QC approval.", "code": "qc_not_required"})
		return
	case item.Status == "retired":
		c.JSON(http.StatusConflict, gin.H{"error": "This item is retired in Finance.", "code": "item_retired"})
		return
	case item.QCStatus == decision:
		c.JSON(http.StatusConflict, gin.H{"error": "This item is already " + decision + ".", "code": "already_decided"})
		return
	}
	saved, err := h.Store.RecordProductDecision(ctx, store.ProductDecision{
		ProductCode: item.Code, ProductName: item.Name,
		Decision: decision, Notes: body.Notes, DecidedBy: actor,
	})
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "record product decision", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save the product decision"})
		return
	}
	c.JSON(http.StatusOK, productApproval{StockItem: *item, Decision: &saved, AwaitingFinance: true})
}
