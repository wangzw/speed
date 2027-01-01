# 组织与成员

## 问题陈述

一个部署要服务多个彼此隔离的租户。使用者需要创建租户、把他人拉进租户、在租户之间切换；每个用户账户在开户时都会得到自己的个人租户，不论开户来源、不论邮箱是否已证明、也不论是否已属于其他组织。本文规定这些动作对使用者意味着什么，以及不满足条件时得到什么结果。

## 范围

租户的创建、名称与停用；租户名册的列出；成员关系的授予、停用、恢复与移除；邀请的签发、链接、通知投递、重发、撤销与接受；租户切换；个人租户；非成员访问租户资源的可见结果；代为操作期间的租户选择与当前租户。

### 不在范围内

除个人租户开通所需的角色与授权外，平台域的权限目录、平台角色与绑定属于平台设置与授权；租户管理员在组织管理面对本租户角色与绑定的管理属于租户管理能力。账户本身的建立、登录、邮箱验证与注销属于自助注册、登录与账户自助；代为操作的发起、记录与结束属于平台运营与账户安全。租户的层级与租户树、租户数据的导出不属于本能力。

## 参与者

- **平台运营者**：持有平台域的租户读取与租户管理权限，可登记租户、发起所有权转移请求、删除组织、停用与启用、列出名册；名称创建后不可改。发起者为未证明邮箱的账户时，其写动作被拒绝。
- **成员管理员**：在某个租户内持有成员管理权，可在该租户内签发、重发与撤销邀请、查看与增删成员。
- **受邀人**：持有邀请链接的访问者，可以是已有账户，也可以在系统中尚无账户。接受邀请不需额外的租户权限。
- **用户账户**：不论开户来源是自助注册、短信首登、社交或企业首登还是管理员创建，也不论邮箱是否已证明、是否已属于其他组织，每个用户账户在开户时都会获得个人租户，并在其中持有非内建 `tenant-admin` 角色。
- **普通租户成员**：被授予成员关系的账户，可进入该租户并使用其中的资源。
- **代为操作中的运营者**：会话以被代为操作的账户的身份行事，被限定在一个租户内。

## 功能需求

### REQ-tenancy-001

系统必须允许平台运营者登记一个新租户，为它给出名称、显示名与可选资料，新租户处于启用状态；登记者成为该组织的所有者，并成为首任 tenant-admin。内部标识由系统生成，运营者不填写，界面也不展示。

- **验收**：登记一个未被占用的名称与显示名成功，租户随即出现在名册读取结果中且状态为启用；登记者是该租户的所有者并持有 tenant-admin。名称已被别的租户占用时被拒绝，名册不新增任何租户。名称为空、含空白或控制字符时在写入之前被拒绝。界面没有填写或查看内部标识的入口。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: an operator registers a tenant, invites its first member, and the member joins`（覆盖登记、名称冲突拒绝、启用状态；登记者即所有者与首任 tenant-admin 由后端用例覆盖）

### REQ-tenancy-002

系统必须为每个租户保持唯一的名称；名称在创建后不可修改。

- **验收**：名称在全部租户中唯一；对已创建租户修改名称的请求被拒绝，名称与状态都不变；以另一个租户已用的名称登记被拒绝。内部标识不随名称变化，也不在界面上出现。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: an operator registers a tenant, invites its first member, and the member joins`（覆盖名称冲突拒绝与详情页无改名控件；改名请求被拒绝由后端用例覆盖）

### REQ-tenancy-003

系统必须允许平台运营者停用与重新启用租户，停用不删除租户，名称不变。

- **验收**：停用后名册中该租户状态为停用，仍可按名称读取到它，名称与停用前相同。重新启用后状态为启用。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: the operator deletes a tenant and its name cannot be reused`（覆盖停用后开关为关、重新启用后为开；名称不变由名册行按名称定位体现）

### REQ-tenancy-004

停用的租户不得由请求面解析出来，发往它的请求与发往不存在的租户的请求得到相同结果。

- **验收**：租户停用后，带着该租户名的业务请求得到 404；重新启用后同一请求进入该租户。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-005

系统必须允许平台运营者列出全部租户，结果按名称排序；一个租户也没有时给出空列表而不是错误。

- **验收**：名册中有若干租户时，列表包含全部租户且按名称排序。一个租户都没有时，读取成功且列表为空。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: an operator registers a tenant, invites its first member, and the member joins`

### REQ-tenancy-006

租户名册的读取必须要求平台域的租户读取权限。

- **验收**：持有读取权限而不持管理权限的调用方能读。不持读取权限者读被拒绝（403）。在某个租户内获得授权但在平台域不持有的调用方，不能借请求面触到名册。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-007

发起者是未证明邮箱的账户时，登记、发起、取消或确认所有权转移、删除组织与改状态必须被拒绝；没有任何邮箱的账户与服务账户不受这条限制。

- **验收**：邮箱未证明的运营者执行登记、发起所有权转移、取消所有权转移、确认所有权转移、删除组织与改状态各得到 403，名册与组织不发生改变。同一账户证明邮箱后，同一写动作成功。服务账户或没有任何邮箱的账户的写不被这条拒绝。拒绝一条转移请求不受这条限制。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-008

