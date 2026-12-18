#!/bin/sh

. "$CLAUDE_PROJECT_DIR/.claude/hooks/hook-path.sh"

if ! hook_edit_path; then
    printf '%s\n' 'Cannot check the edit without a valid file path.' >&2
    exit 2
fi

case "$file_path" in
    *_templ.go)
        printf '%s\n' 'Generated Go file. Edit the .templ source and run templ generate.' >&2
        exit 2
        ;;
esac

if [ -e "$file_path" ] || [ -L "$file_path" ]; then
    parent=$(CDPATH= cd -P -- "${file_path%/*}" && pwd -P) || exit 2
    case "$parent/" in
        "$project_dir/internal/db/migrations/"*)
            printf '%s\n' 'Existing migration is append-only. Add a new numbered migration.' >&2
            exit 2
            ;;
    esac
fi
