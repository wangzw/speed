# credential.admin

本[模块](../../../glossary.md)是 [credential](design-credential.md) 的管理面：给租户管理员管理租户级凭据、给成员管理自己的凭据的 HTTP 路由。它拥有这些路由、它们的权限判定、对外的凭据视图、写入之前的审计与给凭据主人的通知，不拥有凭据的记录、投放计划与续期；它经 `credential.Credentials` 与 `credential.Authorizer` 做每一件事。读职责清单前应持有的一句话心智模型是：一条路由管哪些凭据由它所在的组决定，租户组只见租户级凭据，自助组只见调用者自己的凭据，秘密只能写入、任何路由都不交回。

## 职责

- **挂出租户组的路由。** 列举、查看、建立、修改、替换、停用、启用、删除租户级凭据，查看它被哪些使用者使用，为它发起、完成与取消用户授权。每条路由在路径点名的租户的域里判定权限。
- **挂出自助组的路由。** 成员在当前租户里对自己的用户级凭据做同样的动作，另可改变它能否在本人不在场时使用。这些路由不要求权限，只要求调用者是这个租户的成员、是一个用户账户。
- **声明权限。** 以 `authz.PermissionSpec` 声明 `credential.read` 与 `credential.manage`，并标为治理权限。
- **把凭据渲染成不含秘密的视图。** 秘密字段只出现在请求里。
- **在每次写入之前落审计。** 审计写不进时不执行动作。
- **把失效与临期告知凭据的主人。** 订阅 `credential.manager` 发布的失效与临期事件，经通知模块给主人发一条通知（REQ-credential-063、REQ-credential-064）。

### 非职责

- **不保管凭据，不续期，不交出取值。** 谁用哪份凭据由使用它的代码经 `credential.Uses` 决定，本模块没有交出秘密的路由，也没有与执行环境有关的路由。
- **不提供平台域的路由。** 平台运营者经本模块看不到任何租户的凭据；代为操作一位成员时除外，那时他看到的是该成员看得到的。
- **不让任何人看到别人的用户级凭据。** 租户管理员也不能列举或查看成员的用户级凭据。
- **不承接第三方的授权回调。** 提供方把浏览器带回的地址是宿主前端的一个页面，由它调用本模块的完成路由。
- **不导出 MCP 工具。** 写路由的请求体带秘密。
- **不提供界面。**

## 外部接口契约

### 登记

| 包 | 模块名 | 交付 | 表态 |
|---|---|---|---|
| `pkg/credential/admin` | `credential.admin` | 无 | 恒为启用 |

模块名、配置的命名空间与 OpenAPI 的分组取同一取值。描述符的资源里有：`speedhttp.Spec` 与 `speedhttp.Operations`，OpenAPI 片段，`authz.PermissionSpec` 与 `authz.TranslationSpec`，`audit.Vocabulary`，`notification.TypeSpec`，静态特性 `credential.admin`，配置的声明，以及 zh-CN 与 en-US 的消息目录。本模块没有迁移集。前端据特性决定是否显示凭据的管理入口。

### 路由

租户组的基路径是 `/api/v1/tenants/:tenant/credentials`，作用域 `ScopeTenants`。自助组的基路径是 `/api/v1/credentials`，空作用域：它管的是调用者自己的东西，路径不带租户，租户由所挂的端的租户解析层给出，先例是 [notification.inbox](../notification/design-notification-inbox.md)。下表是路由的全集，相对路径对租户组与自助组相同：