系统必须允许成员管理员按页列出某个租户的成员，逐行给出用户名、显示名、成员关系启用状态、成员关系来源、加入时间与当前持有的角色名；成员按服务端的稳定次序分页，角色名按升序且不重复；界面不显示账户标识。服务账户的情形见 REQ-service-account-004。

- **验收**：第一页的每名成员都带有用户名、显示名、启用状态、来源、加入时间与角色名；界面不出现账户标识；持有多个角色的账户给出全部角色名且按升序、无重复；没有角色的账户给出空角色列表。租户没有成员时，读取成功且列表为空。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`

### REQ-tenancy-009

系统必须允许成员管理员把一个账户加为该租户的成员。服务账户的情形见 REQ-service-account-003。

- **验收**：加入后，该账户带着这个租户的业务请求被准入，不再得到非成员的不可访问结果。对同一账户重复加入成功，成员列表里该账户只出现一次。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-enterprise-sso-onboarding.spec.ts` `enterprise-sso-onboarding: an operator connects an OIDC provider and an employee signs in with the work email`

### REQ-tenancy-010

系统必须允许成员管理员移除某个租户的成员；移除后该账户不再是成员。服务账户的情形见 REQ-service-account-003。

- **验收**：移除后，该账户带着这个租户的业务请求得到与非成员相同的不可访问结果，成员列表不再包含它。移除一个本就不是成员的账户不改变任何状态。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts` `client-program-authorization: the tool loses access with the user's`（覆盖成员被移除后其带该组织的请求得到与不存在的组织相同的 404；成员列表不再包含它、移除本就不是成员的账户不在该用例内驱动）

### REQ-tenancy-011

系统必须允许成员管理员签发一条邀请，点名租户、被邀请的地址与可选的其中一个角色；通知未成功送达时，签发应答必须一次性交出接受链接，通知成功送达时应答只报告投递结果，不再交出令牌。不带期限时取设置的时长，设置的取值域为 1 小时到 90 天。

- **验收**：签发成功时得到一条待接受邀请。投递失败或本部署未配置邮件时，应答一次性给出接受链接，该链接的明文此后不能从任何读取面再次取得；投递成功时，通知携带链接，应答不含令牌。地址不成形时被拒绝，且不产生邀请；期限不晚于当前时刻时被拒绝，且不产生邀请。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`

### REQ-tenancy-012

同一租户与同一地址下必须至多存在一条未过期的待接受邀请；对已有未过期待接受邀请的地址再次签发必须被拒绝；旧邀请已过期时允许签发新邀请并接替旧邀请。

- **验收**：对已有未过期待接受邀请的地址签发被拒绝为冲突，邀请列表不新增待接受邀请；两个并发的签发只成功一个。旧邀请已过期时签发成功，旧行仍为已过期而不是已撤销，新链接是唯一可接受的链接。邀请列表里该地址最多一条未过期的待接受邀请。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`（覆盖重复签发被拒绝为冲突且列表只有一条待接受邀请；并发签发与过期接替不在该用例内驱动）

### REQ-tenancy-013

邀请链接必须以可区分的结果区分“不存在”与三种终态：已过期、已撤销与已接受各自给出对应说明；失效链接一律不产生成员关系。

- **验收**：不存在的链接提示链接无效或已被删除，并提示收到过多个邀请链接时使用最新的那个。已过期的链接提示邀请已过期并请对方联系邀请人重新邀请；已撤销的链接提示邀请已被撤销；已接受的链接，当前会话已是该组织成员时显示已是成员并提供进入组织的入口，否则提示邀请已被使用。已过期与已撤销的读取不展示邀请摘要；已接受的读取返回组织名称与显示名，不返回地址与邀请人。不存在与三种终态都不产生账户或成员关系。已是成员时的去路是进入组织；其余情形（不存在、已过期、已撤销、已被使用）已登录时给出回到首页，未登录时给出登录，已被使用时另说明接受过的人用接受时的账户登录。未失效的待接受链接进入接受流程。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`（覆盖已接受的终态与重复打开）；`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: an operator registers a tenant, invites its first member, and the member joins`（覆盖已接受的终态与进入组织）

### REQ-tenancy-014

系统必须允许成员管理员撤销一条待接受且未过期的邀请，并记录撤销时间；撤销一条已过期或已接受的邀请必须被拒绝；撤销一条已撤销的邀请必须成功，并保留原撤销时间。

- **验收**：撤销待接受邀请后该链接不能再被接受，邀请读得到撤销时间。撤销一条已过期或已接受的邀请得到冲突结果，成员关系保持不变。重复撤销同一条已撤销的邀请成功，撤销时间不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-015

系统必须允许成员管理员按页列出某个租户的邀请。

- **验收**：租户有邀请时，第一页返回一页之内的邀请，继续翻页可取得其余邀请，直至遍历全部邀请。租户没有邀请时，读取成功且列表为空。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`

### REQ-tenancy-016

邀请落点在访问者未登录时必须直接展示邀请摘要与登录、注册入口，不落到通用登录页；登录或注册后仍停留在该链接。

