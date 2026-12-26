# notification.inbox

本[模块](../../../glossary.md)是站内信的收件箱存储与读取接口：投递流水线经它写站内信行，宿主也可以在自己的事务里经它写行，HTTP 接口只读行与标记已读。它拥有 `in_app_messages` 表、写行的去重、`notification.inbox.created` 事件与[变更日志](../../../glossary.md)（`pkg/changelog`）里的 `notification.inbox` 流，不拥有消息文本的渲染、渠道选择与实时推送。读职责清单前应持有的一句话心智模型是：收件箱是“收件人看得见什么”的那本账，写入有两个入口：`Write`，本能力之内调用它的只有投递流水线；`WriteTx`，宿主在自己的事务里调用它。

## 职责

本模块交付**站内信收件箱**：一个账户在应用内的消息行，以及它的列出、未读计数与标记已读。一条站内信由[投递流水线](design-notification-delivery.md)或没有账户与租户的宿主（见“依赖”一节）经 `Write` 写进来，或由宿主经 `inboxtx.Writer` 的 `WriteTx` 在宿主自己的事务里写进来（见“写行与去重键”），HTTP 接口把行读出来、把行标为已读，**不新建站内信行**。

列出消息与未读数两个只读 operation 导出给 MCP 服务器 `agent` 的工具（`http.ExportTool`）：agent 经这两个工具读取消息内容与未读数（[mcp](../design-mcp.md)、REQ-programmatic-access-006）。标记已读与全部标记已读两个写路由不导出。经工具调用时，租户由 mcp 从令牌的限定租户写进重放，调用方不能点名组织（REQ-programmatic-access-011）。

新写入的站内信同时是提供给服务器 `agent` 的一种 [MCP 事件](../../../glossary.md)：本模块声明 `notification.inbox.message_created`，并登记读取它的来源。agent 订阅之后收到新消息的内容，连接断开之后从上次的[事件位置](../../../glossary.md)续读（REQ-programmatic-access-016、REQ-programmatic-access-022）。来源经变更日志的适配器 `pkg/changelog/eventsource` 读 `notification.inbox` 流：每写一行，同一个事务向这个流追加一条记录，来源按记录的位置排出先后，再按记录读出那一行；该去读了，由变更日志在提交之后发出的唤醒信号提示。协议的应答、权限的核对与心跳归 mcp（[mcp](../design-mcp.md)）。

行是租户作用域的：租户取自上下文，收件人是某个账户。`read_at` 是从空到一个时刻的单向变化，此后不再改写，首读时间戳因而稳定。写入口按去重键幂等，同一个去重键只落一行；标记已读由谓词给出，匹配的是“尚未标记”这个条件，与消息是否过期无关。过期的行在宿主配置的宽限期之后由本模块清除（见“清除过期消息”）。

本模块的实现子包 `pkg/notification/inbox` 登记模块 `notification.inbox`，排他交付功能 `notification.Inbox`（功能标识写作 `(*notification.Inbox)(nil)`）与 `inboxtx.Writer`（`(*inboxtx.Writer)(nil)`）。根包 `pkg/notification` 是接口包，声明 `Inbox` 接口、它的输入输出类型与消息视图，不登记模块；在调用方事务里写行的接口单列在接口包 `pkg/notification/inboxtx`（[ADR-notification-inbox-transactional-write](../../../adr/adr-notification-inbox-transactional-write.md)）。

### 非职责

- **不投递、不渲染。** 站内信是“给自己人发消息”的一个渠道；写这一行的标题与正文由投递流水线按收件人的语言渲染好之后交进来，时间参数在其中是标记而不是时刻，收件箱只存不改。渲染、渠道选择与出站投递属于[投递流水线](design-notification-delivery.md)。
- **不维护到客户端的连接。** 把“刚写入一行”推给浏览器是[推送模块](design-notification-stream.md)的事，把 MCP 事件送给 agent 是 [mcp](../design-mcp.md) 的事；本模块只写行、读行、发一条总线事件，并为 MCP 事件的订阅从事件位置之后读出新行。
- **不判定谁能读谁的收件箱。** 本模块不声明权限点，路由不带自有权限闸。谁可以读某个收件人的收件箱由宿主侧的授权决定（[ADR-notification-scope](../../../adr/adr-notification-scope.md)）。
- **不校验通知类型。** 一个 `type_key` 是不是已声明的类型，由[偏好与分类法](design-notification-preferences.md)这个消费点校验；本模块收下它并原样存下，不对照分类法。
- **不接收非用户收件人。** 站内信的一行有一个账户收件人；外部联系人的同意台账刻意后置（[ADR-notification-scope](../../../adr/adr-notification-scope.md)），因此没有生产者写到 `external` 类的收件人。
- **不做已读以外的改写。** HTTP 接口只改 `read_at` 一列；行一旦写入，其余列不再变化。行只在过期满宽限期之后由本模块的清除删去。

## 外部接口契约

### 登记单元与名字

| 包 | 模块名 | 交付 | 排他 |
|---|---|---|---|
| `pkg/notification` | 不登记 | `Inbox` 接口、消息视图与它的输入输出类型、本模块用到的哨兵 | — |
| `pkg/notification/inboxtx` | 不登记 | `Writer` 接口与它的三个哨兵 | — |
| `pkg/notification/inbox` | `notification.inbox` | `Inbox` 功能（`(*notification.Inbox)(nil)`）与 `Writer` 功能（`(*inboxtx.Writer)(nil)`） | 都排他 |

配置命名空间取模块名 `notification.inbox`。构造期依赖：必需 `(*db.Database)(nil)`、`(*tenant.Catalog)(nil)`；可选 `(*event.Bus)(nil)`、`(*log.Logger)(nil)`、`(*http.Router)(nil)`、`(*i18n.Localizer)(nil)`、`(*events.Registry)(nil)`、`(*changelog.Log)(nil)`、`(*outbox.Outbox)(nil)`。取用写作 `core.Resolve[notification.Inbox](reg)` 与 `core.Resolve[inboxtx.Writer](reg)`，依赖声明写作 `core.Requirement{Token: (*notification.Inbox)(nil)}` 与 `core.Requirement{Token: (*inboxtx.Writer)(nil)}`。

