# 让 agent 在收到站内信时继续工作

## 参与者

终端用户，是组织 A 的成员，有权读取自己在组织 A 的通知；以及用户使用的 agent，它按 MCP 规范连接产品的 MCP 端点，支持 MCP 的 events 扩展（[REF-mcp-events](../../references.md)）。

## 前置条件

- 部署提供 MCP 端点，配置了名为 `agent` 的服务器。
- agent 已经过用户批准，取得限定在组织 A 的访问。
- agent 使用 2026-07-28 或更晚的 MCP 协议。
- 组织 A 内另一名成员或系统行为将向该用户发出站内信。

## 步骤

1. 用户要求 agent 在收到新站内信时继续工作。agent 连接 MCP 端点，列出系统提供的 [MCP 事件](../../glossary.md)，其中有新到的站内信。
2. agent 订阅新到的站内信，收到订阅成立的确认。此后 agent 空闲，不再发出请求。
3. 组织 A 中有一条站内信写给该用户。agent 收到一个事件，内容是这条站内信的标题、正文、分组、参数与链接，agent 据此继续工作。
4. agent 以同一授权调用收件箱列举工具，列表里有这条站内信，内容与事件相同。
5. agent 的连接中断，其间又有几条站内信写给该用户。agent 带着上次收到的[事件位置](../../glossary.md)重新订阅，依次收到这几条，每条一次，已经收到过的不再出现。
6. agent 关闭订阅。此后写给该用户的站内信不再送给 agent，仍可以在收件箱里读到。

## 结果

- agent 空闲时也收到新到的站内信，不需要反复查询收件箱。
- 连接中断期间写入的站内信在重新订阅之后补送，每条一次。
- agent 只收到该用户在组织 A 的站内信。

## 备选路径

- agent 订阅时限定一个分组：只收到该分组的站内信。
- 中断的原因是系统重启：订阅在停机时正常结束；系统恢复之后 agent 带着上次的事件位置重新订阅，收到停机期间写入的站内信。
- agent 给出的事件位置无法识别：订阅仍然成立，agent 得到可能有遗漏的标记，再从仍保留的站内信中最早的一条收起。
- agent 的访问没有限定任何组织，或组织 A 已删除：订阅不成立，答复的原因是没有权限。
- agent 的访问限定在组织 B：只收到该用户在组织 B 的站内信。
- 订阅期间用户失去组织 A 的成员关系：系统在下一次核对时结束订阅，原因是没有权限，重新订阅不成立。
- 订阅期间 agent 的访问令牌到期：系统在下一次核对时正常结束订阅，没有给出终止的原因；agent 以新的访问令牌带着上次的事件位置重新订阅，接着收到其后的站内信。
- agent 使用更早的 MCP 协议：系统不声明支持 events 扩展，订阅的请求得到不认识这个方法的答复。

## 覆盖的需求

- `REQ-programmatic-access-006`
- `REQ-programmatic-access-011`
- `REQ-programmatic-access-015`
- `REQ-programmatic-access-016`
- `REQ-programmatic-access-017`
- `REQ-programmatic-access-018`
- `REQ-programmatic-access-019`
- `REQ-programmatic-access-020`
- `REQ-programmatic-access-021`
- `REQ-programmatic-access-022`
- `REQ-notifications-001`
- `REQ-notifications-015`

## 端到端测试

`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription`（步骤 1 至 4）、`TestE2EInboxEventsResumeAfterADisconnect`（步骤 5 与 6，包括订阅关闭之后写入的站内信仍在收件箱里；无法识别的事件位置）、`TestE2EInboxEventsResumeAfterARestart`（系统重启）、`TestE2EInboxEventsStayWithTheirRecipient`（限定分组、访问限定在组织 B、别的账户的站内信不出现）、`TestE2EInboxEventsNeedAccessToTheInbox`（没有限定组织、失去成员关系后不能再订阅）。

订阅期间失去成员关系而结束由 `pkg/mcp` 的用例经 HTTP 覆盖；访问令牌到期、已删除的组织与更早协议的订阅请求由 `pkg/mcp` 的包内用例覆盖。