- **验收**：匿名访问有效邀请链接先看到邀请人显示名与组织名称（组织设了显示名时显示显示名），再看到受邀角色（邀请带角色时）与打码后的被邀请地址，有效期在最后，以及登录与注册两个入口；页面不是通用登录页。登录或注册后仍在该链接上，看到的摘要与签发时一致。链接无效时提示链接无效，并提示收到过多个邀请链接时使用最新的那个。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`；`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: an operator registers a tenant, invites its first member, and the member joins`

### REQ-tenancy-017

接受邀请必须要求已登录账户自己持有与被邀请地址相同的已证明邮箱；该地址不必是该账户的登录方式。

- **验收**：以未证明被邀请地址的账户接受被拒绝，不产生成员关系，邀请保持待接受；以一个证明过不同地址的账户接受同样被拒绝；以已证明被邀请地址的账户接受，成员关系落在该账户上。被邀请地址可以只是该账户的已证明联系邮箱，不需要是登录标识。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an account that proves a different address cannot accept the invitation`；`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`（覆盖未证明被邀请地址的账户被拒绝且不产生成员关系、已证明该地址的账户接受后成员关系落在该账户；被邀请地址不是登录标识的情形不在这些用例内驱动）

### REQ-tenancy-018

接受邀请不得建立账户：被邀请地址尚无账户时，当事人必须先在开放注册的装配中注册或登录，再证明该地址并接受。

- **验收**：没有登录的请求得到未认证结果。以尚无账户的地址访问链接不会因接受而新建账户；当事人注册、证明地址并接受后，成员关系落在其账户上，系统中该地址仍只对应这一个账户。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-019

被邀请地址必须通过一次独立的邮箱验证码证明；证明不改变该地址在账户上的登录方式，也不改变默认联系地址。

- **验收**：注册后未证明被邀请地址时，打开邀请链接即显示证明步骤，不等点击接受；接受被拒绝。用发往该地址的验证码完成验证后接受成功；该地址不出现在账户的登录方式中，默认联系地址不因接受而改变。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an account that proves a different address cannot accept the invitation`（覆盖打开即显示证明步骤与未证明时拒绝）

### REQ-tenancy-020

一条邀请令牌只能被兑现一次；并发或重复接受至多一次成功。

- **验收**：同一链接先后接受两次，第二次得到已接受的结果。并发接受同一链接时恰好一次成功，且只产生一条成员关系。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`（先后的重复兑换被驱动；并发兑换由后端用例覆盖）

### REQ-tenancy-080

签发邀请时可以指定一个角色，使受邀人接受后随成员关系一起取得该角色；指定角色时，签发者必须持有管理租户角色的权限，并且持有该角色携带的全部权限。

- **验收**：签发者持有租户角色管理权限、且持有目标角色的全部权限时，可以带该角色签发邀请。签发者只有成员管理权限而没有角色管理权限时，带角色的签发被拒绝，且不产生邀请。签发者不持有目标角色的全部权限时，带角色的签发被拒绝，且不产生邀请。角色在租户中不存在时，签发被拒绝。不指定角色时，签发与既有的不带角色邀请行为一致。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`（覆盖带角色签发与重发后角色不变；越权与角色不存在的拒绝由后端用例覆盖）

### REQ-tenancy-081

受邀人接受带角色的邀请后，成员关系与角色绑定必须同时成立：受邀人在该租户持有该角色，已是成员的受邀人保留原有成员关系并补上该角色；每次接受都留下一条审计记录。

- **验收**：接受带角色的邀请后，受邀人在该租户持有该角色；已是成员的受邀人接受后保留原有成员关系并补上该角色；每次接受都留下一条审计记录。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`（覆盖带角色邀请被接受后成员持有该角色）

### REQ-tenancy-083

接受之前角色已不可授予时，接受必须被拒绝并撤销该邀请，成员关系与角色绑定都不写入；角色绑定写入失败时邀请保持待接受，成员关系不写入。

- **验收**：接受时角色已被删除、邀请人已离开该组织、邀请人账户已停用，或邀请人已不再持有该角色的全部权限时，接受被拒绝、邀请变为已撤销，成员关系与角色绑定都不写入；角色绑定写入失败时邀请仍为待接受，成员关系不写入。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-021

接受成功后必须落在租户区首页，并把当前租户设为被接受邀请的租户。

- **验收**：接受成功后界面落在租户区首页，当前租户与邀请摘要中的租户一致，不停留在邀请页或登录面。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`

### REQ-tenancy-022

系统必须让当前组织是账户菜单的第一行，在那一行陈述当前组织，并在它展开的子菜单里切换组织。

- **验收**：打开账户菜单，第一行显示当前组织的名字；账户持有其他组织时，这一行可以展开列出其他组织与“创建组织”的子菜单：宽屏在菜单右侧打开子菜单，窄屏（sm 以下）在菜单里原位展开（键盘上右方向键打开、左方向键与 Esc 关闭）；在子菜单里选定另一个组织后，两层菜单都关闭，再打开账户菜单时第一行显示新组织的名字，不需要刷新页面；账户只有一个组织时，这一行是不可点击的上下文行；窄视口的导航抽屉里账户菜单同样含这一行。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-member-organization.spec.ts` `member-organization: a member receives, reads and configures notifications`

### REQ-tenancy-023

选择一个不同的租户必须把界面切到该租户，此后展示的数据属于新租户，切换前租户的数据不再展示。

