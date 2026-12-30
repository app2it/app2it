#!/usr/bin/env python3
"""Put one app's database back to an earlier time, from a restored copy.

  scripts/recover-app-database.py recover --url-file url --copy-host HOST --dir my-app            # rehearse
  scripts/recover-app-database.py recover --url-file url --copy-host HOST --dir my-app --confirm DATABASE
  scripts/recover-app-database.py undo    --url-file url --dir my-app --confirm DATABASE

First make a temporary copy of the installation's database at the time you want
(docs/design/database-recovery.md). HOST is that copy's address. The url file
holds the app's DATABASE_URL, from `app2it db info --url`.

Run it where the database can be reached, such as on the control-plane server.
It needs Python 3.9, and psql, pg_dump and pg_restore 18 or later. This one file is enough;
for AWS, also give --ca-file with Amazon's certificate bundle.

- Without --confirm it only rehearses: the app's database isn't changed.
- The recovery is one transaction. If any part fails, nothing changes.
- Writes to the app's tables wait while its data is saved and replaced, so
  before.dump has everything the app saved up to that moment.
- undo puts before.dump back, and saves what it replaces as before-undo.dump.
  To read either, or to take back a few rows: pg_restore -f before.sql before.dump

The folder holds the app's real data. Delete it when the app's owner agrees.
"""
import argparse
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from urllib.parse import parse_qs, unquote, urlsplit

COMMITTING = "app2it: committing"
SETTINGS = """\\set ON_ERROR_STOP on
SET client_min_messages = warning;
SET statement_timeout = 0;
SET transaction_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET lock_timeout = '30s';
BEGIN;
"""
USER_SCHEMA = "nspname !~ '^pg_' AND nspname <> 'information_schema'"
# Readers continue; writers wait. pg_dump can still read the tables.
LOCK_TABLES = f"""DO $$ DECLARE t record; BEGIN
  FOR t IN SELECT nspname, relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
           WHERE relkind IN ('r', 'p') AND {USER_SCHEMA} ORDER BY 1, 2 LOOP
    EXECUTE format('LOCK TABLE %I.%I IN EXCLUSIVE MODE', t.nspname, t.relname);
  END LOOP;
END $$;
"""
# Leaves the database as app2it makes a new one (pkg/dbprov).
EMPTY = f"""DO $$ DECLARE s text; BEGIN
  FOR s IN SELECT nspname FROM pg_namespace WHERE {USER_SCHEMA} LOOP
    EXECUTE format('DROP SCHEMA %I CASCADE', s);
  END LOOP;
  PERFORM lo_unlink(oid) FROM pg_largeobject_metadata;
END $$;
CREATE SCHEMA public;
REVOKE ALL ON SCHEMA public FROM PUBLIC;
COMMENT ON SCHEMA public IS 'standard public schema';
"""
DUMP = ["pg_dump", "--no-password", "--no-owner", "--no-privileges", "--format=custom"]


def fail(message):
    raise SystemExit(f"recover-app-database: {message}")


