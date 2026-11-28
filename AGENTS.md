# Working on ClinicOps

Keep project-wide rules in this file. Put language-specific rules in the relevant application's `AGENTS.md`.

- Inspect `git status --short` and the staged and unstaged diffs before editing. Preserve existing work and the user's staging choices.
- Work within the human-approved scope. The human owns architectural decisions and core business logic. Ask for clarification when a business rule is ambiguous.
- Handle simple, self-contained tasks directly. Use the [orchestration skill](.agents/skills/orchestration/SKILL.md) when a task benefits from specialized delegation, independent verification, or coordination across dependent work. Select only the subagents needed and follow the same human approval requirements when delegating.
- Preserve the modular monolith and its domain boundaries. Follow the [architecture overview](docs/architecture/overview.md). Obtain human approval before changing the architecture or adding a significant dependency.
- Choose the simplest implementation that meets the current need. Introduce abstractions, packages, or dependencies only when a concrete feature requires them.
- Use only synthetic patient data. Never expose secrets, credentials, or real patient information.
- Follow the [README](README.md) for backend run and verification commands. Review the final diff and report what changed, which checks passed, failed, or were skipped, and any remaining verification gaps.
- Leave staging, committing, and pushing to the human unless explicitly requested.
