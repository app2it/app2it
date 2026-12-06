# CloudFront identity decoding instruction limit

Verified October 22 PDT / October 23 UTC, 2026, during MA3 live acceptance.

## Failure and reproduction

The user reported CloudFront's generic 503 “function ... invalid or could not
run” at `https://auth-demo.apps.example.com/` after switching Okta accounts. The viewer
account had correctly been refused access first (user-reported acceptance).
Anonymous requests still redirected to sign-in, and health, JWKS and a public
app worked. This was separate from earlier route-store propagation delays.

Read-only `TestFunction` against the dev installation's live route function reproduced
`RangeError: Instruction limit exceeded` with synthetic sealed identity JWTs
of 554, 754, 1,088 and 1,621 bytes. An undersized 351-byte identity passed;
invalid seals also passed through the refusal path. Synthetic tokens had invalid
ES256 signatures and were never sent to a hosted app. The route-store seal key
was read in memory only and was not printed or written to a file.

The manual base64url decoder in `pkg/router/edge.js` loops once per encoded
payload character, searches its alphabet and constructs a string byte by byte.
Node VM tests do not enforce the CloudFront instruction limit, so those tests
had not caught the deployment failure. CloudWatch also recorded eight function
execution errors at 03:41Z; this does not identify individual user requests.

## Candidate verification

Replaced the loop with the runtime's global
`Buffer.from(payload, 'base64url').toString('utf8')` inside the existing parse
catch. Seal verification still runs first; host, audience and expiry validation
remain unchanged. This also decodes UTF-8 correctly.

An initial unpublished candidate with a named `Buffer` import failed with
`SyntaxError: Non-default import is not supported`. CloudFront exposes Buffer
as a global, as AWS's CWT example demonstrates; no import is needed. The Node
VM harnesses must explicitly expose their Buffer global.

An isolated, unpublished function associated with the existing route store
tested the corrected source. All four synthetic identities forwarded exactly
their expected JWT, with no function error:

| JWT size (bytes) | Compute utilization |
|---|---|
| 560 | 20 |
| 760 | 20 |
| 1,093 | 20 |
| 1,626 | 25 |

Both temporary candidate functions were deleted. The live function was not
modified by these tests. Compute utilization is AWS's runtime metric; it is
not an independent proof of instruction headroom. The absence of the reproduced
runtime error is the relevant before/after evidence.

Local fixtures now include the complete identity claim shape. Local suites
remain necessary for seal, expiry, renewal, host/audience isolation and public
routing checks; they cannot substitute for a real CloudFront runtime check.

## Sources and verification limits

- [AWS TestFunction documentation](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/test-function.html): returns runtime errors and compute utilization, but does not validate every condition of the eventual request through the distribution.
- [CloudFront runtime 2.0 Buffer API](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/functions-javascript-runtime-20.html): supports native base64url decoding and UTF-8 string conversion.
- [AWS CWT example](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/cwt-support-cloudfront-functions.html): uses global `Buffer.from(encodedToken, 'base64url')` without a Buffer import.

## Live deployment verification

After final `make test` and `make build` passed (two opt-in real-AWS tests
skipped), the user-approved Terraform apply changed only the route function:
0 added, 1 changed, 0 destroyed. The published LIVE source exactly matches the
tested source; ETag `E2EUQ1WTGCTBG2`. LIVE TestFunction then processed 560- and
1,626-byte synthetic identities with no runtime error, forwarded the expected
identity, and reported compute utilization 19 and 20 respectively.

Post-deployment checks: health and all four public apps 200; anonymous and
forged-identity auth-demo requests 401; navigation and start 302; existing
private-next host 401. No control-plane release was needed.

Real-Okta success after the live update still requires browser verification by
the user. Signing out of Okta is separate from ending app2it and hosted-app
sessions; do not interpret a retained app cookie as a new provider login.
