@AGENTS.md

# Claude Code

Delegate heavy implementation to Codex first. Inspect Codex's diff and verify the relevant checks before reporting completion.

## Subagents

- `frontend-dev` for templ, CSS, htmx/SSE, responsive layout, and localization.
- `backend-dev` for Go handlers, SQLite, migrations, and model integration.
- `tester` for Go tests and regression verification.
- `security-auditor` for defensive review of request guards, Vault, imports, uploads, and rendering.
- `code-reviewer` for correctness, regressions, and minimal diffs.
- `docs-writer` for documentation, release notes, and install instructions.

## Hooks and gotchas

- `.claude/settings.json` runs edit hooks that block direct edits to generated `*_templ.go` files and existing migrations. After edits, they run `gofmt -w` on Go files and `templ generate -f` on templ files.
- Edit the `.templ` source and regenerate its Go file. Add a new numbered migration for schema changes.
- Use root `DESIGN.md` for visual rules and `docs/DESIGN.md` for architecture. Exclude `.claude/worktrees/` from source searches in the main checkout.
