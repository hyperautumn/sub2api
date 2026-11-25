package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestHaikuThreadScopeAndExpiry(t *testing.T) {
	r := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache := &gatewayCache{rdb: client}
	b := service.HaikuThreadBinding{AccountID: 12, Model: "claude-haiku-4-5"}
	ctx := context.Background()
	require.NoError(t, cache.SetHaikuThread(ctx, 1, 2, "msg_1", b))
	for _, other := range [][2]int64{{1, 3}, {3, 2}} {
		_, err := cache.GetHaikuThread(ctx, other[0], other[1], "msg_1")
		require.ErrorIs(t, err, service.ErrHaikuThreadNotFound)
	}
	got, err := cache.GetHaikuThread(ctx, 1, 2, "msg_1")
	require.NoError(t, err)
	require.Equal(t, b, got)
	require.NoError(t, cache.SetHaikuThread(ctx, 1, 2, "msg_1", b))
	other := b
	other.AccountID++
	require.NoError(t, cache.SetHaikuThread(ctx, 1, 2, "msg_1", other))
	require.NoError(t, cache.SetHaikuThread(ctx, 1, 2, "msg_1", b))
	_, err = cache.GetHaikuThread(ctx, 1, 2, "msg_1")
	require.ErrorIs(t, err, service.ErrHaikuThreadUnverified)
	r.FastForward(time.Hour)
	_, err = cache.GetHaikuThread(ctx, 1, 2, "msg_1")
	require.ErrorIs(t, err, service.ErrHaikuThreadNotFound)
}
