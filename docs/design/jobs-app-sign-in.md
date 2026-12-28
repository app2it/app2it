# Scheduled jobs on apps that use app sign-in

**Status:** approved December 28, 2026, with option A. Built,
and tested on the demo the same day. Later that day,
[longer jobs](long-jobs.md) replaced the scheduler part: jobs now skip the edge and need no cookie. The SDK part stands.

## Problem

app2it calls a job's path at the app's live address. On an app that uses app sign-in, the edge answers 401, because the
call has no signed-in user. The app never sees it. It affects every kind of app, and new installations with single
sign-on block live deploys of apps without app sign-in, so jobs fail there by default.

There is a second wall. The sign-in SDK's middleware answers 401 to any request without a user, so an app that uses it
would refuse the job even if the edge let it through.

## Getting past the edge

| Option | For | Against |
|---|---|---|
| **A. Send the deployer's warm-up cookie with the call (recommended)** | The edge accepts it today, so no edge or Terraform change. Existing installations need only an upgrade | The cookie isn't tied to the job's path |
| B. A new job cookie, tied to the path | Narrower | Changes the edge function, which has about 500 of its 10,240 bytes left. Every installation needs a Terraform apply. The caller holds the key that makes both cookies, so little is gained |
| C. Call the app's private AWS endpoint directly | Skips the edge | The control plane would need permission to invoke every app |

With A, the scheduler asks the router for the cookie just before each call, as the deployer does. It:

- works for one host, for one minute, and only starts the request: a job can still run for its whole timeout
- is sealed with a key that apps and visitors never have
- is removed by the edge, along with any identity header, so the app sees neither
- is sent only for apps that use app sign-in. Other calls don't change
- is never logged or stored in the job's history, and redirects are still not followed

Tried locally against the real edge function: a job's `POST` is forwarded with the cookie, and gets 401 without it, with
an expired one, or with another app's.

If the sign-in keys can't be read, the run fails and its history says so. It isn't sent without the cookie.

## Getting past the SDK

The edge doesn't vouch for a job, so the app must still check its signature (`X-App2it-Job-Signature`). The SDKs do it:

- **Middleware (Node, and Python ASGI and WSGI)** lets a request through without a user when its signature is valid for
  that exact path, is under five minutes old, and the method is `POST`. It sets the job's name, `req.app2itJob`,
  `request.state.app2it_job` or `environ["app2it.job"]`, and no user. Everything else still gets 401 or 503.
- **`verifyJob` / `verify_job`** does the same check for apps that don't use the middleware. It replaces the code that
  the guide asks people to copy.

A job's handler has no user, so it must not expect one. Only paths listed under `[[jobs]]` are ever signed.

Apps with an older copy of the SDK keep refusing jobs until they copy the new one. The guide says so.

## Not included

- Jobs on previews and at the next host. They don't run there today.
- Giving jobs an identity or roles.

## Tests

- **Scheduler:** the cookie is sent for a protected app and not for a public one; a key failure fails the run; the cookie
  is in neither the log nor the history.
- **Edge:** a job's `POST` is forwarded without an identity, and refused with an expired cookie or another host's.
- **SDKs:** the same signed calls, made by `pkg/jobs`, checked in Node and Python: valid, wrong path, wrong secret, too
  old, wrong method, no secret set, and a visitor who sends the job headers.
- **On the demo:** a Node and a Python app, both with app sign-in and the middleware, run a job by hand and on schedule.
  This also covers the Python job that the Python acceptance test couldn't.

## Order of work

One pull request: scheduler, SDKs, tests and guides. It removes the note in the guides that jobs don't work with app
sign-in. Then the demo test, then v0.3.0 with Python.

## Demo test, December 28, 2026

Release `4f7dbae`, with a Node (Express) app and a Python (FastAPI) app. Both used app sign-in and the SDK's middleware.

- Jobs run by hand and on schedule got `204` on both apps, including one whose path has a query.
- The apps saw the job's name and no user, identity header or app2it cookie.
- An unsigned `POST` and one with a forged signature got `401`. A page load went to sign-in.
- **Found:** a 75-second job with `timeout = "3m"` failed with `504` after 30 seconds on both apps. app2it sets Lambda's
  request timeout to 30 seconds for every app (`LAMBDA_TIMEOUT_SECONDS`), and CloudFront waits 60 seconds for an answer.
  So a job's `timeout` over 30 seconds has never had an effect, with or without app sign-in. Fixed by [longer jobs](long-jobs.md).
- Both apps still finished the 75-second job after the `504`, so a failed run may have done its work.