- **验收**：切换后控件显示新租户，随后打开的租户数据页读取的是新租户的数据，原租户的数据不再出现。切回原租户后读回原租户的数据。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-account-offboarding.spec.ts` `account-offboarding: an operator disables a member and the member returns after the restore`

### REQ-tenancy-084

系统必须按账户在设备上记住所选组织：同一账户在同一设备上整页刷新或重新打开应用后，所选组织仍是该账户可进入的组织时，当前组织恢复为它。

- **验收**：在账户菜单的组织子菜单中选择一个非缺省的组织后整页刷新，当前组织仍是所选组织；从管理后台返回应用后同样如此；同一设备上另一个账户登录时不沿用前一个账户的选择；所选组织已不可进入（成员关系被移除或组织被停用）时，刷新后当前组织按缺省规则落定，不停在不可进入的组织；代为操作期间的组织不被记住。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-operator-first-run.spec.ts` `operator-first-run: the operator proves the email and lands the first settings write`（覆盖切换后整页刷新仍是所选组织，以及从管理后台返回应用后仍是所选组织；账户之间互不沿用、不可进入时回落与代为操作期间不记忆由单元用例覆盖）

### REQ-tenancy-024

代为操作期间当前租户必须是代为操作授权点名的租户。

- **验收**：代为操作开始后，当前租户与代为操作横幅中的租户一致。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-impersonation-for-support.spec.ts` `impersonation-for-support: the operator acts as a member and the record and audit trail survive the end`

### REQ-tenancy-025

不是某个租户成员时访问该租户的资源必须得到不区分原因的不可访问结果。

- **验收**：非成员请求该租户的资源页得到 404。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts` `client-program-authorization: the tool loses access with the user's`（覆盖失去成员关系后对该组织的资源请求得到 404，且与不存在的组织应答相同）

### REQ-tenancy-026

系统必须为每个用户账户在账户建立时建立一个个人租户，不等邮箱验证；个人租户的建立不依赖进入租户区，也不存在按需补齐或再次创建的入口。服务账户不建立个人租户。

- **验收**：新账户建立后立即拥有个人租户，无论开户来源、无论邮箱是否已证明、无论是否已属于其他组织；进入租户区不会触发第二次创建，系统没有补齐个人租户的入口；服务账户没有个人租户。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-first-registration-to-personal-organization.spec.ts` `first-registration: a new visitor reaches a personal organization, and occupancy is refused`

### REQ-tenancy-027

个人租户中非内建 `tenant-admin` 角色的权限必须限于宿主声明的允许集，不含成员管理、邀请、身份提供方管理、代为操作、客户端管理与跨成员放行。

- **验收**：个人租户的租户管理员能执行允许集内的业务动作。执行允许集外的租户级管理动作被拒绝。进程后来新声明的租户级权限不自动进入该角色。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-028

邮箱是否已证明不得成为建立个人租户的条件。

- **验收**：邮箱尚未证明的账户在建立时即拥有个人租户，界面同时呈现验证提示；该账户仍被未验证状态限制：绑定外部身份被拒绝并提示先证明邮箱。证明邮箱后同一绑定可进行，个人租户的名称不变。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-first-registration-to-personal-organization.spec.ts` `first-registration: a new visitor reaches a personal organization, and occupancy is refused`（覆盖未证明邮箱即拥有个人租户与验证提示；未验证状态下的绑定被拒绝不在该用例内驱动）

### REQ-tenancy-029

已属于其他租户的账户必须同样获得个人租户；其他租户的成员关系不得阻止或替代个人租户的建立。

- **验收**：已属于一个业务租户的账户在建立时同样拥有个人租户，其在业务租户的成员关系不变；个人租户与业务租户是两个不同的租户。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-enterprise-sso-onboarding.spec.ts` `enterprise-sso-onboarding: a claim-strategy provider opens the account with the asserted username`（覆盖属于业务租户的账户同时拥有个人租户，二者在组织菜单与名册中是两个不同的租户）

### REQ-tenancy-030

系统不得提供按需创建或补齐个人租户的入口；个人租户被停用后，只能由运营者恢复，账户进入租户区不得重新启用它。

- **验收**：系统没有按需创建或补齐个人租户的入口；运营者停用某个个人租户后，账户进入租户区得到租户不可用的结果，该租户保持停用，状态与名称都不变。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-044

账户停用时，其个人租户必须随之停用；账户恢复时随之恢复，但运营者主动停用的个人租户不得因账户恢复而重新启用。

- **验收**：停用账户后，名册中其个人租户显示为停用；恢复账户后，因账户停用而停用的个人租户重新启用；运营者先行停用的个人租户在账户恢复后仍为停用。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-045

账户删除时，必须删除其个人租户的成员关系、非内建 `tenant-admin` 角色与绑定。

- **验收**：删除账户后，运营者在该租户的成员列表与权限绑定列表中不再看到该账户。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-046

已删除租户的名称不得被重新使用；以曾被使用的名称登记新租户必须被拒绝。

- **验收**：删除一个租户后，以同一名称登记新租户被拒绝，名册不新增租户；已删除的租户仍以已删除的状态存在，不被新租户取代。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: the operator deletes a tenant and its name cannot be reused`

### REQ-tenancy-047

个人租户的创建必须留下审计记录，记明账户、租户与创建动作。

- **验收**：为账户建立个人租户后，运营者在审计检索中以该账户为操作者查到这次创建，记录的对象或明细点明该租户。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-048

个人租户的删除必须留下审计记录，记明账户、租户、实际操作者与删除动作。

- **验收**：删除账户及其个人租户后，运营者在审计检索中以执行删除的运营者为操作者查到这次删除，记录点明被删除的账户与该租户；删除后该租户的创建记录仍可查到。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-049

