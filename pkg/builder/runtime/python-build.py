# Builds Python apps, run by app2it as `python3 -I -c <this file> <command>` in
# the project's directory. -I keeps the app's own files (a json.py, say) from
# shadowing the modules used here. Python only: the build image has no find,
# git or compiler.
import compileall
import os
import re
import shutil
import subprocess
import sys
import tempfile

UV = "uv==0.14.0"
UV_HASHES = (  # PyPI's linux arm64 files for that version
    "8e0f49f43a6b8dffa1101e53543e751f8ef2b89e2554b820dfd556bc4a4ae3c3",
    "48006965143d897c13ea391911db5611305bddbfb87cd3703ee5ffe72515a471",
)
# Packages wait here, apart from the app's files, until the build command ran.
PACKAGES = os.path.join(".app2it", "python")
RELEASE_ROOT = "/var/task"
# Folders that packages ship by mistake. Nothing imports them from the root, so
# the app's own folder wins instead of failing the build.
STRAY = {"test", "tests", "doc", "docs", "example", "examples"}


def fail(message):
    print("error: " + message, file=sys.stderr, flush=True)
    sys.exit(1)


def run(*args, **kwargs):
    code = subprocess.run(args, **kwargs).returncode
    if code != 0:
        sys.exit(code if code > 0 else 1)


def remove(path):
    if os.path.isdir(path) and not os.path.islink(path):
        shutil.rmtree(path)
    elif os.path.lexists(path):
        os.remove(path)


def clean():
    """Removes what a repository shouldn't have: compiled files and virtual
    environments, which hold another machine's packages."""
    for parent, dirs, _ in os.walk("."):
        for name in list(dirs):
            path = os.path.join(parent, name)
            if name in (".git", "node_modules"):
                dirs.remove(name)
            elif name == "__pycache__" or os.path.lexists(os.path.join(path, "pyvenv.cfg")):
                if name != "__pycache__":
                    print(f"# leaving out the virtual environment {os.path.normpath(path)}", flush=True)
                remove(path)
                dirs.remove(name)


def install(version, source):
    got = "%d.%d" % sys.version_info[:2]
    if got != version:
        fail(f"this installation's build image has Python {got}, not {version}; ask your administrator to update it")
    clean()
    remove(PACKAGES)
    os.makedirs(PACKAGES)
    if source == "none":
        return
    with tempfile.TemporaryDirectory() as tmp:
        pinned = os.path.join(tmp, "uv.txt")
        with open(pinned, "w") as f:
            f.write(UV + "".join(" --hash=sha256:" + h for h in UV_HASHES) + "\n")
        tool = os.path.join(tmp, "uv")
        run(sys.executable, "-I", "-m", "pip", "--isolated", "install", "--quiet", "--disable-pip-version-check",
            "--no-cache-dir", "--root-user-action=ignore", "--only-binary", ":all:", "--no-deps", "--require-hashes",
            "--target", tool, "-r", pinned)
        uv = os.path.join(tool, "bin", "uv")
        env = dict(os.environ, UV_CACHE_DIR=os.path.join(tmp, "cache"), UV_LINK_MODE="copy",
                   UV_PYTHON=sys.executable, UV_PYTHON_DOWNLOADS="never", UV_NO_PROGRESS="1")
        into = [uv, "pip", "install", "--target", PACKAGES]
        if source == "uv.lock":
            # This format keeps which index each package comes from.
            locked = os.path.join(tmp, "pylock.toml")
            run(uv, "export", "--quiet", "--format", "pylock.toml", "--frozen", "--no-dev", "--no-emit-project", "--output-file", locked, env=env)
            run(*into, "-r", locked, env=env)
        else:
            run(*into, "-r", source, env=env)
        # A src layout is importable only once the project itself is installed.
        if source != "requirements.txt" and packaged():
            run(*into, "--no-deps", ".", env=env)
    clashes()


def packaged():
    if not os.path.isdir("src") or not os.path.isfile("pyproject.toml"):
        return False
    import tomllib
    with open("pyproject.toml", "rb") as f:
        return "build-system" in tomllib.load(f)


def clashes():
    """Lists the packages' top-level names to move, and fails on a name that
    the app also uses: one of the two would silently replace the other."""
    move, both = [], []
    for name in sorted(os.listdir(PACKAGES)):
        if name in ("bin", "__pycache__") or name.startswith("."):
            continue
        if not os.path.lexists(name):
            move.append(name)
        elif name not in STRAY and (os.path.isdir(os.path.join(PACKAGES, name)) or re.search(r"\.(py|so)$", name)):
            both.append(name)
    if both:
        fail("these names are used by both your app and an installed package: " + ", ".join(both) +
             ". Rename them in your app, or remove the package")
    return move


def build(command):
    path = os.path.abspath(PACKAGES)
    env = dict(os.environ, PYTHONPATH=os.pathsep.join(p for p in (path, os.environ.get("PYTHONPATH")) if p))
    env["PATH"] = os.path.join(path, "bin") + os.pathsep + env.get("PATH", "")
    run("sh", "-c", command, env=env)


def package():
    for name in clashes():
        os.rename(os.path.join(PACKAGES, name), name)
    remove(PACKAGES)
    clean()
    # Compiled files more than halve a large app's start. Hash-based and
    # unchecked, because the zip doesn't keep file times. Some packages ship
    # templates that don't compile, which isn't an error.
    here = os.getcwd()
    compileall.compile_dir(here, quiet=2, workers=min(4, os.cpu_count() or 1), stripdir=here, prependdir=RELEASE_ROOT,
                           rx=re.compile(r"[/\\](\.[^/\\]*|node_modules)[/\\]"),
                           invalidation_mode=__import__("py_compile").PycInvalidationMode.UNCHECKED_HASH)


if __name__ == "__main__":
    {"install": install, "build": build, "package": package}[sys.argv[1]](*sys.argv[2:])
