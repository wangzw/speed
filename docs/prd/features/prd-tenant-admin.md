# 租户管理

## 问题陈述

平台管理面面向平台员工，管理跨租户的平台资产：名册、账户、会话、代为操作与审计。业务租户内部的成员、邀请、企业身份提供方、设置与角色只有平台员工可以管理；租户管理员因此依赖平台员工完成日常管理，而平台员工的权限跨越全部租户，不适合承担单个租户内的常规动作。

本能力为租户管理员提供组织管理面：入口、页面与服务端判定都限于当前业务租户。租户管理员在这条面上完成本租户的成员与邀请、企业身份提供方、组织资料、租户设置、角色与绑定的管理；组织所有者还在这条面上发起所有权转移请求与删除组织；被请求的成员在自己的账户级转移请求页确认或拒绝，所有权在确认后才改变。租户管理员不能借这条面取得平台权限、改写内建角色或越过租户边界。

## 范围

组织管理面的账户菜单入口、区域侧栏与首页卡片；页面级判定与回退；当前租户的成员读取、搜索、停用、恢复与移除、邀请的读取、签发、重发与撤销；当前租户企业身份提供方的读取、登记、启停、删除与邮箱域验证；当前组织资料的读取与写入；所有权转移请求的发起与组织删除；当前租户设置层的读取、写入与移除；当前租户角色、授权与绑定的读取与写入；上述写入的防提权判定；租户切换时入口与卡片的撤下与恢复。

角色页与成员页按动作分工：角色页创建、改写描述与删除角色，授予与撤销权限，并只读地展示角色的使用情况；改变成员归属的绑定与解绑在成员页完成。角色页的成员数只计当前租户的 active 成员，成员页按角色筛选时列出全部持有该角色的成员（含已停用），两处数量可以不同，不视为缺陷。

平台的端点分为三类，作用域与判定域各不相同，不得互相代替：

- 平台资产在平台域的 `/api/v1/system/...` 下，由平台管理面读写。
- 平台管理面按租户寻址的邀请与成员、企业身份提供方页面在 `/api/v1/tenants/{tenant}/...` 下，判定在该租户域；只持平台管理员权限不构成放行，调用方须在该租户持有对应权限。
- 组织管理面在 `/api/v1/tenants/{tenant}/...` 下，作用域是当前租户，判定在该租户域。

### 不在范围内

- 平台管理面的入口、名册、账户、会话、代为操作、审计、短信模板与全局设置管理。
- 平台域的 `platform-admin` 角色、平台域角色与全局层设置；本能力不改变平台管理员在平台域的权限集。
- 租户的创建、所有者转移请求、停用与删除；名称创建后不可改。这些动作属于平台运营与组织所有者。
- 个人租户的开通与个人组织本身；本能力在入口与页面排除个人租户，服务端拒绝其租户管理写入。
- 成员关系的准入判定与邀请接受流程；这些属于组织与成员能力。本能力经组织管理面停用、恢复与移除成员，这些写入本身的行为契约见 REQ-tenancy-054 与 REQ-tenancy-010。
- 用户账户的建立、停用与删除，以及第二因素与会话。
- 服务账户与服务密钥：组织管理面上的服务账户页面见[服务账户](prd-service-account.md)。
- 租户层级、租户树与租户数据导出。

## 参与者

- **租户管理员**：在当前业务租户持有 `tenant-admin`，或持有覆盖某个组织管理页面的权限。`tenant-admin` 在业务租户与 `system` 租户是完整治理集；在个人租户是治理集内的允许子集，且不是内建角色。平台域权限不属于其租户管理能力。
- **普通租户成员**：在当前租户持有成员关系，不持有覆盖任何组织管理页面的权限。看不到账户菜单里的组织管理入口与首页卡片；直达路径回到租户首页。
- **个人租户的租户管理员**：持有个人租户及其 `tenant-admin`。个人租户不出现账户菜单里的组织管理入口与首页卡片，服务端拒绝其租户管理写入。
- **平台运营者**：持有平台域管理权限。平台权限不使其通过组织管理面判定；要执行租户管理动作，须是当前租户的成员并在当前租户持有相应权限。
- **代为操作中的运营者**：会话主体为被代为操作的账户并带有代为操作标记。账户菜单里的组织管理入口与首页卡片不出现。
- **受邀人**：持有邀请链接的访问者。接受邀请后成为租户成员；邀请可以携带一个角色，受邀人接受后取得该角色，但该角色不高于邀请人自己持有的权限，接受邀请本身不使受邀人取得邀请人未持有的租户管理权限。

## 术语表

`治理权限`、`治理集`、`平台管理面`、`组织管理面`、`业务租户` 与 `内建角色` 的含义见项目术语表 [docs/glossary.md](../../glossary.md)。以下术语的含义限于本文档。

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 租户级设置 | tenant-level setting | 本文档 | 由设置声明标记为对租户可见的设置项；本轮是两项准入策略 `tenant.admission.require-mfa` 与 `tenant.admission.require-sso`。未标记为租户级的项与不存在的键对租户是同一个答案。 |
| 设置来源层 | source layer | 本文档 | 一项设置当前有效值的出处，闭集为 `tenant`、`global` 与 `default`，分别对应当前租户层写下的行、全局层写下的行与声明默认值。平台强制一项策略时来源为 `global`。 |

本能力在入口与页面排除 `system` 租户与个人租户；其余业务租户是本能力的对象。服务端对这两个租户上的租户管理写入的拒绝，`system` 租户由 REQ-tenant-admin-037 要求，个人租户由 REQ-tenant-admin-044 要求。`tenant-admin` 在业务租户与 `system` 租户是内建角色，在个人租户不是内建角色；个人租户的 `tenant-admin` 授权集由宿主按个人租户的允许范围维护，不经治理集收敛。

## 功能需求

### REQ-tenant-admin-001

系统必须只在同时满足以下条件时，向已认证账户展示账户菜单里的“组织管理”入口与首页卡片：当前租户是业务租户、当前租户不是 `system` 租户、会话不在代为操作中、本部署装配了至少一条组织管理页面、且账户在当前租户持有的权限覆盖至少一条组织管理页面。

- **验收**：以只持租户管理员权限、不持平台权限的账户进入业务租户，账户菜单出现“组织管理”入口，首页出现卡片；进入组织管理区后，面包屑第一段是当前组织的显示名；同一账户切到个人租户或 `system` 租户，两者都不出现；同一会话进入代为操作后，两者都不出现；一个权限都不覆盖任何组织管理页面的普通成员看不到两者。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-002

账户菜单里的组织管理入口与首页卡片必须指向同一个页面，且该页面是当前账户可进入的第一条组织管理页面；组织管理区的侧栏必须在第一项“返回应用”之后，把当前账户可进入的组织管理页面平铺为链接。

