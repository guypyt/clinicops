---
name: go-backend
description: Use when implementing or changing a ClinicOps Go HTTP API feature under apps/api.
---

# ClinicOps Go API features

Read the repository's `AGENTS.md` and `apps/api/AGENTS.md`. Paths below are relative to the repository root.

1. Read the request and relevant domain decisions. Use `docs/adr/001-architecture-selection.md` for the agreed architecture. Identify the observable outcome and resolve any business rule that would change it.
2. Trace the request from route registration through the handler to the packages it calls. Inspect existing tests and callers to identify the affected HTTP contract and the domain that owns the behavior.
3. Plan the smallest change that delivers the approved outcome. Implement it in the owning domain and wire it into the API as needed. Treat planned components in the ADR as context, not as feature requests.
4. Test the behavior where it is observable. For route changes, send requests through the router and check the public response. For business rule changes, exercise the affected domain behavior, including relevant rejection cases.
5. From `apps/api`, follow “Verify Go changes” in `apps/api/AGENTS.md` to format changed files and run the backend checks.
6. Summarize the behavior delivered, any HTTP contract changes, and concrete risks. Report verification results and explain any failed or skipped checks.