账户删除时，其个人租户必须被标记为已删除；点名该租户的请求必须得到与租户不存在相同的结果。

- **验收**：删除账户后，名册中该个人租户显示为已删除；按该租户名称发起的请求得到与租户不存在相同的结果。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-050

系统必须在账户菜单的组织行与组织子菜单中把个人租户显示为登录账户的显示名，账户没有显示名时显示“个人组织”文案，不得显示该租户的名称。

- **验收**：个人租户的那一项显示登录账户的显示名，名字之后不附加个人标记；账户没有显示名时显示“个人组织”文案；两种情况都不显示该租户的名称。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-031

租户名册的写入必须要求平台域的租户管理权限。

- **验收**：持有读取权限而不持管理权限的调用方写被拒绝（403）。持有管理权限的调用方能登记、发起所有权转移请求、删除组织与改状态。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-032

发起者是否为未证明邮箱的账户，不影响租户名册的读取。

- **验收**：邮箱未证明的账户与已证明的账户读取名册都成功，返回结果相同。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-033

租户的邀请列表必须把待接受的邀请排在已结束的邀请之前。

- **验收**：同一租户下同时存在待接受与已结束的邀请时，待接受的邀请出现在已结束的邀请之前。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-034

已过有效期的待接受邀请仍必须出现在邀请列表中，并带着它的有效期。

- **验收**：一条已过有效期的待接受邀请仍出现在列表里，且读出它的有效期。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-035

账户菜单的组织子菜单打开后必须列出该账户持有有效成员关系（成员关系存在且租户处于启用状态）的其他全部租户，当前租户不在列表中重复。

- **验收**：打开组织子菜单，能看到该账户持有有效成员关系的全部租户中除当前租户以外的每一项；当前租户只出现在账户菜单的组织行，不出现在子菜单里。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`

### REQ-tenancy-036

组织子菜单不得列入当前租户，使当前租户无法被选作切换目标。

- **验收**：打开组织子菜单，当前租户不出现在可选项里，因此不能对当前租户发起切换。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-member-organization.spec.ts` `member-organization: a member receives, reads and configures notifications`

### REQ-tenancy-037

没有当前租户时，账户菜单的组织行必须显示占位文案，展开后仍列出账户可进入的每个租户。

- **验收**：账户没有当前租户时，账户菜单的组织行显示占位文案而不是租户名；展开后列出该账户可进入的全部租户。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-038

代为操作期间账户菜单的组织行只能陈述被代为操作的组织，不得提供组织切换与创建组织的入口；代为操作结束后恢复组织切换。

- **验收**：代为操作开始后账户菜单的组织行显示授予的组织，与代为操作横幅所述的组织相同；它不可点击，没有可选的其他组织，也没有创建组织的入口；代为操作结束后组织切换恢复可用。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-impersonation-for-support.spec.ts` `impersonation-for-support: the operator acts as a member and the record and audit trail survive the end`

### REQ-tenancy-039

代为操作中的身份在代为操作授权点名的租户以外一律被拒绝。

- **验收**：代为操作身份向另一个租户发出请求得到与非成员相同的不可访问结果。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-040

非成员访问租户资源时，界面必须呈现无法访问当前租户的说明并指引联系管理员，而不是呈现为服务没有应答。

- **验收**：页面显示无法访问当前租户的说明与联系管理员的指引，不呈现为服务没有应答。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-041

非成员访问租户资源时的不可访问界面不得提供重试。

- **验收**：页面不显示重试控件。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-042

带具体资源不存在含义的 404 仍必须按资源不存在呈现，不与租户不可访问混同。

- **验收**：对确实不存在的具体资源的请求，页面按资源不存在呈现，不显示无法访问当前租户的说明。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-043

接受成功后必须给出已成为该租户成员的确认。

- **验收**：接受成功后界面显示已成为该租户成员的确认。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`

### REQ-tenancy-051

系统必须允许成员管理员按文本查询筛选成员列表，按显示名或登录标识的前缀匹配；查询为空时不筛选，清空查询恢复全部成员。

- **验收**：以某成员显示名的前缀查询，列表只含显示名以该前缀开头的成员；以用户名或邮箱的前缀查询，列表只含登录标识以该前缀开头的成员；不匹配的成员不出现；查询为空或清空后恢复未筛选的列表；筛选与分页同时使用时，每页只含匹配成员。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenancy-052

系统必须允许成员管理员把成员列表收窄为在当前租户持有指定角色名的成员，角色名精确匹配；同时给出文本查询时，结果同时满足文本查询与角色筛选；指定角色名没有任何成员持有时返回空列表而不是错误。

