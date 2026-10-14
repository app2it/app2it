# appit

> A lightweight, developer-first Platform-as-a-Service (PaaS) built on top of **AWS Lambda Web Functions**.

`appit` brings the simplicity of platforms like Vercel, Render, or Heroku to AWS serverless computing without the complexity of managing Kubernetes or container clusters.

## Features

- **Standard HTTP Programming Model**: Zero custom adapters. Apps listen directly on `process.env.PORT` using Express, Hono, Next.js, Fastify, etc.
- **Git-driven Deployments**: Push code directly with `git push appit main` or via the `appit deploy` CLI.
- **Serverless Concurrency & Streaming**: Powered by AWS Lambda Web Functions with native multi-request concurrency and HTTP streaming.
- **Zero-Idle Billing**: Powered by Active CPU pricing—pay only when your code is actively running, not while waiting on databases or APIs.
- **Automated Tenant Databases**: Instant provisioning of isolated logical PostgreSQL databases on Aurora Serverless v2 per project.
- **Edge DNS & Custom Domains**: Wildcard subdomains (`*.appit.dev`) and automated custom domain routing with CloudFront & Route 53.
- **Real-time Log Streaming**: Live build logs and runtime application logs via Server-Sent Events (SSE).

## Monorepo Layout

```
packages/
├── control-plane/     # Central orchestration API and state management
├── git-server/        # Smart HTTP/SSH Git server & post-receive hook dispatcher
├── builder/           # Build runner: dependency detection, compiling, zip packaging
├── deployer/          # AWS Lambda Web Function provisioning & updates via AWS SDK
├── router/            # CloudFront / Route 53 DNS & edge routing manager
├── logger/            # CloudWatch subscription filter & real-time SSE log streamer
├── db-provisioner/    # Dynamic tenant database creation (Aurora Serverless v2)
├── cli/               # Developer CLI tool (`appit init`, `appit logs`, etc.)
└── shared/            # Shared TypeScript types, schemas, and utilities
```

## Documentation

See [`IMPLEMENTATION_PLAN.md`](./IMPLEMENTATION_PLAN.md) for the detailed architectural blueprint, data model, and development roadmap.
