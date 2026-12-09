package admin

import (
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// ScheduledTestHandler handles admin scheduled-test-plan management.
type ScheduledTestHandler struct {
	scheduledTestSvc *service.ScheduledTestService
}

// NewScheduledTestHandler creates a new ScheduledTestHandler.
func NewScheduledTestHandler(scheduledTestSvc *service.ScheduledTestService) *ScheduledTestHandler {
	return &ScheduledTestHandler{scheduledTestSvc: scheduledTestSvc}
}

type createScheduledTestPlanRequest struct {
	AccountID                int64      `json:"account_id"`
	AccountIDs               []int64    `json:"account_ids"`
	AccountPauseFailures     int        `json:"account_pause_failures"`
	AccountAutoResume        bool       `json:"account_auto_resume"`
	RunOnce                  bool       `json:"run_once"`
	ModelID                  string     `json:"model_id"`
	CronExpression           string     `json:"cron_expression" binding:"required"`
	Enabled                  *bool      `json:"enabled"`
	MaxResults               int        `json:"max_results"`
	AutoRecover              *bool      `json:"auto_recover"`
	QualityPrompt            *string    `json:"quality_prompt"`
	QualityExpected          *string    `json:"quality_expected"`
	QualityPriority          *bool      `json:"quality_priority"`
	QualityIsolationFailures *int       `json:"quality_isolation_failures"`
}

type updateScheduledTestPlanRequest struct {
	AccountPauseFailures     *int       `json:"account_pause_failures"`
	AccountAutoResume        *bool      `json:"account_auto_resume"`
	ModelID                  string     `json:"model_id"`
	CronExpression           string     `json:"cron_expression"`
	Enabled                  *bool      `json:"enabled"`
	MaxResults               int        `json:"max_results"`
	AutoRecover              *bool      `json:"auto_recover"`
	QualityPrompt            *string    `json:"quality_prompt"`
	QualityExpected          *string    `json:"quality_expected"`
	QualityPriority          *bool      `json:"quality_priority"`
	QualityIsolationFailures *int       `json:"quality_isolation_failures"`
}

// ListByAccount GET /admin/accounts/:id/scheduled-test-plans
func (h *ScheduledTestHandler) ListByAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid account id")
		return
	}

	plans, err := h.scheduledTestSvc.ListPlansByAccount(c.Request.Context(), accountID)
	if err != nil {
		response.InternalError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, plans)
}

// Create POST /admin/scheduled-test-plans
func (h *ScheduledTestHandler) Create(c *gin.Context) {
	var req createScheduledTestPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	plan := &service.ScheduledTestPlan{
		AccountID:            req.AccountID,
		AccountPauseFailures: req.AccountPauseFailures,
		AccountAutoResume:    req.AccountAutoResume,
		RunOnce:              req.RunOnce,
		ModelID:              req.ModelID,
		CronExpression:       req.CronExpression,
		Enabled:              true,
		MaxResults:           req.MaxResults,
	}
	if req.Enabled != nil {
		plan.Enabled = *req.Enabled
	}
	if req.AutoRecover != nil {
		plan.AutoRecover = *req.AutoRecover
	}

	applyScheduledQuality(plan, req.QualityPrompt, req.QualityExpected, req.QualityPriority, req.QualityIsolationFailures)
	if len(req.AccountIDs) > 0 {
		h.createBatch(c, req, plan)
		return
	}
	if req.AccountID <= 0 {
		response.BadRequest(c, "account_id is required")
		return
	}
	created, err := h.scheduledTestSvc.CreatePlan(c.Request.Context(), plan)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, created)
}

// Update PUT /admin/scheduled-test-plans/:id
func (h *ScheduledTestHandler) Update(c *gin.Context) {
	planID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid plan id")
		return
	}

	existing, err := h.scheduledTestSvc.GetPlan(c.Request.Context(), planID)
	if err != nil {
		response.NotFound(c, "plan not found")
		return
	}

	var req updateScheduledTestPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	if req.ModelID != "" {
		existing.ModelID = req.ModelID
	}
	if req.CronExpression != "" {
		existing.CronExpression = req.CronExpression
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if req.MaxResults > 0 {
		existing.MaxResults = req.MaxResults
	}
	if req.AutoRecover != nil {
		existing.AutoRecover = *req.AutoRecover
	}

	if req.AccountPauseFailures != nil {
		existing.AccountPauseFailures = *req.AccountPauseFailures
	}
	if req.AccountAutoResume != nil {
		existing.AccountAutoResume = *req.AccountAutoResume
	}
	applyScheduledQuality(existing, req.QualityPrompt, req.QualityExpected, req.QualityPriority, req.QualityIsolationFailures)
	updated, err := h.scheduledTestSvc.UpdatePlan(c.Request.Context(), existing)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, updated)
}

// Delete DELETE /admin/scheduled-test-plans/:id
func (h *ScheduledTestHandler) Delete(c *gin.Context) {
	planID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid plan id")
		return
	}

	if err := h.scheduledTestSvc.DeletePlan(c.Request.Context(), planID); err != nil {
		response.InternalError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "deleted"})
}

// ListResults GET /admin/scheduled-test-plans/:id/results
func (h *ScheduledTestHandler) ListResults(c *gin.Context) {
	planID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid plan id")
		return
	}

	limit := 50
	if l, err := strconv.Atoi(c.Query("limit")); err == nil && l > 0 {
		limit = l
	}

	results, err := h.scheduledTestSvc.ListResults(c.Request.Context(), planID, limit)
	if err != nil {
		response.InternalError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, results)
}

func applyScheduledQuality(plan *service.ScheduledTestPlan, prompt, expected *string, priority *bool, isolationFailures *int) {
	if prompt != nil {
		plan.QualityPrompt = *prompt
	}
	if expected != nil {
		plan.QualityExpected = *expected
	}
	if priority != nil {
		plan.QualityPriority = *priority
	}
	if isolationFailures != nil {
		plan.QualityIsolationFailures = *isolationFailures
	}
}

// createBatch persists one independent plan per distinct selected OpenAI account.
func (h *ScheduledTestHandler) createBatch(c *gin.Context, req createScheduledTestPlanRequest, template *service.ScheduledTestPlan) {
	if req.AccountID != 0 || len(req.AccountIDs) > 1000 || req.ModelID == "" {
		response.BadRequest(c, "provide 1 to 1000 account_ids, an explicit model, and no account_id")
		return
	}
	seen := make(map[int64]bool, len(req.AccountIDs))
	for _, id := range req.AccountIDs {
		if id <= 0 {
			response.BadRequest(c, "invalid account id")
			return
		}
		seen[id] = false
	}
	created := make([]*service.ScheduledTestPlan, 0, len(seen))
	failed := make([]int64, 0)
	failures := make([]gin.H, 0)
	ctx := c.Request.Context()
	for _, id := range req.AccountIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		plan := *template
		plan.AccountID = id
		err := h.scheduledTestSvc.ValidateOpenAIAccount(ctx, id)
		if err == nil {
			var saved *service.ScheduledTestPlan
			saved, err = h.scheduledTestSvc.CreatePlan(ctx, &plan)
			if err == nil {
				created = append(created, saved)
				continue
			}
		}
		failed = append(failed, id)
		failures = append(failures, gin.H{"account_id": id, "error": err.Error()})
	}
	c.JSON(http.StatusOK, gin.H{"created": len(created), "plans": created, "failed_ids": failed, "errors": failures})
}
