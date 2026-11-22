#!/bin/bash
# Build the filtered public copy of this repository and run the automated
# publication gate on it (docs/superpowers/specs/2026-11-06-public-launch-design.md,
# "Publication gate"). It never pushes. A person still reads the result.
#
#   scripts/publication-gate.sh <forbidden-strings.txt> <replacements.txt> <out-dir>
#
# forbidden-strings.txt: one case-insensitive literal per line (# comments).
# replacements.txt:      git filter-repo --replace-text rules, applied to file
#                        contents and commit messages. Both files are private
#                        and stay outside this repository.
# Needs git-filter-repo and a container runtime (for gitleaks).
set -euo pipefail
if [[ $# != 3 ]]; then
  sed -n '6,12p' "$0" >&2
  exit 2
fi
forbidden=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
replacements=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
out=$3
src=$(cd "$(dirname "$0")/.." && pwd)
command -v git-filter-repo >/dev/null || { echo "git-filter-repo is not installed" >&2; exit 1; }
rt=${APP2IT_CONTAINER_RUNTIME:-}
if [[ -z $rt ]]; then
  for c in container docker podman; do command -v "$c" >/dev/null && { rt=$c; break; }; done
fi
[[ -n $rt ]] || { echo "no container runtime for gitleaks" >&2; exit 1; }
[[ ! -e $out ]] || { echo "$out already exists" >&2; exit 1; }

# Internal material that never goes public, in any commit.
remove=(docs/handoffs docs/history SESSION_HANDOFF.md mockup control-plane bin
  docs/design/collaboration-artifacts.md docs/superpowers DECISIONS.md MAINTAINERS-NOTES.md
  docs/design/admin-configuration-gaps.md docs/design/aws-acceptance-plan.md docs/design/aws-hosting-costs.md docs/design/implementation-plan.md docs/design/live-signin-acceptance.md docs/design/milestone-completion.md docs/design/remaining-roadmap.md docs/design/roadmap.md docs/design/v4-foundation.md docs/design/v4-mockup-review.md docs/design/installer-permissions.md docs/design/security-checks.md docs/design/v4-web-console.md)
args=()
for p in "${remove[@]}"; do args+=(--path "$p"); done

git clone -q --no-local --single-branch --branch main "$src" "$out"
cd "$out"
git remote remove origin
git filter-repo --force --invert-paths "${args[@]}" \
  --replace-text "$replacements" --replace-message "$replacements" >/dev/null
echo "Filtered: $(git rev-list --count main) commits on main."

failed=0
# 1. No forbidden string in any file of any commit, or in any message.
n=0
while IFS= read -r s; do
  [[ -z $s || $s == \#* ]] && continue
  n=$((n + 1))
  hits=$(git log --all -p --format=%B | grep -i -F -c -- "$s" || true)
  if [[ $hits != 0 ]]; then
    echo "FAIL 1: forbidden string #$n appears $hits times" >&2
    failed=1
  fi
done < "$forbidden"
[[ $failed == 0 ]] && echo "PASS 1: none of $n forbidden strings in any commit or message."

# 2. gitleaks over all history. Reviewed false positives must be recorded
# again in .gitleaksignore, because filtering changes every commit ID.
if "$rt" run --rm -v "$PWD":/repo -w /repo docker.io/zricethezav/gitleaks:v8.30.1 \
  git --redact --no-banner >/dev/null 2>&1; then
  echo "PASS 2: gitleaks found nothing."
else
  echo "FAIL 2: gitleaks has findings; review them, then record false positives in .gitleaksignore" >&2
  failed=1
fi

# 3. No binaries beyond the allowlist (none today), at any point in history.
big=$(git rev-list --all --objects | git cat-file --batch-check='%(objecttype) %(objectsize) %(rest)' |
  awk '$1 == "blob" && $2 > 300000 {print $3}' | sort -u)
bins=$(git ls-files -z | xargs -0 file 2>/dev/null | grep -E 'ELF|Mach-O' || true)
if [[ -n $big || -n $bins ]]; then
  echo "FAIL 3: large blobs or binaries:" >&2
  printf '%s\n' $big "$bins" >&2
  failed=1
else
  echo "PASS 3: no binaries or blobs over 300 KB in history."
fi

echo "Next: run make test and make build in $out (gate 4), then a person reads the tree (gate 5)."
exit $failed
