#!/usr/bin/env python3
"""List the security changes to repeat after app2it's own database goes back in time.

  APP2IT_ENV=prod scripts/security-changes.py --since 2026-12-30T09:15:00Z
  APP2IT_ENV=prod scripts/security-changes.py --since 2026-12-30T09:15:00Z --until 2026-12-30T11:40:00Z
  scripts/security-changes.py --since 2026-12-30T09:15:00Z --file audit.jsonl

A restored database forgets what happened since: revoked tokens work again and
deleted users are back. This reads the audit log's copy in CloudWatch, which a
restore doesn't touch, and prints a command for each change to repeat. It only
reads. It never runs those commands, and never changes a log.

--since is the time the database was restored to. --until is when app2it was
started on the restored database; without it, now. Event numbers are used a
second time after a restore, so give --until once app2it is running again.

It needs AWS credentials with logs:FilterLogEvents on the installation's audit
group, /<prefix>-<env>/audit. --file reads the same events, one JSON object per
line, from your SIEM or `app2it admin audit --json --limit 0`.

It exits with status 1 if events are missing, after printing what it found.
"""
import argparse
import json
import os
import re
import shlex
import subprocess
import sys
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

# Actions that change no one's access and no setting that a restore would undo
# unsafely. Any action that is neither here nor in RULES is listed under OTHER.
IGNORED = {
    "user.signin", "user.signin.refused", "device.approve", "device.deny", "project.removed", "project.export",
    "deploy.request", "deploy.rollback", "deploy.promote", "deploy.checks_failed", "deploy.checks_overridden",
    "page.publish",
    "preview.link", "preview.remove", "job.run", "task.run", "task.cancel", "task.finish", "deploy.task", "git.push", "database.export", "database.credentials.read",
    "app.signin", "app.signin.denied", "app.logout", "app.vulnerable", "app.vulnerable.cleared",
    "usage.prices", "usage.prices.reset", "project.public_request", "project.public_decline",
    "project.maintenance.on", "project.maintenance.off",
}


def fail(message):
    raise SystemExit(f"security-changes: {message}")


def clean(text):
    """Text from the log, safe to print: names in it are chosen by users."""
    return "".join(c if c.isprintable() else "?" for c in str(text))


class Event:
    def __init__(self, raw):
        self.id, self.seq, self.time = raw["id"], raw["seq"], when(raw["time"])
        self.action, self.actor, self.target = raw["action"], raw["actor_id"], raw["target_id"]
        self.detail = raw.get("detail") or {}
        self.hash, self.prev_hash = raw["hash"], raw["prev_hash"]

    def __getitem__(self, key):
        return self.detail.get(key, "")


def when(text):
    """An RFC 3339 time; Go prints up to nine decimals, Python takes six."""
    m = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d)", text)
    if not m:
        raise ValueError(text)
    fraction = ((m[2] or ".")[1:] + "000000")[:6]
    return datetime.fromisoformat(f"{m[1]}.{fraction}{m[3].replace('Z', '+00:00')}")


def command(*words):
    return " ".join(["app2it", *(shlex.quote(clean(w)) for w in words)])


def on_project(e, *words):
    return command(*words, "--project", e["slug"])


def quota(e):
    return f"# set the quotas again, in the console or with app2it quota: {clean(json.dumps(e.detail, sort_keys=True))}"


def app_grant(e, verb):
    if e["subject_type"] == "user":
        return on_project(e, "protect", verb, "--user", e["subject_id"], "--role", e["role"])
    return on_project(e, "protect", verb, "--team", "SLUG", "--role", e["role"]) + f"  # SLUG: of team {clean(e['subject_id'])}"


