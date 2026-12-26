package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"iag-quality-control/backend/internal/store"
)

// The Lab app's settings (031). Answers keep the shape the app already reads
// ({ok, data, revision}), so its routes only forward. Anyone signed in reads
// them; they shape the screens and documents everybody uses.

func (h *QC) ListAppSettings(c *gin.Context) {
	items, err := h.Store.ListAppSettings(c.Request.Context())
	if err != nil {
		log.Printf("quality-control: list app settings: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read the settings"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "data": items})
}

// GetAppSetting is one setting; one never saved answers data null.
func (h *QC) GetAppSetting(c *gin.Context) {
	item, err := h.Store.GetAppSetting(c.Request.Context(), c.Param("name"))
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		log.Printf("quality-control: get app setting: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read the setting"})
		return
	}
	c.JSON(http.StatusOK, settingBody(item))
}

// PutAppSetting saves {value, expectedRevision?}. A stale revision answers 409
// REVISION_CONFLICT with the setting as it now stands.
func (h *QC) PutAppSetting(c *gin.Context) {
	// The value twice over leaves room for the envelope and escaping.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*store.MaxAppSettingBytes)
	var body struct {
		Value            json.RawMessage `json:"value"`
		ExpectedRevision string          `json:"expectedRevision"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	item, err := h.Store.PutAppSetting(c.Request.Context(), c.Param("name"), body.Value, body.ExpectedRevision, actorOf(c))
	if errors.Is(err, store.ErrRevisionConflict) {
		out := settingBody(item)
		out["ok"], out["code"] = false, "REVISION_CONFLICT"
		out["error"] = "someone else changed this setting; it now shows their version"
		c.JSON(http.StatusConflict, out)
		return
	}
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		log.Printf("quality-control: save app setting: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save the setting"})
		return
	}
	c.JSON(http.StatusOK, settingBody(item))
}

func settingBody(s store.AppSetting) gin.H {
	var data any
	if len(s.Value) > 0 {
		data = s.Value
	}
	return gin.H{"ok": true, "data": data, "revision": s.RevisionText()}
}
