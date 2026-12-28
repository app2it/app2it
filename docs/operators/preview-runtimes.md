---
title: Preview runtimes (Python)
description: Allow or refuse apps that need a Lambda runtime AWS still calls a preview.
---

Python apps run on AWS's `python3.15` runtime for Web Functions. AWS calls it a **public preview**: it has no SLA or
technical support, it can still change, and AWS says it "should not be used for production workloads". AWS has given
no date for general availability.

So app2it refuses Python apps until you allow them. The build stops before any of the app's code runs, and tells the
builder why.

## Allow it

From your checkout, with the settings you use for [Install](install.md):

```bash
APP2IT_ENV=prod scripts/configure.sh --preview-runtimes allow
```

This restarts the control plane. Every Python deploy's log then says that the runtime is a preview.

Python needs [CodeBuild](builds-codebuild.md) or container builds. Builds on [EC2 machines](builds.md) refuse it.
Builds download packages from `pypi.org` and `files.pythonhosted.org`.

## Refuse it again

```bash
APP2IT_ENV=prod scripts/configure.sh --preview-runtimes refuse
```

New Python builds stop. Python apps that are already live keep running, and their owners can still roll them back or
promote a waiting release. To stop one, delete its project.

When AWS makes the runtime generally available, an app2it release will stop asking for this setting.
