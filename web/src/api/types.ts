export interface User { id:string; name:string; email:string; is_admin:boolean; created_at:string }
export interface Organization {id:string; name:string; slug:string; role?:string}
export interface Session {user:User;csrf_token:string;idle_expires_at:string;expires_at:string;idle_timeout_seconds:number;max_lifetime_seconds:number;organizations:Organization[];can_administer_platform:boolean}
export interface DeploymentSummary {id:string;status:string;commit_sha:string;branch:string;target?:string;created_at:string}
export interface Project {id:string;name:string;slug:string;org_id:string;default_branch:string;database_enabled:boolean;git_url:string;role?:string;created_at:string;manual_deploy?:boolean;verify_first?:boolean;root_dir?:string;github_repo?:string;github_confirmed?:boolean;kind?:'app'|'page';latest?:DeploymentSummary;live_url?:string;app_protected?:boolean;owner_id?:string;maintenance?:Outage;disabled?:Outage}
export interface Outage {reason:string;since:string;by:string;back_at?:string;by_admin?:boolean}
export interface Deployment {id:string;project_id:string;commit_sha:string;branch:string;trigger:string;triggered_by?:string;triggered_by_email?:string;status:string;target?:string;wait_reason?:string;created_at:string;started_at?:string;completed_at?:string;cold_response_ms?:number;warm_response_ms?:number;error_message?:string;deployed_url?:string;build_log?:string;revision_id?:string;source_deployment_id?:string;checks?:CheckResult[];checks_override?:string;tasks?:TaskRun[]}
export interface TaskRun {id:string;task:string;trigger?:string;started_by?:string;started_by_email?:string;branch?:string;started_at:string;finished_at?:string;http_status?:number;error?:string;output?:string;output_dropped?:number}
export interface Task {name:string;trigger:string;path:string;timeout_seconds:number;progress?:boolean}
export interface TasksInfo {tasks:Task[];runs:TaskRun[];latest?:TaskRun[]}
export interface CheckFinding {file:string;line:number;rule:string;package?:string;version?:string;severity?:string;fixed?:string;dev?:boolean}
export interface CheckResult {check:string;result:'passed'|'failed'|'blocked'|'not_run'|string;message?:string;findings?:CheckFinding[]}
export interface LiveFinding extends CheckFinding {found_at:string}
export interface LiveCheck {status:'off'|'not_live'|'waiting'|'passed'|'failed'|'not_run'|string;deployment_id?:string;commit_sha?:string;checked_at?:string;message?:string;findings?:LiveFinding[];overdue_since?:string}
export interface Capabilities {databases:boolean;github:boolean;preview_links:boolean;jobs:boolean;runtime_history:boolean;pages?:boolean;public_needs_reason?:boolean}
export interface PublishResponse {project:Project;deployment:Deployment;url:string;version:number;created:boolean}
export interface Preview {branch:string;commit_sha?:string;url?:string;database?:'own'|'production'}
export interface Job {name:string;schedule:string;path:string;timeout_seconds:number;next_run:string}
export interface JobRun {id:string;job:string;trigger:string;started_at:string;finished_at?:string;http_status?:number;error?:string}
export interface JobsInfo {jobs:Job[];runs:JobRun[];latest?:JobRun[]}
export interface AccessEntry {team:string;role:string}
export interface TeamInfo {id:string;slug:string;name:string;scim_group_id?:string;scim_group_name?:string;members?:string[]}
export interface SCIMGroupSummary {id:string;display_name:string}
export interface OrgMember {user_id:string;email?:string;role:string}
export interface OrgDetail {id:string;name:string;slug:string;role?:string;members?:OrgMember[];teams?:TeamInfo[]}
export interface TokenRecord {id:string;name:string;prefix:string;created_at:string;last_used_at?:string;expires_at?:string}
export interface CreatedToken {token:string;api_token:TokenRecord}
export interface ServiceAccount {id:string;name:string;email:string;created_at:string}
export interface AdminProject extends Project {owner_email?:string;owner_status?:string;needs_owner?:boolean}
export interface UserSummary {id:string;email:string;name:string;status:string;project_count:number}
export interface ProjectActivity {action:string;actor:string;time:string;detail?:Record<string,string>}
export interface AuditEvent {seq:number;action:string;actor:string;names?:Record<string,string>;target_type:string;target_id:string;time:string}
export interface ActivityItem {id:string;project_slug:string;status:string;commit_sha:string;trigger:string;created_at:string;error_message?:string;wait_reason?:string}
export interface Activity {queue:ActivityItem[];failures:ActivityItem[]}
export type HealthState = 'healthy'|'degraded'|'unknown';
export interface Observation {component:string;name:string;state:HealthState;reason?:string;detail?:Record<string,string>;checked_at:string}
export interface PlatformStatus extends Capabilities {checked_at:string;components:Observation[];ready:boolean}
export interface DatabaseInfo {engine:string;host:string;port:number;db_name:string;db_user:string;connection_url?:string}
export type EnvTarget = 'build'|'app'|'both';
export interface EnvVar {key:string;value?:string;secret:boolean;for:EnvTarget}
export interface LogEvent {id:number;time:string;source:string;message:string}
export interface LogHistory {events:LogEvent[];next_token?:string}