- **验收**：分别激活账户菜单里的组织管理入口与卡片，落到相同路径，且该路径属于当前账户可进入的组织管理页面集合；区域侧栏在“返回应用”之后列出的链接集合与该集合一致；改变权限集使可进入集合变化后，入口与卡片仍落到同一路径，区域侧栏列出的链接随之变化。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-003

切换租户必须在切换动作发生时撤下账户菜单里的组织管理入口与首页卡片，并在新租户的权限集落定后，按该集合重新决定它们是否出现。

- **验收**：从一个业务租户切到另一个业务租户时，入口与卡片在切换后立即消失；新权限集落定后，若新租户仍有可进入页面则重新出现，否则保持不出现；权限集落定之前两者都不出现。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-004

组织管理区域的页面必须按该页所需权限判定；当前账户缺少该页权限时，转到当前账户可进入的第一条组织管理页面，一条也没有时转到当前租户的首页。

- **验收**：以只覆盖部分页面的账户直达未覆盖页面，落到第一条可进入页面；以不覆盖任何组织管理页面的账户直达区域根或任一子路径，落到当前租户首页。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-005

普通成员在租户区内导航到任一组织管理路径时，必须静默回到当前租户首页，且不显示重定向说明。

- **验收**：以不持任何组织管理页权限的成员导航到区域根与任一子路径，落在租户首页；页面不出现组织管理页面标题、区域侧栏或页面内容，也没有重定向说明。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-006

个人租户与 `system` 租户必须不展示组织管理面的账户菜单入口与首页卡片；直达任一组织管理路径必须回到当前租户首页。

- **验收**：在个人租户与 `system` 租户中，入口与卡片都不出现；直达区域根与任一子路径都落在当前租户首页，页面不出现组织管理内容。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`；`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the system tenant shows no entry and every direct visit returns home`

### REQ-tenant-admin-007

本部署未装配任何组织管理页面时，系统必须不展示组织管理面的账户菜单入口与首页卡片，并让任一组织管理路径回到当前租户首页。

- **验收**：在未装配组织管理页面的部署中，入口与卡片都不出现；直达区域根与任一子路径都落在当前租户首页，且不发出组织管理页面的读取。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-008

组织管理面必须以当前租户为作用域列出成员，逐行给出用户名、显示名、成员关系启用状态、成员关系来源、加入时间与当前持有的角色名，角色名按升序且不重复，成员按服务端的稳定次序分页，界面不显示账户标识；成员列表必须支持文本搜索、按角色筛选与游标分页，这些读取本身的行为契约见 REQ-tenancy-008、REQ-tenancy-051、REQ-tenancy-052 与 REQ-tenancy-053。

- **验收**：第一页只含当前租户的成员，逐行显示用户名、显示名、成员关系启用状态、成员关系来源、加入时间与角色名，界面不出现账户标识，角色名按升序且无重复；持有多个角色的成员给出全部角色名，没有角色的成员给出空角色列表；继续翻页可遍历全部成员；租户没有成员时读取成功且列表为空；其他租户的成员不出现；文本搜索、角色筛选与游标翻页按各自引用的需求生效。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-009

组织管理面必须把签发邀请的租户固定为当前租户，并在签发应答中一次性交出接受链接；签发后系统必须自动向被邀请地址发送含接受链接的通知邮件，投递结果随签发应答报告，投递失败不撤销邀请。签发时可以选择本租户的一个角色，可选“不带角色”；角色选项来自本租户的角色列表，只在调用方持有角色管理权限时出现，且所选角色的每条授予都必须在调用方自己的持有集内。接受链接、地址校验、邮件投递与重发本身的行为契约见 REQ-tenancy-011、REQ-tenancy-012、REQ-tenancy-057 与 REQ-tenancy-058；带角色签发与接受的规则见 REQ-tenancy-080 与 REQ-tenancy-081。

- **验收**：在组织管理面签发一条邀请后，邀请列表出现该地址的待接受邀请，且该邀请只出现在当前租户的列表中；接受链接只在此次应答中出现，此后任何读取都取不到明文；页面报告投递结果，配置了邮件的部署向该地址发出含同一链接的通知邮件，投递失败时邀请仍在列表中且链接仍可接受；带角色签发后，邀请行显示所选角色，接受后成员持有该角色；没有角色管理权限的调用方看不到角色选择，所选角色含调用方无权授予的权限时不发出请求。地址校验、带角色签发与接受、重发与链接失效的行为见 REQ-tenancy-011、REQ-tenancy-012、REQ-tenancy-057、REQ-tenancy-058、REQ-tenancy-080 与 REQ-tenancy-081。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-010

组织管理面的邀请读取与撤销必须以当前租户为作用域；读取可按状态筛选，取值为未过期待接受、已过期、已接受与已撤销，缺省列出待接受。列出、筛选、撤销与重发本身的行为契约见 REQ-tenancy-015、REQ-tenancy-056、REQ-tenancy-058 与 REQ-tenancy-014。

- **验收**：列表打开时只含当前租户的待接受邀请；逐行给出地址、状态、角色、邀请人、有效期至与发出时间，已接受、已过期与已撤销的行另外给出到达该状态的时刻，终态行没有重发与撤销操作；按每个状态筛选时，列表只含该状态的邀请；对其他租户的邀请发起撤销或重发得到与不存在相同的结果。撤销、重发与冲突判定的行为见 REQ-tenancy-014、REQ-tenancy-015、REQ-tenancy-056 与 REQ-tenancy-058。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-011

组织管理面必须以当前租户为作用域列出企业身份提供方，逐项给出协议、名称与启用状态；读取本身的行为契约见 REQ-platform-config-048。

- **验收**：租户 A 的列表只含 A 的提供方，租户 B 的提供方不出现；A 没有提供方时列表为空；列表不包含平台域或其他租户的提供方。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-012

组织管理面必须允许租户管理员为当前租户登记一个企业身份提供方，指名协议、名称与协议配置；登记本身的行为契约见 REQ-platform-config-017 与 REQ-platform-config-037。

- **验收**：登记成功后该提供方出现在当前租户列表，不出现在其他租户的列表；缺少必填配置或协议不受支持时被拒绝，列表不发生改变；新提供方不能被写入其他租户。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-013

组织管理面必须允许租户管理员启用或停用当前租户的企业身份提供方；启停本身的行为契约见 REQ-platform-config-018。

- **验收**：停用一个已验证邮箱域的提供方后，该域的登录发现不再返回它；重新启用后再次返回；其他租户的提供方不受影响。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the organization registers, verifies, disables and removes an SSO provider`

