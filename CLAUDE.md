# embedded-tracker

`et` bundles a local issue tracker and the AI agent skills that drive it into a single Go binary. [README.md](README.md) and `docs/*.md` form the user manual; `just lint test` runs the full local check (matching CI).

## Docs

- `GLOSSARY.md`: Canonical domain terms (`Project`, `Issue`, `Ref`, `Lane`, `Batch`, ...). Use these exact terms across code, skills, and issues. Add new terms when settled; keep entries focused on terminology rather than implementation details.
- `docs/adr/NNNN-slug.md`: Architecture Decision Records for choices that are hard to reverse, surprising without context, and the outcome of a real trade-off. Read the relevant ADR before altering the systemd setup, access checks, SQLite driver, project naming rules, commit/merge workflow, or plugin installation layout. Add a new ADR only when all three criteria apply.

## Invariants

- **Skills and their docs move together.** Every skill in `internal/cli/skill/` must be documented in `docs/install.md`, and every user-invokable skill must also appear under Usage in `README.md`. Update both docs in the same commit whenever skill behavior changes.
- **Skills are templates.** Edit `FILE.md.tmpl`; installation renders each into `PLUGIN/skills/NAME/FILE.md` inside each agent's plugin directory (for Claude Code, `~/.claude/skills/et`; for Codex, `~/.codex/skills/NAME/FILE.md`; see ADR 0008). Reference paths using `{{.Bin}}` (the `et` binary), `{{.Dir}}` (the skill's directory), and `{{.Skills}}` (the skills directory) so each agent points to its own copy; `{{.Usage}}` expands to the CLI reference. Templates render once per agent: `{{.Agent}}` (`claude`, `antigravity`, or `codex`) selects agent-specific phrasing, `{{.Low}}` / `{{.Quick}}` name a lighter subagent for that agent, and `{{.Slash}}NAME` formats how the user invokes a skill (`/et:NAME`, `/NAME`, or `$NAME`).
- **Skills speak in their own words.** Keep guidance inline inside each skill and invoke only other `et` skills—never external plugin skills.
- **No cgo in builds.** The binary builds with `CGO_ENABLED=0` (see ADR 0003). Keep all dependencies pure Go.
- **Single source of truth for lists.** Issue statuses live in `store.Statuses` and `store.ActiveStatuses`; subcommand names in usage strings, CLI switches, and shell completions must stay aligned (enforced by tests). Update those tests whenever adding a status or subcommand.
- **Leave the installed service alone.** The user's installed service is their live tracker, and running `just setup`, `just update`, or `et install` recreates the socket mounted by sandboxes whenever the socket unit changes. Test server changes using `just run` against a throwaway database.
