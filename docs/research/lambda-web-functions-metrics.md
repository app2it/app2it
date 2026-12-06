# Lambda Web Functions: CloudWatch metrics and pricing

Date: November 3, 2026. Purpose: inputs for usage analytics.

## Metrics (verified on the dev installation)

`aws cloudwatch list-metrics` (us-east-1) for the app2it app functions
(`app2it-prj-*`) lists these metrics. The list covers metrics with data in
roughly the last two weeks.

| Namespace | Metric | Dimensions | Notes |
|---|---|---|---|
| `AWS/Lambda/Web` | `ExecutedRequests` | `FunctionName`, `EndpointName` (`production`, `next`) | Requests served per endpoint |
| `AWS/Lambda/Web` | `HTTPResponseStatusClass4XX` | `FunctionName`, `EndpointName` | Appears only once 4xx responses occur |
| `AWS/Lambda/Web` | `HTTPResponseStatusClass5XX` | `FunctionName`, `EndpointName` | Confirmed November 4: published about 80 s after lantern's test route (`/test/server-error`) returned three 500s; app2it's usage report then showed `errors_5xx: 3` |
| `AWS/Lambda/Web` | `ResponseBytes` | `FunctionName` | Data served |
| `AWS/Lambda/Web` | `EnvironmentCPUTime` | `FunctionName` | Unit: Milliseconds (checked with `get-metric-statistics`) |
| `AWS/Lambda/Web` | `EnvironmentActiveTime` | `FunctionName` | Time environments run |
| `AWS/Lambda/Web` | `EnvironmentMaxMemoryUsage` | `FunctionName` | Peak memory |
| `AWS/Lambda/Web` | `EnvironmentConcurrentRequests` | `FunctionName` | Concurrency |
| `AWS/Lambda/Web/Usage` | `ExecutedRequests`, `EndpointActiveEnvironments` | `FunctionName`, `EndpointName`, `ExecutionRegion` | Usage namespace |

**No response-time (latency or duration) metric is published.** Apps on dev
had traffic within the listing window, so a latency metric would have
appeared if one existed. The classic `AWS/Lambda` metrics (`Invocations`,
`Duration`) don't apply to web functions.

Units, confirmed on November 3 with `get-metric-statistics` over one app's
last 7 days:
- `EnvironmentActiveTime`: Milliseconds;
- `EnvironmentMaxMemoryUsage`: Megabytes (peak 151 MB);
- `EnvironmentCPUTime`: Milliseconds;
- `ResponseBytes`: Bytes;
- `ExecutedRequests`: Count (288 in one day).

`EnvironmentActiveTime` summed to about 88.5 million ms in one day, which is
about 24.5 environment-hours: environments stay active between requests. At
151 MB, memory therefore costs about $0.05 a day for that app.

## Pricing (AWS pricing page)

Source: <https://aws.amazon.com/lambda/pricing/>, section "Lambda Web Functions
Pricing", fetched November 3, 2026. The page's examples are "based on prices in
US East (N. Virginia) on Arm":

- requests: **$0.30 per million**;
- active CPU: **$0.0000276944 per vCPU-second**;
- memory: **$0.0000036667 per GB-second**. Environments are billed "for the
  memory it consumes, for as long as it runs", at 1 ms granularity.

Not stated on the page:
- free tier: the examples exclude it;
- effective date;
- data transfer: charged at standard AWS rates.

Third-party summaries found while searching cover classic Lambda only, not Web
Functions. For example:
[CloudZero](https://www.cloudzero.com/blog/lambda-pricing/) and
[Wring](https://wring.co/blog/aws-lambda-pricing-guide).

**Estimate used by usage analytics:**
- requests × $0.30/M;
- plus CPU-seconds × $0.0000276944;
- plus peak memory (GB) × active seconds × $0.0000036667.

Peak memory over the period overstates memory consumed, so the memory term is
an upper estimate. The estimate excludes data transfer, the free tier, the
database and shared platform costs.
