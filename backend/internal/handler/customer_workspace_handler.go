package handler

import (
	"sort"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *APIKeyHandler) customerWorkspace(c *gin.Context) (*service.User, service.CustomerWorkspaceRepository) {
	userID, ok := workspaceAdminUserID(c)
	if !ok {
		return nil, nil
	}
	user, err := h.apiKeyService.CustomerWorkspaceUser(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return nil, nil
	}
	store := h.apiKeyService.CustomerWorkspace()
	if store == nil {
		response.ErrorFrom(c, service.ErrBillingServiceUnavailable)
	}
	return user, store
}

func (h *APIKeyHandler) CustomerWorkspacePolicy(c *gin.Context) {
	user, store := h.customerWorkspace(c)
	if store == nil {
		return
	}
	userID := user.ID
	ctx := c.Request.Context()
	if c.Request.Method == "PUT" {
		var policy service.CustomerWorkspacePolicy
		if err := c.ShouldBindJSON(&policy); err != nil || policy.Validate() != nil {
			response.ErrorFrom(c, service.ErrCustomerWorkspacePolicy)
			return
		}
		if err := store.SaveCustomerWorkspace(ctx, userID, policy, c.DefaultQuery("section", "all")); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, policy)
		return
	}
	policy, _, err := store.LoadCustomerWorkspace(ctx, userID, 0)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if policy == nil {
		policy = &service.CustomerWorkspacePolicy{}
	}

	scopes := service.CustomerWorkspaceScopes(user, 0, "", policy, nil)
	models := make([]string, 0, len(policy.Models))
	for model := range policy.Models {
		models = append(models, model)
	}
	sort.Strings(models)
	for _, model := range models {
		for _, scope := range service.CustomerWorkspaceScopes(user, 0, model, policy, nil) {
			if scope.Model != "" {
				scopes = append(scopes, scope)
			}
		}
	}
	meters, err := store.CustomerWorkspaceMeters(ctx, userID, scopes)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"policy": policy, "meters": meters})
}

func (h *APIKeyHandler) CustomerWorkspaceKeyPolicy(c *gin.Context) {
	user, store := h.customerWorkspace(c)
	if store == nil {
		return
	}
	userID := user.ID
	keyID, ok := managedKeyID(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == "PUT" {
		var policy service.CustomerWorkspaceKeyPolicy
		if err := c.ShouldBindJSON(&policy); err != nil || policy.Validate() != nil {
			response.ErrorFrom(c, service.ErrCustomerWorkspacePolicy)
			return
		}
		if err := store.SaveCustomerWorkspaceKey(ctx, userID, keyID, policy); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, policy)
		return
	}
	key, err := h.apiKeyService.GetByID(ctx, keyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if key.UserID != userID {
		response.ErrorFrom(c, service.ErrAPIKeyNotFound)
		return
	}
	policy, keyPolicy, err := store.LoadCustomerWorkspace(ctx, userID, keyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if keyPolicy == nil {
		keyPolicy = &service.CustomerWorkspaceKeyPolicy{Mode: service.CustomerWorkspaceInherit}
	}
	byModel := make(map[string]bool)
	if policy != nil {
		for model := range policy.Models {
			byModel[model] = true
		}
	}
	for model := range keyPolicy.Models {
		byModel[model] = true
	}
	models := make([]string, 0, len(byModel))
	for model := range byModel {
		models = append(models, model)
	}
	sort.Strings(models)
	var scopes []service.CustomerWorkspaceScope
	for _, scope := range service.CustomerWorkspaceScopes(user, keyID, "", policy, keyPolicy) {
		if scope.KeyID != 0 {
			scopes = append(scopes, scope)
		}
	}
	for _, model := range models {
		for _, scope := range service.CustomerWorkspaceScopes(user, keyID, model, policy, keyPolicy) {
			if scope.KeyID != 0 && scope.Model != "" {
				scopes = append(scopes, scope)
			}
		}
	}
	meters, err := store.CustomerWorkspaceMeters(ctx, userID, scopes)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"policy": keyPolicy, "meters": meters, "customer_policy": policy})
}

func (h *APIKeyHandler) CustomerWorkspaceBilling(c *gin.Context) {
	user, authorized := workspaceAdminUserID(c)
	if !authorized {
		return
	}
	reader, ok := h.apiKeyService.CustomerWorkspace().(service.CustomerWorkspaceBillingReader)
	if !ok {
		response.ErrorFrom(c, service.ErrBillingServiceUnavailable)
		return
	}
	location := time.FixedZone("Asia/Singapore", 8*60*60)
	start, startErr := time.ParseInLocation(time.DateOnly, c.Query("start_date"), location)
	end, endErr := time.ParseInLocation(time.DateOnly, c.Query("end_date"), location)
	key, keyErr := strconv.ParseInt(c.DefaultQuery("api_key_id", "0"), 10, 64)
	page, limit := response.ParsePagination(c)
	if startErr != nil || endErr != nil || keyErr != nil || key < 0 || end.Before(start) || page > 1000000 {
		response.BadRequest(c, "Invalid billing filters")
		return
	}
	bill, err := reader.ReadCustomerWorkspaceBilling(c.Request.Context(), user, key, start, end.AddDate(0, 0, 1), limit, (page-1)*limit, c.Query("view") == "summary")
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, bill)
}
