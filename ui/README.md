# ui — surfaces

**Status: building (U0–U4 implemented).** Design: `docs/specs/ui.md`. Guide: [docs/guide/ui.md](../docs/guide/ui.md).

Two front ends on the same engine API; neither has features the CLI lacks.

- `tui/`: terminal UI opened as a tmux popup, keyboard-first (lazygit / k9s style).
- `web/`: local web dashboard (Portainer style) for overview, relations, history, usage.
