# 为第三方工具开一个服务账户并交付密钥

## 参与者

租户管理员，在业务组织 A 持有 `tenant-admin`，已登记第二因素。另有一个第三方工具：只能配置一个 Bearer 凭据的程序，也能按 OAuth 2.0 的客户端凭据授权换取访问令牌。

## 前置条件

- 部署装配了服务账户能力，接受服务密钥的两种用法，没有设置密钥的最长有效期。
- 租户管理员已登录，本次登录完成了多因素认证且尚在规定时长之内，当前组织是组织 A；系统里另有组织 B。
- 组织 A 有一个非内建角色，带租户管理员本人也持有的一项权限。

## 步骤

1. 打开组织管理面的服务账户页；列表为空。
2. 新建服务账户，填写显示名；列表出现这一项，状态为启用。
3. 打开它的详情，为它绑定那个角色；详情的角色列表出现该角色。
4. 签发一把密钥，填写标签，不填到期时间；面板显示密钥值并提示只显示一次。
5. 从详情里复制服务账户的标识，连同密钥配置进工具；工具以密钥直接调用组织 A 内该角色允许的一项操作，调用成功。
6. 工具调用该角色不允许的一项操作，调用被拒；工具请求组织 B 内的同一项操作，得到与组织不存在相同的结果。
7. 工具以服务账户的标识与密钥换取访问令牌，再以访问令牌调用第 5 步的操作；调用成功。
8. 回到密钥列表；这把密钥带有最近使用时间。
9. 撤销这把密钥；工具以密钥直接调用被拒，换取访问令牌被拒，第 7 步换得的访问令牌调用同样被拒。

## 结果

- 撤销之前，工具只能在组织 A 内、以服务账户所持角色的权限调用操作，两种用法的结果相同。
- 撤销之后，工具的两种用法与此前换得的访问令牌都不再被接受；租户管理员本人的会话不受影响。

## 备选路径

- 第 4 步之前，租户管理员的多因素认证早于规定时长：签发得到加强认证的要求，完成后重试成功。管理员只有登录时用过的那一种第二因素时，加强认证先要求口令、再要求这个因素，在原地完成。
- 第 4 步时，服务账户持有一项租户管理员不持有的权限：签发被拒，密钥列表不变。
- 第 9 步改为停用服务账户：工具的两种用法与此前换得的访问令牌都被拒；重新启用后，同一把密钥恢复可用。
- 第 9 步改为删除服务账户，勾选已了解后果并确认一次之后：它不再出现在列表里，原密钥不再被接受，按原标识读不到它。
- 平台运营者设置了密钥的最长有效期之后，第 4 步不填到期时间被拒，填入上限之内的到期时间成功。

## 覆盖的需求

- `REQ-service-account-002`
- `REQ-service-account-006`
- `REQ-service-account-007`
- `REQ-service-account-008`
- `REQ-service-account-014`
- `REQ-service-account-017`
- `REQ-service-account-019`
- `REQ-service-account-020`
- `REQ-service-account-022`
- `REQ-service-account-025`
- `REQ-service-account-026`
- `REQ-service-account-027`
- `REQ-service-account-028`
- `REQ-service-account-029`
- `REQ-service-account-038`
- `REQ-service-account-039`
- `REQ-service-account-040`
- `REQ-service-account-043`

## 端到端测试

`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts`：

- `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`
- `service-account-for-tool: an issue after the multi-factor window takes the step-up and then succeeds`
- `service-account-for-tool: issuing under a narrow administrator is refused as a secret escalation until the permission is granted`
- `service-account-for-tool: disabling a service account refuses its tool and enabling restores the same secret`
- `service-account-for-tool: deleting the service account stops its secret and removes it from the list`
- `service-account-for-tool: a platform maximum lifetime refuses an open-ended issue and accepts an expiry within it`
