# 服务账户

## 问题陈述

组织要把第三方工具接进自己的数据：同步数据的程序、监控与报表工具、不由人操作的 agent。没有专门的途径时，组织只能把某个成员的账户借给工具：成员离开，接入随之中断；成员的权限通常多于工具需要的；审计里分不清一次操作出自人还是工具。

本能力为组织提供[服务账户](../../glossary.md)：给工具用的账户，归属于一个组织，由该组织的管理员管理它的建立、停用、删除与权限，工具凭[服务密钥](../../glossary.md)认证。平台的自动化工具以属于 `system` 组织的服务账户接入。

## 范围

本能力覆盖服务账户的建立与归属，改名、停用、启用与删除，服务密钥的签发、撤销与到期，服务密钥的两种用法，服务账户在所属组织内的权限，组织管理面与平台管理面上的管理入口，以及这些动作的审计。

### 不在范围内

- 个人访问令牌：用户账户没有可以直接出示的长期凭据。
- 按密钥收窄权限：同一个服务账户的各把密钥权限相同。
- 一个服务账户属于多个组织，或在组织之间转移。
- 个人组织内的服务账户。
- 按来源地址限制密钥的使用。
- 服务账户与服务密钥的数量上限，密钥到期之前的提醒。
- 组织查看自己的审计记录。
- 工作负载以身份令牌换取服务账户的访问，见[程序化访问](prd-programmatic-access.md)。

## 参与者

- **租户管理员**：在当前业务组织持有 `tenant-admin`，或持有服务账户管理权限的账户。建立与管理本组织的服务账户，签发与撤销它们的密钥，为它们绑定角色。
- **平台运营者**：持有平台管理权限的账户。在平台管理面管理 `system` 组织的服务账户；经账户管理停用或删除任一账户的权力同样及于服务账户（REQ-platform-admin-068、REQ-platform-admin-070）。
- **工具**：持有服务密钥的程序。以服务账户的身份调用接口，能做什么由该服务账户在所属组织内的角色决定。
- **部署者**：决定部署是否装配服务账户能力，以及接受服务密钥的哪些用法。

## 功能需求

### REQ-service-account-001

部署没有装配服务账户能力时，系统不得提供建立服务账户、签发服务密钥或以服务密钥认证的任何途径。

- **验收**：在没有装配该能力的部署上，建立服务账户与签发密钥的接口不存在；以账户标识与任意密钥换取访问令牌被拒绝，原因是不支持这种换取方式；把任意值当作服务密钥直接调用接口被拒绝，其中包括格式与服务密钥相同的值。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-037

部署没有装配服务账户能力时，管理界面不得出现服务账户的页面与导航入口。

- **验收**：在没有装配该能力的部署上，组织管理面与平台管理面都没有服务账户的导航入口；直达服务账户页面的路径不呈现该页面。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-044

平台管理面的账户新建入口必须只建立用户账户。

- **验收**：新建面板没有账户类型的选择，提交后建立的是用户账户；经账户新建接口请求建立服务账户被拒绝，账户列表不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-045

平台管理面的账户状态入口不得启用服务账户：服务账户只能在它所属组织的服务账户管理入口重新启用。

- **验收**：平台运营者在账户详情里停用一个服务账户成功；该服务账户的账户详情不提供启用；经账户状态接口请求启用它被拒绝，它仍是停用状态；在它所属组织的服务账户页上启用它成功。账户详情里的停用需确认一次，确认文案写明只能在所属组织的服务账户页重新启用。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-002

系统必须允许持有服务账户管理权限的管理员在当前业务组织内建立服务账户，建立时只需显示名；不持有该权限的账户不得建立。

- **验收**：租户管理员在组织 A 填写显示名后提交，服务账户建立成功，状态为启用；不持有服务账户管理权限的成员提交同一请求被拒绝，组织 A 的服务账户不变。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-003

服务账户必须恰属于一个组织，即建立它的组织：建立之后不得变更归属，不得加入其他组织，它在所属组织的成员关系不得被停用、恢复或移除。

- **验收**：在组织 A 建立的服务账户属于组织 A；把它直接加为组织 B 的成员被拒绝；对它在组织 A 的成员关系执行停用、恢复或移除都被拒绝；被拒绝的写入之后，它仍只属于组织 A。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-038

组织管理面必须提供当前组织的服务账户列表，每项带显示名、状态与建立时间。

- **验收**：在组织 A 建立两个服务账户后，组织 A 的服务账户列表恰列出这两项，各带显示名、状态与建立时间；组织 B 的列表里没有它们。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-004

成员列表与成员数量不得计入服务账户。