### REQ-tenant-admin-014

组织管理面必须允许租户管理员删除当前租户的企业身份提供方，并连同它名下的邮箱域声明一并删除；删除本身的行为契约见 REQ-platform-config-019。

- **验收**：删除后该提供方不再出现在列表中，其邮箱域不再参与登录发现，其他提供方对这些域名的验证状态不变；其他租户的提供方不受影响。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the organization registers, verifies, disables and removes an SSO provider`

### REQ-tenant-admin-015

组织管理面必须允许租户管理员为当前租户的企业身份提供方声明一个邮箱域并取得验证令牌；域验证与冲突判定的行为契约见 REQ-platform-config-020、REQ-platform-config-038 与 REQ-platform-config-021。

- **验收**：声明后该域显示为未验证，用该域邮箱发起登录发现找不到该提供方；DNS 记录匹配后该域转为已验证并参与发现；记录不匹配时仍为未验证；已被另一个提供方验证的域被拒绝，双方的验证状态都不变；其他租户的提供方不受影响。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-016

组织管理面的“安全与访问”页必须只呈现租户层真正拥有的设置项；本轮是“要求多因素认证”与“要求企业单点登录”两项准入策略。每项必须给出说明、当前状态、生效范围与关闭后的影响。受保护租户只渲染只读说明，不渲染开关。

- **验收**：页面只出现这两项，各自带标题、说明、状态、生效范围与关闭影响；不出现键值表、命名空间导航、搜索或批量保存；平台级设置的名称、值、来源与存在性都不出现；受保护租户只渲染只读说明，不渲染开关。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` 的 `tenant-admin: the administrator invites, governs and switches the organization`（设置步：两项策略的呈现与平台级名称不出现）与 `tenant-admin: a platform-enforced policy is read-only and cannot be turned off`；设置步的零可见 API 断言见 REQ-tenant-admin-019。受保护租户一条没有端到端测试：只读呈现由 `web/packages/admin-ui/src/OrganizationSecurityPage.test.tsx` 的 `renders a protected tenant read-only with no switches` 覆盖；写入被拒由授权层的拒绝覆盖，`starters/demo/server/personal_settings_test.go` 的 `TestThePersonalTenantSettingsWriteIsRefused` 在个人租户上断言该层返回 403，请求到不了宿主的设置写入守卫，守卫本身由 `starters/demo/server/tenancy_test.go` 的 `TestTheSettingsWriteGuardRefusesAPersonalDomainWrite` 与 `pkg/settings/tenantadmin` 的 `TestAWriteSettingsRefusalIsProtected` 覆盖。

### REQ-tenant-admin-017

组织管理面必须允许租户管理员为当前租户开启或关闭一项准入策略；关闭必须先经一次说明影响的确认，开启即时保存。关闭在平台未强制时写入租户层 false，不删除租户层行。

- **验收**：开启后页面立即显示已启用，重新读取仍为已启用；关闭时先出现确认，确认后显示未启用；平台未强制时关闭写入成功，租户层写入 false 且有效值随之变为假；写入失败时开关回滚到原值并显示可读的拒绝原因；请求在途时同一开关不可再次提交。
- **状态**：已实现
- **端到端测试**：starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts 的 `tenant-admin: an administrator turns a policy on, reads it back, and turns it off`（开启即时保存并重读为开；关闭先确认，确认后重读为关）。写入失败回滚由 OrganizationSecurityPage.test.tsx 覆盖。

### REQ-tenant-admin-018

一项准入策略的有效值必须是平台层值与租户层值的逻辑或：平台层为真时策略对租户强制生效，租户层不能把它关闭；平台层为假时租户层可以自行开启。页面必须标出平台强制状态，并把该策略的开关只读为开。平台强制时提交关闭必须被拒绝，且不改变任何层。

- **验收**：平台为真、租户为假时有效值为真，开关只读为开并显示“平台强制启用”，没有关闭入口；平台为假、租户为真时有效值为真；两层都为假时有效值为假；来源层在平台强制时为 `global`，平台未强制而租户层有行时为 `tenant`，两层都无行时为 `default`；平台强制时通过产品 API 提交关闭得到 409，租户层与全局层都不变，不产生成功审计。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` 的 `tenant-admin: a platform-enforced policy is read-only and cannot be turned off`（UI 只读）及其后的 off-UI 409 断言。

### REQ-tenant-admin-019

组织管理面必须让平台级设置对租户完全不可见：全量读不得返回它们；`TenantAccess` 非 `TenantNone` 的项可见，其中只有 `TenantReadWrite` 的项可写；未声明、`TenantNone` 与不存在的键得到同一个答案。

- **验收**：全量读只含两项准入策略；`TenantAccess` 为 `TenantRead` 的项可见但写与删得到 403 `read-only`；`TenantNone` 或未声明的键（如 `authn.*`、`ratelimit.*`、`notification.delivery.*` 下的键）读、写、删都得到不携带内容的 404，响应体不含键名、值、来源、默认值或存在性；按命名空间读的端点已删除，请求由路由层返回 404 或 405，不返回设置内容。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` 的 `tenant-admin: the administrator invites, governs and switches the organization`（设置步：租户全量读的键集合只含两项；对平台级键的写与删均 404；按命名空间读 404/405）。

### REQ-tenant-admin-020

组织管理面必须把作用层固定在路径点名的租户上：不接受 `layer` 或 `tenant` 查询参数，出现即 400；每一条写与删都固定作用于路径租户的层，没有第二条通道把一次写指到全局层或另一个租户。

- **验收**：请求带 `layer` 或 `tenant` 查询参数（无论取值）时，读与写都得到 400，动作不执行；写与删只落在路径租户的租户层，全局层与另一租户的行不变。
- **状态**：已实现
- **端到端测试**：未实现。作用层由路由固定到路径租户，`layer` 与 `tenant` 参数在路由层被拒绝；该行为由路由声明与设置模块的测试覆盖，当前 e2e 不发送这两个参数。

### REQ-tenant-admin-021

组织管理面必须遮蔽敏感设置项的值，并拒绝把遮蔽串写回敏感项。遮蔽与写回拒绝的机制已实现；当前没有租户级敏感项。

- **验收**：读取敏感项时只返回遮蔽文本，同一视图中的非敏感项返回原值；把遮蔽串作为值提交给敏感项得到 422，租户层值与审计都不变；本轮两项准入策略都不敏感，租户面没有可驱动的敏感项。
- **状态**：已实现
- **端到端测试**：未实现。当前无租户级敏感项，机制由设置模块的合成声明测试覆盖。

### REQ-tenant-admin-022

