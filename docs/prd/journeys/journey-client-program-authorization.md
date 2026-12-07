# 授权一个命令行工具代表本人访问

## 参与者

终端用户，是两个组织的成员，不持有平台管理权限，在本机使用一个部署者登记的命令行工具。备选路径里另有平台运营者，负责开关自述的工具。

## 前置条件

- 部署登记了这个命令行工具，工具收回跳的地址在用户本机。
- 用户能在浏览器里登录，是组织 A 与组织 B 的成员，在组织 A 里有权调用工具要用的一项操作。
- 用户在浏览器里尚未登录。

## 步骤

1. 在本机运行工具的登录命令；浏览器打开产品的授权同意页，用户尚未登录，页面先给出登录屏。
2. 登录；浏览器停在同一个同意页，页面给出工具的名字、回跳地址的主机、工具由部署者登记的说明，以及用户所属的组织。
3. 选定组织 A，批准；浏览器回到工具，工具报告登录成功。
4. 用工具调用组织 A 里的那项操作；调用成功。
5. 用工具进入组织 B；工具得到与组织不存在相同的结果。用工具调用一项用户本人无权调用的操作；调用被拒。
6. 在浏览器里打开账户的会话列表；列表里有一项标出工具的名字与批准时刻。
7. 撤销这一项；工具再调用组织 A 里的操作被拒，工具自行续期也被拒，报告需要重新登录；用户浏览器里的会话照常。

## 结果

- 撤销之前，工具只能在组织 A 里、以用户本人的权限调用操作。
- 撤销之后，工具不能再调用，也不能自行续期；用户的其他会话不受影响。

## 备选路径

- 在同意页拒绝：浏览器回到工具，工具报告被拒，没有取得访问。
- 在登录屏改用重定向类的登录方式（例如社交账号）：提供方的往返结束后，浏览器回到同一个同意页。
- 工具未经登记，或它给出的回跳地址不在它登记的地址之列：同意页显示错误说明，浏览器不离开产品。
- 平台运营者开启自述的工具之后，一个以 https 地址自述名字与回跳地址的工具发起登录：同意页标明它是自述的，批准后工具取得访问；运营者关闭之后，同一工具再发起登录，同意页显示错误说明。
- 批准之后用户改了口令、被停用，或失去组织 A 的成员关系：工具随之失去相应的访问。

## 覆盖的需求

- `REQ-programmatic-access-001`
- `REQ-programmatic-access-002`
- `REQ-programmatic-access-003`
- `REQ-programmatic-access-004`

## 端到端测试

`starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts`：

- `client-program-authorization: a user approves a registered tool for one organization and revokes it`
- `client-program-authorization: a redirect sign-in returns to the same request`
- `client-program-authorization: a denial leaves the tool without access`
- `client-program-authorization: the tool loses access with the user's`
- `client-program-authorization: an unknown tool or a foreign return address stops on the consent page`
- `client-program-authorization: a self-described tool is accepted only while the operator allows it`