- **验收**：在一个组织里建立服务账户之后，该组织的成员列表里没有它，成员数量与角色页的成员数都不因它改变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-043

服务账户的详情必须给出它的标识，供工具换取访问令牌时使用。

- **验收**：服务账户的详情显示它的标识并可以复制；以这个标识与该服务账户的一把有效密钥换取访问令牌成功。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-005

系统必须允许租户管理员修改本组织服务账户的显示名。

- **验收**：保存新的显示名后，列表与详情都显示新值；修改另一组织的服务账户被拒绝，结果与该服务账户不存在相同。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-006

系统必须允许租户管理员停用与重新启用本组织的服务账户。停用期间，以它的服务密钥换取访问令牌与直接出示都必须被拒绝，停用之前换得的访问令牌不再被接受；重新启用之后，仍然有效的服务密钥恢复可用。

- **验收**：停用一个持有有效密钥的服务账户后，以该密钥换取访问令牌被拒绝，以该密钥直接调用接口被拒绝，停用之前换得的访问令牌调用接口被拒绝；重新启用后，以同一把密钥换取访问令牌与直接调用都成功，停用之前换得的访问令牌仍被拒绝。在服务账户页停用需确认一次，确认文案写明使用它的工具立即失去访问；启用不需确认。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: disabling a service account refuses its tool and enabling restores the same secret`

### REQ-service-account-007

系统必须允许租户管理员删除本组织的服务账户。删除之后，它的服务密钥、换得的访问令牌与角色绑定全部失效，账户不得被恢复。

- **验收**：删除一个持有有效密钥与角色绑定的服务账户后，它不再出现在服务账户列表里；以原密钥换取访问令牌与直接调用都被拒绝，此前换得的访问令牌被拒绝；按原标识读取它、启用它或再次删除它，都得到服务账户不存在的结果。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: deleting the service account stops its secret and removes it from the list`

### REQ-service-account-008

组织管理面删除服务账户之前必须要求确认一次，并要求勾选已了解后果，确认文案说明会一并移除它的服务密钥与角色绑定。

- **验收**：删除需勾选已了解后果并确认一次后才生效，确认文案说明会一并移除服务密钥与角色绑定；取消或不勾选都不发出删除，服务账户保持原状。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: deleting the service account stops its secret and removes it from the list`

### REQ-service-account-009

组织删除时，系统必须一并删除属于它的全部服务账户。

- **验收**：删除一个有两个服务账户的组织后，这两个服务账户都读不到；以它们的密钥换取访问令牌与直接调用都被拒绝，此前换得的访问令牌被拒绝。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-010

系统必须允许平台运营者在平台管理面建立与管理属于 `system` 组织的服务账户：建立时只需显示名，此后可以改名、停用、启用、删除，并签发与撤销它们的服务密钥。平台管理面的服务账户页面只列出 `system` 组织的服务账户。

- **验收**：平台运营者在平台管理面只填显示名建立一个服务账户，它属于 `system` 组织，出现在平台管理面的服务账户列表里；对它改名、停用、启用、删除、签发与撤销密钥各自成功；不持有相应平台权限的账户发起这些写入被拒绝；业务组织的服务账户不出现在这份列表里。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-011

只有属于 `system` 组织的服务账户可以持有平台域的角色。

- **验收**：把平台域的角色绑定给 `system` 组织的服务账户成功，它随后能调用该角色允许的平台管理接口；把同一角色绑定给业务组织的服务账户被拒绝，它调用平台管理接口被拒绝。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-012

个人组织内不得建立服务账户。

- **验收**：个人组织的界面没有服务账户入口；个人组织的持有人绕过界面直接请求在个人组织内建立服务账户被拒绝，个人组织内没有服务账户。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-013

平台管理面的账户列表与账户详情必须标明每个服务账户所属的组织。

- **验收**：平台运营者按账户类型筛选出服务账户后，列表每项带所属组织的名称；打开其中一项的详情，详情显示同一个组织。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-039

系统必须允许管理服务账户的管理员为它签发服务密钥，签发时可以给出标签与到期时间。

- **验收**：带标签与到期时间签发成功，密钥列表给出这把密钥的标签与到期时间；不给到期时间签发同样成功，这把密钥在列表里显示为永不到期。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`；`service-account-for-tool: a platform maximum lifetime refuses an open-ended issue and accepts an expiry within it`

### REQ-service-account-014

服务密钥的值必须只在签发时显示一次，此后任何界面与接口都不再给出。

- **验收**：签发后出现展示密钥值的面板，并提示该值只显示一次；关闭面板后，密钥列表与详情只给出标签、时间与状态，没有密钥值。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-015

未关闭只显示一次的密钥值时，关闭所在面板必须先确认放弃。