| 方法与相对路径 | 动作 | 租户组的权限 | 自助组 |
|---|---|---|---|
| `GET /` | 列举 | `credential.read` | 调用者自己的 |
| `GET /kinds` | 列出可用的种类与提供方 | `credential.read` | 允许 |
| `GET /:id` | 查看 | `credential.read` | 调用者自己的 |
| `GET /:id/holders` | 列出正在使用它的各使用者：种类与标识 | `credential.read` | 调用者自己的 |
| `POST /` | 建立 | `credential.manage` | 归调用者 |
| `PUT /:id/secret` | 替换原件 | `credential.manage` | 调用者自己的 |
| `PATCH /:id` | 改名字与说明；自助组另可改变可否在本人不在场时使用 | `credential.manage` | 调用者自己的 |
| `POST /:id/disable` | 停用 | `credential.manage` | 调用者自己的 |
| `POST /:id/enable` | 启用 | `credential.manage` | 调用者自己的 |
| `DELETE /:id` | 删除；查询串 `force=true` 时在有使用者的情形下仍然删除 | `credential.manage` | 调用者自己的 |
| `POST /authorizations` | 发起用户授权 | `credential.manage` | 归调用者 |
| `POST /authorizations/complete` | 以回调带回的 `state` 与 `code` 完成授权码流程 | `credential.manage` | 发起者本人 |
| `POST /authorizations/:auth/poll` | 向提供方问一次设备码流程是否完成 | `credential.manage` | 发起者本人 |
| `GET /authorizations/:auth` | 查看一次授权的状态，不问提供方 | `credential.read` | 发起者本人 |
| `DELETE /authorizations/:auth` | 取消进行中的授权 | `credential.manage` | 发起者本人 |

`:auth` 是授权会话的标识，不是秘密；`state` 与 `code` 只出现在请求体里，不进路径与查询串：入口模块的访问日志记路径。除 `GET` 之外的路由都是写路由，`POST /authorizations/:auth/poll` 也在内：它会落下一份凭据。

租户组的路由只作用于租户级凭据，自助组的路由只作用于归调用者的用户级凭据。`:id`、请求体里重新授权的 `credential`、`:auth` 所指的授权，所指的对象不在该组的范围之内时答 404，与不存在的相同。`:tenant` 取平台域时租户组答不带正文的 404。

### 访问控制

**判定在 handler 内做出。** 管理路由经 `authz.Gate` 在中间件的声明表里登记为开放，handler 先读调用者的身份，再按所在的组判定，次序固定：

1. 请求没有身份答 401。
2. 自助组：调用者不是一个用户账户答 403 `user-required`，判据是认证方式里有服务密钥或工作负载，或账户出自口令表。调用者不是路径所解析出的租户的成员答 404：以 `authn.Memberships.Membership` 核对，成员关系被暂停的同样答 404。持有租户访问权的平台运营者过得了准入层而不是成员，他建的凭据会被核心的定期核对删掉，因此在这里拦下；代为操作一位成员的运营者以那位成员的身份核对。
3. 自助组：调用者处于代为操作而这条路由是写路由，答 403，类取 authn 的 `urn:speed:authn:impersonation-restricted`。这个类现在只在 authn 的内部包里，本模块依赖 authn 的根包把它导出为 `authn.ImpersonationRestrictedProblemType`。
4. 写路由读发起者的注册验证状态，尚未验证答 403，类取 `authn.ContactRequiredProblemType`，读不出答 503；服务账户豁免。
5. 租户组：经 `guard.Guard.RequirePermissionIn` 在 `authz.Domain(租户)` 询问本条路由的权限，不足时由 guard 写出它自己的拒绝。自助组不询问 guard。
6. 请求点名的凭据与授权会话，核对它在该组的范围之内。
7. 写路由解析正文、检查格式、落审计，再调 `credential.Credentials` 或 `credential.Authorizer`；读路由直接调用并应答。

**自助组不要求权限，要求成员资格。** 普通成员没有内建的授权，而一个成员管理自己的凭据不涉及别人的东西。准入层挡住与这个租户无关的调用者，本模块再核对成员关系；启动时对 `endpoints` 里的每个端核对：它由租户解析层守护，并由准入层守护（`authn.ScopeGuard.Covers`）。任何一项不成立即启动失败：没有准入层的端上，任何登录的用户都能在任意租户里建凭据。路径不带租户，租户解析须取自请求头或子域名，取自路径的端挂不了自助组。

**代为操作。** 用户级凭据代表账户持有人本人在第三方的身份，自助组的写路由因此在代为操作期间一律拒绝，读路由照常：代为操作的运营者看得到被代为操作的成员自己看得到的凭据描述。租户组的写路由不授予任何人登录或成员资格，按 [authn 的代为操作](../authn/design-authn-impersonation.md)的判据照常判定，留下的改动由审计事后发现。