组织管理面必须以当前租户为作用域列出该租户的角色，逐行给出角色名、描述、权限数与 active 成员数，并标出内建角色 `tenant-admin`；平台域的角色不出现在任何租户域。成员数只计当前租户的 active 成员；服务账户的情形见 REQ-service-account-004；身份状态不可用时该项显示为不可用，不得以绑定数充当成员数。角色列表与内建标记的行为契约见 REQ-platform-config-022。

- **验收**：列表包含当前租户的全部角色，逐行给出角色名、描述、权限数与 active 成员数，`tenant-admin` 带内建标记；新建但未授予权限的角色权限数为零；持有该角色的成员全部停用时成员数为零；身份状态不可用时，角色表的成员数单元显示空值占位（破折号），使用情况摘要显示“成员状态不可用”，两者都不以零或绑定数代替；其他租户的角色与平台域的角色（含 `platform-admin`）都不出现。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖角色列出、描述、权限数、成员数与内建标记。

### REQ-tenant-admin-023

组织管理面必须允许租户管理员在当前租户创建一个非内建角色，填写角色名与自由文本描述；新角色初始不持有任何权限。角色名是绑定使用的键，创建之后不可改写，只有描述可以改写。角色创建本身的行为契约见 REQ-platform-config-023。

- **验收**：创建后列表出现该角色，其描述为所填文本，其授权为空；角色名去掉首尾空白后为空、与内建角色同名、或已被当前租户占用时被拒绝，列表不改变；被拒绝的同名创建不覆盖已存在的角色，也不改变它的描述与授权；角色页不提供改名的控件。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖创建角色、填写描述与初始计数。

### REQ-tenant-admin-024

组织管理面必须允许租户管理员删除当前租户的非内建角色，并撤销该角色的全部授权与绑定；删除前必须二次确认，确认文案说明授权与绑定将一并撤销且不可恢复。删除本身的行为契约见 REQ-platform-config-024。

- **验收**：删除确认出现，文案说明级联撤销授权与绑定且不可恢复；确认后该角色从列表消失，其授权与绑定随之消失；经该角色获得过权限的账户在权限读取中不再看到这些权限；内建角色不能被删除，删除入口不出现。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-025

组织管理面必须把内建角色 `tenant-admin` 保持为只读：租户管理员可以查看它的描述与授权，不能创建、改写或删除它，不能改写它的描述，也不能修改它的授权；内建角色的描述由服务端按请求语言本地化。该行为契约见 REQ-platform-config-025。

- **验收**：界面上内建角色只提供查看授权的入口，不提供改写、删除、改名与改授权的控件；它的描述随界面语言切换而换成对应语言；绕过界面发起创建同名角色、改写、删除或改授权时都被拒绝，角色名称、描述与授权集不变。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖内建标记与只读查看授权入口。

### REQ-tenant-admin-026

组织管理面必须只展示治理权限供授予。治理集是封闭集：`authz.tenant.role.read`、`authz.tenant.role.manage`、`settings.tenant.read`、`settings.tenant.write`、`tenant.profile.read`、`tenant.profile.write`、`authn.membership.manage` 与 `authn.idp.manage`；服务账户的管理权限是否在其中，由 REQ-service-account-033 规定；部署装配了凭据的管理接口时另含凭据的读取与管理权限（REQ-credential-042）；平台域权限与其他非治理权限不出现在目录中。目录返回完整治理集，不按调用者可授予集合过滤。目录读取本身的行为契约见 REQ-platform-config-026。

- **验收**：权限目录只含上列治理权限、REQ-service-account-033 规定的那一项，以及装配了凭据的管理接口时凭据的读取与管理权限；平台管理、账户、会话、审计、租户名册、代为操作、短信模板与全局设置相关权限都不出现；调用者不持有某项治理权限时该项仍出现，只是不可授予；目录不因某个模块新声明一条权限而自动扩大。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖目录默认折叠、展开后的治理集与平台权限不出现；不可授予标记未由 e2e 驱动。

### REQ-tenant-admin-027

组织管理面必须允许租户管理员为当前租户的非内建角色授予一项治理权限，且调用者必须在当前租户持有该权限；授予高危权限前必须二次确认，确认文案说明该权限扩大持有者对其他账户或本租户策略的权力。授予本身的行为契约见 REQ-platform-config-027。

- **验收**：授予一项调用者持有且治理的权限成功，角色授权出现该项；调用者不持有该权限时被拒绝；该权限不是治理权限时被拒绝；授予高危权限时先出现二次确认，取消不发出写入；两种拒绝都不改变角色授权。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖授予一项治理权限与高危二次确认。

### REQ-tenant-admin-028

组织管理面必须允许租户管理员撤销当前租户非内建角色持有的一项权限；撤销以服务端为每条授予给出的权限码为输入。无法映射到当前权限目录的历史授予保持资源与动作的原样显示，页面说明原因，撤销控件保持禁用。撤销本身的行为契约见 REQ-platform-config-028。

- **验收**：撤销后该项从该角色的授权中消失，重新加载后仍不在；经该角色持有该权限的账户在权限读取中不再看到它；历史授予显示资源与动作而不是权限码，撤销控件禁用，页面说明该授权无法映射到当前权限目录。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖授予行的可读名称、权限码与撤销；不可映射行未由 e2e 驱动。

### REQ-tenant-admin-029

组织管理面必须允许租户管理员按账户列出当前租户的角色绑定；该入口在成员管理页，角色页不提供按账户查询绑定的控件。列出本身的行为契约见 REQ-platform-config-029。

- **验收**：打开某成员的管理区，列出它在当前租户的全部角色绑定；其他租户的绑定不出现；账户没有绑定时列表为空；角色页没有按账户查询绑定的控件。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 11 覆盖成员管理区的绑定列表。

### REQ-tenant-admin-030

组织管理面必须允许租户管理员把当前租户的一名成员绑定到一个角色，前提是该角色的全部授权都不超出调用者在当前租户持有的授权，且被绑定账户是当前租户的有效成员；该入口在成员管理页，角色页不提供绑定控件。绑定本身的行为契约见 REQ-platform-config-039。

- **验收**：绑定一个授权为调用者授权子集的角色成功，绑定列表出现该角色；绑定一个含调用者未持有权限的角色被拒绝；绑定一个非成员被拒绝；两种拒绝都不产生绑定；角色页没有绑定控件。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 11 覆盖成员管理区的绑定。

### REQ-tenant-admin-031

组织管理面必须允许租户管理员解除当前租户的一项角色绑定；该入口在成员管理页，角色页不提供解绑控件。解除本身的行为契约见 REQ-platform-config-040。

- **验收**：解除后该绑定从账户的绑定列表中消失，重新加载后仍不在；该账户的权限读取中不再出现由该角色带来的权限；角色页没有解绑控件。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 11 与 step 13 覆盖成员管理区的解绑。

