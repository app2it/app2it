package appauth

import (
	"context"
	"sort"

	"github.com/appit-platform/appit/pkg/models"
)

// AccessStore is the part of store.Store access evaluation reads.
type AccessStore interface {
	GetAppAuthPolicy(ctx context.Context, projectID string) (*models.AppAuthPolicy, error)
	ListUserTeams(ctx context.Context, userID string) ([]*models.Team, error)
}

// Roles returns u's app roles on project p (D86): the distinct role names
// of every grant that names u or one of u's teams, sorted; otherwise
// [DefaultAppRole] when management (u's project management role) is at
// least viewer; otherwise nil, meaning no access. Disabled, deleted and
// service accounts never have access. It does not check whether p is
// protected.
func Roles(ctx context.Context, st AccessStore, u *models.User, p *models.Project, management models.ProjectRole) ([]string, error) {
	if u == nil || !u.Active() || u.IsService {
		return nil, nil
	}
	policy, err := st.GetAppAuthPolicy(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	teams, err := st.ListUserTeams(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, t := range teams {
		mine[t.ID] = true
	}
	set := map[string]bool{}
	for _, g := range policy.Grants {
		if (g.SubjectType == models.AppGrantUser && g.SubjectID == u.ID) || (g.SubjectType == models.AppGrantTeam && mine[g.SubjectID]) {
			set[g.Role] = true
		}
	}
	if len(set) == 0 {
		if management >= models.RoleViewer {
			return []string{models.DefaultAppRole}, nil
		}
		return nil, nil
	}
	roles := make([]string, 0, len(set))
	for r := range set {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	return roles, nil
}
