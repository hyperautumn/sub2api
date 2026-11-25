//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestManagedAPIKeyRoutesRequireAdminJWT(t *testing.T) {
	h := NewAPIKeyHandler(nil)
	tests := []struct {
		role, method, id string
		want             int
	}{
		{service.RoleUser, "jwt", "42", http.StatusForbidden},
		{service.RoleAdmin, service.AuditAuthMethodAdminAPIKey, "42", http.StatusForbidden},
		{service.RoleAdmin, "jwt", "0", http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.role+"/"+tc.method, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyUserRole), tc.role)
				c.Set("auth_method", tc.method)
			})
			router.POST("/users/:id/managed-keys", h.CreateManagedKey)
			router.POST("/users/:id/managed-keys/batch", h.CreateManagedKeyBatch)
			router.PUT("/users/:id/managed-keys/:key_id", h.UpdateManagedKey)
			router.DELETE("/users/:id/managed-keys/:key_id", h.DeleteManagedKey)
			router.GET("/users/:id/managed-key-groups", h.ManagedCustomerGroups)
			router.GET("/users/:id/managed-keys", h.ListManagedCustomerKeys)
			for _, route := range router.Routes() {
				path := strings.NewReplacer(":id", tc.id, ":key_id", "21").Replace(route.Path)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(route.Method, path, nil))
				require.Equal(t, tc.want, w.Code, route.Method)
			}
		})
	}
}
