# AWS features from late 2026 that app2it could use

Researched December 27, 2026, from AWS documentation, plus local checks of AWS's public runtime
images where marked **Verified**. No AWS resources were created. This is input for later decisions,
not an approved change.

## Summary

| Feature | AWS status | Use in app2it | Priority |
|---|---|---|---|
| Node.js 26 on Web Functions | Supported | A second Node version for apps | **Now** |
| Python 3.15 on Web Functions | Public preview | Host FastAPI, Flask and Django apps | **Now**, labeled preview until AWS supports it |
| CodeBuild on Lambda MicroVMs | Released December 14 | A VM for each build, with no build images, instances or proxy host to run | **Now**, starting with a spike |
| Aurora PostgreSQL branching | Preview | Preview databases with real data | Later |
| Aurora data groups | Preview, PostgreSQL 19 beta | Restore, move or encrypt one project's database | Watch |

## Node.js 26

- `nodejs26.x` is supported alongside `nodejs24.x`. A revision's runtime can't be changed, so moving
  an app to another version means a new deploy, and rolling back must restore the old runtime.
- Build image: `public.ecr.aws/lambda/nodejs:26` exists for arm64 and has Node 26.15.1, npm 11.21.3
  and glibc 2.34, the same glibc as the Node 24 image. **Verified.**
- **The Node 26 image has no Corepack.** The Node 24 image does. app2it runs pnpm and Yarn through
  `corepack`, so those builds would fail on 26: the same small pnpm project installed on 24 and
  failed on 26 with `corepack: command not found`. **Verified.**

**Status:** built December 27, 2026, and tested on AWS that day: a pnpm app went from Node 24 to 26,
back to 24 and to 26 again, and the revision serving it had the right runtime each time. Corepack comes
from npm on Node 26. The list below is the original assessment.

**What it would take**

- Choose the version per project, from `engines.node` or a setting in `app2it.toml`, with 24 as the
  default. Today both are fixed for the whole installation: `DefaultRuntime` in `pkg/deployer` and
  `BUILD_IMAGE`.
- Pick the build image from the same choice, so native modules match the runtime.
- Supply pnpm and Yarn without relying on the image's Corepack.
- Store the runtime with each deployment. `Entry` is stored today and the runtime isn't, so rollback,
  promote and redeploy would otherwise use the wrong one.
- Disposable EC2 builds need an image with both versions; `scripts/prepare-build-ami.sh` accepts
  only Node 24.

## Python 3.15

- `python3.15` is in **public preview**: no SLA or technical support, breaking changes possible, and
  AWS says not to use it for production workloads.
- Lambda runs the HTTP server. The app exposes an ASGI or WSGI callable, `main:app` by default, or
  the one named in `AWS_LAMBDA_PYTHON_ENTRYPOINT` as `module:callable`. FastAPI, Starlette, Flask and
  Django fit.
- Streamlit still doesn't: it needs WebSockets, which Web Functions don't pass through.
- Dependencies must be at the root of the bundle, next to the app.
- Build image: `public.ecr.aws/lambda/python:3.15` has Python 3.15.3, pip 26.3 and glibc 2.34, and
  no uv, Poetry, Node, git or C compiler. FastAPI, psycopg and pandas installed from prebuilt arm64
  packages and imported, 186 MB in total. **Verified.** Packages without an arm64 build for Python
  3.15 would fail to install.

**What it would take**

- Detect Python projects from `requirements.txt` or `pyproject.toml`, and find the entry point.
  `CheckEntry` expects a file, and a Python entry is `module:callable`.
- Install steps, starting with pip and `requirements.txt`; uv and Poetry lockfiles after that.
- Set the Python entry variable instead of `AWS_LAMBDA_NODEJS_ENTRYPOINT`, and don't set `NODE_ENV`.
- A Python version of the sign-in SDK. Only a Node one exists.
- `DATABASE_URL` and the database certificate checked with psycopg and SQLAlchemy.
- Package hosts for the EC2 build proxy, whose default list has only npm and Yarn registries:
  `pypi.org` and `files.pythonhosted.org`.
- A project with both a Python API and a Node frontend needs both toolchains in one build. Leave it
  out of the first version.
- An administrator setting that allows preview runtimes, off by default.

## CodeBuild on Lambda MicroVMs

Builds run in containers on the control-plane host by default, or on disposable EC2 instances as an
opt-in. The EC2 option needs a private build image, a proxy instance running all the time and a
cleanup loop.

**What AWS documents**

- Each build gets its own virtual machine, for up to 8 hours. arm64 only, which matches Web Functions.
- Managed images only, with one runtime each. They include `nodejs24`, `nodejs26` and `python3.15`.
- Sizes start at 0.25 vCPU and 0.5 GiB, up to 4 vCPU and 8 GiB, and grow to four times that during a
  build. Disk is 10 to 128 GB.
- Available in all five Regions where Web Functions launched.
- Builds run as root inside the VM. The announcement says "fast startup times", with no figure.
- Local caching isn't available; S3 caching is.

**Cost** (us-east-1 list price): $0.0000332333 per vCPU-second and $0.0000044 per GB-second, with a
60-second minimum. The size with 1 vCPU and 2 GiB costs about $0.0025 a minute, or about $0.01 a
minute if it runs at its peak size throughout. An `m7g.large` build instance is about $0.0014 a
minute, but it also needs the proxy instance, about $12 a month. Under steady heavy use EC2 is
cheaper; for a few builds a day CodeBuild is.

**The main concern is network access.** MicroVM builds don't support VPC connectivity, so app2it's
filtering proxy can't be enforced: a build script could send data anywhere on the internet. That's
weaker than the EC2 option. On the other hand, a build in AWS's network can't reach the
installation's VPC, database or control-plane host, which is stronger than the default container
builds. It would suit replacing the default, with EC2 kept for customers who need outbound filtering.

