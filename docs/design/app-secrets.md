# Keep app secrets from people with AWS account access

**Status:** approved December 29, 2026 (options 1A and 2B) and built.
Tested on an AWS installation the same day; see [Test results](#test-results). A new installation from scratch hasn't been
tried.

## Problem

An app gets its settings as Lambda environment variables: the secrets its builder set, its database address with the
password, and the key that signs its scheduled jobs. app2it encrypts them in its own database and never shows a secret
again. But there are two places in the AWS account where they can be read (S8 and D11 in the
[security review](security-review-2026-12.md)):

1. **The function's settings.** Anyone who may call `GetWebFunctionRevision` sees every value. Such read access is often
   given widely, to support staff, auditors and monitoring tools. Old versions keep theirs too: app2it keeps the 10 newest.
2. **A running build** (found while writing this). With CodeBuild, the builder's settings, though not the database
   address, travel to the build in a file in the transfer bucket. Anyone who may read that bucket can read the file. The build's
   record also holds a signed link to it, which works for anyone who can see the record. The file is deleted when the
   build ends.

CloudTrail isn't a third place: in a real `CreateWebFunctionRevision` event, the environment variables were hidden.

## Proposal

**Encrypt both with a KMS key that only app2it and Lambda may use.** Apps, builders and the CLI don't change.

Web Functions accept a customer's KMS key for each version. It covers the version's code and environment variables, and
AWS says that a person who reads a version "also need[s] `kms:Decrypt` on the key to see its environment variables"
([AWS documentation](https://docs.aws.amazon.com/lambda/latest/dg/web-functions-encryption.html)). Lambda decrypts them
itself when it starts the app.

## Decision 1: how to protect the settings

| Option | For | Against |
|---|---|---|
| **A. A KMS key for the function (recommended)** | No change to apps. AWS does the work. $1 a month for each installation, and $3 at most after two yearly rotations, plus a little for use ([KMS pricing](https://aws.amazon.com/kms/pricing/)) | Someone who may change the key's policy can still give themselves access |
| B. Keep them in Secrets Manager, and have the app fetch them | Values never appear in the function's settings | Each app needs new code or a wrapper around its start. Apps with a database need a network path to Secrets Manager. AWS charges for each secret. An AWS administrator can still read them |
| C. Leave it, and document it | Nothing to do | The problem stays |

## Decision 2: who may use the key

| Option | Who can still read secrets |
|---|---|
| A. The account's IAM policies decide, as for app2it's other keys | Everyone with a broad `kms:Decrypt`, which includes administrators and power users |
| **B. The key's own policy names only app2it's control plane, its build transfer role and Lambda (recommended)** | Nobody by default. An administrator can change the key's policy first, and CloudTrail records that |

With B the account's administrators can still manage the key, so nobody can be locked out of it.

**Neither option stops a determined AWS administrator.** They can change the key's policy, or get into the control plane's
server, which must be able to read every secret to deploy apps. What B gives is that reading a secret takes a deliberate
step that leaves a record, instead of a click.

## How it works

- **The key.** One for each installation, separate from the two that exist, because its policy is stricter. Its policy
  allows:

  | Who | May | Only |
  |---|---|---|
  | Lambda | Decrypt | for app2it functions in this account |
  | The control plane's role | Create data keys, decrypt, describe | through Lambda, for app2it functions |
  | The build transfer role | Create data keys, decrypt | through S3, for the transfer bucket |
  | The account's administrators | Manage the key | not decrypt with it, or grant others that without changing the policy |

- **Who creates it.** The restricted installer can create only keys with AWS's default policy, by design. So the
  administrator's [bootstrap](bootstrap-terraform.md) creates it, as it does the data key, and the installation gets its
  address in a new setting, `apps_kms_key_arn`. An unrestricted installation creates its own.
- **Always on.** There's no setting to turn it off, and an installation without the key can't deploy. A silent fallback
  would hide the problem that this solves.
- **Builds.** The transfer bucket uses the same key. The build now downloads the whole file
  before it starts, and the control plane deletes it then, instead of at the end. That leaves one gap: until then, usually well under a minute, the signed link in the
  build's record still works.

## What it doesn't do

- It doesn't hide an app's secrets from the app, its builders' code, or anything the app writes to its log.
- It doesn't hide values that a build puts into the bundle, such as keys compiled into a web page.
- It doesn't cover disposable EC2 builds, which get their settings over SSH and don't use the bucket.
- The code bundle in the artifact bucket keeps its current encryption.

## Risks

| Risk | Answer |
|---|---|
| **If the key is disabled or deleted, apps stop starting.** AWS says running ones continue for an unspecified time | AWS makes deletion wait, 30 days here. The installer and the control plane can't disable or delete it. The operator guide will say so in bold |
| AWS doesn't say what a reader without the key gets: an error, or a reply without the values | Both are fine for this purpose. The test must show which, because the control plane reads versions too |
| The key could slow an app's first start, because Lambda asks KMS | Measure it. Without a customer key, Lambda already uses one of its own |
| A version's key can't be changed later | A new key applies from each app's next deployment, and the old one must stay until no version in use needs it. Automatic yearly rotation doesn't have this problem |
| A wrong key policy stops every deployment | The first deployment fails with AWS's reason, and the live versions keep running. The policy gets tests, as the others have |

## Testing

- **First, on the demo and before building the rest:** one key and one function made by hand, to check what AWS doesn't
  document. A reader without the key must not see the values, an administrator must be refused, and the app must start.
  Compare 10 first starts with and without the key. **If the values are still visible, stop:** option A doesn't work.
- **Without AWS:** the key's policy, the installer's and control plane's permissions, that each version names the key, and
  that the settings file is deleted once fetched, and also when a build fails or is cancelled.
- **On the demo afterwards:** a read-only role can read neither a function's secrets nor a running build's settings file;
  a deployment, a preview, a rollback and a scheduled job work; and the restricted installer can apply it all.

app2it has no outside installations yet, so there's no upgrade path. The demo needs the new key from its bootstrap, and
its apps need deploying again. Their old versions stay readable until they're deleted.

## Size

Medium, not large as first estimated: the key and its policy in Terraform, one setting, one field when a version is
created, the earlier deletion, and the guides.

## Decisions

1. **How:** A, a KMS key for the function.
2. **Who may use it:** B, only app2it and Lambda.

## Test results

**December 29, 2026, on AWS, before building.** Temporary functions, roles and a key with the proposed policy.

| Check | Result |
|---|---|
| A read-only role reads a version without the key, as today | It sees the secret |
| The same role reads a version encrypted with the key | A normal reply with no environment variables, and one error entry |
| A user with `AdministratorAccess` reads it | The same: no variables. IAM alone would have allowed the decrypt, so the key's policy is what stops it |
| That user calls KMS with the key directly | Refused |
| The role that deploys reads it | It sees the variables, so the control plane keeps working |
| The app starts and has its secret | Yes, and its execution role needs no KMS permission |
| Changing the key's policy | Recorded in CloudTrail |
| 10 first requests, median | 279 ms with the key, 387 ms without. Both ranged from 82 to about 700 ms, so there's no clear difference |

**The same day, on an existing installation, with the restricted installer role.**

| Check | Result |
|---|---|
| Bootstrap, main Terraform, setting and upgrade, in that order | Applied without errors. A later plan had no changes |
| A read-only role and an administrator read every new version of 3 apps | No settings shown |
| Both try to read a running build's file | Refused: no `kms:Decrypt` |
| When the build's file was deleted | 13 seconds after it appeared, with the build still running. The link in the build's record then gave a 403 |
| The build and the app have their secret | Yes, both |
| A second release, a preview, a rollback, a scheduled job and the app's log | All worked |
| Versions made before the key | Still readable, until 10 newer ones replace them |