# action: (what it changes, whether undoing it gives access back, how to repeat it).
# Only the last event for each "what" matters. Role changes count as giving
# access back, because the role before may have been higher.
RULES = {
    "user.disable": (lambda e: ("active", e.target), True, lambda e: command("admin", "disable", e.target)),
    "user.enable": (lambda e: ("active", e.target), False, lambda e: command("admin", "enable", e.target)),
    "user.delete": (lambda e: ("deleted", e.target), True, lambda e: command(
        "admin", "delete", e.target, "--reason", e["reason"] or "deleted before the restore")),
    "user.erase": (lambda e: ("erased", e.target), True, lambda e: command(
        "admin", "erase", e.target, "--confirm", "EMAIL") + "  # EMAIL: see app2it admin users --all"),
    "user.tokens.reset": (lambda e: ("tokens", e.target), True, lambda e: command("admin", "reset-tokens", e.target)),
    "token.revoke": (lambda e: ("token", e.target), True, lambda e: command("admin", "tokens", "revoke", e.target)),
    "scim.token.rotate": (lambda e: ("scim-token",), True, lambda e: command("admin", "scim-token")
                          + "  # then give the new token to your identity provider"),
    "scim.token.revoke": (lambda e: ("scim-token",), True, lambda e: command("admin", "scim-token", "--revoke")),
    "org.member.set": (lambda e: ("org", e.target, e["user"]), True, lambda e: command(
        "org", "add", e["org"], e["user"], *(["--owner"] if e["role"] == "owner" else []))),
    "org.member.remove": (lambda e: ("org", e.target, e["user"]), True, lambda e: command("org", "remove", e["org"], e["user"])),
    "team.member.add": (lambda e: ("team", e.target, e["user"]), False, lambda e: command("team", "add", e["org"], e["team"], e["user"])),
    "team.member.remove": (lambda e: ("team", e.target, e["user"]), True, lambda e: command(
        "team", "remove", e["org"], e["team"], e["user"])),
    "team.delete": (lambda e: ("team", e.target), True, lambda e: command("team", "delete", e["org"], e["team"])),
    "team.link": (lambda e: ("team-link", e.target), True, lambda e: command(
        "team", *(["link", e["org"], e["team"], e["scim_group"]] if e["scim_group"] else ["unlink", e["org"], e["team"]]))),
    "group.update": (lambda e: ("group", e.target), True, lambda e: f"# push the group {clean(e['name'])} again from your identity provider"),
    "group.delete": (lambda e: ("group", e.target), True, lambda e: f"# delete the group {clean(e['name'])} again from your identity provider"),
    "group.create": (lambda e: ("group", e.target), False, lambda e: f"# push the group {clean(e['name'])} again from your identity provider"),
    "access.grant": (lambda e: ("access", e.target, e["team"]), True, lambda e: on_project(e, "access", "grant", e["team"], e["role"])),
    "access.revoke": (lambda e: ("access", e.target, e["team"]), True, lambda e: on_project(e, "access", "revoke", e["team"])),
    "app.protect": (lambda e: ("protect", e.target), True, lambda e: on_project(e, "protect", "on")),
    "app.unprotect": (lambda e: ("protect", e.target), False, lambda e: on_project(e, "protect", "off")),
    "app.grant.set": (lambda e: ("app-grant", e.target, e["subject_type"], e["subject_id"], e["role"]), False,
                      lambda e: app_grant(e, "grant")),
    "app.grant.remove": (lambda e: ("app-grant", e.target, e["subject_type"], e["subject_id"], e["role"]), True,
                         lambda e: app_grant(e, "revoke")),
    "project.public_revoke": (lambda e: ("public", e.target), True, lambda e: command("admin", "allow-public", e["slug"], "--revoke")),
    "project.public_allow": (lambda e: ("public", e.target), False, lambda e: command(
        "admin", "allow-public", e["slug"], "--reason", e["reason"])),
    "project.disable": (lambda e: ("disabled", e.target), True, lambda e: on_project(e, "disable", "--reason", e["reason"])),
    "project.enable": (lambda e: ("disabled", e.target), False, lambda e: on_project(e, "enable")),
    "project.transfer": (lambda e: ("owner", e.target), True, lambda e: command("admin", "transfer", e["slug"], "--to", e["to"])),
    "github.disconnect": (lambda e: ("github", e.target), True, lambda e: on_project(e, "github", "disconnect")),
    "github.connect": (lambda e: ("github", e.target), False, lambda e: on_project(e, "github", "connect", e["repo"])),
    "project.delete": (lambda e: ("project", e.target), True, lambda e: "# if it has a database, app2it db destroy first; then: " + command(
        "projects", "delete", e["slug"], "--confirm", e["slug"], "--reason", e["reason"] or "deleted before the restore")),
    "user.create": (lambda e: ("created", e.target), False, lambda e: "# they can sign in again with single sign-on; otherwise use "
                    "app2it admin create-user" + (". THIS ONE WAS AN ADMINISTRATOR" if e["admin"] == "true" else "")),
    "user.update": (lambda e: ("identity", e.target), False, lambda e: "# push this user again from your identity provider"),
    "user.sso.link": (lambda e: ("sso", e.target), True, lambda e: command("admin", "link-sso", e.target, "--subject", "ID", "--replace")
                      + "  # ID: the person's ID at your identity provider"),
    "token.create": (lambda e: ("created", e.target), False, lambda e: f"# create the token {clean(e['name'])} again: the old one no longer works"),
    "service.create": (lambda e: ("created", e.target), False, lambda e: command("service-account", "create", e["org"], e["name"])),
    "org.create": (lambda e: ("created", e.target), False, lambda e: command("org", "create", e["slug"])),
    "team.create": (lambda e: ("created", e.target), False, lambda e: command("team", "create", e["org"], e["team"])),
    "project.create": (lambda e: ("created", e.target), False, lambda e: f"# create the project {clean(e['slug'])} again and push its code"),
    "project.update": (lambda e: ("settings", e.target), False, lambda e: f"# check this project's settings: {clean(json.dumps(e.detail, sort_keys=True))}"),
    "env.set": (lambda e: ("env", e.target, e["keys"]), True, lambda e: f"# before its next deploy, set these variables of {clean(e['slug'])} "
                f"again, because the old values are back: {clean(e['keys'])}"),
    "env.unset": (lambda e: ("env", e.target, e["key"]), True, lambda e: on_project(e, "env", "unset", e["key"])),
    "database.create": (lambda e: ("database", e.target), False, lambda e: on_project(e, "db", "create")),
    "database.delete": (lambda e: ("database", e.target), False, lambda e: on_project(e, "db", "destroy", "--confirm", e["slug"])),
    "app.key.rotate": (lambda e: ("app-key",), True, lambda e: "# the app sign-in keys replaced in an emergency are back; replace them again"),
    "quota.defaults": (lambda e: ("quota", "defaults"), False, quota),
    "quota.org": (lambda e: ("quota", e.target), False, quota),
    "quota.member": (lambda e: ("quota", e.target, e["org"]), False, quota),
}
CREATES = {"user.create", "token.create", "service.create", "org.create", "team.create", "project.create", "group.create"}
# These take something away, so there is nothing to repeat on what the restore removed.
REMOVALS = {
    "user.disable", "user.delete", "user.erase", "user.tokens.reset", "token.revoke", "org.member.remove",
    "team.member.remove", "team.delete", "group.delete", "access.revoke", "app.grant.remove", "project.public_revoke",
    "github.disconnect", "project.delete", "env.unset", "database.delete",
}
OTHER = "# not known to this script; look at the event"


