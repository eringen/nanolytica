package templates

import (
	"context"
	"net/url"
	"strings"
)

type TeamOption struct{ ID, Name, Role string }
type TeamContext struct {
	ID, Name, UserID string
	CanEdit, Owner   bool
	Teams            []TeamOption
}
type teamContextKey struct{}

func WithTeam(ctx context.Context, team TeamContext) context.Context {
	return context.WithValue(ctx, teamContextKey{}, team)
}
func CurrentTeam(ctx context.Context) TeamContext {
	t, _ := ctx.Value(teamContextKey{}).(TeamContext)
	return t
}
func CanEditTeam(ctx context.Context) bool {
	t, ok := ctx.Value(teamContextKey{}).(TeamContext)
	return !ok || t.CanEdit
}
func TeamURL(ctx context.Context, path string) string {
	id := CurrentTeam(ctx).ID
	if id == "" {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "team=" + url.QueryEscape(id)
}
func TeamRoleLabel(role string) string {
	if role == "full" {
		return "Full access"
	}
	return "Read only"
}

type TeamMemberView struct {
	ID, Name, Email, Role string
	Owner                 bool
}
type TeamInviteView struct {
	ID, Email, Role, Expires string
	Expired                  bool
}
type TeamPanelView struct {
	Members              []TeamMemberView
	Invitations          []TeamInviteView
	CSRF, Message, Error string
}
