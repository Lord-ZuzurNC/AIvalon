#!/bin/sh

# Sourced by the edit hooks. Keep JSON strings intact so file contents
# mentioning "file_path" cannot be mistaken for a tool input field.
hook_file_path() {
    if command -v jq >/dev/null 2>&1; then
        jq -er '.tool_input.file_path | strings | select(length > 0)'
        return
    fi

    escaped_path=$(grep -oE '"([^"\\]|\\.)*"|:' | sed -n '
        /^"file_path"$/ {
            n
            /^:$/ {
                n
                s/^"\(.*\)"$/\1/p
                q
            }
        }
    ')
    [ -n "$escaped_path" ] || return 1
    # Without jq, decode path punctuation and reject other JSON escapes.
    if printf '%s\n' "$escaped_path" | grep -Eq '^([^\\]|\\[/"\\])*\\[^/"\\]'; then
        return 1
    fi
    printf '%s\n' "$escaped_path" | sed 's@\\\([/"\\]\)@\1@g'
}

hook_edit_path() {
    project_dir=$(CDPATH= cd -P -- "$CLAUDE_PROJECT_DIR" && pwd -P) || return 1
    file_path=$(hook_file_path) || return 1
    case "$file_path" in
        [A-Za-z]:[\\/]*)
            file_path=$(cygpath -u "$file_path") || return 1
            ;;
        /*) ;;
        *) file_path=$project_dir/$file_path ;;
    esac
}
