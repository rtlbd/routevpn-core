---
paths:
  - "api/proto/**"
  - "api/gen/**"
  - "internal/app/nodegw/**"
---

# Agent protocol rules

- Changes within `routevpn.agent.v1` are additive only. Never remove,
  renumber or retype a field, and never reuse a field number (reserve it).
- After editing `.proto`, run `make proto`, then `make proto-check`. Commit
  `api/proto` and `api/gen` together. Never hand-edit `api/gen`.
- New behaviour is gated on an Agent capability. Older Agents must keep
  working.
- The Agent is the separate `routevpn-agent` repository. Write down the
  Agent-side changes a protocol change needs.
- A node may act only on itself. Bind every result and event to the
  authenticated node.
- Load the `agent-protocol` skill.