### REQ-tenant-admin-032

系统必须拒绝调用方经平台管理面解除自己在当前租户的 `tenant-admin` 绑定。

- **验收**：在平台管理面，调用方对自身的 `tenant-admin` 绑定发起解除被拒绝，绑定仍在；同一账户在当前租户持有的其他角色绑定仍可解除。组织管理面对这条写的暴露见 REQ-tenant-admin-046。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-033

系统必须拒绝使当前租户失去最后一条 `tenant-admin` 绑定的解除，包括经移除成员间接造成的情形。服务账户持有的绑定见 REQ-service-account-032。

- **验收**：租户只有一条 `tenant-admin` 绑定时，解除该绑定被拒绝；移除持有该绑定的成员同样被拒绝；绑定与成员关系都不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-034

`platform-admin` 只在平台域存在，租户域没有这个角色；系统必须拒绝在租户域创建、授予或绑定 `platform-admin`。

- **验收**：在租户域对 `platform-admin` 发起创建、授权或绑定都被拒绝，当前租户的角色、授权与绑定都不变；平台域自身的 `platform-admin` 不受这条影响。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-035

系统必须拒绝经组织管理面授予任何非治理权限，即使调用者在当前租户持有该权限。

- **验收**：调用者持有某项非治理权限时，把该权限授予当前租户的角色被拒绝，角色授权不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-036

系统必须拒绝经组织管理面把当前租户的非成员账户绑定到任何角色。

- **验收**：对非成员账户发起绑定被拒绝，绑定列表不变；该账户成为当前租户成员后，同一绑定可以成功。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-037

经组织管理面，`system` 租户必须是不可管理的：系统必须拒绝在该租户上执行任何租户管理写入。组织管理面在该租户的入口、首页卡片与直达回退见 REQ-tenant-admin-006。

- **验收**：以在 `system` 持有 `tenant-admin` 的账户发起任一租户管理写入都被拒绝；`system` 的角色、授权与绑定都不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-038

系统必须拒绝一个经组织管理面发起的请求，当它点名的租户与请求所解析出的当前租户不同时，即使调用方在点名的租户持有租户管理员权限。

- **验收**：当前租户为 A、请求点名 B 时，任一租户管理读写都被拒绝；把当前租户切换为 B 后，同一请求被受理；被拒绝时 B 的角色、授权、绑定与设置都不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-039

系统必须只按调用者在当前租户持有的权限判定组织管理动作，平台域权限不构成放行：未凭平台授权进入当前租户的非成员发起的请求得到与租户不可访问相同的结果；凭平台授权进入当前租户、在当前租户不持有相应权限的调用方得到 403 `forbidden`。

- **验收**：不持平台授权、不是当前租户成员的账户发起租户管理读写，得到与租户不可访问相同的结果；只持平台管理员权限、不是当前租户成员的账户发起同样的读写，得到 403 `forbidden`；同一账户成为成员但在当前租户不持相应权限时仍被拒绝；在当前租户持有相应权限的成员被受理。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_tenant_admin_outsider_test.go` `TestE2EAPlatformAdministratorOutsideTheTenantIsForbiddenItsManagement`（角色、权限目录、绑定、设置、组织资料、成员、邀请、SSO 提供方与服务账户的读，以及一次角色写入）

### REQ-tenant-admin-040

每次租户管理写入，服务端必须在动作之前写入一条强制档审计记录；审计记录写不进时，该写入不得执行，并得到依赖不可用的结果。

- **验收**：让审计写入失败，分别发起一次成员写入（加入、停用或恢复成员，移除成员）、一次邀请写入（签发、撤销）、一次 SSO 写入（登记、启停、删除提供方，声明、验证、移除邮箱域）、一次角色写入、一次授权写入、一次绑定写入与一次设置写入，每次都在动作之前得到依赖不可用的结果，目标数据不变；审计恢复后同一写入成功，并产生成功记录。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-041

被拒绝的租户管理写入必须不改变任何状态，不产生该动作的成功审计记录，并经组织管理面显示失败提示，说明该动作未生效；失败提示落在发起该写入的分区，并点名被拒绝的角色或权限。

- **验收**：对每一条防提权拒绝路径发起写入，拒绝后角色、授权、绑定、成员关系与设置都不变；审计记录中没有该动作的成功行；组织管理面显示失败提示，不把该次尝试显示为成功；角色创建、描述改写、删除、授予与撤销的失败提示分别落在角色区或授权区，并点名对应的角色或权限。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 15 覆盖一次被拒绝的角色创建与失败提示。

### REQ-tenant-admin-042

代为操作期间，组织管理面必须不渲染任何管理页面，直达任一管理路径必须回到当前租户首页；服务端按被代为操作的账户在当前租户持有的权限判定其余请求，REQ-tenant-admin-069 列出的写入一律拒绝。

- **验收**：以带代为操作标记的会话直达区域根与任一子路径，页面落在当前租户首页，不出现管理页面标题、区域侧栏或页面内容；同一会话直接发起的租户管理写入按被代为操作账户的权限判定，被代为操作的账户不持相应权限时被拒绝，REQ-tenant-admin-069 列出的写入即使持有权限也被拒绝；结束代为操作后按原权限集恢复。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-069

代为操作期间，服务端必须拒绝效果能在代为操作结束之后授予登录或成员资格的租户管理写入：写成员关系（加入、恢复、停用与 SSO 豁免）、签发邀请、登记与改写企业身份提供方、声明与验证邮箱域；被代为操作的账户在该租户持有相应权限也拒绝。移除成员、撤销与重发邀请、删除提供方与移除邮箱域、服务账户的建立与启停、角色与绑定、租户设置与组织资料的写入不受这条限制。

- **验收**：代为操作一位持有租户管理员权限的成员，直接提交上列每一种写入，各自被拒绝，成员关系、邀请、提供方与邮箱域都不变，审计中没有这些动作的记录；同一代为操作中移除一名成员、撤销一张邀请照常成功。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-043

租户管理写入的发起者读作未验证（有邮箱而没有一条已证明的）时，服务端必须拒绝；没有任何邮箱的账户与服务账户不受这条限制。

- **验收**：以邮箱未证明的租户管理员分别发起成员写入（加入、停用或恢复成员，移除成员）、邀请写入（签发、撤销）、SSO 写入（登记、启停、删除提供方，声明、验证、移除邮箱域）、角色写入、授权写入、绑定写入与设置写入，均被拒绝且目标状态不变；同一账户证明邮箱后同一写入成功；服务账户或没有任何邮箱的账户的写入不被这条拒绝；被拒绝的账户不因它如何创建而与预置、导入的未证明账户不同。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-044

个人租户的租户管理写入必须在服务端被拒绝，即使调用方绕过界面直接发起写入；个人租户的 `tenant-admin` 不因此获得任何治理集之外的权限。

- **验收**：以在个人租户持有 `tenant-admin` 的账户直接发起任一租户管理写入，均被拒绝，个人租户的角色、授权、绑定与设置都不变；个人租户的 `tenant-admin` 授权集保持为治理集内的允许子集。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-045

系统必须允许租户管理员经组织管理面移除当前租户的一名成员；移除只作用于当前租户。移除会使租户失去最后一条 `tenant-admin` 绑定时，服务端必须拒绝；只持平台管理员权限不构成移除的理由，调用者须在当前租户持有 `authn.membership.manage`：未凭平台授权进入当前租户的非成员发起移除得到与租户不可访问相同的结果，凭平台授权进入当前租户、在当前租户不持有该权限的调用方得到 403 `forbidden`。移除本身的行为契约见 REQ-tenancy-010。

- **验收**：移除后该账户带着该租户的业务请求得到与非成员相同的不可访问结果，成员列表不再包含它；移除持有该租户最后一条 `tenant-admin` 绑定的成员被拒绝，成员关系与绑定都不变；不持平台授权、不是当前租户成员的调用方发起移除得到与租户不可访问相同的结果，只持平台管理员权限、不是当前租户成员的调用方发起移除得到 403 `forbidden`，两者都不改变成员关系；其他租户的成员关系不受影响。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_tenant_admin_outsider_test.go` `TestE2EAPlatformAdministratorOutsideTheTenantIsForbiddenAMemberRemoval`（两类非成员的移除与成员关系不变，以及租户管理员移除后成员列表不再包含该账户）

