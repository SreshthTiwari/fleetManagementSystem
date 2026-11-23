package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
)

// Role is a coarse permission level.
type Role string

const (
	RoleOperator Role = "operator" // everything, including approving actions
	RoleAgent    Role = "agent"    // read + propose actions; can never approve
	RoleViewer   Role = "viewer"   // read-only
)

type ctxKey int

const roleKey ctxKey = 1

// Auth maps bearer tokens to roles. An empty map disables authentication and
// grants the operator role (only for tests and local experiments).
type Auth struct{ tokens map[string]Role }

// ParseTokens parses "role:token,role:token".
func ParseTokens(spec string) *Auth {
	a := &Auth{tokens: map[string]Role{}}
	for _, p := range strings.Split(spec, ",") {
		if r, t, ok := strings.Cut(strings.TrimSpace(p), ":"); ok && t != "" {
			a.tokens[t] = Role(r)
		}
	}
	return a
}

func (a *Auth) roleFor(r *http.Request) (Role, bool) {
	if len(a.tokens) == 0 {
		return RoleOperator, true
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		tok = r.URL.Query().Get("token") // WebSocket clients cannot set headers
	}
	for t, role := range a.tokens {
		if subtle.ConstantTimeCompare([]byte(t), []byte(tok)) == 1 {
			return role, true
		}
	}
	return "", false
}

// Require wraps a handler, enforcing that the caller has one of roles.
func (a *Auth) Require(h http.HandlerFunc, roles ...Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		role, ok := a.roleFor(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}
		for _, allowed := range roles {
			if role == allowed {
				h(w, r.WithContext(context.WithValue(r.Context(), roleKey, role)))
				return
			}
		}
		writeErr(w, http.StatusForbidden, "role "+string(role)+" may not perform this operation")
	}
}

func roleOf(r *http.Request) Role {
	v, _ := r.Context().Value(roleKey).(Role)
	return v
}

var (
	anyRole = []Role{RoleOperator, RoleAgent, RoleViewer}
	opsOnly = []Role{RoleOperator}
	canAsk  = []Role{RoleOperator, RoleAgent}
)

// RoleFrom returns the role authenticated by Require, for other services that
// reuse this middleware.
func RoleFrom(r *http.Request) Role { return roleOf(r) }
