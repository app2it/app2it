# Erasing a deleted user's personal data

**Status:** approved December 29, 2026 and built. Tested on AWS on December 29, 2026: see [Test results](#test-results).

## Problem

Deleting a user turns the account off, but app2it keeps the name and email address for good. Someone who leaves can ask
their employer to erase their personal data, and European law can
[require it](https://gdpr-info.eu/art-17-gdpr/). app2it gives the employer no way to do that. This isn't legal advice:
the company decides what it must erase and what it may keep.

## Where the data is

| Place | What it holds | After a deletion today |
|---|---|---|
| User record | Name, email address, sign-in ID, the reason for the deletion | Kept |
| Provisioning record (SCIM) | Given name, family name, user name, external ID | Kept |
| Access lists, quotas and app visits | The user's app2it ID only | Some rows stay; visits go after 35 days |
| **Audit log** | The email address in **every event the person caused**, and in events about them. IP addresses | Kept, and can't be edited |
| Audit log's copy in CloudWatch | The same | Kept 400 days by default. The host can't delete it |
| The host's own log | Email addresses in some lines | Until the host rotates its log |
| Aurora's backups | All of the database | 7 days |

The user record is easy. **The audit log is the real question.** The database refuses changes to it, and each event's hash
covers the one before, so removing an address would break the proof that nobody altered the log.

## Proposal

**Stop writing names and email addresses into the audit log, and add a command that erases the user record.**

- The log records the person's app2it ID, such as `usr_1a2b3c`. The console and CLI look up the email address when they
  show the log, so it reads as it does today.
- Erasing the user record then removes the name from the log's display everywhere at once. The log itself is untouched,
  and `app2it admin audit --verify` still passes.
- After that, the log shows `erased user (usr_1a2b3c)`. You can still see that one person did these things, but not who.

## Decision 1: the audit log

| Option | For | Against |
|---|---|---|
| **A. Record IDs only, and look names up (recommended)** | One erasure covers the log, its copy and old exports. The hash chain stays as it is | A tool that reads the CloudWatch copy sees IDs, and needs a list of users to show names |
| B. Leave the log alone and erase the rest | Smallest change | The email address stays in every event, so little is really erased |
| C. Keep the text in a separate table, with only a fingerprint in the log | The log keeps the address used at the time | More to build, and the CloudWatch copy must leave the text out anyway |
| D. Encrypt each person's text with their own key, and delete the key to erase | Covers the copy too | The most complex, and reading the copy needs the keys |

With A, the log shows a person's current email address, not the one they had at the time.

## Decision 2: when to erase

| Option | For | Against |
|---|---|---|
| **A. A separate step after deletion (recommended)** | An administrator decides, and can keep the name while an incident is being investigated | Someone has to do it |
| B. Automatically, some days after deletion | Nobody has to remember | Can erase a name that an investigation still needs |
| C. Together with deletion | Simplest | A mistaken deletion, or one sent by the identity provider, can't be traced to a person |

An automatic setting can be added later if someone asks for it.

## How it works

```bash
app2it admin delete dana@example.com --reason "left the company"
app2it admin erase dana@example.com --confirm dana@example.com
```

- **It refuses a user who isn't deleted,** and it can't be undone.
- **It clears** the name, email address, sign-in ID, deletion reason and provisioning record, and removes the person's
  remaining access and quota settings. The user's ID stays, so projects and events that name it still
  make sense.
- **It's logged** as `user.erase`, with the user's ID and who did it, but not the erased address.
- **The email address becomes free again.** A new account with it gets a new ID and inherits nothing. app2it never
  creates accounts at sign-in, but an identity provider that still lists the person can create one again over SCIM.
  Remove them there first.
- **No log is deleted or changed.** That includes the count of app visits, which holds only the ID and expires after 35
  days.
- **Reasons are free text,** in the log as well. The guide warns against putting names in them.
- **Refused sign-ins** record the provider's ID for the person instead of the email address. The address stays in the
  host's log, where an administrator can look when someone can't get in.
- **Pushes from GitHub** record the GitHub user name of someone who may have no app2it account. That stays, as `github:name`.

## What it doesn't erase

The guide lists these, so that an administrator can answer a request fully:

- **IP addresses in the audit log.** They stay next to the ID. The CloudWatch copy leaves after the time you set.
- **The provider's ID** for someone whose sign-in was refused or linked by hand. If a provider uses the email address as
  its ID, the log says "an email address" instead.
- **Aurora's backups,** for 7 days, and the host's log until it rotates.
- **What the apps stored.** Apps with app2it sign-in receive the person's name and email address, and may keep them.
- **Code.** Git commits carry their author's name and email address.
- **Your identity provider,** and any tool that copied the log.

An ID can still count as personal data while something links it to a person. Erasing the record removes app2it's own link.

## Events already recorded

Older events keep their addresses, because the log can't be edited. Only the demo has any, from its owner and test accounts.
Nobody else runs app2it yet, so doing this **before the next release** means no other installation ever has the problem.

## Testing

- **Without AWS:** no event contains an email address, checked for every kind of event; the log still verifies after an
  erasure; a user who isn't deleted is refused; the address can be used again and the new account inherits nothing; the
  console and CLI show names, and `erased user` afterwards. The tests run on both database stores.
- **On the demo:** create, delete and erase a test user, then look for the address in the API's answers and the
  CloudWatch copy.

## Test results

On the demo, December 29, 2026, upgraded from the version that logged email addresses:

- **The old log still verifies.** All 262 earlier events, and the hash of the last one, were the same before and after.
- **Erasing refused** an active user, a wrong confirmation, and a user already erased. The address stayed reserved until
  the user was erased.
- **The address was gone afterwards** from the users, projects, apps, identity and organization lists and the audit log,
  as the API returns them. The control plane's own log never had it.
- **The four new events held no email address,** in the database or in CloudWatch.
- **Not tested there:** the console's button, a user with single sign-on or SCIM, and using the address again. Automated
  tests cover the button, SCIM and using the address again.

## Size

Medium, in one pull request: a database change, every place that writes an event (about 50), the lookup in the API, the
new command, a button in the console, and the guides. No Terraform and no new AWS cost.

## Decisions

1. **Audit log:** A, record IDs only and look names up.
2. **When:** A, a separate step after deletion.
3. **Never delete or change a log,** decided while building. Since December 31, 2026, this covers deleted projects too. The first draft also removed app visits.