### REQ-tenant-admin-046

经组织管理面，系统必须把“解除自己在当前租户的 `tenant-admin` 绑定”这一写暴露为可发起的路由与页面，并在该面拒绝它；该入口在成员管理页，角色页不提供解绑控件。平台管理面的同一规则见 REQ-tenant-admin-032。

- **验收**：租户管理员在成员管理区找到自己的 `tenant-admin` 绑定并发起解除；服务端拒绝，页面显示失败提示，该绑定仍在；角色页没有解绑控件。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 13 覆盖自解绑被拒绝。

### REQ-tenant-admin-047

经组织管理面，系统必须把“解除当前租户的 `tenant-admin` 绑定”这一写暴露为可发起的路由与页面，使 REQ-tenant-admin-033 的服务端规则可以经该面到达；该入口在成员管理页。

- **验收**：租户管理员在成员管理区找到一条 `tenant-admin` 绑定并发起解除；最后一条绑定的解除被服务端拒绝，页面显示失败提示，绑定仍在。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-048

经组织管理面，系统必须把角色创建、描述改写、授权与绑定三类写暴露为可发起的路由与页面，使 REQ-tenant-admin-034 对 `platform-admin` 的拒绝可以经该面到达；绑定入口在成员管理页。

- **验收**：租户管理员在组织管理面发起创建角色、改写描述、授予权限与绑定角色；以 `platform-admin` 为目标时服务端拒绝，页面显示失败提示，当前租户的角色、授权与绑定不变。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 15 覆盖创建 `platform-admin` 被拒绝；授予与绑定两半不可经界面到达，授予目录与成员管理区的角色列表都不提供 `platform-admin`。

### REQ-tenant-admin-049

经组织管理面，系统必须让成员、邀请、SSO、角色（含描述改写）、授权、绑定与设置的每一类写入在审计记录写不进时向发起者呈现依赖不可用，且目标数据不变；REQ-tenant-admin-040 的审计前置因此可以经该面观察到。

- **验收**：让审计写入失败，从组织管理面分别发起上列每一类写入，每次都得到依赖不可用的失败提示，目标数据不变；审计恢复后同一写入成功，并产生成功记录。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-050

经组织管理面，系统必须让成员、邀请、SSO、角色（含描述改写）、授权、绑定与设置的每一类写入在发起者邮箱未证明时被拒绝，并提示先证明邮箱；REQ-tenant-admin-043 的邮箱证明门控因此可以经该面观察到。

