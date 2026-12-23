package handlers

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/alvor-technologies/iag-platform-go/approvalchain"

	"iag-quality-control/backend/internal/events"
	"iag-quality-control/backend/internal/middleware"
	"iag-quality-control/backend/internal/store"
)

func (h *QC) CreateCertificationRequest(c *gin.Context) {
	var body struct {
		BatchBusinessID string `json:"batch_business_id" binding:"required"`
		LotBusinessID   string `json:"lot_business_id"`
		CoaNumber       string `json:"coa_number"`
		DocumentRef     string `json:"document_ref"`
		Notes           string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.validateBatch(c.Request.Context(), body.BatchBusinessID); err != nil {
		if respondStoreErr(c, err) {
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "scm validation failed"})
		return
	}
	if body.LotBusinessID != "" {
		if err := h.validateExportLot(c.Request.Context(), body.LotBusinessID); err != nil {
			if respondStoreErr(c, err) {
				return
			}
			c.JSON(http.StatusBadGateway, gin.H{"error": "scm validation failed"})
			return
		}
	}
	chainKey, firstStage, err := h.certificationStart(c)
	if chainDenied(c, err, "starts a certification") {
		return
	}
	req, err := h.Store.CreateCertificationRequest(c.Request.Context(), store.CreateCertificationInput{
		ChainKey:        chainKey,
		InitialStage:    firstStage,
		BatchBusinessID: body.BatchBusinessID,
		LotBusinessID:   body.LotBusinessID,
		CoaNumber:       body.CoaNumber,
		DocumentRef:     body.DocumentRef,
		RequestedBy:     middleware.ActorLabel(c),
		Notes:           body.Notes,
	})
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create certification request"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"request": req})
}

func (h *QC) ListPendingCertifications(c *gin.Context) {
	items, err := h.Store.ListPendingCertifications(c.Request.Context(), 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not list certifications"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": len(items)})
}

func (h *QC) GetCertificationRequest(c *gin.Context) {
	req, err := h.Store.GetCertificationRequest(c.Request.Context(), c.Param("id"))
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load certification"})
		return
	}
	c.JSON(http.StatusOK, req)
}

func (h *QC) ApproveCertification(c *gin.Context) {
	var body struct {
		Decision string `json:"decision" binding:"required"`
		Notes    string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// Each certification stage — QC review, ops approval, CEO sign-off — is a
	// signed act (019); the last one issues the CoA.
	signer, err := h.signerFrom(c)
	if respondSignatureErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not check the signature"})
		return
	}
	in := store.ApproveCertificationInput{
		RequestBusinessID: c.Param("id"),
		Approver:          signer.Email,
		Decision:          body.Decision,
		Notes:             body.Notes,
	}
	if h.Chains != nil {
		// The caller must hold the desk this stage is, on the chain version
		// the request began on. A request that is not pending or does not
		// exist is left to the store to report, as before.
		cur, err := h.Store.GetCertificationRequest(c.Request.Context(), c.Param("id"))
		if err == nil && cur.Status == "pending" {
			next, err := h.certificationStep(c, cur, signer.Email)
			if errors.Is(err, approvalchain.ErrWrongDesk) {
				c.JSON(http.StatusConflict, gin.H{"error": "this request is on a stage its approval chain no longer has"})
				return
			}
			if chainDenied(c, err, "approves this certification stage") {
				return
			}
			in.ExpectStage, in.NextStage = cur.Stage, next
		}
	}
	req, coa, issued, err := h.Store.ApproveCertificationStage(c.Request.Context(), in)
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "approval failed"})
		return
	}
	meaning := "approved"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(body.Decision)), "reject") {
		meaning = "rejected"
	}
	reason := strings.TrimSpace(body.Notes)
	if reason == "" {
		reason = "Certification stage " + meaning
	}
	if _, err := h.Store.SignRecord(c.Request.Context(), store.SignInput{
		Entity: "certification-requests", BusinessID: c.Param("id"), Meaning: meaning, Reason: reason, Signer: signer,
	}); err != nil {
		log.Printf("quality-control: certification %s %s but not signed: %v", c.Param("id"), meaning, err)
	}
	resp := gin.H{"request": req}
	if issued {
		data := map[string]any{
			"lot_business_id":   coa.LotBusinessID,
			"coa_number":        coa.CoaNumber,
			"document_ref":      coa.DocumentRef,
			"batch_business_id": coa.BatchBusinessID,
		}
		if err := h.publish(c.Request.Context(), "qc.coa.issued", data); err != nil {
			if errors.Is(err, events.ErrDisabled) {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "kafka unavailable", "request": req, "coa": coa})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "kafka publish failed"})
			return
		}
		resp["coa"] = coa
		resp["event_type"] = "qc.coa.issued"
	}
	// Certification is decided stage by stage: issuing the CoA is the terminal
	// approval, anything else advanced the request to the next reviewer.
	// Certification requests name their approver, not an addressable requester,
	// so this goes to the quality desk.
	if issued {
		h.notifyAlert(c.Request.Context(), "certification", "approval.decision",
			"Certification approved: "+req.BusinessID,
			"Certification request "+req.BusinessID+" was approved and CoA "+coa.CoaNumber+" issued.")
	} else {
		h.notifyAlert(c.Request.Context(), "certification", "approval.pending",
			"Certification awaiting approval: "+req.BusinessID,
			"Certification request "+req.BusinessID+" was advanced by "+middleware.ActorLabel(c)+
				" and is awaiting the next approval stage.")
	}
	c.JSON(http.StatusOK, resp)
}