- **验收**：选择一个有成员持有的角色后，列表只含在该租户持有该角色名的成员，其他成员不出现；选择一个没有成员持有的角色后，列表为空且读取成功；同时给出文本查询时，结果只含同时满足文本查询与角色筛选的成员；清空角色筛选后恢复按文本查询筛选的列表。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization` 的 step 5 覆盖按角色筛选收窄列表与清除筛选后恢复。没有成员持有该角色时的空列表、角色筛选与文本查询同时给出时的组合结果，未由 e2e 覆盖，分别由 `pkg/authn/admin/members_test.go` 的 `TestTheMemberListFiltersByRoleExactly` 与 `TestTheMemberListCombinesTheRoleFilterWithTheQuery` 覆盖。

### REQ-tenancy-053

系统必须在成员列表的每一页给出下一页的游标，最后一页给出空游标；按游标遍历不重复、不跳过成员；改变文本查询或角色筛选后从第一页重新开始。

- **验收**：从第一页按游标连续读取，取得的成员集合与全部匹配成员一致，没有重复或遗漏；最后一页给出空游标；改变文本查询或角色筛选后，下一读取从第一页开始，不携带旧查询或旧筛选下的游标。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-054

系统必须允许成员管理员停用与恢复某个租户的成员关系。停用后该账户按非成员处理，成员关系与角色绑定保留；恢复后成员关系与角色绑定带来的权限恢复。服务账户的情形见 REQ-service-account-003 与 REQ-service-account-006。

- **验收**：停用后，该账户带着该租户的业务请求得到与非成员相同的不可访问结果，成员列表仍包含它且状态为停用，它的角色绑定仍在；恢复后同一请求被准入，角色带来的权限恢复；停用与恢复其他成员不改变该账户的状态。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenancy-055

系统必须拒绝一名成员管理员停用自己的成员关系；另一位管理员可以停用该管理员。拒绝必须以可与最后一名管理员冲突相区分的专用结果报告，且不产生该动作的成功审计记录。

- **验收**：调用方停用自己得到专用拒绝，成员关系保持启用，角色绑定不变；另一位管理员停用同一账户成功，该账户按非成员处理；拒绝不产生停用动作的成功审计记录；该拒绝之外的情形按 REQ-tenancy-054 生效。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenancy-056

系统必须允许成员管理员把邀请列表按状态收窄为未过期的待接受、已过期、已接受与已撤销之一；缺省列出全部状态。已过期是待接受邀请按有效期派生的视图，不改变其存储状态，也不从待接受邀请中删除它。

- **验收**：分别按每个取值读取，只得到对应状态的邀请；已过期的待接受邀请出现在已过期视图，不出现在未过期待接受视图；缺省读取包含全部状态；已过期的待接受邀请仍以待接受存储，但不能再被撤销；取值集合之外的筛选被拒绝为请求错误，而不是当作全部。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the administrator invites, governs and switches the organization`

### REQ-tenancy-057

系统必须在签发或重发邀请后向被邀请地址发送一封含接受链接的通知邮件；邮件写明邀请人的显示名，到期时间以易读的日期时间呈现并标注 UTC；签发结果报告投递结果，取值为已发送、失败或本部署未配置邮件。投递成功时签发结果不交出接受令牌；投递失败不得撤销邀请、不得使签发失败，接受链接仍在签发结果中一次性给出。通知邮件使用发起请求的语言。

- **验收**：配置了邮件投递的部署签发邀请后，被邀请地址收到含接受链接的通知邮件，邮件含邀请人显示名与标注 UTC 的到期时间，签发结果报告已发送且不含令牌；投递失败时签发仍成功，邀请存在，链接仍可接受，签发结果报告失败、给出链接并留下投递失败的审计记录；未配置邮件的部署签发成功、报告未配置并给出链接；以另一种请求语言签发时，邮件按该语言呈现。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an operator invites an address and the invitee joins the tenant`（覆盖未配置投递与应答带令牌；已发送与失败分支由后端用例覆盖）

### REQ-tenancy-058

系统必须允许成员管理员按邀请标识对一条未过期的待接受邀请重发：在同一条邀请上换一枚接受令牌并重新投递，邀请标识、地址与到期时间不变，旧令牌立即失效；重发结果按 REQ-tenancy-057 的规则交出或隐藏新的接受链接。已接受、已过期与已撤销的邀请不能重发，被拒绝为冲突。

- **验收**：对待接受邀请重发后，邀请标识不变，列表行数不变，到期时间不变，发送次数加一；旧令牌读取为不存在，新令牌读取为待接受，新链接可接受，打开旧链接时说明链接无效并提示收到过多个邀请链接时使用最新的那个。对已接受、已过期或已撤销的邀请重发得到冲突结果，邀请的令牌、发送次数与终态不变。重发的投递与链接交出规则与首次签发一致，计入同一地址的发送预算。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: an operator registers a tenant, invites its first member, and the member joins`（覆盖重发换令牌、不新增行、有效期不变、旧链接失效与新链接可接受；重发后角色不变由 `journey-tenant-admin.spec.ts` 的 `tenant-admin: the administrator invites, governs and switches the organization` 覆盖）

### REQ-tenancy-059

个人租户的对外名称必须等于账户的用户名，用户不得单独修改；个人租户的内部标识不得出现在界面中，也不得作为用户可查询的标识。

- **验收**：个人租户在地址中使用由用户名派生的名称，在账户菜单的组织行与组织子菜单中按 REQ-tenancy-050 以账户显示名指称；界面没有查看或修改内部标识的入口；用户修改用户名时被拒绝，名称随之保持不变。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-first-registration-to-personal-organization.spec.ts` `first-registration: a new visitor reaches a personal organization, and occupancy is refused`（覆盖账户菜单的组织行与组织子菜单以用户名指称个人组织，新账户的显示名就是用户名；地址中的名称与用户名修改被拒绝由后端用例覆盖）

### REQ-tenancy-060

每个业务组织必须有一个 owner；owner 默认为该组织的创建者，必须持有 tenant-admin。owner 对普通成员不可见，tenant-admin 可见。

- **验收**：创建业务组织后，owner 为创建者且持有 tenant-admin；普通成员看不到 owner，tenant-admin 能看到 owner。owner 以显示名与用户名指认，显示名重名时用户名足以区分；界面不显示账户标识或租户内部标识。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the owner reads the profile and saves its four descriptive fields`；`tenant-admin: a non-owner administrator reads the profile but sees no ownership controls`