- **验收**：以邮箱未证明的租户管理员从组织管理面分别发起上列每一类写入，都被拒绝，页面提示先证明邮箱，目标数据不变；同一账户证明邮箱后同一写入成功。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the unproved administrator is refused, proves the address and retries` 覆盖邮箱未证明时写入被拒绝、证明后同一写入成功。

### REQ-tenant-admin-051

组织管理面的成员管理页必须为每名成员提供管理区，展示该成员在当前租户的角色绑定，并提供绑定与解绑角色的入口；角色本身的创建、授权与删除仍在角色页。绑定与解绑的服务端规则见 REQ-tenant-admin-030 与 REQ-tenant-admin-031。

- **验收**：打开某成员的管理区，列出它在当前租户的全部角色绑定；绑定一个角色后该列表出现该角色，解绑后该角色从列表消失；缺少查看角色绑定权限的调用者看到说明且页面不读取绑定，也不出现绑定与解绑控件；只有查看权限而没有管理权限的调用者看到绑定，但看不到绑定与解绑控件；成员管理区的绑定结果与角色页读取到的绑定一致；解绑前显示一次确认，确认文案说明角色权限立即失效、调用者不能解绑自己当前账户的 tenant-admin 绑定，且会移除本组织最后一名 tenant-admin 的解绑由服务端拒绝；取消确认不产生写入，绑定仍在。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 11 覆盖列出绑定、绑定、解绑确认与解绑成功，step 13 覆盖调用者自己的 tenant-admin 绑定在发起前即禁用。取消确认不产生写入由 `web/packages/admin-ui/src/OrganizationMembersPage.test.tsx` 的 `binds a role and unbinds one only after confirmation` 覆盖；最后一名 tenant-admin 的解绑被服务端拒绝由 `pkg/authz/policy/administration_test.go` 的 `TestDeletingTheLastTenantAdministratorBindingIsRefused` 覆盖。两项均未由 e2e 覆盖。

### REQ-tenant-admin-052

组织管理面的成员分区必须提供文本搜索控件，按显示名或登录标识的前缀筛选成员，并把搜索无匹配的空结果与租户没有成员的空列表分别呈现；搜索控件在列表加载、为空与读取失败时仍然可用。搜索本身的行为契约见 REQ-tenancy-051。

- **验收**：输入前缀后列表收窄到匹配成员；没有匹配时显示搜索空态并复述本次查询，而不是显示租户没有成员；清空查询后恢复全部成员；列表加载中、为空或读取失败时搜索控件仍可见可用；搜索变化后列表回到第一页。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-053

组织管理面的成员分区必须提供按角色筛选的控件，选项来自当前租户的角色列表；筛选必须写入当前地址的角色参数，使带该参数的地址可直接打开已筛选的视图；筛选与文本搜索同时生效，并可单独清除。筛选列出全部持有该角色的成员，含已停用的成员；角色页的成员数只计 active 成员，两处数量可以不同，不视为缺陷。角色筛选本身的行为契约见 REQ-tenancy-052。

- **验收**：带某个角色名参数的地址打开成员页时，列表按该角色筛选，控件显示该角色；持有该角色的已停用成员仍出现在筛选结果中；选择另一个角色后地址随之更新；清除筛选后该参数从地址移除并恢复未筛选；角色列表读取失败时保留当前筛选并说明无法加载选项，提供重试；筛选与搜索同时给出时，结果同时满足两者；没有匹配时显示与角色筛选对应的空态。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 5 覆盖按角色筛选收窄成员列表，带角色参数的地址直达筛选视图，以及清除筛选后恢复未筛选。角色列表读取失败时保留当前筛选并提供重试，角色没有成员持有时显示筛选空态，未由 e2e 覆盖，由 `web/packages/admin-ui/src/OrganizationMembersPage.test.tsx` 覆盖；筛选与文本搜索同时生效的服务端组合未由 e2e 覆盖，由 `pkg/authn/admin/members_test.go` 的 `TestTheMemberListCombinesTheRoleFilterWithTheQuery` 覆盖。

### REQ-tenant-admin-054

组织管理面的成员分区与邀请分区必须在列表超过一页时各自提供游标分页控件，显示上一页、下一页与当前页码；最后一页不提供下一页；单页列表不显示分页控件；切换租户、改变搜索或筛选后回到第一页。

- **验收**：列表超过一页时，第一页的下一页可用，点击后显示下一页的成员或邀请；到最后一页后下一页不可用，上一页可返回之前一页；列表只有一页时分页控件不出现；切换租户、改变文本搜索或改变状态筛选后回到第一页，且不携带旧条件下的游标。分页本身的行为契约见 REQ-tenancy-053 与 REQ-tenancy-015。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-055

成员管理页必须为每名成员的管理区提供停用与恢复成员关系的控件；停用前要求确认，确认文案说明该成员将暂时无法访问本组织、角色绑定保留且可随时恢复；成功后列表与打开的管理区同步更新。停用与恢复本身的行为契约见 REQ-tenancy-054。

- **验收**：对已启用成员点停用出现确认，确认文案说明暂停访问、保留角色绑定与可恢复；确认后该成员状态显示为停用，管理区提供恢复；恢复后状态显示为启用；取消确认不产生写入，状态不变。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-056

成员管理区必须在调用者打开自己的管理区时禁用停用控件并说明原因；绕过界面直接发起停用自己时，服务端以专用错误 `authn.cannot_suspend_self` 拒绝，页面显示与该原因一致的专用说明，而不是通用失败。服务端规则见 REQ-tenancy-055。

- **验收**：打开自己的管理区，停用控件不可用并显示不能停用自己的说明；以绕过界面的请求停用自己得到专用错误码，成员关系保持启用；打开其他成员的管理区，停用控件可用；页面不把该拒绝显示为网络错误或依赖不可用。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-057

成员管理区必须提供移除成员的入口，使用一次确认，确认前必须勾选“我了解上述后果，这项操作不能撤销”；确认文案说明移除会清除该成员在本租户的全部角色绑定、不可撤销，并指引需要暂停访问时改用停用；移除自己时文案提示若这是最后一名管理员会被服务端拒绝。服务端以通用冲突拒绝时，页面必须在失败提示旁说明该租户必须保留至少一名活跃的 `tenant-admin`，不得把冲突显示为普通网络错误。移除本身的行为契约见 REQ-tenancy-010，最后管理员保护见 REQ-tenant-admin-033。

- **验收**：移除前出现一次确认，勾选确认项之前确认按钮不可用，文案包含清除全部角色绑定、不可撤销与改用停用；移除非最后管理员成功，该成员从列表消失且角色绑定被清除；移除持有最后一条 `tenant-admin` 绑定的成员得到通用冲突，页面在失败提示旁显示必须保留至少一名活跃的 `tenant-admin` 的说明，成员关系与绑定不变；移除自己时确认文案提示最后管理员的拒绝。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`（移除成功路径；最后管理员冲突由组件层用例覆盖）

### REQ-tenant-admin-058

邀请分区必须提供状态筛选控件，取值为全部、待接受、已过期、已接受与已撤销，打开时默认待接受；筛选由服务端执行，空结果按当前筛选成文；工具栏在列表加载、为空与读取失败时仍然可用。选择全部时，列表按待接受、已过期、已接受、已撤销分组，组内按发出时间倒序。筛选本身的行为契约见 REQ-tenancy-056。

- **验收**：页面打开时只列出待接受邀请；选择每个状态后列表只含该状态的邀请，已过期显示为独立状态而不是待接受；选择全部时四个状态按待接受、已过期、已接受、已撤销的次序分组出现，组内按发出时间倒序；没有匹配时显示与当前筛选对应的空态；筛选变化后回到第一页；列表加载中、为空或读取失败时筛选控件仍可见可用。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-059

签发或重发成功后，邀请分区必须在一次性面板中展示接受地址、有效期、任何获得链接的人都能加入本租户的提示与投递结果；面板提供复制控件；只有面板持有链接或令牌时，关闭前才要求确认，确认后才清除链接，邮件已送达的面板没有可交接的值，关闭直接清空；只有刚签发或刚重发的那一条邀请提供复制链接，列表中的历史行不提供。

- **验收**：签发后面板显示接受地址、有效期、风险提示与投递结果；复制得到与签发结果一致的链接；持有链接的面板关闭控件先出现确认，取消时面板与链接仍在，确认后面板消失且页面不再提供该链接；投递结果为已发送的面板关闭时不出现确认，直接消失；刷新或重新读取列表后历史行没有复制链接；重发后面板替换为新链接，旧链接不再显示。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-060

邀请分区必须为列表中的待接受邀请提供重发入口，终态邀请不提供；重发前要求确认，确认框说明旧链接立即失效、有效期不变与邀请的到期时刻；确认后在同一条邀请上换令牌重新投递，不新增邀请行，新链接进入一次性面板。重发本身的语义见 REQ-tenancy-058。

