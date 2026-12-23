# notification.inbox

本[模块](../../../glossary.md)是站内信的收件箱存储与读取接口：它是投递流水线写站内信行的唯一下游，HTTP 接口只读行与标记已读。它拥有 `in_app_messages` 表、写行的去重与 `notification.inbox.created` 事件，不拥有消息文本的渲染、渠道选择与实时推送。读职责清单前应持有的一句话心智模型是：收件箱是“收件人看得见什么”的那本账，写入只有投递流水线一个来源。

## 职责

本模块交付**站内信收件箱**：一个账户在应用内的消息行，以及它的列出、未读计数与标记已读。一条站内信由[投递流水线](design-notification-delivery.md)写进来（本模块的写入口是它唯一的下游写入口），HTTP 接口把行读出来、把行标为已读，**不新建站内信行**。

列出消息与未读数两个只读 operation 导出给 MCP 服务器 `agent` 的工具（`http.ExportTool`）：agent 经这两个工具读取消息内容与未读数（[mcp](../design-mcp.md)、REQ-programmatic-access-006）。标记已读与全部标记已读两个写路由不导出。经工具调用时，租户由 mcp 从令牌的限定租户写进重放，调用方不能点名组织（REQ-programmatic-access-011）。

新写入的站内信同时是提供给服务器 `agent` 的一种 [MCP 事件](../../../glossary.md)：本模块声明 `notification.inbox.message_created`，并登记读取它的来源。agent 订阅之后收到新消息的内容，连接断开之后从上次的[事件位置](../../../glossary.md)续读（REQ-programmatic-access-016、REQ-programmatic-access-022）。来源直接读 `in_app_messages` 表，总线事件 `notification.inbox.created` 只用来得知该去读表了。协议的应答、权限的核对与心跳归 mcp（[mcp](../design-mcp.md)）。

行是租户作用域的：租户取自上下文，收件人是某个账户。`read_at` 是从空到一个时刻的单向变化，此后不再改写，首读时间戳因而稳定。写入口按去重键幂等，同一个去重键只落一行；标记已读由谓词给出，匹配的是“尚未标记”这个条件，与消息是否过期无关。过期的行在宿主配置的宽限期之后由本模块清除（见“清除过期消息”）。

本模块的实现子包 `pkg/notification/inbox` 登记模块 `notification.inbox`，排他交付功能 `notification.Inbox`（功能标识写作 `(*notification.Inbox)(nil)`）。根包 `pkg/notification` 是接口包，声明 `Inbox` 接口、它的输入输出类型与消息视图，不登记模块。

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
| `pkg/notification/inbox` | `notification.inbox` | `Inbox` 功能（`(*notification.Inbox)(nil)`） | 排他 |

配置命名空间取模块名 `notification.inbox`。构造期依赖：必需 `(*db.Database)(nil)`、`(*tenant.Catalog)(nil)`；可选 `(*event.Bus)(nil)`、`(*log.Logger)(nil)`、`(*http.Router)(nil)`、`(*i18n.Localizer)(nil)`、`(*events.Registry)(nil)`。取用写作 `core.Resolve[notification.Inbox](reg)`，依赖声明写作 `core.Requirement{Token: (*notification.Inbox)(nil)}`。

**端名清单 `notification.inbox.endpoints` 在路由能力在场时必填。** `Init` 见到 `(*http.Router)(nil)` 在场而这一项为空即启动失败，以完整路径 `notification.inbox.endpoints` 点名这一项；`(*http.Router)(nil)` 缺席时本模块不挂路由，这一项不被读取，空清单合法。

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

`Inbox` 的每个方法都作用在上下文里的租户与一个**显式传参**的收件人上（投递是无请求路径，它自己知道收件人；路由从身份解析出收件人再传进来）；约束的主体是每个交付 `Inbox` 的实现：

