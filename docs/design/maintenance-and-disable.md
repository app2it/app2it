# Maintenance mode, and disabling an app

**Status:** built for v0.5.0 (December 31, 2026). The maintainer asked for the rest of v0.5.0 to be finished and hasn't reviewed
this design separately. [Tested on AWS](#aws-results) the same day.

An administrator could disable a person but not an app. The app of someone who left, or an app that leaks data, went on serving until
someone deleted it. And a builder had no way to tell visitors about a planned break.

## Decisions

| Question | Decision | Why |
|---|---|---|
| Where is it decided? | In CloudFront's edge function, from the app's route | The app isn't called at all, so it also works when the app is broken |
| What does maintenance cover? | The live address only | A builder must be able to try a release before visitors come back |
| Does maintenance end at the time given? | No, a person ends it | Work often takes longer. The inventory flags an app that is past its time |
| Who sees the maintenance reason? | Everyone, even on an app with sign-in | It is there to be read, and sign-in needs the app's normal route. The CLI, the console and the guide say so |
| Who sees the reason for disabling? | The project's members and platform admins | It may be about a person or an incident. It isn't in the route |
| What does disabling refuse? | Deploys, promotions, rollbacks, check overrides, tasks and jobs | The app comes back as it was |
| A push to a disabled app | The code is kept and not deployed | Refusing the push would hide work |
| A run that is under way | It isn't stopped | app2it can't stop code in an app, and a half-done migration is worse |
| Who may do it? | Maintainers. If a platform admin disabled the app, only a platform admin can change that, or delete the app | Otherwise the owner could undo an admin's decision, also by deleting the app and making it again under the same name |
| Jobs that come due while disabled | Recorded as skipped | A gap in the history would look like a fault |

## How it works

`projects.maintenance` and `projects.disabled` hold the reason, the time, who did it, and the expected end. The route value of each
address gets a prefix: `m:<back at>:<reason>:` for maintenance, or `d:::` for a disabled app. The usual value follows, so nothing else
about the route changes. Route reconciliation restores the prefix like the rest of the route.

A deployment could be queued just before the app is disabled. The build worker therefore checks again before it builds, before and after
the deploy tasks, and before live traffic moves. If a new release's first request gets the disabled answer, the worker reads the setting:
it puts the previous release back if the app is disabled, and tries again if CloudFront is only behind. Otherwise the answer would hide a
release that can't start.

The store checks the admin rule in the same transaction as the change, so a maintainer's request that overlaps an admin's can't undo it.

CloudFront allows 10,240 bytes for a function, and 17 were free. Terraform now removes comments and indentation from the function when
it uploads it. A test applies the same expression and checks the size.

## Upgrade

The edge function changes, so an installation must apply Terraform. With the old function, an app in maintenance or disabled answers
404: it is out of service, but without the page.

## Limits

- Disabling doesn't change the database password or the app's secrets. Something outside app2it that has them still works.
- A route changes everywhere within about a minute.

## AWS results

On the demo, December 31, 2026, with an app that needs sign-in, a preview, a database and a job that runs every minute:

| Test | Result |
|---|---|
| Terraform | One change, the edge function, in place. Other apps kept answering during it and the server upgrade |
| Maintenance | 503 with the page or JSON, `no-store` and `Retry-After`. HTML in the reason was escaped |
| Preview and next address in maintenance | Asked for sign-in as before, not 503 |
| A deploy, a task and the job in maintenance | All worked. The deploy log says that the live address wasn't tried |
| Disabling | 503 at the live, preview and next addresses, without the reason |
| Deploy, rollback, promotion, task and job run while disabled | Refused, with the reason |
| A push to `main` and to a new branch while disabled | Accepted and not deployed |
| The job while disabled | Recorded as skipped |
| Enabling | The same release answered, and the job ran again |

Each change took 40 to 65 seconds to reach every CloudFront server. Until then, old and new answers alternate.

## Tests

Automated tests cover the edge function's page, JSON and headers, private addresses, escaping of the reason, each refusal, the
admin rule, skipped jobs, a deployment that was already queued, both stores, the CLI and the console.