class Database:
    """How to reach one database. The password goes in a private file, because
    other users of the computer can read a process's arguments."""

    def __init__(self, url, private, name, ca_file=None, host=None):
        try:
            u = urlsplit(url)
            port = u.port or 5432
        except ValueError:
            fail("the url file doesn't hold a valid DATABASE_URL")  # never print it
        self.name = unquote(u.path.lstrip("/"))
        if u.scheme not in ("postgres", "postgresql") or not (u.hostname and u.username and u.password and self.name):
            fail("the url file doesn't hold a valid DATABASE_URL")
        self.host = u.hostname
        if host:
            self.host, _, other = host.partition(":")
            port = other or port
        passfile = Path(private) / name
        password = unquote(u.password).replace("\\", "\\\\").replace(":", "\\:")
        passfile.write_text(f"*:*:*:*:{password}\n")
        passfile.chmod(0o600)
        self.env = {"PATH": os.environ.get("PATH", ""), "HOME": str(private), "PGHOST": self.host, "PGPORT": str(port),
                    "PGUSER": unquote(u.username), "PGDATABASE": self.name, "PGPASSFILE": str(passfile),
                    "PGCONNECT_TIMEOUT": "30", "PGAPPNAME": "app2it-recover"}
        if parse_qs(u.query).get("sslmode") == ["disable"]:  # local development only
            self.env["PGSSLMODE"] = "disable"
        elif ca_file:
            self.env.update(PGSSLMODE="verify-full", PGSSLROOTCERT=str(Path(ca_file).resolve()))
        else:
            fail("give --ca-file, to check that this is the real database")

    def run(self, command, cwd=None, stdin=None):
        return subprocess.run(command, env=self.env, cwd=cwd, input=stdin, capture_output=True, text=True)

    def query(self, sql):
        done = self.run(["psql", "-XqAt", "-w", "-v", "ON_ERROR_STOP=1"], stdin=sql)
        if done.returncode != 0:
            fail(f"can't read the database at {self.host}: {done.stderr.strip()}")
        return done.stdout.strip()

    def dump(self, path):
        done = self.run([*DUMP, f"--file={path}"])
        if done.returncode != 0:
            fail(f"can't save the database at {self.host}: {done.stderr.strip()}")

    def to_sql(self, dump, sql):
        """pg_dump's own SQL has a COMMIT after each large object, which would end
        our transaction early. pg_restore --single-transaction has only one BEGIN
        and COMMIT, around everything; blank those too. rehearse checks the result."""
        done = self.run(["pg_restore", "--single-transaction", "--no-owner", "--no-privileges", f"--file={sql}", str(dump)])
        if done.returncode != 0:
            fail(f"can't read {dump}: {done.stderr.strip()}")
        with open(sql, "r+b") as f:
            begin = f.read(4096).find(b"\nBEGIN;\n")
            tail = max(f.seek(0, os.SEEK_END) - 4096, 0)
            f.seek(tail)
            commit = f.read().rfind(b"\nCOMMIT;\n")
            if begin < 0 or commit < 0:
                fail(f"pg_restore wrote something unexpected for {dump}")
            f.seek(begin + 1)
            f.write(b"--    ")
            f.seek(tail + commit + 1)
            f.write(b"--     ")

    def server(self):
        return self.query("SELECT inet_server_addr(), inet_server_port(), pg_postmaster_start_time()")

    def counts(self):
        """Rows in each table."""
        each = self.query(f"""SELECT format('SELECT %L, count(*) FROM %I.%I', nspname || '.' || relname, nspname, relname)
            FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
            WHERE relkind = 'r' AND {USER_SCHEMA}""").splitlines()
        rows = self.query(" UNION ALL ".join(each)).splitlines() if each else []
        return {table: int(n) for table, _, n in (row.rpartition("|") for row in rows)}


def replace(db, folder, load, save):
    """Save the database as `save`, then replace its contents with `load`, both
    names in folder. Returns after the commit, or exits with nothing changed."""
    part, sql = save + ".part", load + ".sql"
    db.to_sql(folder / load, folder / sql)
    script = (SETTINGS + LOCK_TABLES + f"\\! {' '.join(DUMP)} --file={part}\n"
              "\\if :SHELL_ERROR\nDO $$ BEGIN RAISE EXCEPTION 'the current data could not be saved'; END $$;\n\\endif\n"
              + EMPTY + f"\\i {sql}\n\\echo {COMMITTING}\nCOMMIT;\n")
    done = db.run(["psql", "-Xq", "-w", "-o", os.devnull], cwd=folder, stdin=script)
    (folder / sql).unlink()
    if done.returncode == 0:
        (folder / part).rename(folder / save)
        return
    if COMMITTING in done.stdout:
        fail(f"the connection was lost while finishing, so the change may or may not have been made. "
             f"Check the app's data. What it had before is in {folder / part}.\n{done.stderr.strip()}")
    (folder / part).unlink(missing_ok=True)
    raise Unchanged(done.stderr.strip())


class Unchanged(Exception):
    """The replacement failed and the database is as it was."""


