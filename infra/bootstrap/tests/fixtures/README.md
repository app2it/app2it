# Bootstrap test fixtures

Policy directories for `infra/bootstrap/tests/bootstrap.tftest.hcl`. They are
generated, not hand-written, so the manifests carry real SHA-256s:

| Directory | Contents |
|---|---|
| `ok/` | `scripts/installer-policy.py` and `scripts/boundary-policy.py` output for `acc.installer.json` (`app2it`/`acc`, account `123456789012`, `us-east-1`, `data_kms_key_alias = alias/app2it-acc-data`, hosted zone `Z0123456789ABCDEFGHIJ`). |
| `inline/` | `ok/` plus a small `inline-01.json` listed in the manifest. |
| `eleven/` | Eleven trivial managed policies and a matching manifest (over the IAM limit of 10 per role). |
| `tampered/` | `ok/` with one byte of `managed-01.json` changed; the manifest is unchanged. |
| `missing/` | `ok/` without `managed-10.json`; the manifest still lists it. |
| `unlisted/` | `ok/` plus an `inline-01.json` the manifest doesn't list. |
| `raised/` | `eleven/` with `max_managed_policies` raised to 20. |
| `empty/` | `ok/` without any policy file; the manifest still lists them. |
| `tampered-boundary/` | `ok/` with one byte of `platform-boundary.json` changed; the manifest is unchanged. |
| `missing-boundary/` | `ok/` without `project-boundary.json`; the manifest still lists its hash. |

`acc.installer.json` is `docs/operators/examples/installer.json` with the
environment changed to `acc`, `app_domain` changed to `acc.example.com`, and
`codebuild_builds` left out so that the grant needs no inline policy.

Regenerate all of them after a generator change (offline, no AWS calls):

```sh
infra/bootstrap/tests/fixtures/regenerate.sh
terraform -chdir=infra/bootstrap test
```