**权限的声明。** `credential.read` 与 `credential.manage` 列在 `PermissionSpec.Permissions` 与 `TenantGoverned` 里，分组为凭据；`credential.manage` 标为高危：持有它的账户可以替换租户级凭据，这个租户里用到它的每个使用者随之换成新的凭据。翻译行的资源是 `credential`，动作是 `read` 与 `manage`。本模块不给任何角色授予 `credential.read` 与 `credential.manage`（[authz](../design-authz.md) 的“对宿主的要求”）。个人租户的内建管理员不持有这两条权限，个人租户里只用自助组。

**登记者。** 建立与发起授权时，本模块把调用者的生效账户填为登记它的账户；代为操作期间在租户组登记的，填的是被代为操作的账户，实际的操作者在审计行里。

### 视图

字段名用小写加下划线，时刻是带 `Z` 的 UTC ISO 8601，没有值的交 `null`。

凭据的视图：

| 字段 | 含义 |
|---|---|
| `id`、`name`、`description` | 标识、名字、说明 |
| `owner` | `tenant` 或 `user` |
| `kind`、`form`、`provider` | 种类；`value`、`directory` 或 `signing`；授权所用的提供方 |
| `state` | `empty`、`valid`、`invalid` |
| `invalid_reason` | 失效的归类原因 |
| `unavailable` | 不可交出的原因：`disabled`、`account-disabled`、`membership-suspended`、`kind-missing`、`provider-missing` |
| `account` | 种类读出的第三方账号 |
| `expires_at` | 原件的截止时刻 |
| `unattended` | 可否在本人不在场时使用；租户级凭据恒为 `true` |
| `version` | 原件的版本 |
| `created_by`、`created_at`、`updated_at` | 登记它的账户，建立与最近一次修改的时刻 |
| `renewed_at`、`last_error` | 最近一次续期或刷新成功的时刻，最近一次失败的归类原因 |

建立的请求体带 `name`、`description`、`kind`、`fields`（字段名到取值的映射，目录型种类不带）与自助组的 `unattended`；替换的请求体只带 `fields`；修改的请求体带 `name`、`description` 与自助组的 `unattended` 之中要改的各项。`fields` 的取值不出现在任何应答、日志与审计明细里。授权专用的种类不能经建立与替换的路由写入。

发起授权的请求体带 `provider`、`flow`（`code` 或 `device`）、`name`、`description`、`scopes`，以及重新授权时的 `credential`；应答带授权会话的标识、到期时刻，以及授权码流程的 `url` 与 `state`，或设备码流程的 `user_code`、`verification_url` 与轮询的间隔。完成的请求体带 `state` 与 `code`。查看与轮询的应答带 `status`（`pending`、`completed`、`failed`）与完成后的凭据视图；已完成的授权在会话到期之前再查仍交回同样的结果。发起的应答在 `status` 之外带会话的 `id` 与 `expires_at`，授权码流程另带 `url` 与 `state`，设备码流程另带 `user_code`、`verification_url` 与轮询间隔 `interval`（整数秒）。完成的应答只带 `status` 与凭据视图。授权失败时，查看的应答带 `reason`，完成与轮询的 409 应答在详情里写失败的归类原因；用户在授权页拒绝时，回调页以空的 `code` 调用完成路由，会话以 `denied` 失败。

`GET /kinds` 交回启用的种类与配置里声明的提供方的名字 `providers`。每个种类带 `name`、存放形态 `form`、可否经建立的路由登记 `creatable`、字段是否不限 `free_form`、登记时要给的字段 `inputs`，以及登记时可以另给的字段 `optional_inputs`，后者让前端知道一个种类还能带哪些可选字段，例如 `ssh-key` 的 `passphrase`。

### 审计动作

每条写路由对应一个审计动作，以 `audit.Vocabulary` 声明：

| 动作 | 路由 |
|---|---|
| `credential.admin.credential.create` | `POST /` |
| `credential.admin.credential.replace` | `PUT /:id/secret` |
| `credential.admin.credential.update` | `PATCH /:id` |
| `credential.admin.credential.disable` | `POST /:id/disable` |
| `credential.admin.credential.enable` | `POST /:id/enable` |
| `credential.admin.credential.delete` | `DELETE /:id` |
| `credential.admin.authorization.begin` | `POST /authorizations` |
| `credential.admin.authorization.complete` | `POST /authorizations/complete`、`POST /authorizations/:auth/poll` |
| `credential.admin.authorization.cancel` | `DELETE /authorizations/:auth` |

