package middleware

import (
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// CustomerWorkspaceGatewayPolicy covers discovery, token counts and operations
// whose usage lifecycle does not pass through the synchronous quota recorder.
func CustomerWorkspaceGatewayPolicy() gin.HandlerFunc {
	return func(c *gin.Context) {
		route, method := c.FullPath(), c.Request.Method
		requestPath := c.Request.URL.Path
		discovery := method == http.MethodGet && (strings.HasSuffix(route, "/models") || strings.HasSuffix(route, "/models/:model"))
		count := method == http.MethodPost && (strings.HasSuffix(route, "/count_tokens") || strings.HasSuffix(requestPath, "/input_tokens") ||
			strings.HasSuffix(requestPath, ":countTokens"))
		unsupported := (method == http.MethodPost && (strings.HasSuffix(route, "/async") ||
			strings.HasSuffix(route, "/images/batches") || strings.HasSuffix(route, "/live") || strings.HasSuffix(route, "/realtime/calls") ||
			strings.Contains(route, "/videos") || strings.HasSuffix(route, "/custom-voices"))) ||
			(method == http.MethodGet && strings.HasSuffix(route, "/realtime"))
		if !discovery && !count && !unsupported {
			c.Next()
			return
		}
		store := service.CustomerWorkspaceRepositoryFromContext(c.Request.Context())
		key, _ := GetAPIKeyFromContext(c)
		if store == nil || key == nil || key.User == nil || key.User.IsAdmin() {
			c.Next()
			return
		}
		p, k, err := store.LoadCustomerWorkspace(c.Request.Context(), key.UserID, key.ID)
		if err != nil {
			customerWorkspaceGatewayError(c, http.StatusServiceUnavailable, "billing_service_error", "Customer policy is temporarily unavailable")
			return
		}
		if unsupported && (p.RequiresAdmission() || k.RequiresAdmission()) {
			customerWorkspaceGatewayError(c, http.StatusUnprocessableEntity, "CUSTOMER_POLICY_UNSUPPORTED", service.ErrCustomerWorkspaceTransport.Message)
			return
		}
		var allowed []string
		if p != nil {
			allowed = p.AllowedModels
		}
		if len(allowed) == 0 && k != nil {
			allowed = k.AllowedModels
		}
		if len(allowed) == 0 {
			c.Next()
			return
		}

		allows := func(model string) bool { return p.Allows(model) && k.Allows(model) }
		var candidates []string
		if model := groupModelAllowlistModelFromParams(c); model != "" {
			candidates = []string{model}
		} else if count {
			var ok bool
			candidates, ok = groupModelAllowlistModelsFromBody(c)
			if !ok {
				return
			}
		}
		for _, model := range candidates {
			if !allows(model) {
				customerWorkspaceGatewayError(c, http.StatusNotFound, "model_not_found", service.ErrCustomerWorkspaceModel.Message)
				return
			}
		}
		if discovery && key.Group != nil {
			// Only this request sees the effective intersection. The auth cache
			// keeps the original group configuration for all other callers.
			models := make([]string, 0, len(allowed))
			for _, model := range allowed {
				if allows(model) && (!key.Group.ModelAllowlistEnabled() || key.Group.ModelAllowlist.Allows(model)) {
					models = append(models, model)
				}
			}
			accountKey, group := *key, *key.Group
			group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: models}
			accountKey.Group = &group
			c.Set(string(ContextKeyAPIKey), &accountKey)
			// A manifest ETag produced under another policy is not reusable.
			c.Request.Header.Del("If-None-Match")
		}
		c.Next()
	}
}

func customerWorkspaceGatewayError(c *gin.Context, status int, code, message string) {
	if status == http.StatusServiceUnavailable { // Operational failures remain visible to monitoring.
		c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"type": "billing_service_error", "message": message}})
		return
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
	if status == http.StatusNotFound {
		MarkIngressRejected(c, IngressRejectModelNotAllowed)
	}
	if strings.Contains(c.Request.URL.Path, "/messages") || strings.Contains(c.Request.URL.Path, "/v1beta") {
		groupModelAllowlistErrorWriter(c)(c, status, message)
		c.Abort()
		return
	}
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"type": "invalid_request_error", "code": code, "message": message}})
}