**端名清单 `notification.inbox.endpoints` 在路由能力在场时必填。** `Init` 见到 `(*http.Router)(nil)` 在场而这一项为空即启动失败，以完整路径 `notification.inbox.endpoints` 点名这一项；`(*http.Router)(nil)` 缺席时本模块不挂路由，这一项不被读取，空清单合法。

**MCP 事件登记接口在场时，变更日志也必须在场。** 事件来源建在变更日志的流上，`Init` 见到 `(*events.Registry)(nil)` 在场而 `(*changelog.Log)(nil)` 缺席即启动失败，点名缺席的 `(*changelog.Log)(nil)`。两者都缺席或只有变更日志在场时启动照常；没有变更日志时写入不追加记录，这样写下的行不作为 MCP 事件送出。本模块在 `Resources` 里声明变更日志的流 `notification.inbox`（`changelog.Stream`，不设保留期），流名常量是 `ChangeStream`。

**清除由两项配置控制。** `notification.inbox.purge-after` 是行过期之后再保留多久才被清除，缺省 0，即不清除；`notification.inbox.purge-interval` 是两轮清除之间的间隔，缺省 1 小时。两项都是时长，取启动时的快照，改动要重启。`purge-after` 为负，或 `purge-interval` 不大于 0 时，`Prepare` 以 `ErrInvalidConfig` 终止启动，以完整路径点名那一项；`purge-interval` 在不清除时同样校验。

