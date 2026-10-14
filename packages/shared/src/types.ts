export interface Project {
  id: string;
  slug: string;
  name: string;
  gitRepoPath: string;
  defaultBranch: string;
  createdAt: string;
  updatedAt: string;
}

export type DeploymentStatus = "QUEUED" | "BUILDING" | "DEPLOYING" | "READY" | "FAILED";

export interface Deployment {
  id: string;
  projectId: string;
  commitSha: string;
  branch: string;
  status: DeploymentStatus;
  buildLogUrl?: string;
  s3ArtifactKey?: string;
  functionArn?: string;
  functionUrl?: string;
  deployedUrl: string;
  errorMessage?: string;
  createdAt: string;
  completedAt?: string;
}

export interface EnvVar {
  id: string;
  projectId: string;
  key: string;
  value: string;
  isSecret: boolean;
}

export interface DatabaseResource {
  id: string;
  projectId: string;
  engine: "POSTGRESQL";
  host: string;
  port: number;
  dbName: string;
  dbUser: string;
  connectionUrl: string;
  createdAt: string;
}

export interface DomainMapping {
  id: string;
  projectId: string;
  hostname: string;
  status: "PENDING_VERIFICATION" | "ACTIVE" | "FAILED";
  acmCertificateArn?: string;
}

export interface WebhookPushPayload {
  projectId: string;
  commitSha: string;
  branch: string;
  author?: string;
  message?: string;
}