- **验收**：密钥值仍在展示时关闭面板，出现放弃确认；取消则面板保持，密钥值仍在。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-016

一个服务账户必须能同时持有多把有效的服务密钥，使工具可以先换上新密钥、再撤销旧密钥。

- **验收**：为同一个服务账户签发第二把密钥后，两把密钥都能换取访问令牌，也都能直接调用接口；撤销第一把之后，第二把照常可用。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-017

系统必须允许管理服务账户的管理员撤销它的任一把服务密钥。撤销之后，以该密钥换取访问令牌与直接出示都必须被拒绝，此前用它换得的访问令牌不再被接受。

- **验收**：撤销一把密钥后，它在列表里的状态变为已撤销；以它换取访问令牌被拒绝，以它直接调用接口被拒绝，撤销之前用它换得的访问令牌调用接口被拒绝；同一服务账户的其他密钥不受影响。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-018

到期的服务密钥不得再被接受：换取访问令牌与直接出示都被拒绝。

- **验收**：一把带到期时间的密钥在到期之前两种用法都成功，到期之后两种用法都被拒绝；它在列表里的状态显示为已到期。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-019

工具必须能以服务账户的标识与服务密钥，按 OAuth 2.0 的客户端凭据授权（[REF-rfc6749](../../references.md)）换取访问令牌。访问令牌有效期不超过一小时，不附刷新令牌。

- **验收**：以正确的账户标识与密钥换取成功，应答里有访问令牌而没有刷新令牌，访问令牌在一小时内到期；以它调用接口，身份是该服务账户；账户标识与密钥不匹配、密钥不存在或账户标识不存在时换取被拒绝，这些情形的应答相同。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-020

工具必须能把服务密钥作为 Bearer 凭据（[REF-rfc6750](../../references.md)）直接放在请求里调用接口，结果与以该密钥换得的访问令牌调用同一操作相同。

- **验收**：以密钥直接调用一项服务账户有权调用的操作成功，调用一项无权调用的操作被拒绝；两种情形的结果与审计记录，同以该密钥换得的访问令牌调用同一操作相同；只配置了一个 Bearer 凭据的 MCP 客户端以密钥调用工具成功。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-021

部署者必须能配置部署接受服务密钥的哪些用法：换取访问令牌、直接出示，或两者；缺省两者都接受。没有被接受的用法必须被拒绝。

- **验收**：缺省配置下两种用法都成功；配置为只接受换取访问令牌时，直接出示被拒绝，换取照常；配置为只接受直接出示时，换取被拒绝，原因是不支持这种换取方式，直接出示照常。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-022

以服务密钥取得的访问必须[限定](../../glossary.md)在服务账户所属的组织，两种用法都是如此：进入其他组织时，得到与该组织不存在相同的结果。

- **验收**：属于组织 A 的服务账户，以换得的访问令牌与以密钥直接出示，调用组织 A 内的操作都按它的权限判定；以同样两种方式进入组织 B，都得到与组织 B 不存在相同的结果。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-023

服务账户必须能调用组织内的 MCP 工具，操作落在它所属的组织，调用方不能另行点名组织。

- **验收**：属于组织 A 的服务账户，以换得的访问令牌与以密钥直接出示，调用一个组织内的 MCP 工具都成功，操作落在组织 A；调用参数里自行带上组织一项时得到错误结果。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-040

服务账户在所属组织内的权限必须只来自角色绑定：没有任何角色绑定的服务账户，调用需要权限的操作必须被拒绝。

- **验收**：新建的服务账户调用一项需要权限的操作被拒绝；为它绑定带该权限的角色后，同一调用成功；解绑后再次被拒绝。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-024

在组织管理面为服务账户绑定与解绑角色，必须受用户账户的同一套规则约束：绑定者不能绑定高于自己权限的角色。

- **验收**：在组织管理面，绑定者不持有某个角色的全部权限时，把该角色绑定给服务账户被拒绝，服务账户持有的角色不变；绑定者持有该角色的全部权限时，绑定成功。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-025

组织管理面必须让租户管理员在服务账户的详情里查看它持有的角色，并为它绑定与解绑本组织的角色。

- **验收**：服务账户详情列出它当前持有的角色；在详情里绑定一个角色后，该角色出现在列表里，角色页的使用情况里出现这个服务账户并标明它是服务账户；解绑后两处都不再出现。所选角色的授权里含权限目录标为高危的权限时，绑定之前确认一次，确认文案以可读名列出这些权限并写明工具将能做这些事，取消则不绑定；不含高危权限的角色直接绑定。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-026

为服务账户签发服务密钥的管理员，必须持有该服务账户在所属组织内持有的每一项权限；否则系统必须拒绝签发。