### REQ-tenancy-061

业务组织的 owner 必须可以请求把所有权转给该组织的 active 成员，但所有权只有在目标确认之后才改变。目标尚未持有 tenant-admin 时，确认自动授予；确认只改变所有权，原 owner 仍是该组织的 active 成员并保留其全部角色绑定（含 tenant-admin），不被移除，其绑定不被清除。平台员工可以发起同一请求。目标是服务账户的情形见 REQ-service-account-031。

- **验收**：owner 发起请求后，owner 不变，目标没有新增绑定，目标收到站内通知并能在账户级入口看到待处理请求；目标确认后所有权改变，目标获得 tenant-admin；目标原本不是 tenant-admin 时自动获得；原 owner 仍是该组织的 active 成员，仍持有 tenant-admin 及其余全部角色绑定；请求者已不是所有者时确认得到冲突，所有权不变；目标拒绝或请求到期后所有权不变；转给非成员被拒绝；平台员工可以发起同一请求。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the owner hands the organization to an active member and stays an administrator`；`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: a transfer whose target stopped being an active member is refused with the conflict copy`；`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: the operator transfers a tenant owner through the member selector`（覆盖 owner 与平台员工发起、目标在通知中心收到通知并确认后所有者变为目标、目标获得 tenant-admin、原 owner 仍是成员并保留 tenant-admin、目标不再是 active 成员时发起被拒绝；确认前 owner 不变与目标无新增绑定未断言，请求者已不是所有者时的确认冲突、目标拒绝与请求到期不在这些用例内驱动）

### REQ-tenancy-066

同一业务组织在同一时刻最多只有一条待处理的所有权转移请求；已有待处理请求时再次发起必须被拒绝，且不得静默改换目标。

- **验收**：第一条请求待处理时再次发起得到冲突，待处理请求的目标不变；取消或到期后可以重新发起。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-067

被请求的目标成员必须能凭自己的身份看到、确认或拒绝待处理的所有权转移请求，而不需要组织资料读取权限，也不要求当前组织就是该组织。

- **验收**：目标在通知页的待处理转移请求一节看到请求，该节不要求当前组织就是该组织，也不依赖通知派发；确认后所有权改变；拒绝后所有权不变；非目标账户与不存在的请求得到相同的不存在结果；目标已不是 active 成员或账户已停用时确认被拒绝；请求者已不是所有者时确认被拒绝并报告冲突。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the owner hands the organization to an active member and stays an administrator`（覆盖目标在通知页的待处理转移请求一节看到请求并确认，确认后所有权改变；该节不依赖当前组织与通知派发、拒绝、非目标账户、目标不再是 active 成员或账户已停用、请求者已不是所有者的情形不在该用例内驱动）

### REQ-tenancy-068

当前 owner 或平台员工必须可以取消一条待处理的所有权转移请求；取消不改变所有权。

- **验收**：owner 取消成功，请求不再待处理；非当前 owner 取消被拒绝；平台员工可以取消；取消后的请求不能被确认。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-069

所有权转移请求必须在固定窗口后到期；到期后所有权不变，请求不能被确认。组织删除必须在同一事务里取消该组织的待处理请求。

- **验收**：窗口过后确认得到冲突或到期结果，所有权不变，待处理列表不再出现该请求；删除组织后其待处理请求不再出现且不能确认。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-070

系统必须在记录所有权转移请求后向目标账户发出站内通知；通知派发失败不得撤销请求，也不得阻止目标确认或拒绝。

- **验收**：owner 发起请求后，目标账户收到一条点名该组织与请求的站内通知；派发失败时请求仍待处理，目标仍能在通知页的待处理转移请求一节看到并处理它。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the owner hands the organization to an active member and stays an administrator`（覆盖发起后目标收到转移请求的站内通知并显示到期时间；通知点名该组织未断言，派发失败时请求仍可处理不在该用例内驱动）

### REQ-tenancy-062

只有业务组织的 owner 或平台员工可以删除该组织；删除必须经过明确的二次确认。

- **验收**：owner 可以删除自己的组织；平台员工可以删除任意业务组织；非 owner 的 tenant-admin 不能删除；删除需要输入组织名称确认。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the owner types the name, deletes the organization, and the name stays taken`；`tenant-admin: a non-owner administrator reads the profile but sees no ownership controls`（非 owner 的 tenant-admin 看不到删除入口）；`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: the operator deletes a tenant and its name cannot be reused`

### REQ-tenancy-063

账户是任何活跃业务组织的 owner 时，系统必须拒绝删除与停用该账户，直到所有权转移完成或组织被删除。

- **验收**：owner 账户删除被拒绝，提示先完成所有权转移或删除组织；owner 账户停用同样被拒绝；所有权转移完成后同一账户可以删除或停用；不属于任何业务组织 owner 的账户不受影响。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-064

