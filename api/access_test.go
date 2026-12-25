package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"

	"github.com/Bnei-Baruch/auth-api/pkg/middleware"
)

// serve runs the access routes with the given claims, as the real auth middleware would set them.
// A nil claims value is a request that skipped token checks (the `key` shortcut or SKIP_AUTH).
func serve(t *testing.T, claims *middleware.IDTokenClaims, method, path string) int {
	t.Helper()
	a := &App{} // no Keycloak client: every call below must be refused before reaching it
	router := mux.NewRouter()
	router.HandleFunc("/access/groups", a.accessGroups).Methods("GET")
	router.HandleFunc("/access/find", a.accessFind).Methods("GET")
	router.HandleFunc("/access/groups/{gid}/members/{uid}", a.accessAdd).Methods("PUT")
	router.HandleFunc("/access/groups/{gid}/members/{uid}", a.accessRemove).Methods("DELETE")

	h := middleware.ContextMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rCtx, ok := middleware.ContextFromRequest(r); ok {
			rCtx.IDClaims = claims
		}
		router.ServeHTTP(w, r)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Code
}

func claimsWith(roles ...string) *middleware.IDTokenClaims {
	return &middleware.IDTokenClaims{Email: "admin@example.com", RealmAccess: middleware.Roles{Roles: roles}}
}

func TestAccessRefusesWithoutRole(t *testing.T) {
	t.Setenv("ACCESS_GROUPS", "g1")
	paths := []struct{ method, path string }{
		{"GET", "/access/groups"},
		{"GET", "/access/find?email=a@b.c&group=g1"},
		{"PUT", "/access/groups/g1/members/u1"},
		{"DELETE", "/access/groups/g1/members/u1"},
	}
	cases := map[string]*middleware.IDTokenClaims{
		"no claims (key shortcut / skipped auth)": nil,
		"token without the role":                  claimsWith("study-materials_admin", "auth_admin"),
	}
	for name, claims := range cases {
		for _, p := range paths {
			if code := serve(t, claims, p.method, p.path); code != http.StatusUnauthorized {
				t.Errorf("%s: %s %s = %d, want 401", name, p.method, p.path, code)
			}
		}
	}
}

func TestAccessRefusesGroupNotInList(t *testing.T) {
	t.Setenv("ACCESS_GROUPS", "g1, g2")
	c := claimsWith(AccessRole)
	if code := serve(t, c, "PUT", "/access/groups/other/members/u1"); code != http.StatusUnauthorized {
		t.Errorf("add to unlisted group = %d, want 401", code)
	}
	if code := serve(t, c, "DELETE", "/access/groups/other/members/u1"); code != http.StatusUnauthorized {
		t.Errorf("remove from unlisted group = %d, want 401", code)
	}
	if code := serve(t, c, "GET", "/access/find?email=a@b.c&group=other"); code != http.StatusBadRequest {
		t.Errorf("find with unlisted group = %d, want 400", code)
	}
}

func TestAccessEmptyListAllowsNothing(t *testing.T) {
	t.Setenv("ACCESS_GROUPS", "")
	if code := serve(t, claimsWith(AccessRole), "PUT", "/access/groups/g1/members/u1"); code != http.StatusUnauthorized {
		t.Errorf("add with empty allow-list = %d, want 401", code)
	}
	if code := serve(t, claimsWith(AccessRole), "DELETE", "/access/groups/g1/members/u1"); code != http.StatusUnauthorized {
		t.Errorf("remove with empty allow-list = %d, want 401", code)
	}
}

func TestAllowedGroupIDsParsing(t *testing.T) {
	t.Setenv("ACCESS_GROUPS", " g1 ,g2,, ")
	ids := allowedGroupIDs()
	if len(ids) != 2 || !ids["g1"] || !ids["g2"] {
		t.Errorf("got %v", ids)
	}
}

// A crafted user ID must be refused before any Keycloak call (the App here has no client).
func TestAccessRefusesBadUserID(t *testing.T) {
	t.Setenv("ACCESS_GROUPS", "g1")
	id := "59cbcc43-1e6d-442b-aaf9-7ece6b2112b2"
	for _, uid := range []string{id + "%23", id + "%3F", id + "%3Fx=1", "u1", id + "%20"} {
		for _, m := range []string{"PUT", "DELETE"} {
			if code := serve(t, claimsWith(AccessRole), m, "/access/groups/g1/members/"+uid); code != http.StatusBadRequest {
				t.Errorf("%s with user id %q = %d, want 400", m, uid, code)
			}
		}
	}
}