**Other design points**

- The build's service role is reachable from build code, so it should allow almost nothing. Pass
  source in and take the result out through short-lived signed S3 addresses.
- CodeBuild shows a build's environment variables to anyone who can read its build records. Send
  project settings with the source, not as CodeBuild variables.
- Reuse the `Executor` boundary, and the bounded archive reading in `pkg/buildvm`, for the returned
  workspace.
- The CodeBuild project, role, log group and installer permissions are new Terraform.
- Check the account's limit on concurrent builds. Several CodeBuild limits default to 1, and the
  quota page doesn't list one for MicroVMs.

### Trial, December 27, 2026 **Verified in AWS**

Eight short builds in us-east-1 on the 1 vCPU, 2 GiB size, in a temporary project that has been deleted.
The role could only write logs. Source and result moved through signed S3 addresses.

| Measure | Result |
|---|---|
| Request to the first build command | 4.9 to 5.8 seconds (6 builds) |
| pnpm install, Vite build and prune, Node 26 | 6.4 to 8.1 seconds (5 builds). The same app took 12 to 20 seconds in containers on a `t4g.medium` control-plane host |
| pip install of FastAPI, psycopg and pandas, Python 3.15 | 20.1 seconds (1 build) |
| Four builds started together | All ran at once, with no queueing |
| Environment | Root user, 4 vCPUs and 8 GiB visible, glibc 2.34 as on Web Functions. Has git and gcc; the Node 26 image has no Corepack |

**What a build can reach**

- Any public address tried, over HTTP and HTTPS, as expected without a VPC.
- Three private addresses, in the ranges installations use, didn't answer.
- **Its service role's credentials,** through `AWS_CONTAINER_CREDENTIALS_FULL_URI`. With the log-only
  role, listing S3 buckets and reading the CodeBuild project were both denied.
- **A second role through the metadata service:** `CoFaBuildMicroVmGuestRole`, which appears to be
  AWS's own for running the VM. We only asked for its name and didn't test what it can do. Ask AWS
  before relying on this for untrusted code.
- CodeBuild's own variables, including one named `CODEBUILD_AUTH_TOKEN`. Its use wasn't tested.

**Conclusion:** fast and simple enough to design as the replacement for builds on the control-plane
host. The design, and a second trial that blocked both roles, are in
[Builds on CodeBuild MicroVMs](../design/codebuild-builds.md).

This supersedes the Lambda MicroVMs section of
[Nitro Sandboxes for builds](nitro-sandboxes-for-builds.md) as the managed option to try first.

## Aurora PostgreSQL branching

- Announced December 2, 2026, as a preview. AWS doesn't recommend it for production workloads.
- A branch is a writable copy of a cluster's data that stores only what changes. It has its own
  address and serverless compute, which scales to zero.
- PostgreSQL 17 or later. app2it's default is 18.6.
- Ohio, Frankfurt and Mumbai only. Ohio is the only one where Web Functions launched.
- Up to 50 branches per cluster, each expiring after 1 hour to 90 days.
- No charge for branching itself, only for the branch's compute and changed data.

**Fit:** app2it keeps every project's database in one cluster, and a branch is of the cluster, so one
preview would copy every project's data. The documentation doesn't offer branching a single database.
Database users and roles carry over, so existing permissions still separate projects, but the copies
add exposure, and the limit of 50 is shared.

**If preview databases are built first,** give each preview an empty database on the existing cluster,
filled by the app's own migrations. Branching could be added later as an opt-in for testing with real
data.

## Aurora data groups

- A container for one or more databases in a shared cluster. Each can have its own KMS key, be restored
  separately, be monitored separately, and move to another cluster with a few seconds' interruption.
- Preview only: PostgreSQL 19 beta 4, in the RDS preview environment in Ohio, with I/O-Optimized
  storage. Up to 100 per cluster by default.

**Fit:** one group per project would give per-project restore and encryption, which the shared cluster
can't do today. Look again when it reaches a supported PostgreSQL version.

## Not checked

- On real AWS: Node 26 and Python cold starts, Python apps, and branch creation.
- Smaller launches from the same period. This was a quick survey, not a full list.

## Sources

Read December 27, 2026:

- Web Functions: [runtimes](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-runtimes.html),
  [Python](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-python.html),
  [Node.js](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-nodejs.html),
  [revisions](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-revisions.html)
- CodeBuild: [announcement](https://aws.amazon.com/about-aws/whats-new/2026/12/codebuild-lambda-microvm-support/),
  [MicroVM guide](https://docs.aws.amazon.com/codebuild/latest/userguide/lambda-microvm.html),
  [images](https://docs.aws.amazon.com/codebuild/latest/userguide/lambda-microvm-compute-images.html),
  [compute types](https://docs.aws.amazon.com/codebuild/latest/userguide/build-env-ref-compute-types.html),
  [quotas](https://docs.aws.amazon.com/codebuild/latest/userguide/limits.html),
  [pricing](https://aws.amazon.com/codebuild/pricing/) and the AWS price list for us-east-1
- Aurora branching: [announcement](https://aws.amazon.com/about-aws/whats-new/2026/12/aurora-postgresql-branching-preview/),
  [overview](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-branching.html),
  [limits](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-branching-limitations.html)
- Aurora data groups: [announcement](https://aws.amazon.com/about-aws/whats-new/2026/12/amazon-aurora-data-groups/),
  [overview](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-data-groups-overview.html),
  [requirements and limits](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-data-groups-reqs-limits.html)