明细的键是封闭集：凭据标识、授权会话的标识、种类、归属的类别、提供方的名字、授权的流程、是否强制删除。明细不含字段的取值、授权的 `state` 与 `code`。建立凭据与发起新建凭据的授权时，本模块先生成凭据的标识，写进审计行，再经 `Spec.ID` 与 `AuthRequest.NewID` 交给 `credential.manager`：审计行在动作之前写，写的时候已经有标识（REQ-credential-047）。轮询每一次都写一行，尚未完成的记为失败。

### 给主人的通知

本模块以 `notification.TypeSpec` 声明下列通知类型，缺省的渠道是站内信，可以退订，并订阅对应的事件：

| 通知类型 | 事件 | 参数 |
|---|---|---|
| `credential.admin.credential.invalidated` | `credential.credential.invalidated` | 凭据的名字、失效的归类原因 |
| `credential.admin.credential.expiring` | `credential.credential.expiring` | 凭据的名字、截止时刻 |

收件人是凭据的主人：用户级凭据是它所归的用户，租户级凭据是登记它的账户。登记它的账户为空，或经 `authn.Memberships` 查得它已不是这个租户的成员时不发；此时没有人收到这份凭据的通知。订阅的处理经 `tenant.Catalog.Enter` 进入事件所属的租户，语言经 `i18n.Resolver.LocaleFor` 取收件人的偏好，派发的 `OccurrenceID` 取事件的标识：事件总线可以把同一个事件投给每个副本，通知模块据它只派发一次。通知的参数不含秘密。装配里没有通知模块、事件总线、租户目录或 i18n 引擎时本模块不订阅这些事件；派发失败只记 `Error`。投递所用的上下文因取消而结束时（事件总线 `Stop` 的宽限期耗尽时即是），派发失败，以及进不去租户、读不出凭据、读不出登记者的成员关系时写的日志，都只记调试日志；判据与分发层处理订阅者错误的相同，只看这个上下文（见 [design-event](../event/design-event.md#投递承诺的下界)）。

### 宿主可见的接口

- **模块名**：`credential.admin`。
- **配置**：`endpoints`，要挂路由的端名清单，必填，不收通配。启动时的核对见“访问控制”。
- **权限**：`credential.read`、`credential.manage`。
- **通知类型**：`credential.admin.credential.invalidated`、`credential.admin.credential.expiring`。
- **特性**：`credential.admin`。
- **应答里的错误类**：`urn:speed:credential:<码>`，码见“错误与失败语义”；注册未验证与代为操作受限取 authn 的错误类。
- **重定向地址**：`credential.manager` 的每个提供方配置里的重定向地址指向宿主前端的页面，该页面取回调的 `state` 与 `code`，调用发起授权的那个组的完成路由。

### 对外接口

路由的方法与路径、请求与应答的字段、错误类的码、权限码、审计动作的名字、通知类型的名字、特性的名字，是与前端及宿主之间的接口。本包处于早期阶段，接口不做稳定性承诺（[ADR-no-stability-promise](../../../adr/adr-no-stability-promise.md)）。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/credential` | 必需的 `Credentials` 与 `Authorizer` |
| `pkg/http` | 在 `Init` 取用路由器挂载路由；声明 `Spec` 与 `Operations`；取用 `TenantAdminRouteGuard`，租户组的每条路由经它包一层，使路径里的租户与解析出的租户一致并拒绝平台域，装配里没有它时拒绝挂载 |
| `pkg/authz` | 声明权限与翻译行；必需的 `guard.Guard`；在 `Init` 取用 `authz.Gate` 把路由登记为开放 |
| `pkg/authn` | 读调用者的身份；必需的 `authn.SignupVerification` 与 `authn.ScopeGuard`；必需的 `authn.Memberships`，自助组核对调用者是成员，发通知之前核对登记者仍是成员 |
| `pkg/tenant` | 读请求上下文里的租户；必需的 `tenant.EndpointTenancy`，使租户解析模块的 `Init` 在先并据它核对各端；`tenant.Catalog`，订阅的处理经它进入租户 |
| `pkg/audit` | 必需的 `audit.Audit`；声明审计词汇 |
| `pkg/feature` | 声明特性 |
| `pkg/notification` | 可选的 `notification.Dispatcher`；声明通知类型 |
| `pkg/event` | 可选，订阅失效与临期的事件 |
| `pkg/i18n` | 权限说明、审计动作标题与通知文案的消息目录，zh-CN 与 en-US；可选的 `i18n.Resolver`，取收件人的语言；可选的 `i18n.Localizer`，把失效原因译成收件人语言的短语 |
| `pkg/log` | 可选，记诊断 |

`pkg/credential` 的根包与 `credential.manager` 不 import 本模块及它的这些依赖。

## UML 图

一次自助组的建立请求。图里看不出的约束：审计行写在动作之前、动作的事务之外；`credential.manager` 的事务由它自己开。

```mermaid
sequenceDiagram
    participant U as 成员
    participant A as credential.admin
    participant D as audit
    participant C as credential.Credentials
    U->>A: POST /api/v1/credentials
    A->>A: 读身份，判用户账户与代为操作
    A->>A: 读注册验证状态
    A->>A: 解析正文，检查格式，生成凭据标识
    A->>D: Record(credential.admin.credential.create，带标识)
    D-->>A: 已写入
    A->>C: Create(Spec，带标识，Owner 与 CreatedBy 为调用者)
    C-->>A: Credential
    A-->>U: 201，不含秘密的视图
```

## 核心数据结构

本模块没有自己的表。它读写的凭据与授权会话都在 [credential](design-credential.md) 的表里，审计行在审计模块的表里。

## 核心算法与流程

### 走查

成员甲在租户 T 里授权一个提供方：

| 步骤 | 请求 | 之后的持久状态 |
|---|---|---|
| 1 | `POST /api/v1/credentials/authorizations`，`flow` 为 `code` | 审计行一条，带预生成的凭据标识；`credential.manager` 的授权会话一行，归甲 |
| 2 | 甲在提供方的页面上同意，浏览器回到宿主前端的页面 | 无变化 |
| 3 | 前端调 `POST /api/v1/credentials/authorizations/complete`，正文带 `state` 与 `code` | 审计行一条；授权会话置为已完成；凭据一行，标识是预生成的那个，归甲，`state` 为 `valid` |
| 4 | 前端重复第 3 步 | 审计行一条；无别的变化，应答是同一份凭据 |
| 5 | 租户管理员调 `GET /api/v1/tenants/T/credentials` | 无变化；应答里没有甲的这份凭据 |

### 范围的核对

一个组能触及的对象由归属决定：租户组是归属为租户的，自助组是归属为调用者这个用户的。核对覆盖请求里点名对象的每一处：

- 路径里的 `:id`：先 `Get`，归属不在范围之内答 404。
- 重新授权的请求体里的 `credential`：同样先 `Get` 再核对。自助组的调用者因此不能把自己的授权写进租户级的凭据或别人的凭据。`credential.manager` 的 `Begin` 与完成另各核对一次。
- 路径里的 `:auth`：经 `Authorizer.Session` 读出会话，核对它未过期、归属在范围之内。
- 完成路由的 `state`：本模块把该组的归属交给 `Complete`，它在向提供方换取令牌之前核对会话的归属，不符答 `ErrNotFound`，本模块答 404。会话的归属在发起时就定了：一个组里发起的授权在另一个组里完成不了，一位成员发起的授权也不能由另一位成员带着自己的 `code` 来完成。

## 错误与失败语义

应答是 RFC 9457 的问题详情（[REF-rfc9457](../../../references.md)）。本模块自己的错误类取 `urn:speed:credential:<码>`。

| 情形 | 状态 | 类 |
|---|---|---|
| 没有身份 | 401 | 无 |
| 权限不足 | 403 | 由 guard 写出 |
| 自助组的调用者不是用户账户 | 403 | `urn:speed:credential:user-required` |
| 自助组的调用者不是这个租户的成员 | 404 | `urn:speed:credential:not-found` |
| 取消一个正被另一次调用完成的授权会话（`ErrPending`） | 409 | `urn:speed:credential:authorization-busy` |
| 完成或轮询一个已经失败的授权会话（`ErrAuthFailed`） | 409 | `urn:speed:credential:authorization-failed`，原因在详情里 |
| 代为操作期间调用自助组的写路由 | 403 | `authn.ImpersonationRestrictedProblemType` |
| 发起者的注册尚未验证 | 403 | `authn.ContactRequiredProblemType` |
| 凭据或授权会话不存在、已过期、不在该组的范围之内 | 404 | `urn:speed:credential:not-found` |
| 请求体不合格式，种类不可用，字段与种类不符，提供方没有声明，种类不能经这条路由写入 | 400 | `urn:speed:credential:invalid` |
| 提供方的地址是没有被允许的内网地址 | 502 | `urn:speed:credential:address-not-allowed` |
| 同一归属之内名字重复 | 409 | `urn:speed:credential:name-taken` |
| 给出的标识仍被凭据、待回收行或取用行引用（`ErrIDTaken`） | 409 | `urn:speed:credential:id-taken` |
| 删除还有使用者在用的凭据而没有要求强制 | 409 | `urn:speed:credential:in-use` |
| 凭据数已到上限 | 409 | `urn:speed:credential:quota-exceeded` |
| 重新授权得到的是另一个账号，或账号读不出 | 409 | `urn:speed:credential:account-changed` |
| 设备码授权尚未完成 | 200，`status` 为 `pending` | 无 |
| 第三方不可达或暂时拒绝 | 502 | `urn:speed:credential:upstream` |
| 装配里没有这次调用所需的功能 | 501 | `urn:speed:credential:unsupported` |
| 审计写不进，或读注册验证状态失败 | 503 | 无 |

`credential.Credentials` 或 `credential.Authorizer` 拒绝一次已经落了审计的写入时，本模块再尽力写一行结果为失败的审计，它自己的失败只记 `Error`，不改变应答。

## 并发与事务边界

本模块不开事务。审计行在动作之前写入，与动作不在同一个事务里：审计行写下而动作失败时留下一条允许行与一条失败行，以动作标识关联。同一份凭据上并发的替换，后到的生效，各有自己的审计行。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 租户组的路由 | 已实现 | `pkg/credential/admin/routes.go` `routes`、`mount`、`declareOpen`；`pkg/credential/admin/operations.go` `tenantSpec`、`tenantOperations`；`pkg/credential/admin/handlers.go` `listCredentials`、`listKinds`、`showCredential`、`listHolders`、`createCredential`、`replaceCredential`、`updateCredential`、`switchCredential`、`deleteCredential`；`pkg/credential/admin/handlers_auth.go` `beginAuthorization`、`completeAuthorization`、`pollAuthorization`、`showAuthorization`、`cancelAuthorization`；`pkg/credential/admin/pipeline.go` `guardRoute`、`guardCredentialRoute`；`pkg/credential/admin/scope.go` `ownerInScope`、`groupOwner`；`pkg/credential/admin/errors.go`；`pkg/credential/admin/config.go` `schema` |
| 自助组的路由 | 已实现 | `pkg/credential/admin/routes.go` `routes`、`mount`、`declareOpen`；`pkg/credential/admin/operations.go` `selfSpec`、`selfOperations`；处理函数与访问管道同租户组，`pkg/credential/admin/pipeline.go` `requireMember`、`requireVerifiedActor` |
| 权限、审计词汇与特性的声明 | 已实现 | `pkg/credential/admin/permissions.go` `PermissionRead`、`PermissionManage`、`permissionSpec`、`translationSpec`；`pkg/credential/admin/audit.go` `vocabulary`；`pkg/credential/admin/messages.go` `messageCatalog`；`pkg/credential/admin/admin.go` `Module`、`ModuleName` |
| 给主人的通知 | 已实现 | `pkg/credential/admin/notifications.go` `NotificationInvalidated`、`NotificationExpiring`、`invalidatedSpec`、`expiringSpec`；`pkg/credential/admin/subscriptions.go` `subscribeNotifications`、`onInvalidated`、`onExpiring` |
