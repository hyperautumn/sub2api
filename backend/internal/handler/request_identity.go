package handler

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/egresscapture"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func rememberRequestIdentity(req *http.Request, key *service.APIKey, body []byte, websocket bool) *http.Request {
	var groupID int64
	if key.GroupID != nil {
		groupID = *key.GroupID
	}
	if websocket {
		return egresscapture.RememberWebSocketIdentity(req, key.ID, groupID, body)
	}
	return egresscapture.RememberIngressIdentity(req, key.ID, groupID, body)
}