**本模块声明静态[特性](../../../glossary.md) `notification.inbox`。** 描述符的 `Resources` 带 `feature.Spec{Name: "notification.inbox"}`；这个特性在场，表示本进程挂出“路由”一节的收件箱路由（[feature](../design-feature.md)）。路由能力在场时端名清单必填，所以模块进入启用集、进程有路由器时这组路由无条件挂出，声明为静态特性符合架构不变量 18（[architecture](../../architecture.md#架构不变量)）。

### 交付的功能

```go
type ListQuery struct {
    Group  string // 空即全部组
    Limit  int
    Offset int
}
type MessagePage struct {
    Items []Message
    Total int
}
type Inbox interface {
    Write(ctx context.Context, recipient string, m Message, dedupeKey string) (Message, error)
    List(ctx context.Context, recipient string, q ListQuery) (MessagePage, error)
    UnreadCount(ctx context.Context, recipient string) (int, error)
    MarkRead(ctx context.Context, recipient, messageID string) error
    ReadAll(ctx context.Context, recipient string) (int, error)
}
```

```go
// 接口包 pkg/notification/inboxtx，由 notification.inbox 排他交付。
type Writer interface {
    WriteTx(tx *gorm.DB, recipient string, m notification.Message, dedupeKey string) (notification.Message, error)
}
```

`Inbox` 的每个方法都作用在上下文里的租户与一个**显式传参**的收件人上（投递是无请求路径，它自己知道收件人；路由从身份解析出收件人再传进来）；约束的主体是每个交付 `Inbox` 的实现：

- **租户取自上下文，不从入参取。** 收件人由方法参数给出，行的租户列由模型内嵌的 `tenant.Model` 落下、语句的过滤由名册模块的插件完成；上下文无租户时受约束模型的语句拒绝执行。
- **`Write` 按去重键幂等。** 同一个 `dedupeKey` 只落一行；重复调用返回既有行的视图而**不新建、不发事件**。空 `dedupeKey` 或空 `recipient` 是调用方缺陷，`Write` 以 `ErrInvalidRequest` 拒绝，不写任何行。
- **`Write` 受租户作用域约束。** 收件人是账户标识，不代表授权；写给别的租户的账户由租户作用域挡下，不落行。本模块只要求收件人非空，不核对它是不是认证模块登记过的账户：路由与 MCP 事件以请求身份的生效账户作收件人，这个账户也可以是宿主自己的校验后端交出的（见依赖一节没有账户与租户的宿主）。
- **`MarkRead` 命中已读行时不写库。** 一个能被本收件人看见、已经标记过的 `messageID` 是一次成功的空操作；`read_at` 只从空到一个时刻，首读时间戳不被覆盖。
- **`MarkRead` 对看不见的 `messageID` 答同一个 `ErrMessageNotFound`。** 未知 id、属于他人、属于他租户一律相同，不区分、不泄露存在性。
- **`ReadAll` 只匹配尚未标记的行**，返回本次标记的行数；目标态与现状相同不写库，重复调用返回 0 且成功。
- **`Write` 按 `Message.ExpiresAt` 落下过期时刻。** 为空即不过期。不晚于写入时刻的值（按毫秒比较）是调用方缺陷，`Write` 以 `ErrInvalidRequest` 拒绝，不写任何行。过期时刻的检查先于去重：带着不晚于写入时刻的过期时刻重复写入，同样以 `ErrInvalidRequest` 拒绝；其余情形下，去重键命中既有行时返回既有行的视图，过期时刻也是既有行的。
- **`WriteTx` 在调用方的事务里写行。** 行写在 `tx` 自己的会话上、`tx` 的上下文下，随调用方的语句一同提交或回滚，不另取连接，也不提交；租户取自 `tx` 的上下文。去重、空收件人与空去重键的处置与 `Write` 相同，同一个去重键在一个事务里写第二次时读回第一次写的行。
- **`WriteTx` 在发出语句之前拒绝三种情形，什么都不写。** `tx` 不在事务中（句柄本身、事务之外派生的会话、语句或上下文为空的事务）以 `inboxtx.ErrNoTransaction` 拒绝，不出自交付句柄的连接池以 `inboxtx.ErrOtherDatabase` 拒绝，判据与 `txqueue.Queue.EnqueueTx` 相同；装配有事件总线而没有发件箱时以 `inboxtx.ErrNoOutbox` 拒绝，不写下一行却不发它的事件（REQ-notifications-013）。
- **`WriteTx` 的事件随调用方的提交发出。** 新落一行时，`notification.inbox.created` 经 `outbox.Outbox.Stage` 暂存在同一个事务里，调用方提交之后由发件箱发布，回滚则不发；命中既有行时不暂存。装配里没有事件总线时与 `Write` 一样不发事件。
- **`WriteTx` 的语句出错之后，调用方回滚自己的事务。** PostgreSQL 上一条出错的语句已经中止了调用方的事务；`WriteTx` 把错误外传，不尝试恢复。

### 哨兵错误

| 哨兵 | 定义处 | 含义 |
|---|---|---|
| `ErrMessageNotFound` | `pkg/notification` | 收件箱点名了本收件人看不见的消息：未知 id、他人、他租户一律相同 |
| `ErrInvalidRequest` | `pkg/notification` | 请求结构不可读：空收件人、空去重键、分页越界 |
| `ErrNoTransaction` | `pkg/notification/inboxtx` | `WriteTx` 的会话不在事务中 |
| `ErrOtherDatabase` | `pkg/notification/inboxtx` | `WriteTx` 的事务不出自交付句柄的连接池 |
| `ErrNoOutbox` | `pkg/notification/inboxtx` | 装配有事件总线而没有发件箱，`WriteTx` 无从随提交发出事件 |

调用方以 `errors.Is` 判别，包裹一律用 `%w`。本能力其余的哨兵（`ErrUnknownType`、`ErrUnknownChannel`、`ErrNotUnsubscribable`、`ErrParamsNotAllowed`、`ErrInvalidConfig`）由根包定义、由别的模块使用，不在本模块的路由上出现。

### 路由

基路径 `/api/v1/notifications`，本模块在 `Init` 里把路由挂在入口模块的登记接口上，端取自配置项 `notification.inbox.endpoints` 点名的那些端，路径取 gin（[REF-gin](../../../references.md)）写法。每条路由点名一个路径参数 `:message_id` 或不分页参数，**不带自有权限闸**：路由本身的访问控制由宿主侧的授权决定。下表是路由的全集（封闭集），列出方法、路径与成功应答。

| 方法 路径 | 成功应答 |
|---|---|
| `GET /api/v1/notifications/messages` | 200，`{"messages": [Message...], "total": N}` |
| `GET /api/v1/notifications/messages/unread-count` | 200，`{"unread": N}` |
| `POST /api/v1/notifications/messages/read-all` | 200，`{"read_count": N}` |
| `POST /api/v1/notifications/messages/:message_id/read` | 204，无正文 |

路由的响应体里，`Message` 视图逐字段从根包的 `Message` 构造：`id`、`type_key`、`group`、`title`、`body`、`params`、`link`、`read_at`、`created_at`；`read_at` 为 `null` 表示未读，契约声明它可空，`created_at` 恒有值；时间按带 `Z` 的 UTC ISO 8601 写出（[ADR-api-time-format](../../../adr/adr-api-time-format.md)）。

### MCP 事件 `notification.inbox.message_created`

描述符的 `Resources` 带这种 [MCP 事件](../../../glossary.md)的声明（`events.Type`），`Init` 经 `(*events.Registry)(nil)` 登记它的来源；登记接口缺席时不登记，本模块的其他功能不受影响。声明与来源要遵守的约定见 [mcp](../design-mcp.md) 的接口包 `pkg/mcp/events`。

| 项 | 取值 |
|---|---|
| 提供它的 MCP 服务器 | `agent`，与本模块导出的工具相同 |
| [把关接口](../../../glossary.md) | `notification.inbox.listMessages` |
| 订阅参数 | `group`，可选，与把关接口的同名参数含义相同：不给或为空即全部分组 |
| 内容 | 路由给出的 `Message` 视图，不含 `read_at`；消息不带参数时 `params` 为 `null` |
| 标识 | 消息的 `id`，重送时不变 |
| 时间 | 写这条消息时追加的变更日志记录的时刻，取自数据库的时钟 |
| 范围 | 订阅者的账户在令牌[限定租户](../../../glossary.md)里的收件箱；账户是请求身份的生效账户，代为操作期间为被代为操作的账户 |

已标记已读的消息照样送出，已过期的不送。写这条消息的事务提交之后，它即可送出（见“从事件位置读取新消息”）。把关接口的路径不带租户段，租户解析选 `path` 取法时 mcp 不提供这种事件。

### 对外接口

- `Inbox` 的方法集，`ListQuery`、`MessagePage` 与根包的 `Message` 视图的字段名，以及哨兵 `ErrMessageNotFound`、`ErrInvalidRequest`，是本模块对调用方的接口。加方法、改签名或改字段名对取用 `Inbox` 的调用方是不兼容变更。`inboxtx.Writer` 的方法与哨兵 `ErrNoTransaction`、`ErrOtherDatabase`、`ErrNoOutbox` 同样是对调用方的接口。
- **宿主可见的接口**：模块名 `notification.inbox`，配置键 `notification.inbox.endpoints`、`notification.inbox.purge-after` 与 `notification.inbox.purge-interval`，路由的路径，事件类型名常量 `EventInboxCreated`（`"notification.inbox.created"`）与它的载荷字段，变更日志的流名常量 `ChangeStream`（`"notification.inbox"`）与流里记录的 `Kind`、`Key`、`Tenant`、`Data` 的取值，以及 `Problem.Type` 前缀 `urn:speed:notification:` 及其下的码（`bad-request`、`message-not-found`）。改动它们是宿主可见的破坏性变更。
- 特性名 `notification.inbox`。前端经生成的特性名类型引用它，改名或撤去是宿主可见的破坏性变更。
- 导出给 MCP 服务器 `agent` 的只读工具声明（`notification.inbox.listMessages`、`notification.inbox.getUnreadCount`，写在片段里的 `x-speed-mcp`）是宿主可见的接口；两个写路由不导出。导出这两个工具要求租户解析选 `header` 或 `subdomain` 取法：收件箱路径不带租户段，`path` 取法下 mcp 在 `Start` 去掉这两个工具并写一行 Warn。
- MCP 事件 `notification.inbox.message_created` 的名字、订阅参数与内容的字段名是宿主与客户端可见的接口。内容可以增加字段，删去、改名或改类型的变更另起一个事件名。事件位置的写法不对客户端承诺。写法改变时新版本不认旧写法：客户端交回旧写法的事件位置，按认不出的事件位置处置（见“从事件位置读取新消息”），订阅照常成立并得到有遗漏的标记。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/core` | 登记描述符、交付功能 |
| `pkg/config` | 声明输入项 |
| `pkg/db` | `in_app_messages` 表与迁移集；交付句柄 |
| `pkg/tenant` | 租户作用域：模型内嵌 `tenant.Model`，语句过滤由名册模块的插件完成；构造期声明 `(*tenant.Catalog)(nil)`，MCP 事件的每次读取经它的 `Enter` 进入订阅所属的租户；清除过期消息经 `tenant.CrossTenant` 在调用点标明跨租户 |
| `pkg/http` | 可选：把自己挂到入口模块的登记接口上 |
| `pkg/event` | 可选：发布 `notification.inbox.created` |
| `pkg/mcp/events` | 声明 MCP 事件；可选：取用 `events.Registry` 登记来源。这个接口包只依赖标准库，MCP 的 Go SDK 不进入本模块的依赖闭包 |
| `pkg/notification/inboxtx` | 在调用方事务里写行的接口与它的哨兵，由本模块交付 |
| `pkg/changelog` | 声明变更日志的流 `notification.inbox`；可选：取用 `changelog.Log`，每写一行在同一个事务里追加一条记录；MCP 事件的来源读这个流 |
| `pkg/changelog/eventsource` | 把 `notification.inbox` 流做成 MCP 事件的来源：事件位置、有遗漏的标记、时间下限与唤醒由它实现，按租户与收件人筛选由本模块给出 |
| `pkg/event/outbox` | 可选：取用 `outbox.Outbox`，`WriteTx` 经它把 `notification.inbox.created` 暂存在调用方的事务里 |
| `pkg/authn` | 从请求上下文取调用方身份，作为读与标记已读的收件人 |
| `pkg/feature` 根包 | 声明静态特性（`feature.Spec`）；根包只依赖标准库 |
| `pkg/log` | 可选：记诊断 |
| `pkg/i18n` | 可选：`i18n.Localizer` 按请求的协商语言渲染本模块写出的 `Problem` 的标题与正文；缺席时用本模块内嵌的英文文案 |

**`pkg/authn` 是上下文存取，不是构造期依赖。** 路由读调用方身份经 `pkg/authn` 的包级存取函数（`FromContext`），身份是请求上下文里的一个值、不来自任何模块实例，因此本模块不把它声明为 `core.Requirement`。方向满足架构不变量：本模块 import 认证根包，认证不认识本模块。

**本模块不 import 投递、偏好与推送模块。** 本能力之内，投递流水线是写入口的唯一调用方，它单向依赖本模块交付的 `Inbox`；本模块不认识投递的 `Dispatcher`、偏好或 Hub。

**没有账户与租户的宿主照样经名册装配，不改本模块的任何接口。** 名册仍是必需依赖，行不脱离租户（[ADR-tenant-scoping](../../../adr/adr-tenant-scoping.md)）。一个没有账户体系、用自己的键认出调用方的宿主，例如只监听回环地址、按每次启动生成的会话键认出会话的本机服务，按下面的做法使用写入、读取与 MCP 事件：

- 宿主在名册上登记唯一的一个租户，做法见 [tenant](../tenant/design-tenant.md) 的对宿主的要求。
- 宿主交付一个校验后端（`authn.Verifier`，见 [authn](../authn/design-authn.md)），以自定义的 `Authorization` scheme 认领会话键：客户端发 `Authorization: <scheme> <会话键>`。认证只认 `Authorization` 与 cookie 两种载体，任意自定义请求头读不到。后端在 `Accepts.Accounts` 声明账户前缀，通过时交出的账户是这个前缀加会话的标识，限定租户是那一个租户。账户标识是 1 到 64 字节的 `[A-Za-z0-9._-]`，会写进每一行的 `recipient_user_id` 列、`notification.inbox.created` 的载荷与变更日志里 `notification.inbox` 流的记录，因此取会话的标识，不取会话键本身。
- 收件人就是这个账户字符串：路由与 MCP 事件按它读，宿主写入时按它点名收件人。
- 挂收件箱路由的端由解析模块守护，取法选 `header`。MCP 事件的把关接口与导出的两个工具经重放到达这个端，mcp 把限定租户的名字写进重放请求的那个请求头；`path` 取法下 mcp 不提供这种事件，也去掉这两个工具（见 MCP 事件一节与对外接口）。客户端直接调用路由时自己带上这个请求头。
- 装配了 mcp 的宿主同时装配变更日志模块 `changelog.db`。mcp 交付 MCP 事件登记接口，事件来源建在变更日志的 `notification.inbox` 流上，登记接口在场而变更日志缺席时启动失败（见登记单元与名字），只用导出的工具、不订阅事件的宿主也是如此。写这条消息的事务提交之后，它即可作为 MCP 事件送出（见“从事件位置读取新消息”）。
- 没有请求的写入，例如宿主后台流程发出的消息，先经名册的 `Enter` 进入那个租户，再在它返回的上下文下调 `Write`。要让消息与宿主自己的写入同成同败时，在这个上下文上开事务，在事务里调 `WriteTx`（规则见交付的功能）。去重键由宿主自己算，要带上租户的标识，因为 `dedupe_key` 的唯一索引不分租户（见核心数据结构）。

## UML 图

写入口 `Write` 的一条路径：一行站内信从投递流水线进来，落库并提交之后才发事件；装配有变更日志时，插入与追加日志记录在同一个短事务里，图中合为插入一步。图看不出的约束是：行先提交、事件后发，事件发失败不回滚那一行；总线的缺席只让事件不发，行照常落库，使用方回读那一行（见[推送模块](design-notification-stream.md)）。

```mermaid
sequenceDiagram
    participant P as 投递流水线
    participant I as 收件箱
    participant D as 交付的库
    participant B as 事件总线
    P->>I: Write（一行渲染好的站内信）
    I->>D: 按去重键插入 in_app_messages
    D-->>I: 提交
    I->>B: Publish notification.inbox.created（提交之后）
    I-->>P: 返回该行的消息视图
```

下图是本模块交付 `Inbox` 的结构：一个功能接口、一份消息视图与查询的类型。图上看不出的是：`inboxStore` 还实现接口包 `pkg/notification/inboxtx` 的 `Writer`（见“交付的功能”），`Inbox` 与 `Writer` 都由它排他交付，一个进程里各恰好一个实现；`Message` 是读写共用的视图，`Write` 与 `WriteTx` 按它落行、返回它。

```mermaid
classDiagram
    class Inbox {
        <<interface>>
        +Write(recipient, m, dedupeKey) Message
        +List(recipient, q) MessagePage
        +UnreadCount(recipient) int
        +MarkRead(recipient, messageID)
        +ReadAll(recipient) int
    }
    class Message
    class ListQuery
    class MessagePage
    class inboxStore
    inboxStore ..|> Inbox
    Inbox ..> Message
    Inbox ..> ListQuery
    Inbox ..> MessagePage
```

## 核心数据结构

**站内信表 `in_app_messages`**，一行一条站内信，租户作用域（内嵌 `tenant.Model`，租户列名为约定列 `tenant_id`）。时刻按 UTC 保存；`params` 以 JSON 持有，本模块不解释它的内容。

| 列 | 含义 |
|---|---|
| `id` | 主键，应用生成的 UUID |
| `tenant_id` | 租户列，由内嵌的 `tenant.Model` 提供 |
| `recipient_user_id` | 收件账户标识 |
| `type_key` | 通知类型键，形如 `<模块>.<实体>.<动作>` |
| `group` | 分组，供按组过滤 |
| `title`、`body` | 已按收件人的语言渲染的标题与正文；时间参数是标记，不是时刻 |
| `params` | 已按类型白名单过滤的参数，JSON；时间参数是 RFC 3339 字符串 |
| `link` | 可选的跳转目标 |
| `dedupe_key` | 去重键，非空 |
| `expires_at` | 过期时刻，空即不过期 |
| `read_at` | 首读时刻，空即未读 |
| `created_at`、`updated_at` | 写入与更新时间 |

索引：`dedupe_key` 唯一（去重键已经含租户，因而一个全局唯一索引即可）；`(tenant_id, recipient_user_id, created_at)` 供收件人维度的倒序列出；`expires_at` 上只含非空值的部分索引供清除挑出过期满宽限期的行。MCP 事件的读取不经这几个索引：它按位置读变更日志里的记录，再按主键 `id` 读出属于订阅者的那一行（见“从事件位置读取新消息”）。

**消息视图 `Message`** 是投出去的行，只含调用方需要读的字段，不含 `tenant_id`、`recipient_user_id`、`dedupe_key`、`updated_at` 这些记账列。`ExpiresAt` 是写入方给出的过期时刻，`Write` 按它落 `expires_at`，`Write` 与 `List` 返回的视图带上它；路由的响应体与 MCP 事件的内容不含过期时刻。

## 核心算法与流程

### 走查

初始状态：收件箱表里没有收件人 `u1` 的任何行。

1. 投递流水线调 `Write(ctx, "u1", m, "K")`。收件箱在自己的短事务里插入一行，`dedupe_key` 为 `K`，`read_at` 为空，并在同一个事务里向变更日志的 `notification.inbox` 流追加一条记录；提交之后发布 `notification.inbox.created`。持久状态：表里一行，事件的载荷带这一行的 `message_id`、`tenant_id`、`recipient_user_id` 与 `type_key`。
2. 同一个 `K` 再次调用 `Write`。插入撞上 `dedupe_key` 的唯一索引，`Write` 读回既有行并返回它的视图，不新建行、不发事件。持久状态不变。
3. `POST /messages/:message_id/read` 命中这一行：`read_at` 从空写成一个时刻，答 204。再发一次：语句匹配 0 行，再取一次本收件人范围内的 id，存在即返回成功、不写库，首读时间戳不变。
4. `POST /messages/read-all` 只匹配 `read_at IS NULL` 的行；这一次匹配 0 行，答 `{read_count: 0}` 且成功。持久状态不变。
5. 行的 `expires_at` 到期之后，它不再出现在 `GET /messages` 的列表里、也不再计入未读数，但在清除之前它的 `read_at` 仍可被标记。配置了 `notification.inbox.purge-after` 时，过期满这段宽限期的行由清除删去，此后点名它的标记答 404。
6. 装配里没有事件总线，或事件发布失败时，那次写入的行照样在表里；推送拿不到提示，收件人回读那一行。
7. 宿主在自己的事务里调 `WriteTx(tx, "u1", m, "K2")`，之后回滚。行、日志记录与暂存的事件一起消失，持久状态不变。同一个 `K2` 在另一个事务里写入并提交之后，行与日志记录才出现，事件经发件箱发布。

### 路由的判定顺序

这些路由共享一段前缀，之后各自分开。前缀：从请求上下文取调用方身份（`pkg/authn` `FromContext`）；没有身份即 401：本模块不设权限闸，身份是用来确定读谁的收件箱的，缺了它无从服务。租户由解析层在中间件里写进上下文，路由不再判定租户。

| 路由 | 判定顺序 | 应答码 |
|---|---|---|
| `GET /messages` | 取身份（缺即 401）→ 解析 `group`（可选）、`limit`、`offset`：`limit` 缺省或 0 取 50，`<0` 或 `>200` 即 400，`offset<0` 即 400 → `List` | 200；参数越界 400 |
| `GET /messages/unread-count` | 取身份（缺即 401）→ `UnreadCount` | 200 |
| `POST /messages/read-all` | 取身份（缺即 401）→ `ReadAll` | 200 |
| `POST /messages/:message_id/read` | 取身份（缺即 401）→ `MarkRead(messageID)`：命中即 204，未命中即 404 | 204；404 |

**越界是整页拒绝，不静默截断。** `limit` 超过上限或 `offset` 为负时，路由答 400 而不取一个被夹住的值；一个越界的请求要么按原样答错，要么整页缺失，本模块取按原样答错这一条。

**`GET /messages` 的排序固定**：`created_at DESC, id DESC`。`created_at` 相同的两行按 `id` 倒序，翻页在并发写入下因而稳定：同一时刻写入多行时，一个 `id` 已经排定，不会在两次翻页之间跳序。

### 写行与去重键

**写行的入口是 `Write` 与 `WriteTx`，本能力之内调用 `Write` 的只有投递流水线，`WriteTx` 由宿主在自己的事务里调用**（[ADR-notification-delivery](../../../adr/adr-notification-delivery.md)）；没有账户与租户的宿主直接调用 `Write` 的做法见依赖一节。路由不调用 `Write`；HTTP 接口只读行与改 `read_at`。

`Write` 在交付的库上开一个短事务插入一行，按 `dedupe_key` 幂等：插入命中唯一索引即返回既有行的视图，不新建、不追加日志记录、不发事件。新落一行时，同一个事务在变更日志里追加一条记录，作为事务的最后一条语句（见“从事件位置读取新消息”）；装配里没有变更日志时只有那一次插入。去重键由投递流水线按逐渠道的公式算出（`idempotency_key = hex(sha256(canonicalJSON{tenant, type_key, recipient_class, user_id, channel, locale, occurrence_id, params}))`，站内信渠道的取值固定为 `in_app`），本模块收下这个键，不重算它（[ADR-notification-delivery](../../../adr/adr-notification-delivery.md)）。

**行先提交、事件后发。** `Write` 先把行插入并在自己的事务里提交，提交成功之后才发布 `notification.inbox.created`。本模块是这条事件的唯一发布方：写这一行的是 `Write`，发事件的也是它，调用它的[投递流水线](design-notification-delivery.md)不发布。装配里有总线时事件照发，发布失败不回滚那一行、也不向调用方报错；装配里没有总线时事件不发，行照常落库。这一条使“一次送不到任何人的通告什么都不丢”：使用方回读那一行即可，事件只决定它多快得到提示（[ADR-notification-stream](../../../adr/adr-notification-stream.md)）。

**事件载荷是封闭集**：`{message_id, tenant_id, recipient_user_id, type_key}`。事件的类型名常量 `EventInboxCreated` 由本模块在自己的包里声明；事件的标识由 `event.NewID` 赋予，发布方不预设它。审计动作不在此列：本模块不发审计事件，谁审计由宿主在配置里点名。

**流里的记录与事件载荷同形。** 每写一行追加的记录：`Kind` 是 `notification.inbox.created`，`Key` 是消息的 `id`，`Tenant` 是行的租户，`Data` 是上面的事件载荷。记录与行在同一个事务里提交，命中既有行时不追加。

**在调用方的事务里写行经 `WriteTx`**（[ADR-notification-inbox-transactional-write](../../../adr/adr-notification-inbox-transactional-write.md)）。宿主要让一条站内信与自己的写入同成同败时，取用 `inboxtx.Writer`，在自己的事务里调 `WriteTx`。它与 `Write` 做同样的插入、同样按去重键收敛、同样追加日志记录，差别只在三处：语句发在 `tx` 的会话上，不另取连接，也不提交；租户取自 `tx` 的上下文；新落一行时 `notification.inbox.created` 经发件箱暂存，调用方提交之后才发布。

**`WriteTx` 不渲染、不查偏好、不记投递账。** 它写的是调用方交进来的成品消息，与投递流水线写进来的行在表里没有区别；类型的渠道偏好只在派发时生效。要让通知按偏好走各渠道的宿主仍用 `Dispatcher.Dispatch`，派发不加入调用方的事务（见 [notification.delivery](design-notification-delivery.md) 的非职责）。

### 标记已读的谓词

**`ReadAll` 的幂等由谓词给出。** 它的语句是 `UPDATE in_app_messages SET read_at = <现在> WHERE <本收件人> AND read_at IS NULL`；谓词匹配的是“尚未标记”这个条件。重复调用匹配 0 行、返回 `read_count` 为 0 且成功。标记不以消息是否过期、是否已从列表隐藏为条件：一条已过期的行在清除之前照旧可被标为已读；清除之后行已不在，`MarkRead` 答 `ErrMessageNotFound`，`ReadAll` 也不再计入它。

**`MarkRead` 命中已读行时不写库。** 语句是 `UPDATE ... SET read_at = <现在> WHERE <本收件人> AND id = ? AND read_at IS NULL`。匹配到一行即成功；匹配 0 行时再取一次本收件人范围内的 `id`：存在即命中的是已读行，返回成功而不写库、保留首读时间戳；不存在即 `ErrMessageNotFound`，路由答 404。未命中（未知 id、他人、他租户）在语句层面就被收成一个“看不见”，不作区分。

### 列出与计数

**`List` 与 `UnreadCount` 排除已过期的行**，与未读计数同一条判据：`expires_at IS NULL OR expires_at > <现在>`。过期的行不再出现在列表里，也不再计入未读数，但在清除之前它们的 `read_at` 可以被标记（见标记已读的谓词）。`List` 的过滤参数只有 `group` 一个：为空即不按组过滤，非空即只取该组的行；`Offset` 与 `Limit` 铺到 `LIMIT ? OFFSET ?`。

### 清除过期消息

**过期满宽限期的行由本模块删除**（[ADR-notification-inbox-expiry](../../../adr/adr-notification-inbox-expiry.md)）。宽限期取配置项 `notification.inbox.purge-after`：为 0 时不清除，过期的行留在表里，只是不再可见；大于 0 时，删去 `expires_at` 不为空且不晚于“现在减去宽限期”的行。没有过期时刻的行永不清除。

**每个副本各自清除。** `notification.inbox.purge-after` 大于 0 时，本模块在 `Start` 里起一个后台循环：立即清除一轮，此后每隔 `notification.inbox.purge-interval` 再清除一轮。一轮由若干条删除语句组成，每条至多删 1000 行、各自提交；一条删不满 1000 行即本轮结束，一轮至多执行 100 条，剩下的行留给下一轮。语句经交付的句柄执行，上下文在调用点以 `tenant.CrossTenant` 标明跨租户，一轮清除覆盖全部租户。`purge-after` 为 0 时不起循环。

**失败留到下一轮。** 一条语句失败时写一条警告日志，本轮到此为止，下一轮再试；清除的失败不影响读写，也不终止进程。`Stop` 取消正在进行的那一轮并等循环退出；等到 `Stop` 的上下文结束仍未退出时写一条警告，不再等待。停止之后才失败的语句只记调试日志。

**清除之后。** 被删的行不再能被标记：`MarkRead` 答 `ErrMessageNotFound`，`ReadAll` 不再计入它。MCP 事件的读取不受影响，见下一节。

### 从事件位置读取新消息

**[事件位置](../../../glossary.md)是变更日志里的位置。** 每写一行，写它的事务在变更日志的 `notification.inbox` 流里追加一条记录（见“写行与去重键”）。MCP 事件的来源由变更日志的适配器 `pkg/changelog/eventsource` 建在这个流上（见 [changelog](../changelog/design-changelog.md) 的适配器一节，[ADR-changelog-event-source](../../../adr/adr-changelog-event-source.md)）：事件位置写作记录位置的十进制数，不带符号与前导零，`0` 是收件箱的起点。位置在一个流里严格递增，并按提交的先后可见：读到位置 n 之后，不会再出现位置不大于 n 的记录。几个副本同时写入，或调用方的事务开得再久，先提交的消息都排在前面，按位置读取因此不会漏掉一条，也不必等待。这个流不设保留期，事件位置因此不会过期；一行不在了只是它不再送出，其后的位置照常可读。

**事件位置、有遗漏的标记、时间下限与分页由适配器按 mcp 的约定实现。** 认不出的事件位置，包括旧写法 `<毫秒数>:<id>`，以及大于这个流当前最大位置的事件位置（例如库从备份恢复之后），都从收件箱的起点重新读起，并标记有遗漏；时间下限按记录追加的时刻判断。

**按租户与收件人筛选由本模块自己做。** 适配器不替来源筛选。订阅打开时，本模块记下订阅者的账户、限定租户与分组参数，对读出的每条记录依次判断：

1. `Kind` 不是 `notification.inbox.created`、`Tenant` 不是订阅的限定租户，或 `Data` 里的 `recipient_user_id` 不是订阅者的账户时，不送出。
2. 否则进入订阅所属的租户，按记录的 `Key` 读出那一行；行已经不在、分组不符或已经过期时，不送出。
3. 余下的记录送出：标识是消息的 `id`，内容是路由给出的 `Message` 视图，时间是记录追加的时刻。

不送出的记录只推进事件位置，因此只检查一次。

**一次读取的代价随事件位置之后整个流的记录数增长，不只是本收件人的。** 全平台的收件箱写入都在这一个流里，适配器每次向变更日志读一页记录，本模块逐条筛掉别的租户与收件人的；读到的记录全被筛掉时，同一次读取至多向变更日志读 10 页。只有属于本收件人的记录才多一条按主键读行的语句。

**从现在开始的订阅**取这个流当前最大的位置作为事件位置；此后提交的消息都排在它之后，一条不漏。

**读取的时机。** 适配器交出变更日志对这个流的唤醒信号：写行的事务提交之后，PostgreSQL 上每个副本都收到，SQLite 上写入所在的进程收到；`changelog.db` 还按轮询间隔检查，补上丢失的信号（见 [changelog.db](../changelog/design-changelog-db.md) 的唤醒）。收件箱的每次写入都唤醒本副本上全部打开的订阅，各自读一次再筛选。信号丢失时，订阅最迟在 `changelog.db` 的下一次轮询或 mcp 的下一次心跳读到。

## 错误与失败语义

| 情形 | 表现 |
|---|---|
| 请求上下文没有身份 | 401；本模块不设权限闸，身份用来确定收件人 |
| `GET /messages` 的 `limit<0`、`limit>200` 或 `offset<0` | 400，`Problem.Type` 为 `urn:speed:notification:bad-request`，整页拒绝 |
| `POST /messages/:message_id/read` 点名未知 id、他人或他租户的行 | 404，`Problem.Type` 为 `urn:speed:notification:message-not-found`，一律相同 |
| `Write` 的 `dedupeKey` 或 `recipient` 为空 | 调用方缺陷，`Write` 返回 `ErrInvalidRequest`，不写行 |
| 路由能力在场而 `notification.inbox.endpoints` 为空 | 终止启动，以完整路径点名这一项 |
| 装配里没有总线 | `Write` 与 `WriteTx` 不发布事件，行照常落库，不报错 |
| `WriteTx` 的 `tx` 不在事务中，或不出自交付句柄的连接池 | 以 `inboxtx.ErrNoTransaction` 或 `inboxtx.ErrOtherDatabase` 拒绝，不发语句、不写行 |
| 装配有事件总线而没有发件箱时调用 `WriteTx` | 以 `inboxtx.ErrNoOutbox` 拒绝，不发语句、不写行 |
| `WriteTx` 的语句出错 | 错误外传；PostgreSQL 上调用方的事务已经中止，调用方回滚它 |
| 装配有 MCP 事件登记接口而没有变更日志 | `Init` 终止启动，点名缺席的 `(*changelog.Log)(nil)` |
| 发布事件失败 | 事件不发，行已经在表里；写一条警告日志，行不被回滚 |
| `List`、`UnreadCount`、`MarkRead`、`ReadAll` 撞上数据库故障 | 语句本身的错误外传，路由答 503，不带 `Problem.Type`，成因只进日志 |
| 变更日志的唤醒信号丢失，或 PostgreSQL 上的监听连接断开 | 打开的 MCP 事件订阅晚一些收到消息，最迟在 `changelog.db` 的下一次轮询或 mcp 的下一次心跳 |
| 读取 MCP 事件时撞上数据库故障 | 读取返回错误，事件位置不前进，mcp 稍后重试 |
| 订阅期间限定租户停用或删除 | 读取返回错误，不再给出消息；mcp 在下一次把关时结束订阅 |
| 客户端给出认不出的事件位置 | 不算错误，按“从事件位置读取新消息”重新读起，并标记有遗漏 |
| 清除的一条删除语句失败 | 写一条警告日志，本轮到此为止，下一轮再试；读写不受影响 |
| `notification.inbox.purge-after` 为负，或 `notification.inbox.purge-interval` 不大于 0 | 终止启动，以完整路径点名那一项 |
| 标记一条已被清除的消息 | 与未知 id 相同：`MarkRead` 答 `ErrMessageNotFound`，路由答 404 |

**本模块不重试、不降级。** 一次写落库即完成，本副本不因事件发不出去而重发；一条读失败即那次请求失败，不由本模块排队补发。

## 并发与事务边界

- **写入口可被多个协程并发调用。** 同一个去重键的两次并发插入由唯一索引裁定：一行落库，另一次命中索引、返回既有行，不产生两行、不产生两条事件。先到的插入还在一个未结束的事务里时，后到的一次等它结束：提交了即命中索引，回滚了即落下自己的一行。
- **写在自己的事务里提交，发布在其外。** `Write` 的插入与日志记录的追加在一个短事务里完成并提交，随后在事务之外发布事件；事件发布不持有任何连接或事务。`WriteTx` 不开事务、不提交，它的语句属于调用方的事务，事件经发件箱在调用方提交之后发布。
- **追加日志记录使收件箱的写入串行提交。** PostgreSQL 上一次追加持有这个流的计数行锁直到事务结束，所有收件箱写入因此一个接一个提交：调用方在 `WriteTx` 之后把事务开得越久，其余写入（包括投递流水线的 `Write`）等得越久，调用方因此在事务的最后、提交之前调用 `WriteTx`。SQLite 本来只有一个写者。两个事务各写两行、交叉命中对方的去重键时，PostgreSQL 会判出死锁并中止其中一个，被中止的一方按自己的重试处置。
- **标记已读是条件写。** `ReadAll` 的两次并发调用各自只匹配当时的未读行，后到的一次匹配 0 行；`MarkRead` 的并发调用最多一次改写 `read_at`，其余命中已读行而不写库。
- **读与计数是只读语句**，不取写锁。SQLite 文件库上它们与持有写锁的事务之间的等待，按 [db](../design-db.md) 的并发与事务边界处置。
- **MCP 事件的读取不占用长连接。** 适配器每次向变更日志读取都在交付句柄上开一个只读事务，读完即结束；本模块再为属于订阅者的记录各发一条只读语句读行，这时适配器不持有连接，连接池只有一条连接时也不互等。先取得变更日志的唤醒信号再读取，两者之间提交的消息不会漏掉。
- **本模块不开跨语句的长事务。** 每个方法是一次语句或一次短事务；没有跨请求保留的连接。`WriteTx` 的语句在调用方的事务里，那个事务开多久由调用方决定。
- **每个副本各自清除，不加协调。** 每条删除语句各自提交，至多删 1000 行；几个副本同时清除时删到的是同一批行，后到的删除匹配 0 行。清除与 `MarkRead` 并发时，先完成的一方决定结果：删除在先，标记匹配 0 行、再取也取不到，答 `ErrMessageNotFound`。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 功能接口、消息视图与查询类型 | 已实现 | `pkg/notification/notification.go` `Message`、`ListQuery`、`MessagePage`、`Inbox`；`pkg/notification/inbox/views.go` `messageView`、`messageViewOf` |
| 模块描述符与迁移集 | 已实现 | `pkg/notification/inbox/inbox.go` `Module`、`ModuleName`、`migrationsFS`；`pkg/notification/inbox/migrations` |
| 写入口与去重键幂等 | 已实现 | `pkg/notification/inbox/store.go` `Write`、`byDedupeKey` |
| 在调用方事务里写行与变更日志的追加 | 已实现 | `pkg/notification/inboxtx/inboxtx.go` `Writer`；`pkg/notification/inbox/store.go` `WriteTx`；`pkg/notification/inbox/inbox.go` `ChangeStream` |
| 路由与判定顺序 | 已实现 | `pkg/notification/inbox/routes.go` `routes`、`mount`；`pkg/notification/inbox/handlers.go` `caller`、`handleList`、`handleUnreadCount`、`handleReadAll`、`handleMessageRead` |
| 事件发布 | 已实现 | `pkg/notification/inbox/inbox.go` `EventInboxCreated`、`Created`；`pkg/notification/inbox/store.go` `publishCreated` |
| 列出、计数与标记已读 | 已实现 | `pkg/notification/inbox/store.go` `List`、`UnreadCount`、`MarkRead`、`ReadAll` |
| operation 声明与 OpenAPI（[REF-openapi](../../../references.md)）片段生成 | 已实现 | `pkg/notification/inbox/operations.go`；`pkg/notification/inbox/openapi_generated_test.go`；片段 `pkg/notification/inbox/openapi/inbox.json` |
| 静态特性 `notification.inbox` 的 `feature.Spec` 声明 | 已实现 | `pkg/notification/inbox/inbox.go` `Module`；`pkg/notification/inbox/feature_test.go` `TestTheModuleDeclaresTheInboxFeature` |
| 只读 operation 导出为 MCP 工具（服务器 `agent`） | 已实现 | `pkg/notification/inbox/operations.go` `listMessagesOperation`、`unreadCountOperation`；`pkg/notification/inbox/openapi/inbox.json` |
| MCP 事件 `notification.inbox.message_created` 的声明、来源、读取与唤醒 | 已实现 | `pkg/notification/inbox/events.go` `messageCreatedType`、`messageEventSource`；`pkg/changelog/eventsource/eventsource.go` `New` |
| 消息的过期时刻与过期消息的清除 | 已实现 | `pkg/notification/inbox/store.go` `Write`；`pkg/notification/inbox/purge.go`；`pkg/notification/inbox/config.go`；`pkg/notification/inbox/migrations` |
