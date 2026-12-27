package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Bnei-Baruch/auth-api/pkg/middleware"
)

const statusTestUser = "59cbcc43-1e6d-442b-aaf9-7ece6b2112b2"

// postStatus calls changeStatus with the given claims; nil claims is a request made with the key.
// The App has no Keycloak client, so every call must be answered before reaching it.
func postStatus(claims *middleware.IDTokenClaims, userID, groupID string) int {
	a := &App{}
	h := middleware.ContextMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rCtx, ok := middleware.ContextFromRequest(r); ok {
			rCtx.IDClaims = claims
		}
		a.changeStatus(w, r)
	}))
	form := url.Values{"user_id": {userID}, "group_id": {groupID}}
	req := httptest.NewRequest("POST", "/status", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestStatusRefusesTokenWithoutRole(t *testing.T) {
	if code := postStatus(claimsWith("gxy_user"), statusTestUser, GalaxyUsers); code != http.StatusUnauthorized {
		t.Errorf("token without auth_admin = %d, want 401", code)
	}
}

// An unknown group is refused after the role check, so 400 here means the caller was let through.
func TestStatusLetsKeyAndAdminThrough(t *testing.T) {
	for name, claims := range map[string]*middleware.IDTokenClaims{"key": nil, "auth_admin": claimsWith("auth_admin")} {
		if code := postStatus(claims, statusTestUser, "other"); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400 for the group", name, code)
		}
	}
}

func TestStatusRefusesBadUserID(t *testing.T) {
	for _, claims := range []*middleware.IDTokenClaims{nil, claimsWith("auth_admin")} {
		for _, id := range []string{"", "u1", statusTestUser + "?", statusTestUser + "?x=1", statusTestUser + "#", statusTestUser + "/", statusTestUser + "\n"} {
			if code := postStatus(claims, id, GalaxyGuests); code != http.StatusBadRequest {
				t.Errorf("user id %q = %d, want 400", id, code)
			}
		}
	}
}

func TestAdminEndpointsRefuseTokenWithoutRole(t *testing.T) {
	a := &App{}
	for name, handler := range map[string]http.HandlerFunc{
		"/groups": a.getGroups, "/users": a.getUsers, "/vusers": a.getVerifyUsers, "/users/{id}": a.getGroupUsers,
		"/user/{id}": a.getUserInfo, "/search": a.searchUsers, "/kmedia": a.kmediaGroup,
	} {
		h := middleware.ContextMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if rCtx, ok := middleware.ContextFromRequest(r); ok {
				rCtx.IDClaims = claimsWith("gxy_user")
			}
			handler(w, r)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", name, rec.Code)
		}
	}
}