def in_window(events, since, until):
    """The events in the window, oldest first, each once: an export can repeat them."""
    found = {e.id: e for e in events if since <= e.time <= until}
    return sorted(found.values(), key=lambda e: (e.seq, e.time))


def problems(events):
    """Reasons to think the list isn't the whole story."""
    out = []
    for before, e in zip(events, events[1:]):
        if e.seq == before.seq:
            out.append(f"event number {e.seq} was used twice, so app2it was already running on a restored database. "
                       "Give --until, the time it was started there")
            break
        if e.seq != before.seq + 1:
            out.append(f"events {before.seq + 1} to {e.seq - 1} are missing")
        elif e.prev_hash != before.hash:
            out.append(f"event {e.seq} doesn't follow event {before.seq}: one of them was changed, or belongs to another copy of the log")
    return out


def changes(events):
    """(repeat now, also changed): lists of (event, what to do)."""
    created = {e.target for e in events if e.action in CREATES}
    last = {}
    for e in events:
        if e.action in IGNORED or (e.action == "app.key.rotate" and e["emergency"] != "true"):
            continue  # app2it rotates its keys again by itself
        key = RULES[e.action][0](e) if e.action in RULES else ("other", e.id)
        last.pop(key, None)  # keep the order of the last change
        last[key] = e
    gone = {key[1] for key in last if key[0] in ("deleted", "project", "team") and len(key) == 2}
    now, also = [], []
    for key, e in last.items():
        if e.action not in RULES:
            now.append((e, OTHER))
            continue
        _, reopens, repeat = RULES[e.action]
        # A restore removes what was created since, and with it all its access.
        # A person or project deleted since needs only the deletion.
        involved = {e.target, e.detail.get("user"), e.detail.get("subject_id")}
        if e.action in CREATES:
            if e.target in gone or ("token", e.target) in last:
                continue
            also.append((e, repeat(e)))
        elif involved & created:
            if e.action not in REMOVALS and not involved & gone:
                also.append((e, repeat(e)))
        elif involved & gone and key[0] not in ("deleted", "erased", "project") and key != ("team", e.target):
            continue
        else:
            (now if reopens else also).append((e, repeat(e)))
    return now, also


