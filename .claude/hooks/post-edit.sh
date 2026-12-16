#!/bin/sh

. "$CLAUDE_PROJECT_DIR/.claude/hooks/hook-path.sh"

if ! hook_edit_path; then
    printf '%s\n' 'Cannot format the edit without a valid file path.' >&2
    exit 2
fi

case "$file_path" in
    *.go) gofmt -w "$file_path" ;;
    *.templ) templ generate -f "$file_path" ;;
    *) exit 0 ;;
esac || {
    printf 'Formatting or generation failed for %s.\n' "$file_path" >&2
    exit 2
}