业务组织删除必须采用标记删除；删除后组织不再提供服务，名称不得复用。业务不提供恢复入口，物理删除由后续合规处理。

- **验收**：删除后按该组织的名称发起请求得到与不存在相同的结果；重新创建相同名称被拒绝；界面没有恢复该组织的入口；数据在物理删除前保留。该组织的待接受邀请被撤销，其链接不能再被接受。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-tenant-admin.spec.ts` `tenant-admin: the owner types the name, deletes the organization, and the name stays taken`；`starters/demo/web/e2e/specs/journey-operator-onboards-tenant.spec.ts` `operator-onboards-tenant: the operator deletes a tenant and its name cannot be reused`（覆盖删除与名称不可复用；删除后按名称的请求与无恢复入口不在用例内驱动）

### REQ-tenancy-065

已验证邮箱的已登录用户必须可以自助创建业务组织，只需提供对外名称、显示名与可选描述；创建者成为该组织的 owner 与首任 tenant-admin；创建成功后当前组织切换到新组织。内部标识由系统生成，用户不填写也看不到。

- **验收**：邮箱已证明的账户在创建页提交未占用的名称、显示名与描述后，组织建立，创建者是 owner 且持有 tenant-admin，界面切到新组织；名称不合规、保留或已被占用时拒绝且不建组织；未证明邮箱的账户被拒绝；服务账户与代为操作会话被拒绝；同一账户超出活跃组织上限或创建频率上限时被拒绝。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-first-registration-to-personal-organization.spec.ts` `first-registration: a new visitor reaches a personal organization, and occupancy is refused`（覆盖创建、切换、落在资料页与落点确认，以及名称已被占用的拒绝；其余拒绝分支由后端用例覆盖）

### REQ-tenancy-071

成员被停用或移除时，系统必须撤销该账户在该租户下的待接受邀请。

- **验收**：一个持有待接受邀请的成员被停用或移除后，该邀请转为已撤销，其链接不能再被接受；已接受与已撤销的邀请不被改写；重复的成员关系变更事件不改变结果。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-072

系统不得向已是该租户成员的账户（活跃或停用）、服务账户签发邀请，也不得向系统租户签发邀请。

- **验收**：对一个已在该租户持有活跃成员关系的地址签发被拒绝；对一个成员关系已停用的地址签发同样被拒绝；对服务账户的地址与系统租户签发被拒绝；被拒绝的签发不产生邀请行与可接受的链接。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-073

系统必须对邀请的签发施加固定窗口的预算，按被邀请地址、发起账户与整个部署分别计数；任一预算耗尽时以限流结果拒绝签发。

- **验收**：连续签发超过单个地址、单个发起账户或整个部署的窗口上限时，后续签发得到 429 与重试时间，且不写邀请行；地址按规范化后的收件箱形态计数，同一收件箱的别名写法不能放大额度；没有调用者身份的宿主命令只受地址与部署两档约束。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-074

系统必须对邀请的接收探测施加固定窗口的预算，按令牌摘要与客户端地址分别计数；超限时以限流结果拒绝，且不透露令牌是否存在。

- **验收**：同一令牌或同一客户端在探测窗口内超过上限时，读取与接受都得到 429 与重试时间；无论令牌是否存在，超限的结果相同；计数后端不可读时得到 503，而不是放行。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-075

签发时给出的显式期限必须晚于当前时刻且不超过 90 天；超过 90 天的期限被拒绝，且不产生邀请。

- **验收**：以晚于当前时刻 89 天或正好 90 天的期限签发成功；以晚于当前时刻 90 天再加 1 分钟的期限签发被拒绝，且不产生邀请；以不晚于当前时刻的期限签发被拒绝，且不产生邀请。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-076

每条邀请的接受路径与撤销路径都必须写入对应时刻：接受写入接受时刻，管理员撤销、成员停用或移除、组织删除与接受失败结算造成的撤销都写入撤销时刻。

- **验收**：接受一条邀请后读得到它的接受时刻；管理员撤销、成员停用或移除、组织删除、接受失败结算造成的撤销都读得到撤销时刻；已接受与已撤销的邀请不被后续路径改写时刻。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-082

邀请必须记录发送次数与最近发送时刻：首次签发记一次发送，每次重发后发送次数加一并刷新最近发送时刻。

- **验收**：首次签发后读得到发送次数为一与最近发送时刻；每次重发后发送次数加一，最近发送时刻更新为本次发送的时刻；撤销与接受不改变发送次数与最近发送时刻。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-tenancy-078

受邀人打开邀请链接时必须能分辨这条邀请此刻是否仍可接受，以及当前账户是否已证明被邀请地址；两种分辨结果都必须在界面上呈现。

- **验收**：已登录账户打开一条仍可接受的邀请时，已证明被邀请地址的账户看到接受动作，未证明的账户看到证明步骤而没有接受动作；打开一条已过期、已撤销或已接受的邀请时，按 REQ-tenancy-013 呈现对应结果，不出现接受动作。证明步骤写明当前登录的账户并提供换一个账户，去验证被邀请地址是主要动作；账户已证明的某个地址与打码地址的可见部分相同时，界面说明这条邀请发往另一个地址。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-invitation-to-tenant.spec.ts` `invitation-to-tenant: an account that proves a different address cannot accept the invitation`（覆盖打开即显示证明步骤与未证明时没有接受动作）

