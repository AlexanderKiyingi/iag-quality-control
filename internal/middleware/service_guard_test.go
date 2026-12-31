package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/alvor-technologies/iag-platform-go/authclient"
	"github.com/gin-gonic/gin"

	"iag-quality-control/backend/internal/ctxkeys"
)

func TestRequireServiceOrPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	run := func(claims *authclient.Claims) int {
		w := httptest.NewRecorder()
		_, r := gin.CreateTestContext(w)
		r.Use(StrictRBAC(), func(c *gin.Context) {
			c.Set(ctxkeys.Claims, claims)
			c.Set(ctxkeys.Permissions, claims.Permissions)
		})
		r.GET("/", RequireServiceOrPermission("x.view", "iag-friend"), func(c *gin.Context) { c.Status(200) })
		r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		return w.Code
	}
	call := []string{"platform.add_servicecall"}
	for name, tc := range map[string]struct {
		claims authclient.Claims
		want   int
	}{
		"named service":          {authclient.Claims{PrincipalType: authclient.PrincipalService, ClientID: "iag-friend", Permissions: call}, 200},
		"another service":        {authclient.Claims{PrincipalType: authclient.PrincipalService, ClientID: "iag-other", Permissions: call}, 403},
		"person, no permission":  {authclient.Claims{PrincipalType: authclient.PrincipalUser, ClientID: "iag-friend", Permissions: []string{"y.view"}}, 403},
		"person with permission": {authclient.Claims{PrincipalType: authclient.PrincipalUser, Permissions: []string{"x.view"}}, 200},
	} {
		if got := run(&tc.claims); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}
