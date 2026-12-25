package api

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/Nerzal/gocloak/v11"
	"github.com/gorilla/mux"
	pkgerr "github.com/pkg/errors"
	"github.com/rs/zerolog/log"

	"github.com/Bnei-Baruch/auth-api/pkg/httputil"
	"github.com/Bnei-Baruch/auth-api/pkg/middleware"
)

// Delegated group management: people holding AccessRole may add users to, and remove them
// from, the groups listed in ACCESS_GROUPS (comma separated group IDs) and no others.
// The change is made with the service account, so the allow-list below is the only limit.
const AccessRole = "access-delegate"

const accessRealm = "main"

// The Keycloak client builds URLs by joining strings without escaping, so a user ID such as
// "<id>#" or "<id>?" would reach a different endpoint (DELETE on the user itself).
// Only a well formed UUID may get that far.
var userIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type accessGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type accessUser struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Email     string `json:"email,omitempty"`
	FirstName string `json:"firstName,omitempty"`
	LastName  string `json:"lastName,omitempty"`
	Enabled   bool   `json:"enabled"`
	Member    bool   `json:"member"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func allowedGroupIDs() map[string]bool {
	ids := make(map[string]bool)
	for _, id := range strings.Split(os.Getenv("ACCESS_GROUPS"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids[id] = true
		}
	}
	return ids
}

// accessCaller lets a request through only with a verified token that carries AccessRole.
// A request that skipped token checks (the `key` shortcut or SKIP_AUTH) has no claims and is refused.
func accessCaller(w http.ResponseWriter, r *http.Request) (string, bool) {
	rCtx, ok := middleware.ContextFromRequest(r)
	if !ok || rCtx.IDClaims == nil || !checkRole(AccessRole, r) {
		httputil.NewUnauthorizedError(pkgerr.New("bad permission")).Abort(w, r)
		return "", false
	}
	return rCtx.IDClaims.Email, true
}

func (a *App) userInGroup(ctx context.Context, userID, groupID string) (bool, error) {
	groups, err := a.client.GetUserGroups(ctx, a.token.AccessToken, accessRealm, userID, gocloak.GetGroupsParams{})
	if err != nil {
		return false, err
	}
	for _, g := range groups {
		if str(g.ID) == groupID {
			return true, nil
		}
	}
	return false, nil
}

// GET /access/groups: the groups this person may add people to.
func (a *App) accessGroups(w http.ResponseWriter, r *http.Request) {
	if _, ok := accessCaller(w, r); !ok {
		return
	}
	ctx := context.Background()
	out := []accessGroup{}
	for id := range allowedGroupIDs() {
		g, err := a.client.GetGroup(ctx, a.token.AccessToken, accessRealm, id)
		if err != nil {
			log.Warn().Err(err).Str("group", id).Msg("access: allowed group not readable")
			continue
		}
		out = append(out, accessGroup{ID: str(g.ID), Name: str(g.Name), Path: str(g.Path)})
	}
	httputil.RespondWithJSON(w, http.StatusOK, out)
}

// GET /access/find?email=...&group=...: accounts with exactly this email, and whether each is in the group.
func (a *App) accessFind(w http.ResponseWriter, r *http.Request) {
	if _, ok := accessCaller(w, r); !ok {
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.FormValue("email")))
	groupID := r.FormValue("group")
	if email == "" || !allowedGroupIDs()[groupID] {
		httputil.RespondWithError(w, http.StatusBadRequest, "email and an allowed group are required")
		return
	}
	ctx := context.Background()
	exact := true
	users, err := a.client.GetUsers(ctx, a.token.AccessToken, accessRealm, gocloak.GetUsersParams{Email: &email, Exact: &exact})
	if err != nil {
		httputil.NewInternalError(pkgerr.WithStack(err)).Abort(w, r)
		return
	}
	out := []accessUser{}
	for _, u := range users {
		member, err := a.userInGroup(ctx, str(u.ID), groupID)
		if err != nil {
			httputil.NewInternalError(pkgerr.WithStack(err)).Abort(w, r)
			return
		}
		enabled := u.Enabled != nil && *u.Enabled
		out = append(out, accessUser{
			ID: str(u.ID), Username: str(u.Username), Email: str(u.Email),
			FirstName: str(u.FirstName), LastName: str(u.LastName), Enabled: enabled, Member: member,
		})
	}
	httputil.RespondWithJSON(w, http.StatusOK, out)
}

// PUT /access/groups/{gid}/members/{uid}: adds the user, then reads the membership back.
func (a *App) accessAdd(w http.ResponseWriter, r *http.Request) {
	caller, ok := accessCaller(w, r)
	if !ok {
		return
	}
	vars := mux.Vars(r)
	groupID, userID := vars["gid"], vars["uid"]
	if !allowedGroupIDs()[groupID] {
		httputil.NewUnauthorizedError(pkgerr.New("group is not allowed")).Abort(w, r)
		return
	}
	if !userIDPattern.MatchString(userID) {
		httputil.RespondWithError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	ctx := context.Background()
	if _, err := a.client.GetUserByID(ctx, a.token.AccessToken, accessRealm, userID); err != nil {
		httputil.RespondWithError(w, http.StatusNotFound, "user not found")
		return
	}
	if err := a.client.AddUserToGroup(ctx, a.token.AccessToken, accessRealm, userID, groupID); err != nil {
		httputil.NewInternalError(pkgerr.WithStack(err)).Abort(w, r)
		return
	}
	member, err := a.userInGroup(ctx, userID, groupID)
	if err != nil {
		httputil.NewInternalError(pkgerr.WithStack(err)).Abort(w, r)
		return
	}
	log.Info().Str("by", caller).Str("user", userID).Str("group", groupID).Bool("member", member).Msg("access: add to group")
	httputil.RespondWithJSON(w, http.StatusOK, map[string]bool{"member": member})
}

// DELETE /access/groups/{gid}/members/{uid}: removes the user, then reads the membership back.
func (a *App) accessRemove(w http.ResponseWriter, r *http.Request) {
	caller, ok := accessCaller(w, r)
	if !ok {
		return
	}
	vars := mux.Vars(r)
	groupID, userID := vars["gid"], vars["uid"]
	if !allowedGroupIDs()[groupID] {
		httputil.NewUnauthorizedError(pkgerr.New("group is not allowed")).Abort(w, r)
		return
	}
	if !userIDPattern.MatchString(userID) {
		httputil.RespondWithError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	ctx := context.Background()
	if _, err := a.client.GetUserByID(ctx, a.token.AccessToken, accessRealm, userID); err != nil {
		httputil.RespondWithError(w, http.StatusNotFound, "user not found")
		return
	}
	if err := a.client.DeleteUserFromGroup(ctx, a.token.AccessToken, accessRealm, userID, groupID); err != nil {
		httputil.NewInternalError(pkgerr.WithStack(err)).Abort(w, r)
		return
	}
	member, err := a.userInGroup(ctx, userID, groupID)
	if err != nil {
		httputil.NewInternalError(pkgerr.WithStack(err)).Abort(w, r)
		return
	}
	log.Info().Str("by", caller).Str("user", userID).Str("group", groupID).Bool("member", member).Msg("access: remove from group")
	httputil.RespondWithJSON(w, http.StatusOK, map[string]bool{"member": member})
}
