#!/usr/bin/env bash
# Promote dev to main: carry dev's tree onto a branch based on origin/main, one
# signed-off commit, and print the push and `gh pr create` commands. The
# script never pushes and never opens the PR.
#
# Usage: scripts/promote-dev-to-main.sh [--dry-run]
#
# Why a tree and not a history merge: dev and origin/main share no ancestor.
# dev was rewritten by filter-repo on 2026-10-28..30, so
# `git merge-base dev origin/main` prints nothing and GitHub cannot open a PR
# between the two branches. A promotion commit therefore takes dev's tree as it
# is and records nothing else: main stays a linear series of promotion commits,
# each one signed off, and the detail of every change stays on dev — follow a
# line back with `git log <promotion>^..dev -- <path>`. The price is that a
# promotion is coarse: release-please writes one CHANGELOG entry per promotion
# from the squash commit's body, so the PR body should carry a readable summary.
#
# pkg/gateway/dist is not part of that tree. dev's .gitignore keeps the built
# web UI out of the repository — only pkg/gateway/dist/.gitkeep is tracked, so
# that `//go:embed all:dist` matches — and the Release workflow rebuilds the UI
# into that directory before packing each tag. The promotion therefore deletes
# the stale v0.1.1 build output that main still carries; that is intended, not
# collateral damage.
#
# --dry-run creates no branch and no commit, touches no remote, and leaves the
# checked-out branch and the working tree as it found them; it works from the
# origin/main this clone already knows and prints that commit, so fetch first to
# inspect the newest base. The real run fetches origin before it starts.
set -euo pipefail

usage() {
  echo "usage: $0 [--dry-run]" >&2
}

dev=dev
base=origin/main
dry_run=false
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=true ;;
    -h|--help) usage; exit 0 ;;
    *) usage; exit 2 ;;
  esac
done

script_dir="$(cd "$(dirname "$0")" && pwd)"
cd "$(git rev-parse --show-toplevel)"

if [[ -n "$(git status --porcelain)" ]]; then
  echo "error: working tree is not clean; commit or stash first" >&2
  exit 1
fi

original_branch="$(git branch --show-current)"
if [[ -z "$original_branch" ]]; then
  echo "error: HEAD is detached; check out a branch first" >&2
  exit 1
fi

# Only the real run goes to the network: a dry run must not hang on a remote
# that does not answer.
if [[ "$dry_run" == false ]]; then
  git fetch --quiet origin
fi

promoted="$(git rev-parse --short "$dev")"
branch="release/promote-${promoted}"
if git show-ref --verify --quiet "refs/heads/${branch}"; then
  echo "error: branch ${branch} already exists; delete it before promoting ${dev} again" >&2
  exit 1
fi

# restore puts the checkout back unless the promotion commit was actually made,
# so a failure halfway through and a --dry-run both leave nothing behind.
restore() {
  status=$?
  trap - EXIT
  if [[ "$dry_run" == true || "$status" -ne 0 ]]; then
    git reset -q --hard
    git switch -q "$original_branch"
    git branch -q -D "$branch" >/dev/null 2>&1 || true
    echo "==> restored ${original_branch}, removed ${branch}" >&2
  fi
  exit "$status"
}
trap restore EXIT

echo "==> promoting ${dev} (${promoted}) onto ${base} ($(git rev-parse --short "$base")) as ${branch}"
git switch --no-track -q -c "$branch" "$base"
git rm -r -q .
git checkout -q "$dev" -- .
git add -A

if [[ "$dry_run" == true ]]; then
  echo "==> dry run: ${branch} would carry this change to ${base}"
  git diff --cached --stat | tail -n 1
  exit 0
fi

subject="feat(release): promote dev ${promoted} to main"
git commit -q -s -m "$subject"
"${script_dir}/check-dco.sh" "$base" "$branch"
echo "==> committed ${branch}: ${subject}"

cat <<EOF

Next, run these yourself — the script does not push:

  git push -u origin ${branch}
  gh pr create --base main --head ${branch} --title "${subject}" --fill

Then replace the PR body with a summary of what is being promoted, for example

  git log <previous promotion>..${dev} --oneline --no-merges | head -50

because the squash commit's body is what release-please turns into the
CHANGELOG entry.
EOF