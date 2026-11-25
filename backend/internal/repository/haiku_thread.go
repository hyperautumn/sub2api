package repository

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

// A message ID is meaningful only for the issuing customer key and group.
func haikuThreadKey(groupID, keyID int64, messageID string) string {
	return fmt.Sprintf("haiku_thread:%d:%d:%x", groupID, keyID, sha256.Sum256([]byte(messageID)))
}

func (c *gatewayCache) GetHaikuThread(ctx context.Context, groupID, keyID int64, messageID string) (service.HaikuThreadBinding, error) {
	var binding service.HaikuThreadBinding
	data, err := c.rdb.Get(ctx, haikuThreadKey(groupID, keyID, messageID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return binding, service.ErrHaikuThreadNotFound
	}
	if err != nil {
		return binding, err
	}
	if err := json.Unmarshal(data, &binding); err != nil || binding.AccountID <= 0 || binding.Model == "" {
		return service.HaikuThreadBinding{}, service.ErrHaikuThreadUnverified
	}
	return binding, nil
}

// In case a proxy reuses a message ID for two different attempts, an
// ambiguous owner must never be used to continue either conversation.
var bindHaikuThread = redis.NewScript(`
local existing = redis.call('GET', KEYS[1])
if existing and existing ~= ARGV[1] then
  redis.call('SET', KEYS[1], '{}', 'EX', ARGV[2])
else
  redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
end
return 1
`)

func (c *gatewayCache) SetHaikuThread(ctx context.Context, groupID, keyID int64, messageID string, binding service.HaikuThreadBinding) error {
	data, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	// The provider removes stored messages within an hour of last use.
	return bindHaikuThread.Run(ctx, c.rdb, []string{haikuThreadKey(groupID, keyID, messageID)}, data, int(time.Hour/time.Second)).Err()
}
