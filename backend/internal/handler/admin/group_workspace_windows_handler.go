package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *AccountHandler) GetGroupWorkspaceWindows(c *gin.Context) {
	role, _ := middleware.GetUserRoleFromContext(c)
	if role != service.RoleAdmin || c.GetString("auth_method") != "jwt" {
		response.Forbidden(c, "An administrator session is required")
		return
	}
	var input struct {
		GroupIDs []int64 `json:"group_ids" binding:"required,min=1,max=200,dive,gt=0"`
		Details  bool    `json:"details"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || (input.Details && len(input.GroupIDs) != 1) {
		response.BadRequest(c, "Invalid group window request")
		return
	}
	data, err := h.accountUsageService.GetGroupWorkspaceWindows(c.Request.Context(), input.GroupIDs, input.Details)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, data)
}
