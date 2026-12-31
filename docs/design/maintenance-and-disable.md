# Maintenance mode, and disabling an app

**Status:** built for v0.5.0 (December 31, 2026). The maintainer asked for the rest of v0.5.0 to be finished and hasn't reviewed
this design separately. Not tested on AWS yet.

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
| Who may do it? | Maintainers. If a platform admin disabled the app, only a platform admin can change that | Otherwise the owner could undo an admin's decision |
| Jobs that come due while disabled | Recorded as skipped | A gap in the history would look like a fault |

## How it works

`projects.maintenance` and `projects.disabled` hold the reason, the time, who did it, and the expected end. The route value of each
address gets a prefix: `m:<back at>:<reason>:` for maintenance, or `d:::` for a disabled app. The usual value follows, so nothing else
about the route changes. Route reconciliation restores the prefix like the rest of the route.

A deployment could be queued just before the app is disabled. The build worker therefore checks again before it builds, and before it
releases.

CloudFront allows 10,240 bytes for a function, and 17 were free. Terraform now removes comments and indentation from the function when
it uploads it. A test applies the same expression and checks the size.

## Upgrade

The edge function changes, so an installation must apply Terraform. With the old function, an app in maintenance or disabled answers
404: it is out of service, but without the page.

## Limits

- Disabling doesn't change the database password or the app's secrets. Something outside app2it that has them still works.
- A route changes everywhere within about a minute.

## Tests

Automated tests cover the edge function's page, JSON and headers, private addresses, escaping of the reason, each refusal, the
admin rule, skipped jobs, a deployment that was already queued, both stores, the CLI and the console.