- **租户取自上下文，不从入参取。** 收件人由方法参数给出，行的租户列由模型内嵌的 `tenant.Model` 落下、语句的过滤由名册模块的插件完成；上下文无租户时受约束模型的语句拒绝执行。
- **`Write` 按去重键幂等。** 同一个 `dedupeKey` 只落一行；重复调用返回既有行的视图而**不新建、不发事件**。空 `dedupeKey` 或空 `recipient` 是调用方缺陷，`Write` 以 `ErrInvalidRequest` 拒绝，不写任何行。
- **`Write` 受租户作用域约束。** 收件人是账户标识，不代表授权；写给别的租户的账户由租户作用域挡下，不落行。
- **`MarkRead` 命中已读行时不写库。** 一个能被本收件人看见、已经标记过的 `messageID` 是一次成功的空操作；`read_at` 只从空到一个时刻，首读时间戳不被覆盖。
- **`MarkRead` 对看不见的 `messageID` 答同一个 `ErrMessageNotFound`。** 未知 id、属于他人、属于他租户一律相同，不区分、不泄露存在性。
- **`ReadAll` 只匹配尚未标记的行**，返回本次标记的行数；目标态与现状相同不写库，重复调用返回 0 且成功。
- **`Write` 按 `Message.ExpiresAt` 落下过期时刻。** 为空即不过期。不晚于写入时刻的值（按毫秒比较）是调用方缺陷，`Write` 以 `ErrInvalidRequest` 拒绝，不写任何行。过期时刻的检查先于去重：带着不晚于写入时刻的过期时刻重复写入，同样以 `ErrInvalidRequest` 拒绝；其余情形下，去重键命中既有行时返回既有行的视图，过期时刻也是既有行的。

### 哨兵错误

| 哨兵 | 定义处 | 含义 |
|---|---|---|
| `ErrMessageNotFound` | `pkg/notification` | 收件箱点名了本收件人看不见的消息：未知 id、他人、他租户一律相同 |
| `ErrInvalidRequest` | `pkg/notification` | 请求结构不可读：空收件人、空去重键、分页越界 |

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
| 时间 | 消息的 `created_at` |
| 范围 | 订阅者的账户在令牌[限定租户](../../../glossary.md)里的收件箱；账户是请求身份的生效账户，冒充期间为被冒充账户 |

已标记已读的消息照样送出，已过期的不送。消息写入满 2 秒后才送出（见“从事件位置读取新消息”）。把关接口的路径不带租户段，租户解析选 `path` 取法时 mcp 不提供这种事件。

### 对外接口

