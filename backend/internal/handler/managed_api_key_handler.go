package handler

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func workspaceAdminUserID(c *gin.Context) (int64, bool) {
	role, _ := middleware.GetUserRoleFromContext(c)
	if role != service.RoleAdmin || c.GetString("auth_method") != "jwt" {
		response.Forbidden(c, "An administrator session is required")
		return 0, false
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid customer ID")
		return 0, false
	}
	return id, true
}

func (h *APIKeyHandler) managedCustomerID(c *gin.Context) (int64, bool) {
	id, ok := workspaceAdminUserID(c)
	if !ok {
		return 0, false
	}
	if err := h.apiKeyService.CheckManagedCustomer(c.Request.Context(), id); err != nil {
		response.ErrorFrom(c, err)
		return 0, false
	}
	return id, true
}

func managedKeyID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("key_id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid key ID")
		return 0, false
	}
	return id, true
}

func (h *APIKeyHandler) ListManagedCustomerKeys(c *gin.Context) {
	userID, ok := h.managedCustomerID(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	pageSize = min(pageSize, 100)
	ctx := c.Request.Context()
	keys, result, err := h.apiKeyService.List(ctx, userID, pagination.PaginationParams{
		Page: page, PageSize: pageSize, SortBy: "created_at", SortOrder: "desc",
	}, service.APIKeyListFilters{})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	uncappedIDs, cumulativeIDs := make([]int64, 0, len(keys)), make([]int64, 0, len(keys))
	for _, key := range keys {
		if key.Quota <= 0 || key.RateLimit5h <= 0 || key.RateLimit1d <= 0 || key.RateLimit7d <= 0 {
			uncappedIDs = append(uncappedIDs, key.ID)
			if key.Quota <= 0 {
				cumulativeIDs = append(cumulativeIDs, key.ID)
			}
		}
	}
	var spending map[int64]service.ManagedAPIKeySpending
	var accountSpending *service.CustomerWorkspaceMeter
	if len(uncappedIDs) > 0 {
		store := h.apiKeyService.CustomerWorkspace()
		reader, ok := store.(service.ManagedAPIKeySpendingReader)
		if !ok {
			response.ErrorFrom(c, service.ErrBillingServiceUnavailable)
			return
		}
		spending, err = reader.ReadManagedAPIKeySpending(ctx, userID, uncappedIDs, cumulativeIDs, time.Now())
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		policy, _, err := store.LoadCustomerWorkspace(ctx, userID, 0)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if policy != nil && policy.Limits.HasSpend() {
			meters, err := store.CustomerWorkspaceMeters(ctx, userID, []service.CustomerWorkspaceScope{
				{Name: "customer", Limits: policy.Limits},
			})
			if err != nil {
				response.ErrorFrom(c, err)
				return
			}
			if len(meters) > 0 {
				accountSpending = &meters[0]
			}
		}
	}
	type item struct {
		*dto.APIKey
		UncappedSpending service.ManagedAPIKeySpending `json:"uncapped_spending"`
	}
	items := make([]item, 0, len(keys))
	for i := range keys {
		items = append(items, item{
			APIKey:           dto.APIKeyFromService(&keys[i]).Localized(c.GetHeader("Accept-Language")),
			UncappedSpending: spending[keys[i].ID],
		})
	}
	response.Success(c, struct {
		response.PaginatedData
		AccountSpending *service.CustomerWorkspaceMeter `json:"account_spending,omitempty"`
	}{
		PaginatedData: response.PaginatedData{
			Items: items, Total: result.Total, Page: page, PageSize: pageSize, Pages: max(1, result.Pages),
		},
		AccountSpending: accountSpending,
	})
}

func (h *APIKeyHandler) ManagedCustomerGroups(c *gin.Context) {
	userID, ok := h.managedCustomerID(c)
	if !ok {
		return
	}
	groups, err := h.apiKeyService.GetAvailableGroups(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]dto.Group, 0, len(groups))
	for i := range groups {
		out = append(out, *dto.GroupFromService(&groups[i]).Localized(c.GetHeader("Accept-Language")))
	}
	response.Success(c, out)
}

