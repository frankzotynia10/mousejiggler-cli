---
description: Write a short handover note to .claude/HANDOFF.md so the next session (after /clear) picks up cleanly
---
Write a handover note for the next session and save it to `.claude/HANDOFF.md` (overwrite any existing file).

Rules:
- 15 lines max. Terse bullets, no prose. No secrets, hostnames, IPs or personal names.
- First line: `# Handoff — <UTC timestamp> — branch <current git branch>`
- Sections, in this order:
  1. **Goal** — what we're trying to accomplish (1 line).
  2. **State** — what's done and what's verified working (include commit SHAs if relevant).
  3. **Tried and failed** — each approach that didn't work and *why*. This is the most important section.
  4. **Exact commands** — the test/build commands to run, and the exact failure output if something is currently broken.
  5. **Next step** — the single next concrete action.
  6. **Key files** — paths that matter, with `file:line` where useful.

$ARGUMENTS

After writing the file, reply with only: "Handoff saved. Run /clear to start fresh with it loaded."
