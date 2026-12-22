#!/usr/bin/env bash
# Check a commit message (or a pull request title) against this project's
# Conventional Commits contract. This script is the single source of truth:
# .githooks/commit-msg, .github/workflows/pr-title.yml and CONTRIBUTING.md
# all defer to it.
#
# Usage:
#   scripts/check-commit-message.sh <message-file>
#   scripts/check-commit-message.sh -              read the message from stdin
#   scripts/check-commit-message.sh --strict -     CI mode (see below)
#
# Rules:
#   <type>(<scope>)!: <subject>
#   - type    one of: feat fix perf refactor test docs build ci chore revert
#   - scope   [a-z0-9._/-]+ (optional)
#   - !       optional breaking-change marker
#   - subject starts with a lowercase letter or digit and does not end
#             with a period
#   - the whole line is at most 100 characters
#   - commit messages also require exactly one
#             `Generated and delivered by: <provider>/<ModelName>@<effort>`
#             footer, copied exactly from the UI footer: its Model value, then
#             `@`, then its Effort value, including provider, capitalization,
#             and reasoning effort
#             (e.g. `Generated and delivered by: qoqo/DeepSeek-Flash@max`)
#
# Without --strict, titles that git itself generates are allowed through:
# "fixup! ", "squash! ", "amend! ", "Merge " and `Revert "` (they disappear
# on squash or are written by git), and the executor footer is required. CI
# passes --strict when checking pull request titles, which are title-only input.

set -u

types='feat|fix|perf|refactor|test|docs|build|ci|chore|revert'
pattern="^(${types})(\([a-z0-9._/-]+\))?!?: [a-z0-9].*[^.]\$"
max_length=100

strict=0
message_file=

for arg in "$@"; do
  case "$arg" in
    --strict) strict=1 ;;
    -) message_file=- ;;
    *) message_file="$arg" ;;
  esac
done

if [[ -z "$message_file" ]]; then
  echo "usage: $0 [--strict] <message-file|->" >&2
  exit 1
fi

# The title is the first line that is neither blank nor a comment.
title=
if [[ "$message_file" == "-" ]]; then
  message=$(cat)
else
  if [[ ! -r "$message_file" ]]; then
    echo "cannot read message file: $message_file" >&2
    exit 1
  fi
  message=$(cat "$message_file")
fi
while IFS= read -r line || [[ -n "$line" ]]; do
  case "$line" in
    ''|'#'*) ;;
    *) title="$line"; break ;;
  esac
done <<< "$message"

fail() {
  echo "PR title must look like \"fix(state): keep the exec timing triple whole\" (type: ${types}); got: ${title}"
  exit 1
}

[[ -n "$title" ]] || fail

if [[ "$strict" -eq 0 ]]; then
  case "$title" in
    'fixup! '*|'squash! '*|'amend! '*|'Merge '*|'Revert "'*) exit 0 ;;
  esac
fi

grep -Eq "$pattern" <<<"$title" || fail
(( ${#title} <= max_length )) || fail

if [[ "$strict" -eq 0 ]]; then
  footer_count=$(grep -c '^Generated and delivered by:' <<<"$message" || true)
  if [[ "$footer_count" -ne 1 ]]; then
    echo "commit message must include exactly one 'Generated and delivered by: <provider>/<ModelName>@<effort>' footer copied from the UI footer (e.g. Generated and delivered by: qoqo/DeepSeek-Flash@max)" >&2
    exit 1
  fi
  executor=$(sed -n 's/^Generated and delivered by:[[:space:]]*//p' <<<"$message")
  if [[ ! "$executor" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)+@[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
    echo "the executor footer must be <provider>/<ModelName>@<effort> copied from the UI footer exactly, including provider, capitalization, and reasoning effort (e.g. Generated and delivered by: qoqo/DeepSeek-Flash@max); got: ${executor:-<empty>}" >&2
    exit 1
  fi
fi

exit 0
