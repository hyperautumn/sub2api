package service

import (
	"context"
	"errors"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

// The version selection records the administrator's expected official CLI version.
// The Messages gateway never uses it to generate client identity fields.
type ClaudeCodeVersionObservation struct {
	Version     string    `json:"version"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
	SampleDay   string    `json:"sample_day"`
	SampleCount int       `json:"sample_count"`
	KeyCount    int       `json:"key_count"`
}

func (s *adminServiceImpl) ListClaudeCodeVersions(ctx context.Context) ([]ClaudeCodeVersionObservation, error) {
	catalogue, ok := s.groupRepo.(interface {
		ListClaudeCodeVersions(context.Context) ([]ClaudeCodeVersionObservation, error)
	})
	if !ok {
		return nil, errors.New("Claude Code version catalogue unavailable")
	}
	return catalogue.ListClaudeCodeVersions(ctx)
}

func (s *adminServiceImpl) validateClaudeGroupOptions(ctx context.Context, platform string, enabled bool, version, previous string) error {
	if platform != PlatformAnthropic && (enabled || version != "") {
		return infraerrors.BadRequest("INVALID_CLAUDE_GROUP", "Claude subagent and CLI options require an Anthropic group")
	}
	if version == "" || version == previous {
		return nil
	}
	versions, err := s.ListClaudeCodeVersions(ctx)
	if err != nil {
		return err
	}
	for _, candidate := range versions {
		if version == candidate.Version {
			return nil
		}
	}
	return infraerrors.BadRequest("UNKNOWN_CLAUDE_CODE_VERSION", "Select a Claude Code version from the observed catalogue")
}

type claudeCodeDailySampler interface {
	SampleClaudeCodeVersions(context.Context, time.Time, time.Time) error
}

var claudeSampleZone = time.FixedZone("Asia/Singapore", 8*3600)

func claudeSamplePeriod(now time.Time) (start, end time.Time) {
	// Today's 01:00 SGT unlocks the day that just ended.
	due := now.In(claudeSampleZone).Add(-time.Hour)
	end = time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, claudeSampleZone)
	return end.AddDate(0, 0, -1), end
}

func (s *DashboardAggregationService) runClaudeCodeSample() {
	repo, ok := s.repo.(claudeCodeDailySampler)
	if !ok {
		return
	}
	start, end := claudeSamplePeriod(time.Now())
	if s.lastClaudeSampleDay.Load() == start.Unix() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	release, acquired := tryAcquireSingletonLeaderLock(ctx, s.lockCache, s.db, "claude:version-sample:leader", s.instanceID, 3*time.Minute)
	if !acquired {
		return
	}
	defer release()
	if err := repo.SampleClaudeCodeVersions(ctx, start, end); err != nil {
		logger.LegacyPrintf("service.claude_version_sample", "sample %s failed: %v", start.Format(time.DateOnly), err)
		return
	}
	s.lastClaudeSampleDay.Store(start.Unix())
}
