# Symphony (Go / Claude) — 开发待办

本实现是 `SPEC.md` 的 Go 参考实现，执行层用 **Claude Code CLI（stream-json 子进程）** 替代 Codex app-server。
首版交付聚焦「本地核心闭环 MVP」，下列为后续开发项，按优先级排列，供检索。

## 状态图例
- [ ] 未开始  · [~] 进行中  · [x] 已完成

---

## 首版 MVP（核心闭环，优先）
- [x] 工程骨架 + CLI（位置参数 WORKFLOW.md / `--port` / `--logs-root`）
- [x] `workflow` loader：YAML front matter + body 切分，类型化错误（SPEC §5）
- [x] `config` typed 层：默认值、`$VAR`/`~` 展开、dispatch preflight 校验（SPEC §6）
- [x] `tracker` 接口 + `Issue` 归一化模型（SPEC §4.1 / §11.3）
- [x] `tracker/memory` 内存适配器（测试 / 免凭证）
- [x] `workspace`：sanitize、根包含 + cwd 不变量、四个 hooks（SPEC §9）
- [x] `agent/prompt`：严格模板渲染（未知变量/filter 失败），`issue` + `attempt`（SPEC §12）
- [x] `agent/claude`：Claude Code stream-json 客户端（常驻进程、session/turn 提取、续 turn、token usage、超时、权限 posture）（SPEC §10）
- [x] `orchestrator`：poll tick、候选筛选+排序、全局/分状态并发、reconciliation、retry、worker exit、启动清理（SPEC §7/§8/§16）
- [x] `agent/runner`：AgentRunner 串联 workspace+prompt+claude+tracker 的 §16.5 worker（含续 turn、context 取消）
- [ ] `obs/logging`：结构化日志（`issue_id` / `issue_identifier` / `session_id`）（SPEC §13.1）
- [ ] 关键 Core Conformance 测试（memory tracker + 假 claude 二进制）

## 待验证（接 orchestrator 前）
- [ ] **确认 Claude `result.usage` 是 per-turn 还是 session 累计**：用一次 2-turn 实跑核对。
      若为累计，则 orchestrator 不能对每轮 result.usage 直接 sum，需按 §13.5 用 delta（相对上次上报总量）。
      当前客户端已只在 `turn_completed` 事件携带 Usage（notification 不带），避免与 assistant 事件双计。

## 后续阶段（推迟项）
- [x] **真实 Linear 适配器** `tracker/linear`：GraphQL 查询、分页、`project.slugId` 过滤、`[ID!]` 类型、
      blocker（inverse `blocks` 关系）与 label 归一、错误分类（SPEC §11.2 / §11.4）
- [x] **main 接线**：tracker→workspace→prompt→runner→orchestrator 装配，信号关停；
      端到端冒烟通过（真实命中 Linear API，401 优雅降级，干净 Stop）。
      注：assignee 路由（§8.2 提及但 §5.3 无配置字段）暂未实现，仅按 required_labels 过滤。
- [x] **动态 reload**：`internal/runtime` Store + fsnotify 监听 WORKFLOW.md，热更新 config + prompt；
      坏配置保留 last-known-good 并发出可见错误；启动期坏配置阻止 boot；active states 经 provider
      动态注入 Linear 查询（SPEC §6.2）
- [x] **HTTP server 扩展**：`/` dashboard、`/api/v1/state`、`/api/v1/<identifier>`、`POST /api/v1/refresh`，
      JSON 错误信封、405 语义、loopback 默认绑定（SPEC §13.7）；端到端冒烟通过
- [ ] **`linear_graphql` 客户端工具**：stdio MCP server 暴露给 Claude 会话，复用 Symphony 的 Linear auth，
      单操作校验、GraphQL errors → success=false 但保留 body（SPEC §10.5 / §13.5）
- [ ] **Token / rate-limit 精确计费**：绝对总量优先、delta 防重复计数、聚合到 orchestrator 状态（SPEC §13.5）
- [ ] **SSH worker 远程执行扩展**：`worker.ssh_hosts` / `max_concurrent_agents_per_host`，
      远程 stdio 启动 claude，主机池调度与 failover 语义（SPEC Appendix A）
- [ ] **可选状态终端 UI**（StatusDashboard 等价物）（SPEC §13.4）
- [ ] **§17 完整 conformance 测试矩阵**补全
- [ ] **README / 实现文档**：写明所选 approval & sandbox trust posture，及与 SPEC 的偏离点
      （`codex` 块 → `claude` 块的字段映射）（SPEC §15）

## 架构改进（Review 记录）
- [ ] **orchestrator loop 上的同步 tracker I/O**（`tick`/`reconcile`/`handleRetry` 直接调 tracker，
      Linear 是分页 GraphQL、30s 超时）。慢轮询会冻结 loop goroutine → 经 `cmds`/`client.events`
      反压卡住所有在跑会话。与 SPEC §16.2 内联伪代码同形，但生产应把 tracker 拉取放到 loop 外、
      结果以消息回灌（保持 loop 永不阻塞于网络）。中期架构改造。

## 低危改进（Review 记录，非阻塞）
- [ ] orchestrator `completed` 集合只增不减（仅记账无消费者）→ 长跑慢内存泄漏；设界或移除。
- [ ] `workspace/hooks.go` `truncate` 按字节切，可能截断 UTF-8 多字节字符 → 日志出现非法 UTF-8。
      改为按 rune 边界回退截断。
- [ ] `workspace/hooks.go` 硬编码 `bash`；仅有 `sh` 的最小化主机会让所有 hook 失败（after_create 致命）。
      SPEC §9.4 允许 `sh -lc`，考虑回退到 sh 或做成可配置。
- [ ] `hooks.go` 用了 `syscall.Setpgid`（unix-only）；如需跨平台需加 build constraint 或抽象。
- [ ] `agent/prompt` 用全局共享 `liquid.Engine`，并发 orchestrator 下多 worker 同时 Render；
      接 orchestrator 后把 `-race` 加入测试门禁验证，必要时每个 Renderer 独立 engine。
- [ ] 本机无 gcc，`go test -race` 跑不了（需 CGO+gcc）。CI/开发机补上 `-race` 门禁，
      尤其覆盖 `agent/claude` 的多 goroutine（readLoop / drainStderr / Stop）。
- [ ] 探测发现 `--permission-mode bypassPermissions` 在 init 事件里被显示为 `acceptEdits`（疑似被降级）；
      需验证无人值守下不会因权限提示挂起，必要时改用 `--dangerously-skip-permissions` 并复核 trust posture。

## 已知设计决策 / 偏离点
- 执行层目标协议从 Codex app-server 改为 Claude Code CLI stream-json（SPEC §10 允许：目标协议为准）。
- front-matter 顶层 `codex` 块改名为 `claude`（SPEC §5.3 允许扩展顶层键）。字段映射：
  `command` / `turn_timeout_ms` / `read_timeout_ms` / `stall_timeout_ms` 一一对应；
  Codex 的 `approval_policy` / `thread_sandbox` / `turn_sandbox_policy` → Claude 的 `--permission-mode`
  （默认 `bypassPermissions`，体现无人值守高信任 posture，工作区隔离为基线控制）。
- 默认 `claude.command`：保持常驻进程，stdin 送 stream-json user turn，stdout 读事件流。