export type QuotaKind = 'org_projects'|'user_projects'|'user_pages'|'org_builds'|'project_builds';
export type QuotaValues = Record<QuotaKind, number>;
export type QuotaOverrides = Record<QuotaKind, number|null>;
export interface MemberQuota {email:string;owned:number;limit:number;member_limit:number|null}
export interface OrgQuota {org:Organization;ceilings:QuotaValues;limits:QuotaOverrides;effective:QuotaValues;ceiling_overrides?:QuotaOverrides;usage:{projects:number;active_builds:number};members:MemberQuota[];can_set_ceilings:boolean}
export interface AdminQuotas {defaults:QuotaValues;orgs:OrgQuota[]}
export interface Allowance {owned:number;owned_limit:number;projects:number;projects_limit:number;builds:number;builds_limit:number}
export interface SCIMToken {id:string;prefix:string;created_at:string;created_by:string;expires_at:string|null;revoked_at:string|null;last_used_at:string|null}
export interface AdminIdentity {sso:{enabled:boolean;issuer?:string;client_id?:string;callback_url?:string;idle_timeout_seconds?:number;max_lifetime_seconds?:number};scim:{base_url:string;state:'off'|'active'|'expiring'|'overlap';expires_at:string|null;tokens:SCIMToken[];lifetimes:number[]}}
export interface CreatedSCIMToken {token:string;base_url:string;expires_at:string|null}
export interface AppGrant {project_id:string;subject_type:'team'|'user';subject_id:string;role:string;name:string;created_at:string}
export interface AppAuthInfo {protected:boolean;available:boolean;grants:AppGrant[];public_request?:string;public_needs_approval?:boolean}

export type UsageRange = '24h'|'7d'|'30d';
export interface UsagePoint {at:string;value:number}
export interface UsageReport {
  range:UsageRange; from:string; to:string; step:'1h'|'6h'|'1d';
  traffic:null|{requests:UsagePoint[];requests_next:UsagePoint[];errors_5xx:UsagePoint[];errors_4xx:UsagePoint[];
    totals:{requests:number;requests_next:number;errors_5xx:number;errors_4xx:number;error_rate:number|null;cpu_ms_per_request:number|null;bytes_served:number}};
  traffic_error?:string;
  people?:{daily:UsagePoint[];distinct:number;recorded_since:string|null};
  deploys:{count:number;failed:number;failure_rate:number|null;median_build_seconds:number|null;series:UsagePoint[]};
  cost?:{requests_usd:number;cpu_usd:number;memory_usd:number;total_usd:number;estimate_note:string;
    prices:{requests_per_million:number;cpu_per_vcpu_second:number;memory_per_gb_second:number;source:string;as_of:string}};
}
export interface UsageProjectRow {slug:string;name:string;org_id:string;org_name:string;requests:number;errors_5xx:number;error_rate:number|null;people:number|null;deployments:number;failed:number;cost_usd:number;traffic_error?:string}
export interface UsageAttention {slug:string;name:string;reason:'errors'|'failed_deployments'|'idle'|'traffic_unavailable';detail:string}
export interface UsageOverview {
  range:UsageRange; from:string; to:string; step:'1h'|'6h'|'1d';
  totals:{requests:number;errors_5xx:number;error_rate:number|null;people:number|null;deployments:number;failed:number;cost_usd:number;projects_counted:number;projects_total:number};
  requests:UsagePoint[]; projects:UsageProjectRow[]; attention:UsageAttention[];
  by_org?:{org_id:string;org_name:string;projects:number;requests:number;cost_usd:number}[];
}
export interface AppInventoryItem {slug:string;name:string;org_id:string;org_slug?:string;org_name?:string;owner_email?:string;owner_status?:string;needs_owner:boolean;protected:boolean;public_allowed:boolean;maintenance?:Outage;disabled?:Outage;live_url?:string;live_since?:string;latest?:DeploymentSummary;people:number|null;checks_deployment?:string;checks?:CheckResult[];attention:string[];created_at:string}
export interface AppInventory {people_days:number;apps:AppInventoryItem[]}
