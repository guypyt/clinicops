---
name: orchestration
description: Guide the ClinicOps main agent in deciding when to delegate and coordinating work across repository specialists.
---

# ClinicOps orchestration

## Decide who should do the work

- Read the applicable `AGENTS.md` files. Inspect the working tree and staged and unstaged diffs before assigning edits. Preserve existing work and staging choices.
- Identify the requirements, observable acceptance criteria, complexity, and dependencies. Handle simple tasks directly when a handoff would add overhead.
- Request a read-only review from `architecture_reviewer` when a proposal affects ADR-001 or another accepted architectural decision. Resolve ambiguous business rules with the human and obtain required approvals for architecture, significant dependencies, or public API contract changes before implementing the affected work.
- Assign approved Go API changes to `backend_engineer` when implementation warrants delegation. Use `qa_engineer` for independent test review or edits to explicitly assigned test files. Select only the roles the task needs and use their configured skills.

## Assign and sequence work

- Give each agent its scope, exact writable files or read-only status, acceptance criteria, constraints, and expected deliverables. Include the contracts it can rely on and ask it to flag any need to expand its assignment.
- Before parallel implementation, settle shared contracts and assign one writer per file, including tests and files the main agent will edit. Run tasks concurrently only when each can finish independently under those contracts.
- Sequence tasks that need the same writable file, an unfinished interface, or an earlier result. Collect the prerequisite result and confirm the previous writer has finished before handing off a file.
- Keep delegation at the main agent. Prohibit nested delegation, queue work within the concurrency limit in `.codex/config.toml`, and preserve each role's configured model and permissions.

## Integrate and verify

- Collect changed files, findings, check results, and open risks. Resolve conflicting results against the approved criteria and contracts. Assign any correction to one owner at a time.
- Review the integrated diff and verify the acceptance criteria using the applicable README and application checks. Report what changed, which checks passed, failed, or were skipped, why any check failed or was skipped, and what risks remain.
- Leave staging, committing, and pushing to the human unless explicitly authorized.
