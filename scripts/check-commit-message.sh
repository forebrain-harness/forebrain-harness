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
#   - commit messages also require exactly one `Model: <provider>/<ModelName>`
#             footer and one `Effort: <effort>` footer immediately below it,
#             copied exactly from the UI footer, including provider,
#             capitalization, and reasoning effort
#             (e.g. `Model: qoqo/DeepSeek-Flash` then `Effort: max`)
#
# Without --strict, titles that git itself generates are allowed through:
# "fixup! ", "squash! ", "amend! ", "Merge " and `Revert "` (they disappear
# on squash or are written by git), and the Model footer is required. CI passes
# --strict when checking pull request titles, which are title-only input.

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
  model_count=$(grep -c '^Model:' <<<"$message" || true)
  if [[ "$model_count" -ne 1 ]]; then
    echo "commit message must include exactly one Model: footer copied from the UI footer (provider/ModelName, e.g. Model: qoqo/DeepSeek-Flash)" >&2
    exit 1
  fi
  model=$(sed -n 's/^Model:[[:space:]]*//p' <<<"$message")
  if [[ ! "$model" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)+$ ]]; then
    echo "Model: must match the UI footer exactly, including provider and capitalization (e.g. Model: qoqo/DeepSeek-Flash); got: ${model:-<empty>}" >&2
    exit 1
  fi
  effort_count=$(grep -c '^Effort:' <<<"$message" || true)
  if [[ "$effort_count" -ne 1 ]]; then
    echo "commit message must include exactly one Effort: footer immediately below Model: (e.g. Effort: max)" >&2
    exit 1
  fi
  model_line=$(grep -n '^Model:' <<<"$message" | cut -d: -f1)
  effort_line=$(grep -n '^Effort:' <<<"$message" | cut -d: -f1)
  if (( effort_line != model_line + 1 )); then
    echo "Effort: must be the line immediately below Model:" >&2
    exit 1
  fi
  effort=$(sed -n 's/^Effort:[[:space:]]*//p' <<<"$message")
  if [[ ! "$effort" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
    echo "Effort: must be a single reasoning-effort value copied from the UI footer (e.g. Effort: max); got: ${effort:-<empty>}" >&2
    exit 1
  fi
fi

exit 0
