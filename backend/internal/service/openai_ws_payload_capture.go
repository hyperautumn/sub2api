package service

import (
	"context"
	"net/http"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/egresscapture"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	coderws "github.com/coder/websocket"
	"github.com/tidwall/gjson"
)

// openAIWSPayloadCaptureConn observes the transformed frames on the upstream
// connection for scoped ID logging or the separately scoped payload recorder.
type openAIWSPayloadCaptureConn struct {
	openaiwsv2.FrameConn
	requestCtx      context.Context
	accountID       int64
	url             string
	headers         http.Header
	handshake       http.Header
	identityHeaders egresscapture.IdentityHeaders
	identityRoute   egresscapture.NetworkRoute

	mu       sync.Mutex
	active   *egresscapture.Attempt
	identity *egresscapture.IdentityAttempt
}

func (c *openAIWSPayloadCaptureConn) WriteFrame(ctx context.Context, typ coderws.MessageType, frame []byte) error {
	var attempt *egresscapture.IdentityAttempt
	if (typ == coderws.MessageText || typ == coderws.MessageBinary) && gjson.GetBytes(frame, "type").String() == "response.create" {
		c.mu.Lock()
		c.active.FinishWebSocket(nil)
		c.active = egresscapture.StartWebSocket(c.requestCtx, c.accountID, c.url, c.headers, c.handshake, frame)
		c.identity.Finish(nil)
		c.identity = egresscapture.StartIdentityWebSocket(c.requestCtx, c.accountID, c.url, c.identityHeaders, c.handshake, frame, c.identityRoute)
		attempt = c.identity
		c.mu.Unlock()
	}
	err := c.FrameConn.WriteFrame(ctx, typ, frame)
	if err == nil {
		attempt.MarkWritten()
	} else {
		c.finish(err)
	}
	return err
}

func (c *openAIWSPayloadCaptureConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	typ, frame, err := c.FrameConn.ReadFrame(ctx)
	if err != nil {
		// Some reads are canceled to update stream deadlines and are retried
		// without ending the WebSocket turn.
		return typ, frame, err
	}
	c.mu.Lock()
	c.active.ReadFrame(frame)
	c.identity.ObserveFrame(frame)
	if egresscapture.IsTerminalFrame(frame) {
		c.active.FinishWebSocket(nil)
		c.active = nil
		c.identity.Finish(nil)
		c.identity = nil
	}
	c.mu.Unlock()
	return typ, frame, nil
}

func (c *openAIWSPayloadCaptureConn) finish(err error) {
	c.mu.Lock()
	c.active.FinishWebSocket(err)
	c.identity.Finish(err)
	c.identity = nil
	c.active = nil
	c.mu.Unlock()
}