- `Inbox` 的方法集，`ListQuery`、`MessagePage` 与根包的 `Message` 视图的字段名，以及哨兵 `ErrMessageNotFound`、`ErrInvalidRequest`，是本模块对调用方的接口。加方法、改签名或改字段名对取用 `Inbox` 的调用方是不兼容变更。
- **宿主可见的接口**：模块名 `notification.inbox`，配置键 `notification.inbox.endpoints`、`notification.inbox.purge-after` 与 `notification.inbox.purge-interval`，路由的路径，事件类型名常量 `EventInboxCreated`（`"notification.inbox.created"`）与它的载荷字段，以及 `Problem.Type` 前缀 `urn:speed:notification:` 及其下的码（`bad-request`、`message-not-found`）。改动它们是宿主可见的破坏性变更。
- 特性名 `notification.inbox`。前端经生成的特性名类型引用它，改名或撤去是宿主可见的破坏性变更。
- 导出给 MCP 服务器 `agent` 的只读工具声明（`notification.inbox.listMessages`、`notification.inbox.getUnreadCount`，写在片段里的 `x-speed-mcp`）是宿主可见的接口；两个写路由不导出。导出这两个工具要求租户解析选 `header` 或 `subdomain` 取法：收件箱路径不带租户段，`path` 取法下 mcp 在 `Start` 去掉这两个工具并写一行 Warn。
- MCP 事件 `notification.inbox.message_created` 的名字、订阅参数与内容的字段名是宿主与客户端可见的接口。内容可以增加字段，删去、改名或改类型的变更另起一个事件名。事件位置的写法不对客户端承诺，但客户端会长期保存它：新版本须认得旧版本给出的事件位置。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/core` | 登记描述符、交付功能 |
| `pkg/config` | 声明输入项 |
| `pkg/db` | `in_app_messages` 表与迁移集；交付句柄 |
| `pkg/tenant` | 租户作用域：模型内嵌 `tenant.Model`，语句过滤由名册模块的插件完成；构造期声明 `(*tenant.Catalog)(nil)`，MCP 事件的每次读取经它的 `Enter` 进入订阅所属的租户；清除过期消息经 `tenant.CrossTenant` 在调用点标明跨租户 |
| `pkg/http` | 可选：把自己挂到入口模块的登记接口上 |
| `pkg/event` | 可选：发布 `notification.inbox.created`；MCP 事件的来源订阅它，得知有新消息 |
| `pkg/mcp/events` | 声明 MCP 事件；可选：取用 `events.Registry` 登记来源。这个接口包只依赖标准库，MCP 的 Go SDK 不进入本模块的依赖闭包 |
| `pkg/authn` | 从请求上下文取调用方身份，作为读与标记已读的收件人 |
| `pkg/feature` 根包 | 声明静态特性（`feature.Spec`）；根包只依赖标准库 |
| `pkg/log` | 可选：记诊断 |
| `pkg/i18n` | 可选：`i18n.Localizer` 按请求的协商语言渲染本模块写出的 `Problem` 的标题与正文；缺席时用本模块内嵌的英文文案 |

**`pkg/authn` 是上下文存取，不是构造期依赖。** 路由读调用方身份经 `pkg/authn` 的包级存取函数（`FromContext`），身份是请求上下文里的一个值、不来自任何模块实例，因此本模块不把它声明为 `core.Requirement`。方向满足架构不变量：本模块 import 认证根包，认证不认识本模块。

**本模块不 import 投递、偏好与推送模块。** 投递流水线是写入口的唯一调用方，它单向依赖本模块交付的 `Inbox`；本模块不认识投递的 `Dispatcher`、偏好或 Hub。

## UML 图

写入口的一条路径：一行站内信从投递流水线进来，落库并提交之后才发事件。图看不出的约束是：行先提交、事件后发，事件发失败不回滚那一行；总线的缺席只让事件不发，行照常落库，使用方回读那一行（见[推送模块](design-notification-stream.md)）。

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

本模块的结构：一个功能接口、一份消息视图与查询的类型。图上看不出的是：`Inbox` 排他交付，一个进程里恰好一个实现；`Message` 是读写共用的视图，写入口按它落行、返回它。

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

索引：`dedupe_key` 唯一（去重键已经含租户，因而一个全局唯一索引即可）；`(tenant_id, recipient_user_id, created_at)` 供收件人维度的倒序列出，以及从事件位置之后读取新消息；`expires_at` 上只含非空值的部分索引供清除挑出过期满宽限期的行。

**消息视图 `Message`** 是投出去的行，只含调用方需要读的字段，不含 `tenant_id`、`recipient_user_id`、`dedupe_key`、`updated_at` 这些记账列。`ExpiresAt` 是写入方给出的过期时刻，`Write` 按它落 `expires_at`，`Write` 与 `List` 返回的视图带上它；路由的响应体与 MCP 事件的内容不含过期时刻。

## 核心算法与流程

### 走查

初始状态：收件箱表里没有收件人 `u1` 的任何行。

1. 投递流水线调 `Write(ctx, "u1", m, "K")`。收件箱在自己的短事务里插入一行，`dedupe_key` 为 `K`，`read_at` 为空；提交之后发布 `notification.inbox.created`。持久状态：表里一行，事件的载荷带这一行的 `message_id`、`tenant_id`、`recipient_user_id` 与 `type_key`。
2. 同一个 `K` 再次调用 `Write`。插入撞上 `dedupe_key` 的唯一索引，`Write` 读回既有行并返回它的视图，不新建行、不发事件。持久状态不变。
3. `POST /messages/:message_id/read` 命中这一行：`read_at` 从空写成一个时刻，答 204。再发一次：语句匹配 0 行，再取一次本收件人范围内的 id，存在即返回成功、不写库，首读时间戳不变。
4. `POST /messages/read-all` 只匹配 `read_at IS NULL` 的行；这一次匹配 0 行，答 `{read_count: 0}` 且成功。持久状态不变。
5. 行的 `expires_at` 到期之后，它不再出现在 `GET /messages` 的列表里、也不再计入未读数，但在清除之前它的 `read_at` 仍可被标记。配置了 `notification.inbox.purge-after` 时，过期满这段宽限期的行由清除删去，此后点名它的标记答 404。
6. 装配里没有事件总线，或事件发布失败时，那次写入的行照样在表里；推送拿不到提示，收件人回读那一行。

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

**写行的唯一入口是投递流水线的 `Write` 调用**（[ADR-notification-delivery](../../../adr/adr-notification-delivery.md)）。路由不调用 `Write`；HTTP 接口只读行与改 `read_at`。

`Write` 在交付的库上做一次插入，按 `dedupe_key` 幂等：插入命中唯一索引即返回既有行的视图，不新建、不发事件。去重键由投递流水线按逐渠道的公式算出（`idempotency_key = hex(sha256(canonicalJSON{tenant, type_key, recipient_class, user_id, channel, locale, occurrence_id, params}))`，站内信渠道的取值固定为 `in_app`），本模块收下这个键，不重算它（[ADR-notification-delivery](../../../adr/adr-notification-delivery.md)）。

**行先提交、事件后发。** `Write` 先把行插入并在自己的事务里提交，提交成功之后才发布 `notification.inbox.created`。本模块是这条事件的唯一发布方：写这一行的是 `Write`，发事件的也是它，调用它的[投递流水线](design-notification-delivery.md)不发布。装配里有总线时事件照发，发布失败不回滚那一行、也不向调用方报错；装配里没有总线时事件不发，行照常落库。这一条使“一次送不到任何人的通告什么都不丢”：使用方回读那一行即可，事件只决定它多快得到提示（[ADR-notification-stream](../../../adr/adr-notification-stream.md)）。

**事件载荷是封闭集**：`{message_id, tenant_id, recipient_user_id, type_key}`。事件的类型名常量 `EventInboxCreated` 由本模块在自己的包里声明；事件的标识由 `event.NewID` 赋予，发布方不预设它。审计动作不在此列：本模块不发审计事件，谁审计由宿主在配置里点名。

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

**[事件位置](../../../glossary.md)由消息的 `created_at` 与 `id` 组成**，消息按这两个值升序排出唯一的先后。它写作 `<created_at 的毫秒数>:<id>`；`id` 可以为空，表示这一毫秒的全部消息之前，`0:` 因此是收件箱的起点。两个值都取自持久保存的列，事件位置在重启之后、在别的副本上都仍然有效。事件位置是这个先后里的一个点，不指向某一行：清除删去的只是已过期、本就不再送出的行；事件位置停在一条已清除的行上时，读取照常从它之后读起，既不按认不出处理，也不标记有遗漏。事件位置因此不因清除而失效。

**只给出写入满 2 秒的消息。** 几个副本同时写入时，`created_at` 较早的一行可能较晚提交；已经读到较晚的一行之后，较早的那行就排在事件位置之前，再也读不到。等 2 秒使较早的一行先提交。提交耗时或副本之间的时钟差超过 2 秒时仍可能漏送，那条消息在收件箱里照样读得到。

一次读取的步骤如下：

1. 认不出事件位置时，返回标记了有遗漏的空页，新的事件位置是订阅给出的时间下限，没有给时间下限的取收件箱的起点。时间晚于现在的事件位置会挡住此后写入的消息，也按认不出处理；送出的消息都已写入满 2 秒，时钟慢 2 秒以内的副本因此不会错认它们的事件位置。
2. 时间下限晚于事件位置时，读取从时间下限开始。两者之间有符合分组且未过期的消息时，同样返回标记了有遗漏的空页，新的事件位置是时间下限。
3. 取上界：事件位置之后、写入满 2 秒的最新一条消息，不看分组与过期。没有这样的消息时返回空页。
4. 在上界之内按升序取符合分组且未过期的消息。一页装不下时，事件位置停在这一页的最后一条，并说明后面还有；否则前进到上界。

分组筛掉的消息和已过期的消息因此只检查一次。上界先于取行确定，其后提交的更新的行留给下一次读取。

**一次读取的代价只随事件位置之后的行数增长，与收件箱的总行数无关。** 语句把 `created_at` 的上下界写成两个直接的范围条件，`id` 只用来区分与事件位置同一毫秒的行；SQLite 与 PostgreSQL 都能凭 `(tenant_id, recipient_user_id, created_at)` 索引只扫描这个范围。

**从现在开始的订阅**取写入满 2 秒的最新一条消息作为事件位置，不看分组与过期；没有这样的消息时取收件箱的起点。订阅之前 2 秒内写入的消息因此也会送出。

**读取的时机。** 每个副本在内存里按（租户，收件人）登记本副本打开的订阅。收到总线事件 `notification.inbox.created` 之后 2 秒，对应的订阅再读一次；一次读取遇到写入未满 2 秒的消息时，也在它满 2 秒时再读一次。经传输投递的总线把事件送到每个副本（[event](../event/design-event.md)）；进程内总线只送到写入所在的副本，别的副本上的订阅最迟在下一次心跳读到。没有总线或总线事件丢失时也是如此：mcp 的每次心跳都会读一次。

## 错误与失败语义

| 情形 | 表现 |
|---|---|
| 请求上下文没有身份 | 401；本模块不设权限闸，身份用来确定收件人 |
| `GET /messages` 的 `limit<0`、`limit>200` 或 `offset<0` | 400，`Problem.Type` 为 `urn:speed:notification:bad-request`，整页拒绝 |
| `POST /messages/:message_id/read` 点名未知 id、他人或他租户的行 | 404，`Problem.Type` 为 `urn:speed:notification:message-not-found`，一律相同 |
| `Write` 的 `dedupeKey` 或 `recipient` 为空 | 调用方缺陷，`Write` 返回 `ErrInvalidRequest`，不写行 |
| 路由能力在场而 `notification.inbox.endpoints` 为空 | 终止启动，以完整路径点名这一项 |
| 装配里没有总线 | `Write` 不发布事件，行照常落库，不报错 |
| 发布事件失败 | 事件不发，行已经在表里；写一条警告日志，行不被回滚 |
| `List`、`UnreadCount`、`MarkRead`、`ReadAll` 撞上数据库故障 | 语句本身的错误外传，路由答 503，不带 `Problem.Type`，成因只进日志 |
| 装配里没有总线、总线事件丢失，或消息写在别的副本而总线是进程内的 | 打开的 MCP 事件订阅晚一些收到消息，最迟在下一次心跳 |
| 读取 MCP 事件时撞上数据库故障 | 读取返回错误，事件位置不前进，mcp 稍后重试 |
| 订阅期间限定租户停用或删除 | 读取返回错误，不再给出消息；mcp 在下一次把关时结束订阅 |
| 客户端给出认不出的事件位置 | 不算错误，按“从事件位置读取新消息”重新读起，并标记有遗漏 |
| 清除的一条删除语句失败 | 写一条警告日志，本轮到此为止，下一轮再试；读写不受影响 |
| `notification.inbox.purge-after` 为负，或 `notification.inbox.purge-interval` 不大于 0 | 终止启动，以完整路径点名那一项 |
| 标记一条已被清除的消息 | 与未知 id 相同：`MarkRead` 答 `ErrMessageNotFound`，路由答 404 |

**本模块不重试、不降级。** 一次写落库即完成，本副本不因事件发不出去而重发；一条读失败即那次请求失败，不由本模块排队补发。

## 并发与事务边界

- **写入口可被多个协程并发调用。** 同一个去重键的两次并发插入由唯一索引裁定：一行落库，另一次命中索引、返回既有行，不产生两行、不产生两条事件。
- **写在自己的事务里提交，发布在其外。** `Write` 的插入在一个短事务里完成并提交，随后在事务之外发布事件；事件发布不持有任何连接或事务。
- **标记已读是条件写。** `ReadAll` 的两次并发调用各自只匹配当时的未读行，后到的一次匹配 0 行；`MarkRead` 的并发调用最多一次改写 `read_at`，其余命中已读行而不写库。
- **读与计数是只读语句**，不取写锁。SQLite 文件库上它们与持有写锁的事务之间的等待，按 [db](../design-db.md) 的并发与事务边界处置。
- **MCP 事件的读取不占用长连接，也不跨语句开事务。** 一次读取是几条各自独立的只读语句；总线事件的到达与读取可以同时发生，先取得信号再读取，两者之间写入的消息不会漏掉。
- **本模块不开跨语句的长事务。** 每个方法是一次语句或一次短事务；没有跨请求保留的连接。
- **每个副本各自清除，不加协调。** 每条删除语句各自提交，至多删 1000 行；几个副本同时清除时删到的是同一批行，后到的删除匹配 0 行。清除与 `MarkRead` 并发时，先完成的一方决定结果：删除在先，标记匹配 0 行、再取也取不到，答 `ErrMessageNotFound`。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 功能接口、消息视图与查询类型 | 已实现 | `pkg/notification/notification.go` `Message`、`ListQuery`、`MessagePage`、`Inbox`；`pkg/notification/inbox/views.go` `messageView`、`messageViewOf` |
| 模块描述符与迁移集 | 已实现 | `pkg/notification/inbox/inbox.go` `Module`、`ModuleName`、`migrationsFS`；`pkg/notification/inbox/migrations` |
| 写入口与去重键幂等 | 已实现 | `pkg/notification/inbox/store.go` `Write`、`byDedupeKey` |
| 路由与判定顺序 | 已实现 | `pkg/notification/inbox/routes.go` `routes`、`mount`；`pkg/notification/inbox/handlers.go` `caller`、`handleList`、`handleUnreadCount`、`handleReadAll`、`handleMessageRead` |
| 事件发布 | 已实现 | `pkg/notification/inbox/inbox.go` `EventInboxCreated`、`Created`；`pkg/notification/inbox/store.go` `publishCreated` |
| 列出、计数与标记已读 | 已实现 | `pkg/notification/inbox/store.go` `List`、`UnreadCount`、`MarkRead`、`ReadAll` |
| operation 声明与 OpenAPI（[REF-openapi](../../../references.md)）片段生成 | 已实现 | `pkg/notification/inbox/operations.go`；`pkg/notification/inbox/openapi_generated_test.go`；片段 `pkg/notification/inbox/openapi/inbox.json` |
| 静态特性 `notification.inbox` 的 `feature.Spec` 声明 | 已实现 | `pkg/notification/inbox/inbox.go` `Module`；`pkg/notification/inbox/feature_test.go` `TestTheModuleDeclaresTheInboxFeature` |
| 只读 operation 导出为 MCP 工具（服务器 `agent`） | 已实现 | `pkg/notification/inbox/operations.go` `listMessagesOperation`、`unreadCountOperation`；`pkg/notification/inbox/openapi/inbox.json` |
| MCP 事件 `notification.inbox.message_created` 的声明、来源、读取与唤醒 | 已实现 | `pkg/notification/inbox/events.go` `messageCreatedType`、`messageSource`；`pkg/notification/inbox/events_read.go` `position`、`newMessages`；`pkg/notification/inbox/events_wake.go` `wakers` |
| 消息的过期时刻与过期消息的清除 | 已实现 | `pkg/notification/inbox/store.go` `Write`；`pkg/notification/inbox/purge.go`；`pkg/notification/inbox/config.go`；`pkg/notification/inbox/migrations` |
