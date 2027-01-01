package store

import (
	"context"
	"errors"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

var (
	ErrNotFound      = errors.New("record not found")
	ErrAlreadyExists = errors.New("record already exists")
	// ErrDisabledByAdmin refuses to change what a platform admin disabled.
	ErrDisabledByAdmin = errors.New("a platform admin disabled the project")
	// ErrHasDatabase refuses to delete a project that still has a database.
	ErrHasDatabase = errors.New("the project still has a database")
	// ErrDisabled refuses a deployment of a disabled project.
	ErrDisabled = errors.New("the project is disabled")
	// ErrNameInCleanup refuses a slug whose deleted project isn't cleaned up
	// yet: its repository and routes are stored by slug, so a new project would
	// inherit them and then lose them.
	ErrNameInCleanup = errors.New("the name belongs to a deleted project that is still being cleaned up")
)

// Store defines the persistent storage operations required by the app2it control plane.
type Store interface {
	// Users
	CreateUser(ctx context.Context, u *models.User) error // ErrAlreadyExists on duplicate ID or email
	GetUserByID(ctx context.Context, id string) (*models.User, error)
	GetUserByEmail(ctx context.Context, email string) (*models.User, error)
	CountUsers(ctx context.Context) (int, error) // including disabled and deleted users
	// ListUsers returns users oldest first, without soft-deleted ones unless
	// includeDeleted.
	ListUsers(ctx context.Context, includeDeleted bool) ([]*models.User, error)

	// User management. Each change is written together with its audit event
	// (sealed by the store), or neither is written. Deleted users cannot be
	// changed: these return ErrNotFound for unknown and deleted users alike.
	SetUserDisabled(ctx context.Context, id string, disabled bool, ev *models.AuditEvent) error
	// SoftDeleteUser marks the user deleted by ev.ActorID with reason and
	// removes all their tokens. The record and its email are kept.
	SoftDeleteUser(ctx context.Context, id, reason string, ev *models.AuditEvent) error
	// EraseUser clears a soft-deleted user's name, email address, sign-in,
	// deletion reason and SCIM profile, and removes their quota and app
	// grants. The ID stays, and the email address can be used again. Audit
	// events and app visits, which hold only the ID, are not touched.
	// ErrNotFound unless the user is deleted and not yet erased.
	EraseUser(ctx context.Context, id string, ev *models.AuditEvent) error
	// ReplaceUserTokens revokes all the user's tokens and, if replacement is
	// non-nil, adds it. It returns how many tokens were revoked and records
	// that count in ev.Detail["revoked"].
	ReplaceUserTokens(ctx context.Context, userID string, replacement *models.APIToken, ev *models.AuditEvent) (int, error)
	// TransferProject makes newOwnerID (an existing, undeleted user) the owner.
	// It returns a *models.QuotaError when the recipient is at their
	// owned-project limit in the project's organization.
	TransferProject(ctx context.Context, projectID, newOwnerID string, ev *models.AuditEvent) error

	// Single sign-on.
	SetUserSSOSubject(ctx context.Context, userID, subject string) error // ErrAlreadyExists if another user has it
	// LinkUserSSOSubject is SetUserSSOSubject by an admin, with its audit
	// event: ErrNotFound for unknown or deleted users.
	LinkUserSSOSubject(ctx context.Context, userID, subject string, ev *models.AuditEvent) error
	GetUserBySSOSubject(ctx context.Context, subject string) (*models.User, error)
	CreateLoginRequest(ctx context.Context, r *models.LoginRequest) error
	// TakeLoginRequest returns and removes an unexpired request (single use).
	TakeLoginRequest(ctx context.Context, stateHash string) (*models.LoginRequest, error)
	CreateSession(ctx context.Context, s *models.Session) error                      // ErrNotFound if the user does not exist
	GetSessionByHash(ctx context.Context, tokenHash string) (*models.Session, error) // ErrNotFound when expired
	// Active session methods reject missing activity and either expired deadline. Touch is atomic and monotonic.
	GetActiveSession(ctx context.Context, tokenHash string, now time.Time, idle time.Duration) (*models.Session, error)
	TouchActiveSession(ctx context.Context, tokenHash string, now time.Time, idle time.Duration) (*models.Session, error)
	DeleteSession(ctx context.Context, id string) error
	CreateDeviceAuthorization(ctx context.Context, d *models.DeviceAuthorization) error                         // ErrAlreadyExists on a used user code
	GetDeviceAuthorizationByUserCode(ctx context.Context, userCode string) (*models.DeviceAuthorization, error) // unexpired only
	// ResolveDeviceAuthorization approves or denies a pending, unexpired
	// authorization on behalf of userID; ErrNotFound otherwise.
	ResolveDeviceAuthorization(ctx context.Context, id, userID string, approve bool) error
	// ClaimDeviceToken returns the unexpired authorization for the device
	// code. If it is approved and no token was issued yet, it is marked
	// issued (TokenIssued true) and the caller issues the token; an already
	// issued one returns ErrNotFound, so a token is issued at most once.
	ClaimDeviceToken(ctx context.Context, deviceCodeHash string) (*models.DeviceAuthorization, error)

	// SCIM provisioning.
	// SetSCIMProfile creates or replaces a user's profile: ErrNotFound for
	// unknown or deleted users, ErrAlreadyExists if another user has the
	// userName (compared case-insensitively).
	SetSCIMProfile(ctx context.Context, p *models.SCIMProfile) error
	GetSCIMProfile(ctx context.Context, userID string) (*models.SCIMProfile, error)
	GetSCIMProfileByUserName(ctx context.Context, userName string) (*models.SCIMProfile, error)
	// ListSCIMProfilesByExternalID returns the profiles of live users whose
	// externalId is exactly externalID (never matching an empty one).
	ListSCIMProfilesByExternalID(ctx context.Context, externalID string) ([]*models.SCIMProfile, error)
	// UpdateUserIdentity changes a user's email and name with its audit
	// event: ErrAlreadyExists if the email is taken, ErrNotFound for unknown
	// or deleted users.
	UpdateUserIdentity(ctx context.Context, userID, email, name string, ev *models.AuditEvent) error
	// SCIM groups: members must be existing, undeleted users (ErrNotFound);
	// names are unique (ErrAlreadyExists). Lists are oldest first.
	CreateSCIMGroup(ctx context.Context, g *models.SCIMGroup) error
	GetSCIMGroup(ctx context.Context, id string) (*models.SCIMGroup, error)
	ListSCIMGroups(ctx context.Context) ([]*models.SCIMGroup, error)
	UpdateSCIMGroup(ctx context.Context, g *models.SCIMGroup) error // name, external ID and the full member set
	DeleteSCIMGroup(ctx context.Context, id string) error
	// SCIM provisioning tokens. CreateSCIMToken stores t and limits
	// every other active token to expire no later than overlapUntil.
	// RevokeSCIMTokens revokes every active token. AuthenticateSCIM returns
	// the active token with this hash at now (ErrNotFound otherwise) and
	// records its use. ListSCIMTokens returns tokens newest first.
	CreateSCIMToken(ctx context.Context, t *models.SCIMToken, overlapUntil time.Time, ev *models.AuditEvent) error
	RevokeSCIMTokens(ctx context.Context, ev *models.AuditEvent) error
	AuthenticateSCIM(ctx context.Context, hash string, now time.Time) (*models.SCIMToken, error)
	ListSCIMTokens(ctx context.Context) ([]*models.SCIMToken, error)

	// Settings: GetSetting returns ErrNotFound for unset keys; SetSetting
	// writes the value with its audit event (nil for internal bookkeeping,
	// such as the audit export cursor), and an empty value unsets it.
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, value string, ev *models.AuditEvent) error

	// Quotas. GetOrgQuota returns empty
	// settings for an organization without any; ErrNotFound for an unknown
	// organization. SetMemberQuota with nil projects removes the member's limit.
	GetQuotaDefaults(ctx context.Context) (models.QuotaValues, error)
	SetQuotaDefaults(ctx context.Context, v models.QuotaValues, ev *models.AuditEvent) error
	GetOrgQuota(ctx context.Context, orgID string) (*models.OrgQuota, error)
	SetOrgQuota(ctx context.Context, q *models.OrgQuota, ev *models.AuditEvent) error
	ListMemberQuotas(ctx context.Context, orgID string) ([]*models.MemberQuota, error)
	SetMemberQuota(ctx context.Context, orgID, userID string, projects *int, ev *models.AuditEvent) error
	GetQuotaUsage(ctx context.Context, orgID string) (*models.QuotaUsage, error)

	// Organizations, teams and project grants. Every
	// change is written with its audit event. New users join the default
	// organization as members (CreateUser).
	CreateOrg(ctx context.Context, o *models.Organization, ev *models.AuditEvent) error // ErrAlreadyExists on a used slug
	GetOrgByID(ctx context.Context, id string) (*models.Organization, error)
	GetOrgBySlug(ctx context.Context, slug string) (*models.Organization, error)
	ListOrgs(ctx context.Context) ([]*models.Organization, error) // oldest first
	// SetOrgMember adds a member or changes their role (owner or member):
	// ErrNotFound for an unknown organization or an unknown or deleted user.
	SetOrgMember(ctx context.Context, orgID, userID, role string, ev *models.AuditEvent) error
	// RemoveOrgMember also removes the user from the organization's teams.
	RemoveOrgMember(ctx context.Context, orgID, userID string, ev *models.AuditEvent) error
	ListOrgMembers(ctx context.Context, orgID string) ([]*models.OrgMembership, error) // undeleted users, by user ID
	ListUserOrgs(ctx context.Context, userID string) ([]*models.OrgMembership, error)
	CreateTeam(ctx context.Context, t *models.Team, ev *models.AuditEvent) error // ErrAlreadyExists on a slug used in the org
	GetTeam(ctx context.Context, orgID, slug string) (*models.Team, error)
	GetTeamByID(ctx context.Context, id string) (*models.Team, error)
	ListTeams(ctx context.Context, orgID string) ([]*models.Team, error) // by slug
	DeleteTeam(ctx context.Context, id string, ev *models.AuditEvent) error
	// SetTeamMember adds (member true) or removes a user. Added users must be
	// members of the team's organization (ErrNotFound otherwise).
	SetTeamMember(ctx context.Context, teamID, userID string, member bool, ev *models.AuditEvent) error
	// LinkTeam makes a team take its members from a SCIM group ("" unlinks);
	// ErrAlreadyExists if another team is linked to the group.
	LinkTeam(ctx context.Context, teamID, scimGroupID string, ev *models.AuditEvent) error
	// ListUserTeams returns the teams a user is an effective member of.
	ListUserTeams(ctx context.Context, userID string) ([]*models.Team, error)
	// SetProjectGrant gives a team of the project's organization a role on
	// it (viewer, builder or maintainer); role "" revokes (ErrNotFound if
	// there was none).
	SetProjectGrant(ctx context.Context, projectID, teamID, role string, ev *models.AuditEvent) error
	ListProjectGrants(ctx context.Context, projectID string) ([]*models.ProjectGrant, error)
	// App2it-managed authentication. GetAppAuthPolicy
	// returns an unprotected policy without grants for a project that has
	// none; ErrNotFound for an unknown project. SetAppProtection and
	// SetAppGrant refuse unknown or deleted projects (ErrNotFound) and are
	// written with their audit event (ev may be nil). SetAppGrant adds (add
	// true) or removes a grant: adding needs a team of the project's
	// organization or an undeleted user (ErrNotFound) and refuses a
	// duplicate (ErrAlreadyExists); removing an absent grant is ErrNotFound.
	GetAppAuthPolicy(ctx context.Context, projectID string) (*models.AppAuthPolicy, error)
	SetAppProtection(ctx context.Context, projectID string, protected bool, ev *models.AuditEvent) error
	// SetProjectPublic records or revokes the exemption from the sign-in
	// deploy check, in one transaction with ev.
	// It also answers a waiting SetPublicRequest.
	SetProjectPublic(ctx context.Context, projectID string, allowed bool, reason string, ev *models.AuditEvent) error
	// SetPublicRequest records that the owner asks to make the app public.
	// Turning sign-in on withdraws it.
	// SetMaintenance and SetDisabled take a project out of service, or put it
	// back (nil), with ev. A disabled project gets no new deployments:
	// CreateDeployment and QueueRollback return ErrDisabled. Unless byAdmin is
	// set, SetDisabled returns ErrDisabledByAdmin for one that a platform admin
	// disabled.
	SetMaintenance(ctx context.Context, projectID string, o *models.Outage, ev *models.AuditEvent) error
	SetDisabled(ctx context.Context, projectID string, o *models.Outage, byAdmin bool, ev *models.AuditEvent) error
	SetPublicRequest(ctx context.Context, projectID, reason string, ev *models.AuditEvent) error
	SetAppGrant(ctx context.Context, g *models.AppGrant, add bool, ev *models.AuditEvent) error
	// ListAppProtectedProjects returns the IDs of undeleted projects with
	// protection on, sorted.
	ListAppProtectedProjects(ctx context.Context) ([]string, error)
	// Sign-in transactions. CreateAppAuthRequest also removes expired ones.
	// GetAppAuthRequest returns an unexpired request not yet authorized.
	// AuthorizeAppAuthRequest sets r's user, session and code fields on that
	// request. TakeAppAuthCode returns and removes the request with this
	// code hash while the code is unexpired (single use). Each returns
	// ErrNotFound otherwise.
	CreateAppAuthRequest(ctx context.Context, r *models.AppAuthRequest) error
	GetAppAuthRequest(ctx context.Context, id string) (*models.AppAuthRequest, error)
	AuthorizeAppAuthRequest(ctx context.Context, r *models.AppAuthRequest) error
	TakeAppAuthCode(ctx context.Context, codeHash string) (*models.AppAuthRequest, error)
	// MarkAppSignIn records that a browser session signed in to host and
	// reports whether it is the first time; ErrNotFound for an unknown session.
	MarkAppSignIn(ctx context.Context, sessionID, host string) (first bool, err error)
	// RecordAppVisit notes that userID used projectID's protected app on the
	// UTC day of at (usage analytics). Repeats are no-ops.
	RecordAppVisit(ctx context.Context, projectID, userID string, at time.Time) error
	// AppVisitCounts returns people per UTC day in [from, to), oldest first
	// (days without visits omitted), and distinct people over the range. The
	// range is widened to the whole UTC days it touches.
	AppVisitCounts(ctx context.Context, projectID string, from, to time.Time) ([]DayCount, int, error)
	// PruneAppVisits deletes visits on days before before.
	PruneAppVisits(ctx context.Context, before time.Time) error
	// AppVisitDistinct counts distinct people with visits to any of the
	// projects on the UTC days [from, to) touches (widened like
	// AppVisitCounts). No projects means 0.
	AppVisitDistinct(ctx context.Context, projectIDs []string, from, to time.Time) (int, error)
	// Token-signing keys, oldest first. DeleteAppAuthKey: ErrNotFound if absent.
	CreateAppAuthKey(ctx context.Context, k *models.AppAuthKey) error
	ListAppAuthKeys(ctx context.Context) ([]*models.AppAuthKey, error)
	DeleteAppAuthKey(ctx context.Context, id string) error

	// Audit log: append-only, hash-chained (models.VerifyAuditChain).
	AppendAuditEvent(ctx context.Context, ev *models.AuditEvent) error // seals ev; ErrAlreadyExists on a duplicate ID
	// ListAuditEvents returns up to limit events with Seq > afterSeq, ascending.
	ListAuditEvents(ctx context.Context, afterSeq int64, limit int) ([]*models.AuditEvent, error)
	// LatestAuditEvents returns the newest limit events, ascending.
	LatestAuditEvents(ctx context.Context, limit int) ([]*models.AuditEvent, error)
	// ListTargetAuditEvents returns the latest limit events about one target
	// (such as "project", id), newest first.
	ListTargetAuditEvents(ctx context.Context, targetType, targetID string, limit int) ([]*models.AuditEvent, error)

	// API tokens
	CreateAPIToken(ctx context.Context, t *models.APIToken) error // ErrNotFound if the user does not exist or is deleted
	GetAPITokenByHash(ctx context.Context, hash string) (*models.APIToken, error)
	ListAPITokensByUser(ctx context.Context, userID string) ([]*models.APIToken, error) // oldest first
	ListAPITokens(ctx context.Context) ([]*models.APIToken, error)                      // everyone's, oldest first
	TouchAPIToken(ctx context.Context, id string, usedAt time.Time) error
	DeleteAPIToken(ctx context.Context, userID, id string) error // ErrNotFound unless the token belongs to userID

	// Projects
	// CreateProject returns a *models.QuotaError when the organization or the
	// owner is at its project limit, and ErrNameInCleanup while a deleted
	// project with the slug is being cleaned up.
	CreateProject(ctx context.Context, p *models.Project) error
	GetProjectByID(ctx context.Context, id string) (*models.Project, error)
	// GetProjectBySlug doesn't find deleted projects, which keep their builds.
	GetProjectBySlug(ctx context.Context, slug string) (*models.Project, error)
	ListProjects(ctx context.Context) ([]*models.Project, error)
	ListProjectsByOwner(ctx context.Context, ownerID string) ([]*models.Project, error) // oldest first
	UpdateProject(ctx context.Context, p *models.Project) error
	DeleteProject(ctx context.Context, id string) error
	// SoftDeleteProject turns the project into a tombstone: it renames
	// the slug (models.TombstoneSlug), records who deleted it and why, fails
	// its queued deployments, and appends ev, atomically. It returns
	// ErrHasDatabase while a database exists, ErrNotFound for unknown or
	// already deleted projects, and, unless byAdmin is set, ErrDisabledByAdmin
	// for one that a platform admin disabled. ListProjects and ListProjectsByOwner omit
	// deleted projects; GetProjectByID still returns them.
	SoftDeleteProject(ctx context.Context, id, deletedBy, reason string, byAdmin bool, ev *models.AuditEvent) (*models.Project, error)
	// ListDeletedProjects returns tombstones whose resources are not yet
	// cleaned up, oldest deletion first.
	ListDeletedProjects(ctx context.Context) ([]*models.Project, error)
	// ListAllDeletedProjects returns every tombstone, latest deletion first.
	ListAllDeletedProjects(ctx context.Context) ([]*models.Project, error)
	// PurgeProjectData removes a tombstone's remaining rows (environment
	// variables, previews, jobs, access) and sets CleanedAt, which frees its
	// slug. Its logs stay: deployments, job and task runs, and app visits.
	PurgeProjectData(ctx context.Context, id string) error

	// Deployments
	CreateDeployment(ctx context.Context, d *models.Deployment) error
	GetDeploymentByID(ctx context.Context, id string) (*models.Deployment, error)
	ListDeploymentsByProject(ctx context.Context, projectID string) ([]*models.Deployment, error)
	// QueueRollback creates the QUEUED rollback deployment d, turns on the
	// project's ManualDeploy if it was off, and appends ev, all atomically.
	// It reports whether auto-deploy was paused by this call.
	QueueRollback(ctx context.Context, d *models.Deployment, ev *models.AuditEvent) (paused bool, err error)
	UpdateDeploymentStatus(ctx context.Context, id string, status models.DeploymentStatus, errMsg string) error
	UpdateDeploymentSuccess(ctx context.Context, id, functionARN, deployedURL string) error
	// ReconcileDeploymentURLs changes only URLs of READY releases with a revision
	// ARN in this project. Other fields and timestamps remain unchanged.
	ReconcileDeploymentURLs(ctx context.Context, projectID, url string) error

	// ClaimNextDeployment atomically picks the next deployment to build and
	// marks it BUILDING with StartedAt set. A lane (models.DeploymentLane)
	// with a deployment BUILDING or DEPLOYING is passed over, as is a project
	// or organization at its build limit: those deployments stay
	// QUEUED. A project's QUEUED deployments are considered oldest first; a
	// push-triggered one with a newer QUEUED deployment of the same branch
	// behind it is marked SKIPPED instead (other triggers are never skipped).
	// Returns ErrNotFound when nothing is claimable.
	ClaimNextDeployment(ctx context.Context) (*models.Deployment, error)
	// Ping checks the store answers (Postgres: a round trip through the
	// pool) and reports pool usage; stores without a pool return zero stats.
	Ping(ctx context.Context) (PoolStats, error)
	// BuildQueueSummary counts QUEUED and BUILDING/DEPLOYING deployments
	// across all projects in one bounded query, with the oldest QUEUED
	// created_at (zero when none).
	BuildQueueSummary(ctx context.Context) (BuildQueue, error)
	// LatestRelease returns the most recently completed READY deployment
	// with a function ARN, in a project that is not deleted, or ErrNotFound.
	// BuildLog is not populated.
	LatestRelease(ctx context.Context) (*models.Deployment, error)
	// AcquireRelease gives a DEPLOYING deployment its project's release lease
	// and reports whether it holds it: one release per project at a
	// time. A lease held by a deployment no longer DEPLOYING is free.
	// ErrNotFound unless the deployment is DEPLOYING.
	AcquireRelease(ctx context.Context, deploymentID string) (bool, error)
	// FinishBuild records a build's outcome. It returns ErrNotFound unless
	// the deployment is still BUILDING.
	FinishBuild(ctx context.Context, id string, r models.BuildResult) error
	// FinishDeploy records a release's outcome. It returns ErrNotFound unless
	// the deployment is DEPLOYING.
	FinishDeploy(ctx context.Context, id string, o models.DeployOutcome) error
	// FailStaleBuilds marks BUILDING or DEPLOYING deployments started before
	// cutoff as FAILED with errMsg, recovering from a crashed worker. It
	// returns how many were failed.
	FailStaleBuilds(ctx context.Context, cutoff time.Time, errMsg string) (int, error)

	// Previews. TouchPreview creates the branch's preview, allocating a
	// unique label that no project slug uses, or records a new push to it; it
	// clears any removal request. ListExpiredPreviews returns previews whose
	// removal was requested or whose last push is before idleBefore.
	TouchPreview(ctx context.Context, projectID, slug, branch string, at time.Time) (*models.Preview, error)
	GetPreview(ctx context.Context, projectID, branch string) (*models.Preview, error)
	ListPreviews(ctx context.Context, projectID string) ([]*models.Preview, error) // by branch
	SetPreviewDeployment(ctx context.Context, projectID, branch, deploymentID, commitSHA, url, database string) error
	RequestPreviewRemoval(ctx context.Context, projectID, branch string) error
	ListExpiredPreviews(ctx context.Context, idleBefore time.Time) ([]*models.Preview, error)
	// DeletePreview forgets a preview that ListExpiredPreviews(idleBefore)
	// would return. It returns ErrNotFound if a push has revived it since.
	DeletePreview(ctx context.Context, projectID, branch string, idleBefore time.Time) error

	// Scheduled jobs. SetJobs replaces the project's jobs with jobs,
	// keeping NextRun of a job whose schedule did not change. ClaimJob moves a
	// job's NextRun from due to next only if it is still due, so one run
	// starts per scheduled time.
	SetJobs(ctx context.Context, projectID string, jobs []models.Job) error
	ListJobs(ctx context.Context, projectID string) ([]models.Job, error) // by name
	ListDueJobs(ctx context.Context, now time.Time) ([]models.Job, error)
	ClaimJob(ctx context.Context, projectID, name string, due, next time.Time) (bool, error)
	CreateJobRun(ctx context.Context, r *models.JobRun) error
	FinishJobRun(ctx context.Context, id string, finished time.Time, status int, errMsg string) error
	// InterruptJobRuns finishes every run that started before at and is still
	// open, with errMsg and no HTTP status, and returns how many it closed.
	InterruptJobRuns(ctx context.Context, at time.Time, errMsg string) (int, error)
	ListJobRuns(ctx context.Context, projectID, job string, limit int) ([]*models.JobRun, error) // newest first; job "" = all

	// Runs of deploy tasks, like job runs. ListTaskRuns returns the runs of
	// the given deployments, oldest first.
	CreateTaskRun(ctx context.Context, r *models.TaskRun) error
	FinishTaskRun(ctx context.Context, id string, finished time.Time, status int, errMsg, output string, dropped int64) error
	InterruptTaskRuns(ctx context.Context, at time.Time, errMsg string) (int, error)
	ListTaskRuns(ctx context.Context, projectID string, deploymentIDs []string) ([]*models.TaskRun, error)
	// Runs started by hand, newest first; task "" lists every task's.
	ListManualTaskRuns(ctx context.Context, projectID, task string, limit int) ([]*models.TaskRun, error)
	GetTaskRun(ctx context.Context, projectID, id string) (*models.TaskRun, error)
	// SaveTaskOutput replaces the kept answer of a run that hasn't finished.
	SaveTaskOutput(ctx context.Context, id, output string, dropped int64) error

	// Daily dependency checks of live apps. ListLiveReleases names each
	// project's live release. SaveLiveCheck replaces a project's check, except
	// its CreatedAt, and appends evs with it; ErrNotFound for a deleted project.
	ListLiveReleases(ctx context.Context) ([]*models.LiveRelease, error)
	ListLiveChecks(ctx context.Context) ([]*models.LiveCheck, error)
	SaveLiveCheck(ctx context.Context, c *models.LiveCheck, evs []*models.AuditEvent) error

	// Environment Variables
	SetEnvVar(ctx context.Context, ev *models.EnvVar) error
	GetEnvVarsByProject(ctx context.Context, projectID string) ([]*models.EnvVar, error)
	DeleteEnvVar(ctx context.Context, projectID, key string) error

	// Database Resources
	SaveDatabaseResource(ctx context.Context, db *models.DatabaseResource) error
	GetDatabaseResourceByProject(ctx context.Context, projectID string) (*models.DatabaseResource, error)
	DeleteDatabaseResource(ctx context.Context, projectID string) error

	// Preview databases: a branch preview's own database (db.Branch is set).
	SavePreviewDatabase(ctx context.Context, db *models.DatabaseResource) error
	GetPreviewDatabase(ctx context.Context, projectID, branch string) (*models.DatabaseResource, error)
	// ListPreviewDatabases returns a project's preview databases by branch,
	// without their ConnectionURL.
	ListPreviewDatabases(ctx context.Context, projectID string) ([]*models.DatabaseResource, error)
	DeletePreviewDatabase(ctx context.Context, projectID, branch string) error

	// Close cleanly terminates connections
	Close() error
}

// PoolStats describes the metadata database connection pool.
type PoolStats struct {
	// InUse is the number of connections currently acquired; Max the pool size.
	InUse, Max int32
}

// BuildQueue summarizes builds waiting and running across all projects.
type BuildQueue struct {
	// Queued counts QUEUED deployments; Building counts BUILDING and DEPLOYING.
	Queued, Building int
	// OldestQueued is the earliest QUEUED created_at in UTC, zero when
	// nothing is queued.
	OldestQueued time.Time
}

// now matches the microsecond precision of Postgres TIMESTAMPTZ so values read
// back compare equal to the ones written, in every Store.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// timestamp defaults a zero time to now and normalizes others to UTC
// microseconds.
func timestamp(t time.Time) time.Time {
	if t.IsZero() {
		return now()
	}
	return t.UTC().Truncate(time.Microsecond)
}

// DayCount is the number of people who used an app on one UTC day.
type DayCount struct {
	Day    time.Time
	People int
}
