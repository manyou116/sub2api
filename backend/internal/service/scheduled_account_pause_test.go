//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScheduledAccountPausePolicyValidation(t *testing.T) {
	plan := &ScheduledTestPlan{ModelID: "gpt-5.2", AccountPauseFailures: 1, RunOnce: true}
	require.NoError(t, validateScheduledQuality(plan))
	plan.AccountAutoResume = true
	require.Error(t, validateScheduledQuality(plan))
	plan.RunOnce = false
	require.NoError(t, validateScheduledQuality(plan))
	plan.AccountPauseFailures = 9
	require.Error(t, validateScheduledQuality(plan))
	plan.AccountPauseFailures = 3
	plan.MaxResults = 2
	require.Error(t, validateScheduledQuality(plan))
}

func TestScheduledAccountTestPassed(t *testing.T) {
	plain := &ScheduledTestPlan{}
	quality := &ScheduledTestPlan{QualityExpected: "391"}
	require.True(t, scheduledAccountTestPassed(plain, &ScheduledTestResult{Status: "success", ResponseText: "hello"}))
	require.False(t, scheduledAccountTestPassed(plain, &ScheduledTestResult{Status: "success", ResponseText: " \n "}))
	require.False(t, scheduledAccountTestPassed(plain, &ScheduledTestResult{Status: "failed", ResponseText: "hello"}))
	require.False(t, scheduledAccountTestPassed(plain, &ScheduledTestResult{Status: "skipped"}))
	require.True(t, scheduledAccountTestPassed(quality, &ScheduledTestResult{Status: "success", ResponseText: "391", QualityVerdict: "pass"}))
	require.False(t, scheduledAccountTestPassed(quality, &ScheduledTestResult{Status: "success", ResponseText: "392", QualityVerdict: "fail"}))
}