- **验收**：服务账户持有某项管理员不持有的权限时，该管理员为它签发密钥被拒绝，密钥列表不变；管理员取得该权限后，同一签发成功。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: issuing under a narrow administrator is refused as a secret escalation until the permission is granted`

### REQ-service-account-027

系统必须让平台运营者设置服务密钥的最长有效期。设置之后，签发密钥必须给出到期时间，且不得晚于签发时刻加最长有效期；没有设置时，到期时间可以不给。

- **验收**：没有设置最长有效期时，不带到期时间的签发成功；设置之后，不带到期时间的签发被拒绝，到期时间超过上限的签发被拒绝，到期时间在上限之内的签发成功；设置之前签发的密钥不受影响。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a platform maximum lifetime refuses an open-ended issue and accepts an expiry within it`

### REQ-service-account-028

服务密钥列表必须为每把密钥给出标签、建立时间、到期时间、最近使用时间与状态。

- **验收**：一把从未用过的密钥，最近使用时间显示为从未使用；以它换取一次访问令牌或直接调用一次接口之后，列表给出最近使用时间；已撤销与已到期的密钥各自显示对应的状态。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-service-account-for-tool.spec.ts` `service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation`

### REQ-service-account-029

签发与撤销服务密钥，停用、启用与删除服务账户，必须要求发起者在规定时长内以本人登记的因素完成过多因素认证，企业身份提供方声明的多因素认证不算；不满足时系统必须要求加强认证，不执行动作。

- **验收**：发起者刚完成多因素认证时，这些动作各自成功；发起者的多因素认证早于规定时长，或只凭单因素登录，或多因素认证只来自企业身份提供方的声明时，这些动作各自得到加强认证的要求，动作没有执行；完成加强认证后重试成功。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-030

代为操作中的运营者不得签发或撤销服务密钥。

- **验收**：以代为操作身份提交签发与撤销各自被拒绝，密钥列表不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-031

服务账户不得成为组织的所有者。

- **验收**：所有者以本组织的一个服务账户为目标发起所有权转移被拒绝，所有者不变，没有产生待确认的转移请求。以服务账户的身份登记组织被拒绝，不产生组织。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-032

组织必须至少保留一名持有 `tenant-admin` 的用户账户：服务账户持有 `tenant-admin` 不计入这一条。

- **验收**：组织里只有一名用户账户与一个服务账户持有 `tenant-admin` 时，解绑该用户账户的 `tenant-admin` 被拒绝，移除它的成员关系被拒绝；再有一名用户账户持有 `tenant-admin` 之后，这两个动作成功。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-033

组织内管理服务账户的权限 `authn.tenant.client.manage` 必须是[治理权限](../../glossary.md)。

- **验收**：组织管理面的权限目录列出该权限；租户管理员能把它授予本组织的一个非内建角色；业务组织的 `tenant-admin` 持有它。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-041

权限 `authn.tenant.client.manage` 必须在权限目录里标为高危，授予之前要求二次确认。

- **验收**：权限目录里该权限带高危标记；把它授予角色之前出现二次确认，取消则不发出写入，角色的授权不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-042

组织管理面的服务账户页面必须只对持有 `authn.tenant.client.manage` 的成员出现。

- **验收**：持有该权限的成员在组织管理面看到服务账户入口并能进入页面；不持有的成员看不到入口，直达路径按 REQ-tenant-admin-004 落到第一条可进入的组织管理页面，一条也没有时落到当前租户首页。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-034

服务账户的建立、改名、停用、启用与删除，以及服务密钥的签发与撤销，必须在动作执行之前写入审计记录；审计写不成时动作不得执行。

- **验收**：这些动作各自成功之后，审计检索里有对应的一条记录，带发起者、所属组织、动作与对象；审计写入不可用时，这些动作各自被拒绝，服务账户与密钥保持原状。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-035

系统必须为每一次以服务密钥换取访问令牌写审计记录，成功与被拒绝都写；审计写不成时换取不受影响。

- **验收**：成功换取一次之后，审计检索里有一条记录，对象是该服务账户，结果为成功；以错误的密钥换取一次之后，有一条结果为被拒绝的记录；审计写入不可用时，以正确的密钥换取照常成功。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-service-account-036

审计检索的结果必须标明发起者是不是服务账户。

- **验收**：服务账户调用一项写操作之后，检索到的那条记录在发起者一栏标明它是服务账户；只能查看审计、不能读取账户的查看者同样看到这个标记；删除该服务账户之后，这条记录仍带这个标记；用户账户发起的记录没有这个标记。
- **状态**：已实现
- **端到端测试**：未实现