- **验收**：点待接受邀请的重发出现确认，文案说明旧链接失效、有效期不变与到期时刻；确认后列表中该地址仍只有一条待接受邀请，发出时间显示已被重发及最近发送时刻，一次性面板显示新链接；旧链接读取为不存在，打开时说明邀请不存在并提示收到过多个邀请链接时使用最新的那个；取消确认不产生写入，列表与链接都不变；终态邀请行没有重发入口。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-061

签发与重发后（重发不新增邀请行），一次性面板必须显示邮件投递结果，取值为已发送、失败或本部署未配置；失败时接受链接仍显示并可复制，页面提示改用复制链接转交；未配置时说明本部署不发送邀请邮件。

- **验收**：投递成功时面板显示已发送；投递失败时面板显示失败，接受链接仍可复制，邀请仍在列表中且可接受；未配置邮件时面板显示未配置并说明本部署不发送邀请邮件；这些结果都不改变邀请的待接受状态。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenant-admin-062

组织管理面的租户设置能力只覆盖两项租户级准入策略；一项策略的有效值取平台层值与租户层值的逻辑或，平台层为真时该项对租户只读为开，平台级设置对租户零可见。本项是能力总述，细项验收见 REQ-tenant-admin-016、REQ-tenant-admin-017 与 REQ-tenant-admin-018，零可见的细项见 REQ-tenant-admin-019。

- **验收**：两项策略是租户面可见设置的全集；平台为真时该项只读为开且标出平台强制；两项的任一组合下有效值都等于两层值的或；任一平台级设置键在租户面不可见、不可写、不可删。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` 的 `tenant-admin: the administrator invites, governs and switches the organization`（设置步）与 `tenant-admin: a platform-enforced policy is read-only and cannot be turned off`。

### REQ-tenant-admin-063

组织管理面的角色页必须在选中一个角色后只读地展示该角色的使用情况：active 成员数与当前持有该角色的成员列表。列表逐行给出显示名、用户名、成员状态与授予时间，支持游标分页；显示名不可用时以用户名显示，账户标识不出现，成员状态不可用时显示为不可用而不是停用。仅持 `authz.tenant.role.read` 的调用者也能读取；页面不出现任何绑定、解绑或按账户查询的控件。服务账户的情形见 REQ-service-account-025。

- **验收**：选中一个角色后显示 active 成员数与成员列表；逐行显示显示名、用户名、成员状态与授予时间，持有多个角色的成员只按该角色出现一次；显示名读不出时该行以用户名显示，任何一行都不出现账户标识；成员状态不可用时显示为不可用，不显示为停用；列表超过一页时提供上一页与下一页，最后一页不提供下一页；只持 `authz.tenant.role.read` 的调用者读到完整的只读列表，页面上没有绑定与解绑控件；成员状态的读取失败时整个使用情况读显示依赖不可用。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖 active 成员数、持有成员与角色页没有绑定控件；成员状态不可用与游标分页未由 e2e 驱动，由 `web/packages/admin-ui/src/OrganizationRolesPage.test.tsx` 覆盖。

### REQ-tenant-admin-064

组织管理面必须允许租户管理员在创建角色时填写自由文本描述，并在之后改写描述；角色名一经创建不可改写，因为它是绑定使用的键。描述不得超过 500 个字符，超长的写入被拒绝且不改变原描述。内建角色的描述由服务端按请求语言本地化，管理面不改写它。

- **验收**：创建角色时填写描述，列表显示该文本；改写描述后列表显示新文本，重新加载后仍是新文本；描述为空可以保存；超过 500 个字符的写入被拒绝，列表仍显示原描述；角色页不提供改名控件；内建角色的描述随界面语言切换而换成对应语言，且没有描述改写入口。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖创建时填写描述与列表显示；描述改写未由 e2e 驱动，由 `web/packages/admin-ui/src/OrganizationRolesPage.test.tsx` 覆盖。

### REQ-tenant-admin-065

组织管理面的权限目录必须逐项给出可读名称、权限码、所属分组与高危标记，并标出调用者当前能否授予该项；可读名称缺失时以权限码为主文本。

- **验收**：目录每项显示可读名称与权限码，可读名称缺失时以权限码为主文本；分组取授权、成员、身份、设置与其它之一；高危权限带可见文本标记，不只靠颜色区分；调用者不持有的项仍出现并标为不可授予；目录读取返回完整治理集，不按可授予集合过滤。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖目录默认折叠与展开后的治理集；可读名称、分组、高危与不可授予标记未由 e2e 驱动，由 `web/packages/admin-ui/src/OrganizationRolesPage.test.tsx` 覆盖。

### REQ-tenant-admin-066

组织管理面的授予视图必须逐条给出该授予翻译成的权限码；无法映射到当前权限目录的历史授予保留资源与动作的原样显示，页面说明原因，撤销控件保持禁用。

- **验收**：授予一条治理权限后，授权行显示可读名称与权限码；撤销一条可映射的授予成功，重新加载后该项仍不在；构造一条翻译不回权限的历史授予时，行显示资源与动作，撤销控件禁用，页面说明该授权无法映射到当前权限目录。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 10 覆盖授予行的可读名称、权限码与撤销；不可映射行未由 e2e 驱动。

### REQ-tenant-admin-067

调用者同时持有 `authn.membership.manage` 时，角色页的使用情况必须提供前往成员页的入口，地址带该角色名参数，打开后成员页按该角色筛选；调用者不持有该权限时入口不出现，角色页内的只读持有成员列表仍然可用。

- **验收**：持成员管理权限的调用者选中角色后看到入口，激活后落到成员页且列表按该角色筛选，地址带该角色名参数；只持 `authz.tenant.role.read` 的调用者看不到入口，使用情况列表仍渲染；入口不替代只读列表，角色页不出现绑定与解绑控件。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenant-admin-068

组织管理面必须提供组织资料页：组织管理员可以查看并编辑当前组织的显示名、描述、联系邮箱与网站；名称、状态与创建时间只读，内部标识不出现。页面可见性由查看组织资料的权限判定，写入由修改组织资料的权限判定，未证明邮箱的写入被拒绝。

- **验收**：拥有查看权限的管理员打开资料页，看到名称、所有者、状态与创建时间四项只读身份与四项可编辑资料，页面没有内部标识；所有者以显示名与用户名指认，显示名重名时用户名足以区分，界面不显示账户标识；保存后页面与组织菜单显示新显示名；只读项没有编辑控件；没有查看权限的管理员不见该页；没有修改权限的管理员看不到可提交的编辑控件或提交被拒绝；未证明邮箱的管理员保存被拒绝并提示先证明邮箱。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the owner reads the profile and saves its four descriptive fields`；`tenant-admin: a non-owner administrator reads the profile but sees no ownership controls`；未证明邮箱的写入拒绝由 `tenant-admin: the unproved administrator is refused, proves the address and retries` 在同规模组织写上验证
