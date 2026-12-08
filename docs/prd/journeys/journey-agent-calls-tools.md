# 让 agent 经 MCP 调用组织内的操作

## 参与者

终端用户，是组织 A 的成员，在组织 A 里有权调用 agent 要用的操作，不持有平台管理权限；用户使用的 agent，只配置了产品的 MCP 端点地址。

## 前置条件

- 部署提供 MCP 端点，并把组织内的一项操作导出为工具。
- agent 遵循 MCP 授权规范，部署登记了它。
- 用户已在浏览器里登录。

## 步骤

1. 让 agent 连接 MCP 端点；agent 报告需要授权，浏览器打开产品的授权同意页。
2. 同意页给出 agent 的名字、回跳地址的主机与用户所属的组织；选定组织 A，批准；浏览器回到 agent。
3. agent 列出工具；导出的操作各成一个工具。
4. agent 调用组织内的那个工具；结果落在组织 A 里，与 agent 以同一授权经 HTTP 接口调用同一操作得到的结果相同。

## 结果

- agent 只凭端点地址完成了授权，以用户的身份在组织 A 里调用了工具。

## 备选路径

- 批准时没有限定组织：agent 调用组织内的工具得到错误结果，说明这次访问没有限定组织。
- 批准时限定的是用户在其中无权调用该操作的组织：工具调用得到错误结果。
- 批准之后用户失去组织 A 的成员关系：工具调用得到与组织不存在相同的错误结果。

## 覆盖的需求

- `REQ-programmatic-access-001`
- `REQ-programmatic-access-006`
- `REQ-programmatic-access-007`

## 端到端测试

`starters/demo/web/e2e/specs/journey-agent-calls-tools.spec.ts`：

- `agent-calls-tools: an agent given only the endpoint address authorizes and calls a tool`
- `agent-calls-tools: a tool call outside the approval returns an error result`