def rehearse(copy, folder, load, problem):
    """Prove that `load` can replace everything in one transaction, by doing it
    on the copy and rolling back."""
    sql = load + ".sql"
    copy.to_sql(folder / load, folder / sql)
    done = copy.run(["psql", "-Xq", "-w", "-o", os.devnull], cwd=folder, stdin=(
        SETTINGS + "SELECT pg_current_xact_id() AS started \\gset\n" + EMPTY + f"\\i {sql}\n"
        "SELECT pg_current_xact_id() <> :'started'::xid8 AS ended \\gset\n"
        "\\if :ended\nDO $$ BEGIN RAISE EXCEPTION 'the saved data ends the transaction early'; END $$;\n\\endif\n"
        "ROLLBACK;\n"))
    (folder / sql).unlink()
    if done.returncode != 0:
        fail(f"stopped before changing the app: {problem}.\n{done.stderr.strip()}")


def show(now, then):
    width = max([len(t) for t in {*now, *then}] + [5])
    print(f"{'Table':<{width}}  {'Rows now':>10}  {'Rows then':>10}")
    for table in sorted({*now, *then}):
        print(f"{table:<{width}}  {now.get(table, '-'):>10}  {then.get(table, '-'):>10}")


def recover(args, db, copy):
    folder = args.dir
    if db.server() == copy.server():
        fail("--copy-host is the app's own database server, not a copy")
    try:
        folder.mkdir(mode=0o700)
    except FileExistsError:
        fail(f"{folder} exists already. Choose a new folder, so that nothing saved is overwritten")
    keep = False
    try:
        show(db.counts(), copy.counts())
        copy.dump(folder / "recovered.dump")
        db.dump(folder / "rehearsal.dump")
        rehearse(copy, folder, "recovered.dump", "the earlier data couldn't be loaded")
        rehearse(copy, folder, "rehearsal.dump", "its current data couldn't be loaded back, so this couldn't be undone")
        (folder / "rehearsal.dump").unlink()
        if not args.confirm:
            print(f"\nRehearsed only: nothing was changed. To recover, add --confirm {db.name}")
            return
        keep = True  # from here the folder may hold the only copy of the app's data
        try:
            replace(db, folder, "recovered.dump", "before.dump")
        except Unchanged as err:
            keep = False
            fail(f"the recovery failed and nothing was changed.\n{err}")
    finally:
        if not keep:
            shutil.rmtree(folder)
    print(f"\nRecovered {db.name}. Check the app now.\nWhat it had before is in {folder / 'before.dump'}; "
          "`undo` puts it back.")


def undo(args, db):
    folder = args.dir
    if not (folder / "before.dump").is_file():
        fail(f"{folder} has no before.dump, so there is nothing to undo")
    for name in ("before-undo.dump", "before-undo.dump.part"):
        if (folder / name).exists():
            fail(f"{folder / name} exists, so this was undone already, or may have been. Check the app's data")
    if not args.confirm:
        fail(f"undo replaces everything in the database. To go on, add --confirm {db.name}")
    try:
        replace(db, folder, "before.dump", "before-undo.dump")
    except Unchanged as err:
        fail(f"the undo failed and nothing was changed.\n{err}")
    print(f"Undone. {db.name} has the data from before the recovery.\n"
          f"What this replaced is in {folder / 'before-undo.dump'}.")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    for name in ("recover", "undo"):
        p = commands.add_parser(name)
        p.add_argument("--url-file", type=Path, required=True, help="a file with the app's DATABASE_URL")
        p.add_argument("--dir", type=Path, required=True, help="the folder for the saved data")
        p.add_argument("--ca-file", help="certificates that sign the database's own")
        p.add_argument("--confirm", metavar="DATABASE", help="the app's database name; needed to change anything")
        if name == "recover":
            p.add_argument("--copy-host", required=True, help="the restored copy's address, HOST or HOST:PORT")
    args = parser.parse_args()
    os.umask(0o077)
    for program in ("psql", "pg_dump", "pg_restore"):
        if not shutil.which(program):
            fail(f"{program} is not installed")
    try:
        url = args.url_file.read_text().strip()
    except OSError as err:
        fail(err)
    args.dir = args.dir.resolve()
    with tempfile.TemporaryDirectory() as private:
        db = Database(url, private, "app", args.ca_file)
        if args.confirm and args.confirm != db.name:
            fail(f"--confirm must be this app's database name, {db.name}")
        if args.command == "undo":
            undo(args, db)
        else:
            recover(args, db, Database(url, private, "copy", args.ca_file, args.copy_host))


if __name__ == "__main__":
    sys.exit(main())
