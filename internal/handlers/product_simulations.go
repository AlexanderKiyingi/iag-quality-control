package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"iag-quality-control/backend/internal/store"
)

// simulationBody is what a save may carry. Pointers tell "not sent" from
// "sent blank", so an edit of the notes cannot blank the result.
type simulationBody struct {
	Name     *string        `json:"name"`
	Product  *string        `json:"product"`
	Scenario *string        `json:"scenario"`
	Inputs   map[string]any `json:"inputs"`
	Result   map[string]any `json:"result"`
	Score    *float64       `json:"score"`
	Notes    *string        `json:"notes"`
	Status   *string        `json:"status"`
}

func (b simulationBody) input(c *gin.Context) store.SimulationInput {
	return store.SimulationInput{Name: b.Name, Product: b.Product, Scenario: b.Scenario, Inputs: b.Inputs,
		Result: b.Result, Score: b.Score, Notes: b.Notes, Status: b.Status, Actor: actorOf(c)}
}

// ListProductSimulations answers GET /product-simulations?q=&status=.
func (h *QC) ListProductSimulations(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "200"))
	items, err := h.Store.ListProductSimulations(c.Request.Context(), c.Query("q"), c.Query("status"), limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not list simulations"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": len(items)})
}

func (h *QC) GetProductSimulation(c *gin.Context) {
	item, err := h.Store.GetProductSimulation(c.Request.Context(), c.Param("id"))
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read the simulation"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"simulation": item})
}

func (h *QC) CreateProductSimulation(c *gin.Context) {
	var body simulationBody
	if err := bindJSONCoerced(c, &body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	item, err := h.Store.CreateProductSimulation(c.Request.Context(), body.input(c))
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save the simulation"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"simulation": item})
}

func (h *QC) PatchProductSimulation(c *gin.Context) {
	var body simulationBody
	if err := bindJSONCoerced(c, &body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	item, err := h.Store.PatchProductSimulation(c.Request.Context(), c.Param("id"), body.input(c))
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save the simulation"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"simulation": item})
}

// ProductQuality answers GET /product-quality: every batch QC has a record of,
// with where it stands, plus QC's latest decision on each product.
func (h *QC) ProductQuality(c *gin.Context) {
	out, err := h.Store.ProductQuality(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read product quality"})
		return
	}
	c.JSON(http.StatusOK, out)
}

// PatchCuppingSession answers PATCH /cupping-sessions/:id: edit a lab trial.
// Only what is sent changes; the change log keeps what it was.
func (h *QC) PatchCuppingSession(c *gin.Context) {
	var body struct {
		Scorers    *[]string      `json:"scorers"`
		Notes      *string        `json:"notes"`
		Fragrance  *float64       `json:"fragrance"`
		Flavor     *float64       `json:"flavor"`
		Aftertaste *float64       `json:"aftertaste"`
		Acidity    *float64       `json:"acidity"`
		Body       *float64       `json:"body"`
		Balance    *float64       `json:"balance"`
		Uniformity *float64       `json:"uniformity"`
		CleanCup   *float64       `json:"cleancup"`
		Sweetness  *float64       `json:"sweetness"`
		Overall    *float64       `json:"overall"`
		DefectCat1 *int           `json:"defect_cat1"`
		DefectCat2 *int           `json:"defect_cat2"`
		Attrs      map[string]any `json:"attrs"`
	}
	if err := bindJSONCoerced(c, &body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	item, err := h.Store.UpdateCuppingSession(c.Request.Context(), c.Param("id"), store.CuppingEdit{
		Scorers: body.Scorers, Notes: body.Notes, Fragrance: body.Fragrance, Flavor: body.Flavor,
		Aftertaste: body.Aftertaste, Acidity: body.Acidity, Body: body.Body, Balance: body.Balance,
		Uniformity: body.Uniformity, CleanCup: body.CleanCup, Sweetness: body.Sweetness, Overall: body.Overall,
		DefectCat1: body.DefectCat1, DefectCat2: body.DefectCat2, Attrs: body.Attrs, Actor: actorOf(c),
	})
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save the trial"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"session": item})
}

// CancelCuppingSession answers POST /cupping-sessions/:id/cancel {reason}.
func (h *QC) CancelCuppingSession(c *gin.Context) {
	var body struct {
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	item, err := h.Store.CancelCuppingSession(c.Request.Context(), c.Param("id"), body.Reason, actorOf(c))
	if respondStoreErr(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not cancel the trial"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"session": item})
}
