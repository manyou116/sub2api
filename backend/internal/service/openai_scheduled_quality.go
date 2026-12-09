package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

func validateScheduledQuality(plan *ScheduledTestPlan) error {
	if plan.AccountPauseFailures > 0 || plan.RunOnce {
		plan.ModelID = strings.TrimSpace(plan.ModelID)
	}
	plan.QualityPrompt = strings.TrimSpace(plan.QualityPrompt)
	plan.QualityExpected = strings.TrimSpace(plan.QualityExpected)
	if (plan.QualityPrompt == "") != (plan.QualityExpected == "") ||
		len(plan.QualityPrompt) > 4096 || len(plan.QualityExpected) > 2048 ||
		((plan.QualityPriority || plan.QualityIsolationFailures > 0) && plan.QualityExpected == "") {
		return fmt.Errorf("quality testing requires a question and expected answer within the size limits")
	}
	if plan.QualityIsolationFailures < 0 || plan.QualityIsolationFailures > 8 {
		return fmt.Errorf("quality isolation requires 0 to 8 consecutive failed results")
	}
	if plan.AccountPauseFailures < 0 || plan.AccountPauseFailures > 8 ||
		(plan.MaxResults > 0 && plan.MaxResults < plan.AccountPauseFailures) ||
		(plan.RunOnce && plan.AccountPauseFailures > 1) {
		return fmt.Errorf("account pause requires 0 to 8 consecutive failures and sufficient retained results; one-time tests allow at most one")
	}
	if plan.AccountAutoResume && (plan.AccountPauseFailures == 0 || plan.RunOnce) {
		return fmt.Errorf("account auto-resume requires a recurring account-pause plan")
	}
	if (plan.AccountPauseFailures > 0 || plan.RunOnce) && strings.TrimSpace(plan.ModelID) == "" {
		return fmt.Errorf("account health testing requires an explicit text model")
	}
	return nil
}

func scheduledQualityVerdict(expected string, result *ScheduledTestResult) string {
	if expected == "" || result.Status != "success" || strings.TrimSpace(result.ResponseText) == "" {
		return ""
	}
	if strings.TrimSpace(result.ResponseText) == expected {
		return "pass"
	}
	return "fail"
}

type OpenAIQualitySample struct {
	AccountID int64
	Model     string
	Passed    int
	Total     int
	Isolated  bool
}

type scheduledOpenAIQualityReader interface {
	RecentOpenAIQualitySamples(context.Context, time.Time) ([]OpenAIQualitySample, error)
}

type scheduledQualityKey struct {
	id    int64
	model string
}

type scheduledQualityScoresSnapshot struct {
	scores    map[scheduledQualityKey]float64
	blocked   map[string][]int64
	expiresAt time.Time
}

type scheduledOpenAIQualityCache struct {
	value atomic.Pointer[scheduledQualityScoresSnapshot]
	load  sync.Mutex
}

func (s *OpenAIGatewayService) scheduledQualityScores(ctx context.Context, candidates []openAIAccountCandidateScore, model string) map[int64]float64 {
	snapshot := s.scheduledQualitySnapshot(ctx, model)
	if snapshot == nil || len(snapshot.scores) == 0 {
		return nil
	}
	result := make(map[int64]float64)
	for _, candidate := range candidates {
		key := scheduledQualityKey{candidate.account.ID, model}
		if score, present := snapshot.scores[key]; present {
			result[key.id] = score
		}
	}
	return result
}

func (s *OpenAIGatewayService) scheduledQualitySnapshot(ctx context.Context, model string) *scheduledQualityScoresSnapshot {
	repo, ok := s.accountRepo.(scheduledOpenAIQualityReader)
	if !ok || model == "" {
		return nil
	}
	snapshot := s.scheduledQuality.value.Load()
	if snapshot == nil || time.Now().After(snapshot.expiresAt) {
		if s.scheduledQuality.load.TryLock() {
			snapshot = s.loadScheduledQuality(ctx, repo)
			s.scheduledQuality.load.Unlock()
		}
	}
	if snapshot == nil || time.Now().After(snapshot.expiresAt) {
		return nil
	}
	return snapshot
}

func (s *OpenAIGatewayService) excludeQualityIsolatedAccounts(ctx context.Context, model string, excluded map[int64]struct{}) map[int64]struct{} {
	snapshot := s.scheduledQualitySnapshot(ctx, model)
	if snapshot == nil || len(snapshot.blocked[model]) == 0 {
		return excluded
	}
	next := make(map[int64]struct{}, len(excluded)+len(snapshot.blocked[model]))
	for id := range excluded {
		next[id] = struct{}{}
	}
	for _, id := range snapshot.blocked[model] {
		next[id] = struct{}{}
	}
	return next
}

func (s *OpenAIGatewayService) loadScheduledQuality(ctx context.Context, reader scheduledOpenAIQualityReader) *scheduledQualityScoresSnapshot {
	lookup, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	now := time.Now()
	snapshot := &scheduledQualityScoresSnapshot{expiresAt: now.Add(30 * time.Second)}
	samples, err := reader.RecentOpenAIQualitySamples(lookup, now.Add(-24*time.Hour))
	if err == nil {
		snapshot.scores = make(map[scheduledQualityKey]float64, len(samples))
		snapshot.blocked = make(map[string][]int64)
		for _, sample := range samples {
			if sample.Isolated {
				snapshot.blocked[sample.Model] = append(snapshot.blocked[sample.Model], sample.AccountID)
			}
			if sample.Total >= 3 {
				// A small additive score preserves hard eligibility and capacity checks.
				snapshot.scores[scheduledQualityKey{sample.AccountID, sample.Model}] = 2*float64(sample.Passed)/float64(sample.Total) - 1
			}
		}
	} else {
		snapshot.expiresAt = now.Add(5 * time.Second)
	}
	s.scheduledQuality.value.Store(snapshot)
	return snapshot
}

