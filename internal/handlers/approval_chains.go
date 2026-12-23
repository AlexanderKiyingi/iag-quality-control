package handlers

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/alvor-technologies/iag-platform-go/approvalchain"
	"github.com/alvor-technologies/iag-platform-go/approvalchain/chainhttp"
	"iag-quality-control/backend/internal/approvals"
	"iag-quality-control/backend/internal/middleware"
	"iag-quality-control/backend/internal/store"
)

// Permissions of the stored approval chains (APPROVAL_CHAINS_FROM_DB).
const (
	// PermManageApprovalChains edits quality control's chains.
	PermManageApprovalChains = "qc.manage_approval_chains"
	// PermConfirmMoneyApprovalChains confirms a change to a chain that moves
	// money. None of QC's chains does; the admin routes still ask.
	PermConfirmMoneyApprovalChains = "finance.confirm_money_approval_chains"
)

// MountApprovalChains serves the stored chains under /api/v1: read routes to
// any signed-in user, admin routes to PermManageApprovalChains.
func (h *QC) MountApprovalChains(v1 *gin.RouterGroup) {
	if h.Chains == nil {
		return
	}
	hs := &chainhttp.Handlers{
		Store: h.Chains,
		ActorID: func(c *gin.Context) string {
			if cl, ok := middleware.PlatformClaims(c); ok && cl != nil {
				return strings.TrimSpace(cl.Email)
			}
			return ""
		},
		MayConfirmMoney: func(c *gin.Context) bool { return callerHasPerm(c, PermConfirmMoneyApprovalChains) },
	}
	hs.MountRead(v1)
	hs.MountAdmin(v1.Group("", middleware.RequirePermission(PermManageApprovalChains)))
}

// callerHasPerm mirrors middleware.RequirePermission for a code asked inline.
func callerHasPerm(c *gin.Context, code string) bool {
	claims, ok := middleware.PlatformClaims(c)
	if !ok || claims == nil {
		return false
	}
	return claims.IsSuperuser || claims.IsStaff || claims.HasPermission(code)
}

// chainActor is the caller as the engine sees them. With no claims at all
// (auth not configured, as in local runs) nothing is narrowed, as elsewhere.
func chainActor(c *gin.Context, id string) approvalchain.Actor {
	claims, ok := middleware.PlatformClaims(c)
	if !ok || claims == nil {
		return approvalchain.Actor{ID: id, Admin: true}
	}
	if strings.TrimSpace(id) == "" {
		id = claims.Email
	}
	return approvalchain.Actor{
		ID:      strings.TrimSpace(id),
		Roles:   []string{"authenticated"},
		Groups:  claims.Groups,
		Admin:   claims.IsSuperuser,
		HasPerm: func(code string) bool { return callerHasPerm(c, code) },
	}
}

func chainDenied(c *gin.Context, err error, what string) bool {
	if err == nil {
		return false
	}
	if approvals.IsDenied(err) {
		c.JSON(http.StatusForbidden, gin.H{"error": "you do not hold the desk that " + what})
		return true
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": "approval chain unavailable"})
	return true
}

// certificationStart is the chain version and first stage a new certification
// request takes. Blank values (switch off) keep the built-in start.
func (h *QC) certificationStart(c *gin.Context) (chainKey, stage string, err error) {
	if h.Chains == nil {
		return "", "", nil
	}
	eng, err := h.Chains.Engine(c.Request.Context())
	if err != nil {
		return "", "", err
	}
	chainKey, err = h.Chains.Pin(c.Request.Context(), approvals.ChainCertification)
	if err != nil {
		return "", "", err
	}
	ch, ok := eng.Registry().Get(chainKey)
	if !ok {
		return "", "", approvalchain.ErrUnknownChain
	}
	engaged := ch.Engaged(approvalchain.Options{})
	if len(engaged) == 0 {
		return "", "", approvalchain.ErrNoEngagedDesks
	}
	return chainKey, string(engaged[0].Key), nil
}

// certificationStep checks that the caller holds the desk the request sits
// on, and says which stage an approval moves it to. A request keeps the chain
// version it began on; one that began before chains were stored follows the
// active chain.
func (h *QC) certificationStep(c *gin.Context, req store.CertificationRequest, actorID string) (next string, err error) {
	ctx := c.Request.Context()
	key, err := h.Store.CertificationChainKey(ctx, req.BusinessID)
	if err != nil {
		return "", err
	}
	if key == "" {
		if key, err = h.Chains.Pin(ctx, approvals.ChainCertification); err != nil {
			return "", err
		}
	}
	eng, err := h.Chains.Engine(ctx)
	if err != nil {
		return "", err
	}
	ch, ok := eng.Registry().Get(key)
	if !ok {
		return "", approvalchain.ErrUnknownChain
	}
	engaged := ch.Engaged(approvalchain.Options{})
	idx := -1
	for i, d := range engaged {
		if string(d.Key) == req.Stage {
			idx = i
		}
	}
	if idx < 0 {
		return "", approvalchain.ErrWrongDesk
	}
	// Earlier approvals on this request, so a chain set to refuse a repeat
	// approver can tell who has already signed.
	var history []approvalchain.Step
	for _, a := range req.Approvals {
		if !strings.EqualFold(a.Decision, "approved") {
			continue
		}
		at := time.Time{}
		if a.DecidedAt != nil {
			at = *a.DecidedAt
		}
		history = append(history, approvalchain.Step{Desk: approvalchain.DeskKey(a.Stage), Action: approvalchain.ActionAdvance, Actor: a.Approver, At: at})
	}
	state := approvalchain.State{
		ChainKey: key, Status: approvalchain.StatusInFlight, Desk: engaged[idx].Key, StageIndex: idx,
		Requester: req.RequestedBy, History: history,
	}
	out, err := eng.Advance(state, chainActor(c, actorID), "")
	if err != nil {
		return "", err
	}
	if out.Status == approvalchain.StatusApproved {
		return approvals.TerminalStage, nil
	}
	return string(out.Desk), nil
}

// releaseApprovalDenied runs the release chain for signing a release decision
// as approved. True means it answered.
func (h *QC) releaseApprovalDenied(c *gin.Context) bool {
	if h.Chains == nil {
		return false
	}
	_, err := approvals.Decide(c.Request.Context(), h.Chains, approvals.ChainRelease, chainActor(c, ""), approvalchain.Options{}, "")
	return chainDenied(c, err, "approves release decisions")
}
