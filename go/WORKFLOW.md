---
tracker:
  kind: linear
  api_key: $LINEAR_API_KEY
  project_slug: my-project
  required_labels:
    - symphony
  active_states:
    - Todo
    - In Progress
polling:
  interval_ms: 30000
workspace:
  root: ~/symphony_workspaces
hooks:
  after_create: |
    git clone "$REPO_URL" . || true
  before_run: |
    echo "starting attempt in $(pwd)"
agent:
  max_concurrent_agents: 3
  max_turns: 20
claude:
  command: claude --print --input-format stream-json --output-format stream-json --verbose --permission-mode bypassPermissions
  turn_timeout_ms: 3600000
  stall_timeout_ms: 300000
---

You are working on issue {{ issue.identifier }}: {{ issue.title }}.

{% if attempt %}
This is continuation/retry attempt {{ attempt }}. Review what you have already done in
this workspace before continuing.
{% endif %}

## Task

{{ issue.description }}

## Rules

- Work only inside this workspace directory.
- When the work is complete, move the issue to its next handoff state in Linear.