func (h *APIKeyHandler) CreateManagedKey(c *gin.Context) {
	userID, ok := workspaceAdminUserID(c)
	if !ok {
		return
	}
	var req CreateAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid API key settings")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || (req.GroupID != nil && *req.GroupID <= 0) || validateAPIKeyCreateRequest(req) != nil {
		response.BadRequest(c, "Invalid API key settings")
		return
	}
	value := func(v *float64) float64 {
		if v == nil {
			return 0
		}
		return *v
	}
	input := service.CreateAPIKeyRequest{
		Name: req.Name, GroupID: req.GroupID, CustomKey: req.CustomKey,
		IPWhitelist: req.IPWhitelist, IPBlacklist: req.IPBlacklist,
		StartInactive: req.GroupID == nil, ExpiresInDays: req.ExpiresInDays,
		Quota: value(req.Quota), RateLimit5h: value(req.RateLimit5h),
		RateLimit1d: value(req.RateLimit1d), RateLimit7d: value(req.RateLimit7d),
	}
	// Include the customer in the administrator's idempotency scope.
	payload := struct {
		UserID int64
		Key    CreateAPIKeyRequest
	}{userID, req}
	executeUserIdempotentJSON(c, "admin.customer_keys.create", payload, service.DefaultWriteIdempotencyTTL(), func(ctx context.Context) (any, error) {
		keys, err := h.apiKeyService.CreateManagedAPIKeys(ctx, userID, service.ManagedAPIKeyBatch{Template: input, Count: 1})
		if err != nil {
			return nil, err
		}
		return dto.APIKeyFromService(keys[0]).Localized(c.GetHeader("Accept-Language")), nil
	})
}

func (h *APIKeyHandler) CreateManagedKeyBatch(c *gin.Context) {
	userID, ok := workspaceAdminUserID(c)
	if !ok {
		return
	}
	var req struct {
		Count     int     `json:"count" binding:"min=0,max=20"`
		GroupID   *int64  `json:"group_id" binding:"omitempty,gt=0"`
		SourceIDs []int64 `json:"source_key_ids" binding:"max=20,dive,gt=0"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Count == 0) == (len(req.SourceIDs) == 0) ||
		(len(req.SourceIDs) > 0 && req.GroupID != nil) {
		response.BadRequest(c, "Invalid API key batch settings")
		return
	}
	payload := struct {
		UserID int64
		Batch  any
	}{userID, req}
	executeUserIdempotentJSON(c, "admin.customer_keys.create_batch", payload, service.DefaultWriteIdempotencyTTL(), func(ctx context.Context) (any, error) {
		keys, err := h.apiKeyService.CreateManagedAPIKeys(ctx, userID, service.ManagedAPIKeyBatch{
			Count: req.Count, SourceIDs: req.SourceIDs,
			Template: service.CreateAPIKeyRequest{GroupID: req.GroupID, StartInactive: req.GroupID == nil},
		})
		if err != nil {
			return nil, err
		}
		return gin.H{"count": len(keys)}, nil
	})
}

func (h *APIKeyHandler) UpdateManagedKey(c *gin.Context) {
	userID, ok := h.managedCustomerID(c)
	if !ok {
		return
	}
	keyID, ok := managedKeyID(c)
	if !ok {
		return
	}
	var req UpdateAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil || validateAPIKeyUpdateRequest(req) != nil || (req.GroupID != nil && *req.GroupID < 0) {
		response.BadRequest(c, "Invalid API key settings")
		return
	}
	input := service.UpdateAPIKeyRequest{
		GroupID: req.GroupID, IPWhitelist: req.IPWhitelist, IPBlacklist: req.IPBlacklist,
		Quota: req.Quota, ResetQuota: req.ResetQuota, RateLimit5h: req.RateLimit5h,
		RateLimit1d: req.RateLimit1d, RateLimit7d: req.RateLimit7d, ResetRateLimitUsage: req.ResetRateLimitUsage,
	}
	if req.Name != "" {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			response.BadRequest(c, "API key name cannot be blank")
			return
		}
		input.Name = &name
	}
	if req.Status != "" {
		input.Status = &req.Status
	}
	if req.GroupID != nil && *req.GroupID == 0 {
		input.GroupID, input.ClearGroup = nil, true
	} else if req.Status == service.StatusActive {
		input.RequireBoundGroup = true
	}
	if req.ExpiresAt != nil {
		if *req.ExpiresAt == "" {
			input.ClearExpiration = true
		} else {
			expires, err := time.Parse(time.RFC3339, *req.ExpiresAt)
			if err != nil {
				response.BadRequest(c, "Invalid expiration time")
				return
			}
			input.ExpiresAt = &expires
		}
	}
	key, err := h.apiKeyService.Update(c.Request.Context(), keyID, userID, input)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.APIKeyFromService(key).Localized(c.GetHeader("Accept-Language")))
}

func (h *APIKeyHandler) DeleteManagedKey(c *gin.Context) {
	userID, ok := h.managedCustomerID(c)
	if !ok {
		return
	}
	keyID, ok := managedKeyID(c)
	if !ok {
		return
	}
	if err := h.apiKeyService.Delete(c.Request.Context(), keyID, userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "API key deleted successfully"})
}