def show(title, found):
    print(f"\n{title}\n")
    if not found:
        print("  None.")
    for e, todo in found:
        print(f"  {e.time.astimezone(timezone.utc):%Y-%m-%d %H:%M:%S} UTC  {clean(e.action)}  {clean(e.target)}  by {clean(e.actor)}\n      {todo}")


def read_cloudwatch(since):
    env = os.environ.get("APP2IT_ENV") or fail("set APP2IT_ENV, such as prod, or give --file")
    check = subprocess.run(["bash", "-c", ". scripts/tf-env.sh && require_account"], cwd=ROOT, capture_output=True, text=True)
    if check.returncode != 0:
        fail(check.stderr.strip())
    group = f"/{os.environ.get('APP2IT_STATE_PREFIX') or 'app2it'}-{env}/audit"
    # CloudWatch's own time for an event is when it was exported, so never earlier.
    start = int(since.timestamp() * 1000) - 60_000
    done = subprocess.run(["aws", "logs", "filter-log-events", "--log-group-name", group, "--start-time", str(start),
                           "--region", os.environ.get("AWS_REGION") or "us-east-1", "--output", "json"], capture_output=True, text=True)
    if done.returncode != 0:
        fail(f"can't read {group}: {done.stderr.strip()}")
    return [e["message"] for e in json.loads(done.stdout)["events"]], group


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--since", required=True, metavar="TIME", help="the time the database was restored to, such as 2026-12-30T09:15:00Z")
    parser.add_argument("--until", metavar="TIME", help="when app2it was started on the restored database (default: now)")
    parser.add_argument("--file", type=Path, help="read events from this file, one JSON object per line")
    args = parser.parse_args()
    try:
        since = when(args.since)
        until = when(args.until) if args.until else datetime.now(timezone.utc)
    except ValueError as err:
        fail(f"{err} is not a time with a time zone, such as 2026-12-30T09:15:00Z")
    if since >= until:
        fail("--since must be before --until, and in the past")
    if args.file:
        lines, source = args.file.read_text().splitlines(), str(args.file)
    else:
        lines, source = read_cloudwatch(since)
    try:
        events = in_window([Event(json.loads(line)) for line in lines if line.strip()], since, until)
    except (ValueError, KeyError, TypeError) as err:
        fail(f"{source} has something that isn't an audit event: {err!r}")
    if not events:
        fail(f"{source} has no events in that time. Check the time and the installation before relying on this")

    found = problems(events)
    for problem in found:
        print(f"WARNING: {problem}.")
    now, also = changes(events)
    print(f"{len(events)} events, number {events[0].seq} to {events[-1].seq}, from {source}")
    show("REPEAT AT ONCE. The restore may have given this access back, or brought back old secrets:", now)
    show("ALSO UNDONE. Repeat what is still wanted:", also)
    print("\nRun them in this order, as a platform administrator. \"Not found\" means there is nothing left to do."
          "\nEvents from the last 30 seconds before app2it stopped may not have been copied.")
    if found:
        print("\nWARNING: this list is not complete. See the top.")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