type qualityPlanClaimer interface {
	ClaimQualityPlan(context.Context, int64, int64, time.Time, time.Time) (bool, error)
	FinishQualityPlan(context.Context, int64, int64, time.Time, time.Time) error
}

func (s *ScheduledTestRunnerService) runQualityPlan(ctx context.Context, plan *ScheduledTestPlan) {
	claims, ok := s.planRepo.(qualityPlanClaimer)
	if !ok || plan.NextRunAt == nil {
		return
	}
	next, err := computeNextRun(plan.CronExpression, time.Now())
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "quality plan %d schedule: %v", plan.ID, err)
		return
	}
	managed := plan.AccountPauseFailures > 0 || plan.RunOnce
	if managed {
		// Exhaustion of the shared scan budget is not an account failure.
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 100*time.Second {
			return
		}
		if plan.RunOnce {
			// A crash can retry the one-time probe after its lease expires.
			next = time.Now().Add(6 * time.Minute)
		}
	}
	claimed, err := claims.ClaimQualityPlan(ctx, plan.ID, plan.QualityRevision, *plan.NextRunAt, next)
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "quality plan %d claim: %v", plan.ID, err)
		return
	}
	if !claimed {
		return
	}
	var result *ScheduledTestResult
	if managed {
		account, lookupErr := s.accountTestSvc.accountRepo.GetByID(ctx, plan.AccountID)
		if lookupErr != nil {
			logger.LegacyPrintf("service.scheduled_test_runner", "account health plan %d lookup: %v", plan.ID, lookupErr)
			return
		}
		if !validScheduledAccountProbe(account, plan.ModelID) {
			now := time.Now()
			result = &ScheduledTestResult{Status: "skipped", ErrorMessage: "Configured account or text model is not eligible; scheduling was not changed", StartedAt: now, FinishedAt: now}
		} else {
			probeCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
			result, err = s.accountTestSvc.runTestBackgroundWithPrompt(probeCtx, plan.AccountID, plan.ModelID, plan.QualityPrompt)
			cancel()
		}
	} else {
		result, err = s.accountTestSvc.runTestBackgroundWithPrompt(ctx, plan.AccountID, plan.ModelID, plan.QualityPrompt)
	}
	if err != nil || ctx.Err() != nil || result == nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "quality plan %d probe incomplete: %v", plan.ID, err)
		return
	}
	if managed && result.Status == "success" && strings.TrimSpace(result.ResponseText) == "" {
		result.Status = "failed"
		result.ErrorMessage = "Test returned no text"
	}
	result.QualityRevision = plan.QualityRevision
	result.QualityVerdict = scheduledQualityVerdict(plan.QualityExpected, result)
	if err = s.scheduledSvc.SaveResult(ctx, plan.ID, plan.MaxResults, result); err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "quality plan %d persist result: %v", plan.ID, err)
		return
	}
	passed := scheduledAccountTestPassed(plan, result)
	if plan.AutoRecover && passed {
		current, lookupErr := s.planRepo.GetByID(ctx, plan.ID)
		if lookupErr == nil && current != nil && current.Enabled && current.AutoRecover && current.QualityRevision == plan.QualityRevision {
			s.tryRecoverAccount(ctx, plan.AccountID, plan.ID)
		}
	}
	if plan.AccountPauseFailures > 0 && result.Status != "skipped" {
		policy, ok := s.accountTestSvc.accountRepo.(scheduledAccountPauseWriter)
		if !ok {
			logger.LegacyPrintf("service.scheduled_test_runner", "account health plan %d: pause writer unavailable", plan.ID)
			return
		}
		if err = policy.ApplyScheduledAccountPause(ctx, plan.ID, plan.QualityRevision, next, passed); err != nil {
			logger.LegacyPrintf("service.scheduled_test_runner", "account health plan %d pause policy: %v", plan.ID, err)
			return
		}
	}
	if err = claims.FinishQualityPlan(ctx, plan.ID, plan.QualityRevision, next, result.FinishedAt); err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "quality plan %d finish: %v", plan.ID, err)
	}
}

type scheduledAccountPauseWriter interface {
	ApplyScheduledAccountPause(context.Context, int64, int64, time.Time, bool) error
}

func validScheduledAccountProbe(account *Account, model string) bool {
	return account != nil && account.IsOpenAI() && !account.IsBPSShadow() && !account.IsImageShadow() &&
		account.IsModelSupported(model) && !isOpenAIImageModel(model) && !isOpenAIImageModel(account.GetMappedModel(model))
}

func scheduledAccountTestPassed(plan *ScheduledTestPlan, result *ScheduledTestResult) bool {
	return result.Status == "success" && strings.TrimSpace(result.ResponseText) != "" &&
		(plan.QualityExpected == "" || result.QualityVerdict == "pass")
}
