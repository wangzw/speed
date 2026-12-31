# starters/demo：需求文档

这套文档规定 starters/demo 对使用者的行为义务。demo 是本仓库可运行、可拷走的 SaaS 骨架，把 `pkg/` 的模块装配成一个可部署给终端用户的程序；文档从系统外部描述它必须做到什么，覆盖登录与注册、账户与安全、程序化访问、服务账户、租户与成员、租户管理、平台运营、通知、界面偏好、部署运维；另含提供给使用者所写业务模块的能力 agent 沙箱、第三方凭据与凭据的投放，demo 自身不装配它们。

## 索引

- [总览](overview.md)：系统是什么、对外提供哪些能力、整体范围边界
- [术语表](../glossary.md)：全项目共用、各文档统一的术语
- [外部来源](../references.md)：文档引用的公开外部来源

### 旅程

| 旅程 | 文档 |
|---|---|
| 口令注册到个人组织 | [口令注册到个人组织](journeys/journey-first-registration-to-personal-organization.md) |
| 短信首登开户到口令登录 | [短信首登开户到口令登录](journeys/journey-sms-signup-to-password-login.md) |
| 社交登录开户 | [社交登录开户](journeys/journey-social-sign-in-and-linking.md) |
| 为已有账户绑定社交账号 | [为已有账户绑定社交账号](journeys/journey-social-account-linking.md) |
| 邀请一位成员进入租户 | [邀请一位成员进入租户](journeys/journey-invitation-to-tenant.md) |
| 停用账户并让它的会话失效 | [停用账户并让它的会话失效](journeys/journey-account-offboarding.md) |
| 登记第二因素并执行一次敏感操作 | [登记第二因素并执行一次敏感操作](journeys/journey-account-security-hardening.md) |
| 用带用户验证的通行密钥登录 | [用带用户验证的通行密钥登录，不再要求第二因素](journeys/journey-passkey-user-verification.md) |
| 账户必须保留一个非通行密钥的登录方式 | [账户必须保留一个非通行密钥的登录方式](journeys/journey-last-login-way.md) |
| 邮箱验证码重置口令 | [邮箱验证码重置口令](journeys/journey-password-reset-email.md) |
| 短信验证码重置口令 | [短信验证码重置口令](journeys/journey-password-reset-sms.md) |
| 成员在组织里收发通知 | [成员在组织里收发通知](journeys/journey-member-organization.md) |
| 开通一个租户并让首位成员进入 | [开通一个租户并让首位成员进入](journeys/journey-operator-onboards-tenant.md) |
| 租户管理员接管一个业务租户的日常管理 | [租户管理员接管一个业务租户的日常管理](journeys/journey-tenant-admin.md) |
| 为租户接入企业身份提供方 | [为租户接入企业身份提供方](journeys/journey-enterprise-sso-onboarding.md) |
| 租户要求多因素认证时的登录内登记 | [租户要求多因素认证时的登录内登记](journeys/journey-tenant-required-mfa-enrollment.md) |
| 租户要求单点登录时的重新认证 | [租户要求单点登录时的重新认证](journeys/journey-tenant-sso-required.md) |
| 代一位成员操作排障，再结束代为操作 | [代一位成员操作排障，再结束代为操作](journeys/journey-impersonation-for-support.md) |
| 运营者首次登录并解除管理写入的限制 | [运营者首次登录并解除管理写入的限制](journeys/journey-operator-first-run.md) |
| 调整运行期设置并在出错时回退 | [调整运行期设置并在出错时回退](journeys/journey-operator-configuration.md) |
| 导出一批变更的审计记录 | [导出一批变更的审计记录](journeys/journey-audit-export.md) |
| 上线一条短信模板并投入发送 | [上线一条短信模板并投入发送](journeys/journey-sms-template-rollout.md) |
| 按偏好调整界面 | [按偏好调整界面](journeys/journey-personalize-interface.md) |
| 把 demo 部署到云主机并让运营者能登录 | [把 demo 部署到云主机并让运营者能登录](journeys/journey-deploy-and-operate.md) |
| 授权一个命令行工具代表本人访问 | [授权一个命令行工具代表本人访问](journeys/journey-client-program-authorization.md) |
| 让 agent 经 MCP 调用组织内的操作 | [让 agent 经 MCP 调用组织内的操作](journeys/journey-agent-calls-tools.md) |
| 让 agent 在收到站内信时继续工作 | [让 agent 在收到站内信时继续工作](journeys/journey-agent-receives-notifications.md) |
| 为第三方工具开一个服务账户并交付密钥 | [为第三方工具开一个服务账户并交付密钥](journeys/journey-service-account-for-tool.md) |
| 在沙箱里完成一项跨越重启的长时间工作 | [在沙箱里完成一项跨越重启的长时间工作](journeys/journey-sandbox-long-running-work.md) |
| 与沙箱里的交互式程序协作 | [与沙箱里的交互式程序协作并访问它开的服务](journeys/journey-sandbox-interactive-program.md) |
| 授权之后在沙箱里持续推送代码 | [成员授权代码托管服务之后，沙箱里的长时间工作持续可以推送代码](journeys/journey-credential-authorized-repository-work.md) |
| 多个沙箱共用一份工具登录 | [在一个沙箱里登录命令行工具，多个沙箱共用这份登录](journeys/journey-credential-shared-tool-login.md) |
| 服务端直接取用凭据与主机上运行工具 | [业务模块在服务端代成员调用第三方接口，并在主机上直接运行工具](journeys/journey-credential-backend-direct-use.md) |

### 能力

| 能力 | 文档 |
|---|---|
| 自助注册 | [自助注册](features/prd-signup.md) |
| 登录 | [登录](features/prd-signin.md) |
| 账户安全 | [账户安全](features/prd-security.md) |
| 账户自助 | [账户自助](features/prd-account.md) |
| 程序化访问 | [程序化访问](features/prd-programmatic-access.md) |
| 服务账户 | [服务账户](features/prd-service-account.md) |
| 组织与成员 | [组织与成员](features/prd-tenancy.md) |
| 租户管理 | [租户管理](features/prd-tenant-admin.md) |
| 平台运营 | [平台运营](features/prd-platform-admin.md) |
| 平台设置与授权 | [平台设置与授权](features/prd-platform-config.md) |
| 通知 | [通知](features/prd-notifications.md) |
| agent 沙箱 | [agent 沙箱](features/prd-sandbox.md) |
| 第三方凭据 | [第三方凭据](features/prd-credential.md) |
| 凭据的投放 | [凭据的投放](features/prd-credential-delivery.md) |
| 防滥用 | [防滥用](features/prd-abuse.md) |
| 界面偏好 | [界面偏好](features/prd-presentation.md) |
| 部署与运维 | [部署与运维](features/prd-deployment.md) |
