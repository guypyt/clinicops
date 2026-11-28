---
name: testing
description: Design, write, or review automated tests for ClinicOps, initially for the Go backend.
---

# ClinicOps testing

1. Derive cases from the requirements and acceptance criteria. For each case, identify the starting state, action, and observable result. Compare with existing tests to find missing happy paths, failures, boundary values, and regressions. For a reported bug, use the input that exposed it.
2. Choose the narrowest boundary that can reveal the defect. Exercise a business rule through its domain package, routing through the HTTP router, and persistence through an integration test when database behavior determines the outcome. Group Go cases in a named table when they share setup and assertions.
3. Define HTTP expectations from the public contract. Send a client-shaped request and check the promised status, headers, and JSON fields. For example, verify the literal field `status` in the response to `GET /healthz`. Decoding into the production response type could hide a field rename.
4. Challenge each assertion with a plausible broken result. Would a handler that always returns 200 pass? Could a rejected request still write data? Assert the observable difference. Never weaken a test merely to make it pass. If the implementation violates the agreed behavior, report the discrepancy and obtain approval before changing production code.
5. For Go test changes, run the focused cases, then follow “Verify Go changes” in `apps/api/AGENTS.md` from the module root (`apps/api`). Use coverage output to locate untested behavior and prioritize gaps by likelihood and impact. A percentage alone cannot establish that a risk is covered.
6. Report which behaviors the tests demonstrate, which checks passed, failed, or were skipped, and what remains unverified. Explain the practical impact of any remaining gap.
