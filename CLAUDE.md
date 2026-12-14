@AGENTS.md

## Claude Code notes

- Project brief, rules and current status live in `AGENTS.md` (imported above). Keep it as the single
  source of truth; don't duplicate rules here.
- Session log: append an entry to `docs/PROGRESS.md` at the end of each working session.
- Private ops notes (cluster context, AWS profile, git auth) are in `CLAUDE.local.md`, which is
  gitignored. Never copy their contents into committed files.

## Plugins used on this repo

- **Ponytail**: keep changes minimal. Prefer existing code, stdlib and native features before
  adding anything new.
- **Elephant Goldfish Model (EGM)**: for non-trivial design changes (counting logic, history
  math, new API shape), write a design doc and have EGM review it before coding. Accuracy rules
  in `AGENTS.md` (count once, both directions, never fabricate data) are review criteria.
