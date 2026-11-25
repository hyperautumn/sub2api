package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/gin-gonic/gin"
)

type HaikuThreadBinding struct {
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
}

type haikuThreadCache interface {
	GetHaikuThread(context.Context, int64, int64, string) (HaikuThreadBinding, error)
	SetHaikuThread(context.Context, int64, int64, string, HaikuThreadBinding) error
}

var (
	ErrHaikuThreadNotFound   = errors.New("Haiku thread binding unavailable")
	ErrHaikuThreadUnverified = errors.New("Haiku thread model or owner could not be verified")
)

func (s *GatewayService) HaikuThreadBinding(ctx context.Context, groupID, keyID int64, previousID string) (HaikuThreadBinding, error) {
	cache, ok := s.cache.(haikuThreadCache)
	if !ok || previousID == "" || len(previousID) > 256 {
		return HaikuThreadBinding{}, ErrHaikuThreadNotFound
	}
	return cache.GetHaikuThread(ctx, groupID, keyID, previousID)
}

const haikuThreadObserverKey = "haiku_thread_response_observer"

// Install a per-attempt callback. Persist before exposing the message ID so an
// immediate continue on another gateway replica finds the correct upstream.
func (s *GatewayService) TrackHaikuThread(c *gin.Context, groupID, keyID, accountID int64, model string) {
	cache, ok := s.cache.(haikuThreadCache)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	c.Set(haikuThreadObserverKey, func(id, responseModel string) {
		if id == "" || len(id) > 256 {
			return
		}
		var binding HaikuThreadBinding
		sent, sentOK := parseHaikuVersion(model)
		reported, reportedOK := parseHaikuVersion(responseModel)
		if sentOK && reportedOK && sent.major == reported.major && sent.minor == reported.minor &&
			(sent.snapshot == "" || reported.snapshot == "" || sent.snapshot == reported.snapshot) {
			binding = HaikuThreadBinding{AccountID: accountID, Model: model}
		}
		// Remember even an unverified response, so a native continue (no
		// system block) asks for replay instead of entering the legacy pool.
		if err := cache.SetHaikuThread(ctx, groupID, keyID, id, binding); err != nil {
			slog.Warn("store Haiku thread binding", "group_id", groupID, "account_id", accountID, "error", err)
		}
	})
}
