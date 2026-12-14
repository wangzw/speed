# 让 agent 经 MCP 接收站内信推送

## 参与者

终端用户，是组织 A 的成员，有权读取自己在组织 A 的通知；以及用户使用的 agent，它按 MCP 规范连接产品的 MCP 端点，支持进度通知。

## 前置条件

- 部署提供 MCP 端点，配置了名为 `agent` 的服务器，并导出站内信推送订阅与收件箱读取工具。
- agent 已经过用户批准，取得限定在组织 A 的访问。
- agent 与 MCP 端点协商使用 2026-07-28 或更晚的协议，并在调用推送工具时给出进度令牌。
- 组织 A 内另一名成员或系统行为将向该用户发出一则站内信。

## 步骤

1. agent 连接 MCP 端点并列出工具，工具清单中有站内信推送订阅与收件箱读取工具。
2. agent 在工具调用的元数据里带上进度令牌，调用站内信推送订阅工具；这次调用保持打开，等待服务端事件。
3. 组织 A 中为用户的站内信写入提交后，agent 在打开的工具调用上收到一条推送提示；提示只携带消息标识、收件人与通知类型，不携带正文、参数或所属组织，这次订阅本身限定在组织 A。
4. agent 以同一授权调用收件箱列举工具。列表中包含这则站内信，带标题、正文、参数与链接。
5. agent 再以同一授权调用未读数工具，读数为写入前的未读数加一。
6. agent 关闭推送订阅的工具调用。订阅结束，此后写入的站内信不再在这条调用上收到提示。

## 结果

- agent 在打开的推送调用上收到站内信写入的提示，提示只带消息标识、收件人与通知类型。
- agent 凭该提示调用收件箱工具回读到这则站内信的完整内容，未读数工具确认未读数加一。
- 关闭推送调用后，agent 不再收到后续推送。

## 备选路径

- agent 调用推送订阅工具时没有给进度令牌、给了不合要求的令牌，或协议版本早于 2026-07-28：工具调用直接返回错误结果，没有进入订阅状态。
- 订阅期间的写入落在另一台服务实例上：agent 没有收到这次推送提示；随后调用收件箱列举工具仍能看到这则站内信。
- agent 的访问没有限定任何组织，或组织 A 从未存在、已删除：订阅与收件箱读取调用都以错误结果返回，不返回任何消息。
- agent 的访问限定在组织 B：订阅与收件箱读取调用只返回组织 B 的消息，不返回组织 A 的消息。
- 批准之后用户失去组织 A 的成员关系：工具调用得到与组织不存在相同的结果。

## 覆盖的需求

- `REQ-programmatic-access-006`
- `REQ-programmatic-access-010`
- `REQ-programmatic-access-011`
- `REQ-programmatic-access-012`
- `REQ-programmatic-access-013`
- `REQ-programmatic-access-014`
- `REQ-notifications-001`
- `REQ-notifications-003`
- `REQ-notifications-013`
- `REQ-notifications-014`
- `REQ-notifications-015`

## 端到端测试

`starters/demo/server/e2e_mcp_push_test.go` `TestE2EPushToolDeliversInboxEvents`（步骤 2 至 6、推送提示字段与收件箱内容、未读数加一、关闭与重开不补发）、`TestE2EPushToolsRefuseCallsWithoutABoundTenant`（没有限定组织的访问）、`TestE2EPushInboxIsScopedToTheBoundTenant`（访问限定在组织 B 时只读组织 B 的消息）；`TestE2EPushToolEndsOnShutdownDrain` 覆盖服务端排空时调用结束，`TestE2EPushCallAuditsLikeADirectSSECall` 覆盖推送调用与直接 SSE 调用的审计等价。

备选路径中的协议版本与令牌拒绝、已删除限定租户由 `pkg/mcp` 的包内用例覆盖，失去成员关系由 `starters/demo/server/e2e_mcp_test.go` 的 `TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall` 覆盖；断开重开不补发、Hub 无历史与按副本隔离由 `pkg/notification/stream` 的包内用例覆盖。提示到达顺序不改变回读内容：收件箱按消息标识从存储回读，不依赖推送到达顺序，由 `pkg/notification/inbox` 的 `TestReadbackContentFollowsEachMessageNotItsOrder` 覆盖。
