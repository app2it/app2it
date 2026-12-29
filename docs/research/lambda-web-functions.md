# AWS Lambda Web Functions: Research Notes

> **As of October 13, 2026.** Lambda Web Functions launched on October 12, 2026, so details will change. Every fact below carries one of three labels:
> * **Verified:** confirmed in this repository (SDK types, tests, or a probe).
> * **Reported:** from AWS's announcement or launch-week write-ups (see [Sources](#sources)).
> * **Unverified:** an assumption app2it relies on that still needs a real AWS deploy.
>
> Implementation: [`pkg/deployer`](../../pkg/deployer/deployer.go).

## What it is

A new serverless compute primitive. The app is an ordinary HTTP server that listens on a port; there's no event handler and no JSON event. AWS runs it in Firecracker microVMs, like other Lambda functions. **Reported.**

Existing Lambda functions are now called **Lambda Event Functions**. AWS describes this as a naming-only change. **Reported.**

## API surface

It's a **separate service**, not a mode of `lambda:CreateFunction`.
* **Go SDK:** `github.com/aws/aws-sdk-go-v2/service/lambdaweb`, v1.2.1 at the time of writing. The classic `service/lambda` module (v1.112.2) has no Web Functions fields. **Verified.**
* **AWS CLI:** the `aws lambda-web …` commands, labeled experimental. They first appeared in awscli 2.37.12; 2.37.13 has the full set. The repo machine has awscli 2.11.15, which is too old (it's only needed for manual work). **Reported**, plus the local version **Verified**.

### Operations (SDK v1.2.1) **Verified**

| Area | Operations |
|---|---|
| Functions | `CreateWebFunction`, `GetWebFunction`, `ListWebFunctions`, `DeleteWebFunction` |
| Revisions | `CreateWebFunctionRevision`, `GetWebFunctionRevision`, `ListWebFunctionRevisions`, `DeleteWebFunctionRevision` |
| Endpoints | `CreateWebFunctionEndpoint`, `GetWebFunctionEndpoint`, `ListWebFunctionEndpoints`, `UpdateWebFunctionEndpoint`, `DeleteWebFunctionEndpoint` |
| Policies | `PutResourcePolicy`, `GetResourcePolicy`, `DeleteResourcePolicy` |
| Other | `GetWebAccountSettings`, `TagResource`, `UntagResource`, `ListTags` |

### Resource model **Verified** (SDK types)

```
WebFunction  (name, state: Pending|Active|Failed|Deleting)
 ├── Revision   immutable; one per code or config change
 │     BuildConfig:   CodeConfig.S3Object{Bucket, Key, VersionId}, RuntimeConfig.Runtime
 │     ServiceConfig: ExecutionRoleArn (required), EnvironmentVariables, TimeoutSeconds (3–900, default 30),
 │                    MaxConcurrencyPerEnvironment (1–128, default 64), EgressNetworkConnectorArn, TelemetryConfig
 │     state: Pending|Active|Failed, plus Errors[]{Attribute, ErrorCode, ErrorMessage}
 └── Endpoint   an HTTPS domain that routes traffic to revisions by weight
       EndpointType:       HomeRegion | MultiRegion | PerRegion
       AuthType:           ApplicationManaged (open) | IamAuth (SigV4/SigV4a)
       AutoDeploymentMode: LatestRevision | Disabled (default)
       RevisionWeights:    [{RevisionId, Weight 1–100}]
       ScalingConfig.MaxEnvironments (2–10000), ThrottleConfig
       state: Pending|Active|Failed|Deleting; UpdateStatus: InProgress|Successful|Failed
```

* `CreateWebFunction` takes a `RevisionConfig` and an `EndpointConfig` together, so a first deploy is a single call. **Verified.**
* Errors are typed: `ResourceNotFoundException`, `ConflictException`, `ValidationException`, `ThrottlingException`, `ServiceQuotaExceededException`, `AccessDeniedException`, and `InternalServerException`. **Verified.**
* In CloudFormation and SAM: `AWS::Serverless::WebFunction` expands into `AWS::Lambda::WebFunction`, `…::WebFunctionRevision`, `…::WebFunctionEndpoint`, and an IAM role. Resource policies use `ResourceArn`; the documented `FunctionResourceArn` is rejected. **Reported.**

## Runtime contract

| Topic | Detail | Status |
|---|---|---|
| Runtime | `nodejs24.x` only at launch (the image has Node 24.21, npm 11, and corepack). `nodejs26.x` and a `python3.15` preview came later: see [AWS features from late 2026](aws-features-december-2026.md) | Reported; image contents Verified |
| Architecture | arm64 only; Amazon Linux 2023, glibc 2.34 | Reported; image Verified |
| Size | 2 vCPU / 2 GB per environment at launch | Reported |
| Entry point | The runtime `import()`s `/var/task/index.js`, or the path in `AWS_LAMBDA_NODEJS_ENTRYPOINT`, with a **9-second import timeout** | Reported |
| Listening | The app must listen on `AWS_LAMBDA_HTTP_ENDPOINT` (`0.0.0.0:3000`). The runtime polls it every 5ms, then calls `POST /2025-09-01/ready` | Reported |
| Code | Loaded from a **versioned** S3 bucket that `lambda.amazonaws.com` can read; no direct zip upload | Reported; `VersionId` field Verified |
| Concurrency | Up to 128 concurrent requests per environment (default 64); the platform also learns its own limit | Reported; bounds Verified |
| Request timeout | `504 Runtime.RequestTimeout` at `TimeoutSeconds` + 1 | Reported |
| Idle lifetime | About 5 minutes without traffic | Reported |
| Shutdown | 1s after `SIGTERM`, then `Runtime.SpinDownTimeout` | Reported |
| Billing | Active CPU time, plus memory for as long as the environment exists | Reported |

**How app2it fits the contract:** it sets `PORT=3000`, so existing `process.env.PORT` apps work. It sets `AWS_LAMBDA_NODEJS_ENTRYPOINT=<entry>`, using the entry file the builder detected. Builds run in `public.ecr.aws/lambda/nodejs:24` on linux/arm64, so native modules match production.

## Gotchas **Reported**

* **No WebSockets.** Server-sent events (streaming responses) work.
* **Request bodies are half-duplex:** read the entire body before writing the response.
* **No Lambda extensions or telemetry API.** `/2020-01-01/extension/register`, `/2022-07-01/telemetry`, and `/runtime/invocation/next` return 404.
* **Sparse environment:** `PATH`, `HOME`, `_HANDLER`, `AWS_LAMBDA_FUNCTION_NAME`, and `AWS_LAMBDA_LOG_GROUP_NAME` are absent; `AWS_ACCOUNT_ID` is present. The function name and revision come from the runtime's `/load` response.
* **Response headers are barely filtered.** Client-supplied `x-forwarded-for` and `server` headers reached the client in testing. Don't trust forwarding headers without a front door you control.
* **Logs are stored twice:** in `/aws/lambda/web/<function>.local` in each running region, and copied to `/aws/lambda/web/<function>` in the home region. Neither expires by default, so set retention.
* **Throttling:** setting `MaxEnvironments` low (for example 4) produced `429 Platform.EndpointMaxEnvThrottle`. Leaving it unset avoided that.
* **SAM CLI 1.168.0 doesn't package a local `CodeUri`.** Upload the zip yourself and pass the `VersionId`.

## Networking and routing

* **Endpoint domains** have the form `<domain-id>.<shard-id>.lambda-web.<region>.on.aws`. `MultiRegion` endpoints also get `<domain-id>.lambda-web.global.on.aws`, routed by latency on a best-effort basis. **Reported.**
* **VPC access** goes through a **Lambda network connector**: `ServiceConfig.EgressNetworkConnectorArn` takes a fully qualified ARN, including the connector version. Revisions that use a connector support only `HomeRegion` endpoints. **Verified** (SDK docs). The Lambda Core API and CloudFormation create connectors. In a test on December 29, 2026, all outside traffic we tried left through the connector, it followed the subnet's route table, functions used the VPC's DNS resolver and had no IPv6 address, and two functions on one connector shared a source address ([details](../design/app-internet-allow-list.md#test-on-aws-december-29-2026)). **Verified**.
* **Serving under your own domain** (app2it uses `*.apps.example.com`): endpoints have no native custom-domain option that I found. The recommended front door is CloudFront with an `IamAuth` endpoint, an origin access control of type `lambda` that always signs, and a resource policy granting `cloudfront.amazonaws.com` the `lambda:InvokeWebFunctionEndpoint` action. **Reported.** app2it's analysis is in [`docs/design/phase6-routing.md`](../design/phase6-routing.md).

## Pricing **Reported** (October 18, 2026)

US East (N. Virginia), Arm, as reported at launch by third parties (not yet
checked against the AWS pricing page): requests $0.30 per million, active vCPU
$0.0000276944 per vCPU-second, memory $0.0000036667 per GB-second for as long as
an environment exists, 1 ms granularity. A worked example (10M requests/month,
50 ms active CPU each, one environment all month at ~0.29 GB) totals about
$19.61. Sources: [Classmethod](https://dev.classmethod.jp/en/articles/aws-lambda-web-functions-ga-express/),
[AWS Builder Center](https://builder.aws.com/content/3KgdjNoXaCVsE5cpXwlOXiGModm/aws-lambda-web-functions-bring-your-http-server-leave-the-handler-behind).
User-facing guidance: [cold-starts.md](../users/cold-starts.md).

## Regions and quotas **Reported**

* **Launch regions:** us-east-1, us-east-2, us-west-2, ap-northeast-1, eu-west-1. A function homed in one region can deploy to others.
* **Documented quotas:** 2,000 vCPUs and 100,000 requests per second per region.
* **A new account showed** 200 vCPUs (100 environments) and 10,000 requests per second (`get-web-account-settings`).
* **Endpoints (verified Oct 19):** each named endpoint gets its own domain; a
  revision can serve several endpoints at once (promote reuses the revision
  serving `next`); `DeleteWebFunctionEndpoint` removes a preview cleanly; a
  resource policy on `…/endpoint/*` covers all of a function's endpoints for
  CloudFront. Whether warm environments carry over between endpoints is
  unknown: the first live request after warming at `next` was only 30–80 ms
  faster for a small app.
* **Per function (verified Oct 19, `GetWebAccountSettings` on the reference account):** `MaxEndpointsPerFunction` 10 and `MaxRevisionsPerFunction` 50. app2it caps previews at 8 per project and prunes revisions no endpoint serves beyond the newest 10.

## Local emulation

* **Floci** (2.2.0, community edition) doesn't emulate `lambda-web`: its health list has no such service, and a probe returned 404. **Verified.** See [`floci.md`](floci.md).
* **LocalStack** announced Web Functions support for "LocalStack for AWS" customers (paid). **Reported.**
* **app2it tests** use a fake of the `deployer.API` interface, plus an opt-in real-AWS test (`APP2IT_TEST_LAMBDAWEB=1`), now passed for first and subsequent deployments in us-east-1.

## Real-AWS verification (October 13, 2026)

`terraform apply` provisioned the prerequisites in us-east-1, and
`scripts/aws-real-test.sh` passed (22.01 seconds). The test uploaded versioned
bundles with a nested entry, created a Web Function, then deployed a second
revision at the same endpoint. Both returned HTTP 200 with the expected body.
Cleanup deleted the temporary function (confirmed missing) and both S3 object
versions. Terraform prerequisites remain available for later work.

| Finding | Evidence and status |
|---|---|
| Entrypoint | `dist/server.js` relative to the bundle root works on both revisions. **Verified in AWS**, consistent with [AWS environment-variable documentation](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-revisions-env-vars.html). app2it now uses this documented form; absolute paths were not tested. |
| Disabled auto-deployment | First endpoint had `{initial revision: 100}` before app2it switched; second deployment retained `{old revision: 100}` until the explicit update. **Verified in AWS.** |
| Execution-role trust | `aws:SourceAccount` on the trust policy caused two assume-role validation failures. The documented Lambda service trust without that condition worked. **Verified in AWS**, following [AWS execution-role instructions](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-permissions.html). |
| Bucket policy | `lambda.amazonaws.com` read access with `aws:SourceAccount`, versioning, TLS-only access, and SSE-S3 allowed both revisions to load. **Verified in AWS.** |
| Readiness | An active revision still had a pending endpoint; AWS rejected its update with `ConflictException`. app2it now waits separately for the endpoint to be active and idle. Both deployments then passed. **Verified in AWS.** |
| Operator IAM policy | Terraform created it; AWS Access Analyzer returned no findings. **Validated policy**, but the real test used existing operator credentials, not credentials restricted exclusively to this policy. |

For the minimal Node HTTP server, the first response after each switch took
779 ms and 614 ms; subsequent requests took 119 ms and 82 ms. These are single
client-observed samples including network/TLS time, not service-wide benchmarks.
Typical framework apps and idle cold starts remain unmeasured.

## Still unverified (later phases)

1. VPC networking against Aurora. The [AWS networking documentation](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-networking.html) now describes connectors, but app2it has not provisioned or exercised one.
2. Dynamic CloudFront origins with OAC (Phase 6 prototype).
3. Aurora-specific admin behavior; Postgres 17 with a non-superuser admin has passed locally (M10).

## Sources

* [AWS What's New: AWS Lambda announces Lambda Web Functions](https://aws.amazon.com/about-aws/whats-new/2026/10/aws-lambda-web-functions/) (Oct 12, 2026)
* [AWS Blog: Announcing AWS Lambda Web Functions](https://aws.amazon.com/blogs/aws/announcing-aws-lambda-web-functions-for-fast-consistent-web-app-performance-anywhere/)
* [Aidan Steele: Some notes on Lambda Web Functions](https://awsteele.com/blog/2026/10/12/some-notes-on-lambda-web-functions.html) (runtime internals, quotas, and gotchas from hands-on testing)
* [LocalStack adds support for AWS Lambda Web Functions](https://www.globenewswire.com/news-release/2026/10/13/3379951/0/en/localstack-adds-support-for-aws-lambda-web-functions-in-local-aws-sandbox-environments.html)
* `github.com/aws/aws-sdk-go-v2/service/lambdaweb` v1.2.1 source: types, enums, and field documentation

## Project runtime role scoping (October 15, 2026)

**Documentation verified, AWS acceptance pending:** AWS's current
[Web Function permissions guide](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-permissions.html)
shows the three log write actions scoped to the centralized group and its
`.local` counterpart. App2it currently serves HomeRegion endpoints, so its policy
restricts both to the home region. Multi-region endpoints would need revisiting
that scope. The new roles retain the Lambda service trust verified earlier.

The [Lambda authorization reference](https://docs.aws.amazon.com/service-authorization/latest/reference/list_lambda.html)
supports Web Function resource-level permissions. The current design replaces the former
service-wide management wildcard with explicit actions and app2it Web Function
ARNs; read-only inventory actions without resource scoping are separated.
Principal tags in the boundary follow
[IAM policy variables](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_variables.html).
Actual service session-tag behavior and cross-project denial still need the
restricted-role AWS test; local/fake tests do not establish those controls.
