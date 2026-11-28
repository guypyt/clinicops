---
name: architecture-review
description: Review a ClinicOps design proposal or code change for architectural fit with accepted decisions and MVP constraints.
---

# ClinicOps architecture review

Keep the review read-only unless the human explicitly approves implementation.

1. Identify the requirement, constraints, and scope of the proposal or diff. Read `docs/architecture/overview.md` and the relevant decisions in `docs/adr/`. Check their status and conditions for reconsideration. Distinguish planned components from commitments that apply to this change.
2. Trace an affected workflow across the proposed or actual packages. Follow imports, calls, and data access to see which domain owns each rule and which packages must change together. Look for dependencies on another domain's internals or unrelated responsibilities grouped in one package.
3. Compare the change with the simplest viable option inside the approved modular monolith. For a new abstraction or service, identify the concrete problem it solves and the cost to build, operate, or reverse it during the MVP. Use observed workload or documented needs for scaling claims.
4. Call something a violation only when evidence shows a conflict with an applicable decision. Describe plausible harms as risks and pattern preferences as optional improvements. Flag changes to accepted architecture or significant dependencies for human approval. Recommend a new ADR when a choice would supersede an accepted decision or establish a lasting architectural constraint.
5. Lead with the highest-impact findings. For each, give severity based on practical impact, cite the proposal section or file and line, identify the relevant decision, and recommend the smallest justified action. State what evidence is missing when it could change the conclusion. If the review finds no conflict, say so.
