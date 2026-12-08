# mcp

mcp 位于入口模块之上：它在配置点名的端点上挂具名的 MCP（[REF-mcp](../../references.md)）服务器，把启用模块导出的 operation 作为工具提供给 agent（REQ-programmatic-access-006）。它不实现任何操作，也不判定访问：它把一次工具调用构造成一个 HTTP 请求，经入口模块的进程内分派交给 operation 所在的端点，认证、租户解析、准入、审计与授权都在那个端点的链上发生（[ADR-mcp-tools-from-operations](../../adr/adr-mcp-tools-from-operations.md)）。读职责清单前应持有的一句话心智模型是：MCP 服务器是从 MCP 协议到 HTTP 接口的网关，每次工具调用都在进程内转成一次 HTTP 调用，这次调用受到的判定与以同一凭据直接调用时相同。

职责、术语表与外部接口契约是第一遍，契约给出配置、MCP 端点的形态与工具的形态；核心算法与流程以[走查](#走查)开头，随后的工具的生成与重放的构造两节说明一个工具从哪里来、调用时发生什么；依赖、UML 图与核心数据结构供查阅；错误与失败语义里的非保证是最后的自检项。

## 职责

- 为每个 MCP 服务器在它点名的端点上挂一条 `POST` 路由，经官方 Go SDK（[REF-mcp-go-sdk](../../references.md)）的可流式 HTTP 传输在无状态模式下应答，只提供工具（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）。
- 在 `Init` 读启用集里各模块的 `http.Spec` 片段，为每个导出的 operation 在它点名的服务器上建一个工具，定出名字、说明、注解、输入模式与输出模式；导出的 operation 不能成为工具时启动失败。
- 把一次工具调用的参数构造成 HTTP 请求，带上 MCP 请求的凭据与连接属性，经 `http.Dispatcher` 交给 operation 所在端点的监听，再把应答转成工具结果。
- 为租户寻址的工具取得租户：取 MCP 请求身份的[限定租户](../../glossary.md)，换成租户名，经 `tenant.Addresser` 写进重放的请求；限定租户不存在或已删除时在任何重放之前拒绝这次调用，答复提示客户端重新授权并选定租户；写入或换名不可用时不提供这些工具，并写一行诊断。
- 把启用模块为各服务器声明的使用说明合成一份，在应答 `initialize` 时交给客户端。
- 取得到 `authz.Gate` 时把各服务器的路由登记为开放：MCP 请求本身不执行任何操作，授权落在重放上。

### 非职责

- **不判定访问。** 一次工具调用是否获准，由重放经过的链判定，与以同一凭据经 HTTP 调用同一操作的判定相同。本模块不读权限，从身份只取限定租户，用来填写重放的租户，并在发出重放之前拒绝限定租户不存在或已删除的调用；账户是不是限定租户的成员，由目标端点的准入层核对。工具调用没有绕开那条链的路径。
- **不承担授权流程。** 未认证的 MCP 请求得到网关的 401，客户端经授权码模块发布的元数据找到授权入口，令牌由令牌端点签发（[authn-authorize](authn/design-authn-authorize.md)）。
- **不决定哪些 operation 是工具。** 这由声明 operation 的模块经 `http.ExportTool` 决定（见 [http](http/design-http.md) 的工具导出）。
- **不提供资源、提示与补全，不向客户端发起请求，不保存会话**（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）。

## 术语表

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| MCP 服务器 | MCP server | 本文 | `mcp.servers` 下的一个具名条目：挂在一个端点的一条路径上，提供导出声明里点了它名字的工具。 |
| 导出的 operation | exported operation | 本文 | 声明时带 `http.ExportTool` 选项的 operation。 |
| 重放 | replay | 本文 | 由一次工具调用构造的 HTTP 请求，以及经进程内分派把它交给目标端点所在监听的这一步。 |
| 目标端点 | target endpoint | 本文 | 导出的 operation 所在 `http.Spec` 的 `Endpoint` 点名的端点。 |
| 租户寻址的工具 | tenant-addressed tool | 本文 | 由 `tenants` 作用域的 operation 导出的工具。 |

## 外部接口契约

本模块不交付功能，也不定义供其他模块实现的接口；它定义一种资源类型 `Instructions`，供模块为服务器声明使用说明。它对外承诺的是模块名、配置键、这种资源类型、MCP 端点的协议形态与工具的形态。

### 模块

```go
core.Module{
    Name: "mcp",
    Requires: []core.Requirement{
        {Token: (*http.Router)(nil)},
        {Token: (*http.Dispatcher)(nil)},
        {Token: (*tenant.Addresser)(nil), Optional: true},
        {Token: (*tenant.NameResolver)(nil), Optional: true},
        {Token: (*tenant.Catalog)(nil), Optional: true},
        {Token: (*log.Logger)(nil), Optional: true},
    },
    Resources: []any{schema()}, // mcp.max-result-bytes、mcp.servers
    Prepare: ..., Init: ..., Start: ...,
}
```

**`Requires` 约束的主体是把本模块纳入命令的每个宿主。** `Router` 与 `Dispatcher` 必需：挂路由与重放都经入口模块。`tenant.Addresser` 可选，缺席时租户寻址的工具不提供；它列进 `Requires`，是为了让租户解析模块在 `Start` 关闭取法的登记窗口、定下选定的取法之后，本模块的 `Start` 才判定写入是否可用。`tenant.NameResolver` 可选，缺席时租户寻址的工具同样不提供：限定租户是内部标识，换不成名字就写不进重放。`tenant.Catalog` 可选，在场时据它认出名册里没有或已删除的限定租户；缺席的装配没有名册，也就没有已删除的租户。`Logger` 可选，在场时 SDK 的日志与本模块的诊断写进它；SDK 自身低于 Warn 的日志行按 Debug 写出，Warn 与 Error 保持原级别，无状态模式下每个请求的几条生命周期行因此不会涌进 Info。`authz.Gate` 不列入 `Requires`，在 `Init` 经 `core.Resolve` 取用。本模块不交付功能，依赖闭包不会把它带进参与集，宿主在命令树上点名 `mcp.ModuleName`。

### 配置

```yaml
mcp:
  max-result-bytes: 1048576
  servers:
    agent:
      endpoint: mcp
      path: /mcp/agent
    user:
      endpoint: mcp
      path: /mcp/user
```

- `servers`：服务器名到条目的映射。服务器名由小写字母、数字与 `-` 组成，以字母开头，与 `http.Tool.Servers` 的写法相同。映射为空或缺席时本模块在 `Prepare` 表态关闭，原因说明没有配置服务器（[ADR-module-enablement](../../adr/adr-module-enablement.md)）。宿主因此可以在每次构建里点名本模块，只在写出服务器的运行里启动它；没有导出工具的运行不写服务器，也就不带一个没有工具的服务器。
- `servers.<名>.endpoint`：挂路由的端名，必填。
- `servers.<名>.path`：路由的路径，必填，取 gin 规整后的写法（见 [http](http/design-http.md) 的登记接口）；每一段只含 RFC 3986 的 `pchar`，段与段之间用 `/` 分隔，段内不允许 `:` 或 `*`（gin 把段内的冒号或星号读作参数标记），也不允许百分号编码：路由按解码后的路径匹配，`%XX` 写出来的路径到不了。
- `max-result-bytes`：一次重放的应答体上限，缺省 1 MiB，必须为正。

各项只从主配置源取值。取值错误在 `Prepare` 以 `ErrInvalidConfig` 失败，错误点名完整键路径与原值；服务器条目里认不出的键同样失败，错误点名可用的键。

### MCP 端点

- 每个服务器在点名的端点上以 `Endpoint.Route` 挂 `POST <path>`。`GET` 与 `DELETE` 得到该端点的 405 加 `Allow: POST`（见 [http](http/design-http.md) 的路由引擎）。
- 应答是 `application/json` 的 JSON-RPC 消息，不发 `Mcp-Session-Id`；协议版本在 SDK 支持的集合里协商。
- 请求体是 JSON 数组，即一组批量消息时，经入口模块的 `Fail` 答 400，不交给 SDK（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）。
- SDK 对不合适的 `Content-Type` 或 `Accept` 答纯文本的 415 或 400，这些是协议层的应答，沿用原样。
- 服务器信息的名字是服务器名，版本是宿主二进制的 main 模块版本，取 `runtime/debug.ReadBuildInfo` 的 `Main.Version`；没有版本信息的构建与取不到构建信息的构建都报 `(devel)`。应答 `initialize` 时带上该服务器的使用说明，没有说明时不带。服务器只声明工具这一项能力，不声明列表变更通知。
- `tools/list` 答服务器的全部工具，不随调用方变化：列表描述接口，调用是否获准在重放时判定。
- SDK 的本机保护关闭（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）；跨源请求由所在端点的跨源层处理。
- 路由不登记豁免与可选认证，受所在端点的认证网关守卫；也不登记可冒充，网关拒绝冒充身份的 MCP 请求（见 [authn-gate](authn/design-authn-gate.md)）。

### 使用说明

```go
// Instructions 是一个模块为一个 MCP 服务器声明的使用说明，放进模块的 Resources。
type Instructions struct {
    Server string // 服务器名
    Text   string // 说明正文，给模型读
}
```

MCP 客户端在 `initialize` 的应答里读到服务器的 `instructions`，据此知道这组工具怎样配合使用；单个工具的用法写在工具的说明里。同一服务器的多份说明按声明它们的模块名升序拼接，段间空一行。点名的服务器不在配置里时记一行 Info，跳过。`Server` 不合服务器名的写法、`Text` 为空，启动以 `ErrInvalidInstructions` 失败。

### 工具的形态

- **名字**是 operation 的标识，例如 `tasks.get`。
- **标题**取 operation 的 `Summary`；**说明**取导出声明的 `Description`，为空时取 operation 的 `Description`，再空取 `Summary`。
- **注解** `readOnlyHint`、`destructiveHint`、`idempotentHint`、`openWorldHint` 取自片段里的导出扩展 `x-speed-mcp`，扩展里没有 `open_world` 时不写 `openWorldHint`。
- **输入模式**是 `type: object`、`additionalProperties: false` 的对象：路径参数各成一个必填属性；查询参数各成一个属性，按片段里的 `required` 定是否必填；operation 有 JSON 请求体时另有属性 `body`，模式即请求体的模式，按请求体的 `required` 定是否必填。参数的 `description` 照抄到属性上。
- **输出模式**只在成功应答体的模式是对象时给出，根上写 `type: object`：根是一个 `$ref` 时就地解引用，被引用的组件成为根。
- 两种模式里经 `#/components/schemas/` 引用的模式搬进 `$defs`，引用改写为 `#/$defs/`，它们传递引用的模式一并搬入。

**租户寻址的工具从令牌的限定租户取得租户。** 片段里 `tenants` 作用域的路径以 `/{tenant}/` 开头，`tenant` 本就是一个路径参数。输入模式去掉 `tenant` 属性，调用方不能点名租户：租户取自 MCP 请求身份的限定租户（[ADR-authn-bound-tenant](../../adr/adr-authn-bound-tenant.md)），令牌没有限定租户时，调用得到错误结果。

一个租户作用域的工具的输入模式：

```json
{
  "type": "object",
  "properties": {
    "task": { "type": "string", "description": "任务的标识" },
    "body": { "$ref": "#/$defs/TaskPatch" }
  },
  "required": ["task", "body"],
  "additionalProperties": false,
  "$defs": {
    "TaskPatch": { "type": "object", "properties": { "title": { "type": "string" } } }
  }
}
```

### 工具结果

下表按重放的结果列出工具结果，是穷举的：

| 重放的结果 | 工具结果 |
|---|---|
| 2xx，带 JSON 应答体 | 文本内容是应答体原文；有输出模式时，`structuredContent` 是解析后的应答体 |
| 2xx，没有应答体 | 不带内容 |
| 非 2xx | `isError` 为真，文本是应答体原文；应答体为空时是状态码与它的标准说明 |
| 未发出：参数不成立 | `isError` 为真，文本点名出错的参数 |
| 未发出：令牌没有限定租户 | `isError` 为真，文本说明这次访问没有限定租户，要重新授权并选定租户 |
| 未发出：限定租户换出空名、名册里没有它，或它已删除 | `isError` 为真，文本说明限定的租户不存在，要重新授权并选定租户 |
| 未发出：租户名写不进重放 | `isError` 为真，文本说明写入失败的原因 |
| 未发出：分派拒绝，或限定租户的换名、名册读取失败 | `isError` 为真，文本是状态为 503 的 RFC 9457（[REF-rfc9457](../../references.md)）问题文档 |
| 应答体超过 `max-result-bytes` | `isError` 为真，文本写明超限与上限 |

参数不成立指：缺必填的路径参数，出现输入模式没有声明的参数，路径参数的取值不是标量，查询参数的取值不是标量或标量的数组。请求体的校验交给 operation 自己：绑定失败的 400 与 422 照常成为错误结果。JSON-RPC 层面的错误，例如消息不合法、工具名不存在，由 SDK 按协议答出。

本模块自己写出的结果文本是协议层的英文字面量，不是面向用户的产品文案，不随请求语言本地化。

### 对宿主的要求

- **命令点名 `mcp` 与入口模块。** 要提供租户寻址的工具，命令同时纳入租户解析模块与交付 `tenant.NameResolver` 的租户名册，且选定的取法支持写入；内建的 `header`、`subdomain` 与 `path` 都支持（见 [tenant](tenant/design-tenant.md) 的取法的接口）。调用这些工具的令牌要带限定租户：授权码由用户在同意页选定，令牌交换由宿主的挂钩给出（见 [authn-authorize](authn/design-authn-authorize.md) 与 [authn-workload](authn/design-authn-workload.md)）。
- **服务器所在的端点受认证网关守卫。** MCP 客户端靠网关的 401 开始授权（REQ-programmatic-access-007）。本模块不核对这一条：不受守卫的端点上，不带凭据的请求也能列出工具，调用在重放时由目标端点拒绝。
- **服务器挂在专用的端点上，MCP 才是单独的限流单元。** 服务器与导出的 operation 在同一个端点上时，工具调用与直接调用落进同一份计数（见限流的记账）。
- **服务器所在的端点受配额层守卫，协议消息才受限。** 不受守卫时，只有重放在目标端点的配额层计数，`initialize`、`tools/list` 与没有走到重放的工具调用都不计数（见限流的记账）。
- **服务器所在的端点不解析租户。** 端点上装了租户解析时，读不出租户名的 MCP 请求在到达本模块之前得到 404。重放的租户由目标端点解析，成员关系由目标端点的准入层核对。
- **所在监听把服务器的路径交给点名的端点。** 服务器路径的字面前导路径落在该端点的认领之下，例如 `/mcp/agent` 落在认领 `/mcp` 之下；不满足时入口模块的 `Serve` 以 `http.ErrUnclaimedRoute` 终止启动（见 [http](http/design-http.md) 的分派 handler）。
- **服务器的 URL 是受众之内的地址。** 客户端以服务器的 URL 作 `resource`，地址不在 `authn.token.audience` 之内时，授权端点答 `invalid_target`；规则见 [authn-token](authn/design-authn-token.md) 的 grant 登记点。
- **服务器所在监听的写出时限长于最慢的导出操作。** 工具调用阻塞到重放应答为止（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）。
- **服务器所在端点的请求体上限容得下最大的 `body` 参数。** MCP 请求整体受该端点的 `max-body-bytes` 约束，重放的请求体再受目标端点的约束。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/core` | 描述符、`Resources`、`Enablement`、`Resolve` |
| `pkg/config` | 声明并读取 `mcp.*` |
| `pkg/http` | `Router` 挂路由，`Dispatcher` 重放，`Spec` 读片段 |
| gin（[REF-gin](../../references.md)） | 路由的 handler 是 `gin.HandlerFunc`；已在 `pkg/http` 的依赖闭包里 |
| `pkg/authn` 根包 | 从 MCP 请求的上下文取身份，读它的限定租户 |
| `pkg/tenant` 根包 | 可选：`Addresser` 写入租户名，`NameResolver` 把限定租户换成名字，`Catalog` 读限定租户的行 |
| `pkg/authz` 根包 | 可选：`Gate`，登记开放 |
| `pkg/log` | 可选：SDK 的日志与启动诊断 |
| 官方 Go SDK（[REF-mcp-go-sdk](../../references.md)） | 协议、可流式 HTTP 传输、工具的登记与分发 |

**依赖方向自上而下。** 本模块位于 `pkg/http`、`pkg/authn` 根包、`pkg/tenant` 根包与 `pkg/authz` 根包之上，它们都不 import `pkg/mcp`；`pkg/mcp` 不被任何模块 import。SDK 与它的依赖只进 import 本模块的包的依赖闭包：宿主，以及为取得 `Instructions` 类型而 import `pkg/mcp` 的模块。

## UML 图

本模块的内部结构与它取用的接口：

```mermaid
classDiagram
    class server {
        -name string
        -endpoint string
        -path string
        -instructions string
        -tools []tool
    }
    class Instructions {
        +Server string
        +Text string
    }
    class tool {
        -def Tool
        -target target
        -tenanted bool
        -catalog Catalog
        -call func
    }
    class target {
        -module string
        -endpoint string
        -method string
        -path string
        -pathParams []string
        -query []string
        -body bool
    }
    class Spec {
        +Endpoint string
        +Prefix string
        +Version string
        +Scope Scope
        +Document []byte
    }
    class Router {
        <<interface>>
        +Endpoint(name string) Endpoint, error
    }
    class Dispatcher {
        <<interface>>
        +Dispatch(from Context, endpoint string, w ResponseWriter, r Request) error
    }
    class Addresser {
        <<interface>>
        +Addressable() bool
        +Address(r Request, name string) error
    }
    class NameResolver {
        <<interface>>
        +NameOf(ctx Context, id ID) string, error
    }
    class Catalog {
        <<interface>>
        +Get(ctx Context, id ID) Tenant, bool, error
    }
    class Identity {
        +BoundTenant() string, bool
    }
    server "1" --> "*" tool : 提供
    tool *-- target : 重放的目标
    server ..> Instructions : 按服务器名合成
    tool ..> Spec : 生成自片段
    server ..> Router : 挂 POST 路由
    tool ..> Dispatcher : 重放
    tool ..> Identity : 读限定租户
    tool ..> NameResolver : 换成租户名
    tool ..> Catalog : 读限定租户的行
    tool ..> Addresser : 写入租户名
```

`server` 与 `tool` 未导出，`Init` 建成、`Start` 定下之后只读。`tool` 由一条导出的 operation 与它所在的 `Spec` 建成：`Spec` 给出目标端点与 API 根，片段给出路径模板、参数与模式。`Instructions` 由各模块声明，本模块按服务器名合成为 `server` 的说明。`Router`、`Dispatcher` 与 `Spec` 属于入口模块；`Addresser` 由租户解析模块交付，`NameResolver` 与 `Catalog` 由租户名册交付，`Identity` 是认证根包的类型。`tool` 的 `catalog` 字段是 `tenant.Catalog`：本模块在 `Init` 取得可选的名册时设进每个工具，缺席时为空，租户寻址的调用据它读限定租户的行。

一次工具调用的消息次序：

```mermaid
sequenceDiagram
    participant C as MCP 客户端
    participant M as 服务器所在端点的链
    participant S as 本模块
    participant D as 进程内分派
    participant A as 目标端点的链
    participant H as operation 的 handler

    C->>M: POST /mcp/agent，tools/call
    M->>M: 网关校验令牌，得到身份与限定租户
    M->>M: 配额层按限定租户计数，授权层按开放登记放行
    M->>S: SDK 为这次请求建服务器并分发到工具
    S->>S: 由参数构造重放，限定租户换成名字写入
    S->>D: Dispatch(MCP 请求的上下文, 目标端点, 记录器, 重放)
    D->>A: 按认领前缀选端
    A->>A: 网关、租户解析、准入、审计、授权，配额层不计数
    A->>H: 调用
    H-->>A: 状态码与 JSON 应答体
    A-->>S: 记录器收下应答
    S-->>C: 工具结果
```

重放在 MCP 请求的处理协程里同步执行，`Dispatch` 返回时记录器里已是完整的应答。

## 核心数据结构

**工具**在 `Init` 由一条导出的 operation 建成，此后只读：

```go
type tool struct {
    def      *mcpsdk.Tool   // 名字、标题、说明、注解、输入与输出模式
    target   target         // 重放的目标
    tenanted bool           // 租户寻址：租户取自身份的限定租户
    catalog  tenant.Catalog // 可选的名册，读限定租户的行；缺席为 nil
    call     func(r *nethttp.Request, args json.RawMessage) (*mcpsdk.CallToolResult, error) // 重放；接通前为 nil
}
type target struct {
    module     string   // 声明 Spec 的模块
    endpoint   string   // Spec.Endpoint
    method     string
    path       string   // 绝对路径模板，取自 Spec.ResolvePath
    pathParams []string // 路径参数名，按模板里的次序
    query      []string // 查询参数名
    body       bool     // 取 "body" 属性作 JSON 请求体
}
```

完整路径模板是 `Spec` 的 API 根接上片段里的 path（见 [http](http/design-http.md) 的 API 声明资源）。**服务器**持有名字、端点、路径、合成后的使用说明与它提供的工具；租户寻址的工具在 `Start` 判定写入不可用时从中去掉。

## 核心算法与流程

### 走查

初始状态：服务器 `agent` 挂在端点 `mcp` 的 `/mcp/agent` 上，端点 `mcp` 认领 `/mcp`、受认证网关与配额层守卫、不解析租户；端点 `api` 认领 `/api`，链上有网关、租户解析、准入、配额层、审计与授权；两个端点都在 `ratelimit.endpoints` 里，租户解析选定 `header` 取法。一个宿主模块声明 `Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: tenants}`，其中 operation `tasks.get` 是 `GET /{tenant}/tasks/{task}`，导出给 `agent`。账户 alice 是租户 acme 的成员，持有一枚限定在 acme 的访问令牌。

1. `Init`：读到这份片段，`tasks.get` 的导出扩展点名 `agent`。建成工具 `tasks.get`，路径模板 `/api/v1/tenants/{tenant}/tasks/{task}`，租户寻址，输入模式只有必填的 `task`；在 `mcp` 上以 `Route` 挂 `POST /mcp/agent`，并向 `authz.Gate` 登记开放。没有持久状态改变。
2. `Start`：`Addresser.Addressable()` 为真，`NameResolver` 在场，`tasks.get` 留在 `agent` 的工具里；诊断写出服务器名、端点、路径与工具名。
3. 客户端送 `POST /mcp/agent`，带 `Authorization: Bearer <令牌>`，消息是 `tasks.get` 的 `tools/call`，参数 `{"task": "42"}`。`mcp` 的链上网关认定 alice，身份带限定租户 acme 的标识；请求没有租户上下文，配额层把它计在接入端点 `mcp`、租户 acme 名下；授权层放行，SDK 为这次请求建服务器并分发到 `tasks.get`。限流计数与访问记录各有改动。
4. 构造重放：从身份取限定租户，经 `NameOf` 换成名字 `acme`；`GET /api/v1/tenants/acme/tasks/42`，复制请求头（含 `Authorization`），设 `Accept: application/json`，照搬来源地址、`Host` 与 TLS 状态；`Address` 把 `acme` 写进租户头。没有持久状态改变。
5. `Dispatch(MCP 请求的上下文, "api", 记录器, 重放)`：重放继承[接入端点](../../glossary.md) `mcp`，分派按 `/api` 选中 `api`；网关以同一枚令牌认定 alice，租户解析得到 acme，准入核对限定租户与 acme 一致、alice 是成员；配额层看到接入端点 `mcp` 受守卫的派生请求，不计数；handler 答 200 与任务的 JSON，审计层写出一行，访问记录写一行，带接入端点 `mcp`。审计行与访问记录各有改动。
6. 记录器收下 200 与应答体，未超限。工具结果的文本是应答体，`structuredContent` 是解析后的对象，SDK 写出 JSON-RPC 应答。

令牌签发之后 alice 被移出 acme 时，第 5 步由准入答 404，第 6 步得到 `isError` 为真、文本是那份 404 问题文档的结果，与经 HTTP 直接调用而 acme 不存在时准入层的作答相同（REQ-programmatic-access-006）。令牌没有限定租户时，第 4 步返回错误结果，不发重放。

### 工具的生成

`Init` 里依次：

1. 取 `core.Resources[http.Spec](reg)`，只留启用集里的模块的（见取材域）。
2. 解析每份 `Document`，逐条读 `paths` 下的 operation，没有 `x-speed-mcp` 的跳过。
3. 对扩展点名的每个服务器：配置里没有这个服务器时记一行 Info，跳过；有时按工具的形态建工具，建不成即以 `ErrUnsupportedOperation` 失败。所在 `Spec` 的 `Endpoint` 不是已声明的端名时，以包装了 `http.ErrUnknownEndpoint` 的错误失败。
4. 同一服务器上两个工具同名时以 `ErrToolConflict` 失败。

**导出的 operation 在下列情形下建不成工具**，这份清单是穷举的：

- 有参数在请求头或 cookie 里；
- 请求体的媒体类型不是 `application/json`；
- 有一个 2xx 应答既不是 `application/json`，也不是无体，或者一个 2xx 都没有；
- 查询参数的模式不是标量或标量的数组；
- 有参数名为 `body`，或者路径参数与查询参数同名；
- operation 的标识不合 MCP 的工具名写法：1 到 128 个字符，只含字母、数字、`_`、`-` 与 `.`；
- 路径项自带 `parameters`，或者一个参数、请求体、应答写成 `$ref`；
- 模式的 `$ref` 指向 `#/components/schemas/` 之外，或者模式自带 `$defs`；
- 路径参数与模板里的名字不一致或重名，或者参数的 `in` 不是路径、查询、请求头、cookie；
- 租户作用域的 operation 把 `tenant` 声明成非路径参数，调用方仍能点名租户；
- 导出扩展的形态不对。

**工具在这里一次建成并校验**：每个建成的工具在一个一次性的 SDK 服务器上登记一次，登记 panic 或出错都以 `ErrUnsupportedOperation` 失败。SDK 对不合法的模式在登记时 panic，对不合法的工具名只记日志，而请求期每条请求都新建服务器；启动时校验过的工具，请求期登记不会失败。

`Start` 里，`tenant.Addresser` 缺席、`Addressable()` 为假或 `tenant.NameResolver` 缺席时，从各服务器去掉租户寻址的工具，记一行 Warn 点名它们。随后逐个服务器写一行 Info：服务器名、端点、路径与工具名；没有工具的服务器记 Warn。

### 取材域

工具的生成按类型收集 `http.Spec`，取**启用集**，做减法（架构不变量 15）：工具调用在本进程里重放，只有本次运行的模块在本进程挂着路由，消解落选与自行关闭的模块不提供工具。**`AllResources` 覆盖不影响工具**：它点名的模块不在本进程运行，本进程没有它的路由，为它建的工具每次调用都会得到 404。使用说明按类型收集 `Instructions`，取材域与工具相同，覆盖同样不影响它：说明描述的是本进程提供的工具。

### 重放的构造

一次工具调用依次：

1. 按输入模式核对参数，不成立时返回错误结果，不发重放。
2. 租户名：租户寻址的工具经 `authn.FromContext` 从 MCP 请求的上下文取身份，读 `BoundTenant()`；没有限定租户时返回错误结果，不发重放。限定租户是内部标识，经 `NameOf` 换成租户名，换出空名时返回限定租户不存在的错误结果，不发重放。已删除租户的名字照样换得出，所以名册在场时另经 `Catalog.Get` 读它的行：名册里没有这一行或它已删除，返回同一个错误结果，不发重放，客户端据此重新授权；停用的租户照常重放，由请求侧作答（[ADR-tenant-deletion](../../adr/adr-tenant-deletion.md)）。`NameOf` 或 `Catalog.Get` 返回错误时不发重放，按分派拒绝作答：错误结果的文本是状态为 503 的问题文档，不要求重新授权。
3. 路径：把模板里的 `{名}` 换成参数值，逐段转义。字符串原样，数字按 JSON 的字面写法，布尔写 `true` 或 `false`。租户名同样填进 `{tenant}`。
4. 查询：标量写一次；数组按元素各写一次同名参数。
5. 请求体：`body` 参数按 JSON 写出，带 `Content-Type: application/json`；没有给出时不带请求体。
6. 请求头：复制 MCP 请求的请求头，去掉描述 MCP 消息本身的 `Content-Type`、`Content-Length`、`Content-Encoding`、`Accept`、`Accept-Encoding`、`Last-Event-ID` 与以 `Mcp-` 开头的头，去掉逐跳头 `Connection` 及它点名的头、`Keep-Alive`、`Proxy-Authenticate`、`Proxy-Authorization`、`TE`、`Trailer`、`Transfer-Encoding` 与 `Upgrade`；再设 `Accept: application/json`。`Authorization` 与 `Cookie` 留下，重放以 MCP 请求的同一凭据认证；`Accept-Language` 留下，错误文本的语言与 MCP 请求一致；`Origin` 与来源地址头留下，跨源层与限流看到同一个来源。
7. 连接属性：`RemoteAddr`、`Host`、`TLS` 与协议版本取自 MCP 请求。
8. 租户：租户寻址的工具调用 `Addresser.Address(重放, 租户名)`，失败时返回错误结果，不发重放。
9. 上下文：新建一个上下文，随 MCP 请求的上下文取消，带同一期限，不带它的任何值。身份、租户、logger 与排空信号都由目标端点的链重新建立；带上 MCP 请求的值，目标端点的层会读到另一条链写下的事实。接入记录也不经这个上下文传递，由分派从 MCP 请求的上下文取得。
10. 分派：`Dispatch(MCP 请求的上下文, 目标端点, 记录器, 重放)`，重放的接入端点是 MCP 请求的接入端点。记录器收下状态码、响应头与应答体，应答体收到 `max-result-bytes` 为止，超出的写入返回错误。它不实现 `Flusher` 与 `Hijacker`：建不成工具的那些形态已经排除了流式应答。随后按工具结果一节的表转换。

### 限流的记账

一次工具调用在配额层只计一次，记在服务器所在端点名下（[ADR-ratelimit-dimension](../../adr/adr-ratelimit-dimension.md)）：

- 服务器所在端点受配额层守卫时，MCP 请求在那里计数。MCP 请求没有租户上下文，租户段取令牌的限定租户，按限定租户在这个端点上的额度判定；令牌没有限定租户时不带租户段，按全局层判定。重放的接入端点受守卫，目标端点的配额层不再计数。`initialize`、`tools/list` 与没有走到重放的工具调用同样各计一次。
- 服务器所在端点不受守卫时，重放在目标端点的配额层计数，记在接入端点即服务器所在端点名下，租户取重放解析出的租户；不派生重放的消息不计数。

服务器所在端点的额度与窗口可以经 `ratelimit.endpoint-limits` 单设，也可以按租户调（见 [ratelimit](design-ratelimit.md) 的设置项）。批量消息答 400，一个 MCP 请求因而只带一条消息，按 MCP 请求计数也就是按消息计数。地址防护层对待重放：服务器所在端点受它守卫时，重放不再占令牌，应答照常按状态码加罚（见 [ratelimit](design-ratelimit.md) 的地址防护层）。

### 阶段行为

| 阶段 | 行为 |
|---|---|
| `Prepare` | 读配置并校验；`servers` 为空时表态关闭。 |
| `Init` | 取 `Router` 与 `Dispatcher`；按工具的生成建工具，收集并合成各服务器的使用说明；为每个服务器取端点、以 `Route` 挂 `POST` 路由；取得到 `authz.Gate` 时以 `Open(POST, path)` 登记各服务器的路由。 |
| `Start` | 按 `tenant.Addresser` 与 `tenant.NameResolver` 定下租户寻址的工具，写诊断。 |

其余阶段无动作。请求由入口模块的监听交来，本模块不持有需要停止的资源。

## 错误与失败语义

启动期的失败一律终止启动：

| 错误 | 判据 | 错误点名 |
|---|---|---|
| `ErrInvalidConfig` | 配置取值错误：服务器名不合写法、缺 `endpoint` 或 `path`、路径不是规整写法或带动态段、`max-result-bytes` 不为正、条目里有认不出的键 | 完整键路径与原值，认不出的键另带可用的键 |
| `http.ErrUnknownEndpoint`（包装） | 服务器或导出 operation 所在的 `Spec` 点名的端点未声明 | 服务器名或模块名，与可用的端名 |
| `ErrUnsupportedOperation` | 导出的 operation 建不成工具 | 模块名、operation 标识与建不成的原因 |
| `ErrToolConflict` | 同一服务器上两个工具同名 | 服务器名、工具名与两处来源的模块名 |
| `ErrInvalidInstructions` | 一份使用说明的 `Server` 不合服务器名的写法，或 `Text` 为空 | 声明它的模块名与不合之处 |

`Init` 要为一个服务器登记开放时，先问授权门 `(POST, path)` 是否已有声明。授权门只按方法与路径记，不论端点，所以别的模块在另一个端点上声明过同一方法同一路径也算；此时登记开放会抹掉那份声明，`Init` 以 `ErrInvalidConfig` 失败，点名服务器、端点与路径。本模块自己的两个服务器挂同一路径不在其列。

两个服务器在同一端点上挂同一路径，或服务器的路径与端点上的其他路由冲突，由入口模块在 `Serve` 以 `http.ErrRouteConflict` 报出。

一次工具调用的失败都写成工具结果，不改变 MCP 请求的状态码（见工具结果一节）。MCP 请求的上下文取消时，重放随之取消，客户端收不到结果；本模块自身的 panic 由所在端点的兜底层接住，答 500。

### 非保证

以下各条落在本模块的承诺之外，按例举列出：

- **错误结果不表示操作没有生效。** 应答体超限、MCP 请求中途断开时，操作可能已经执行完毕。
- **重放不经目标监听的套接字级限制**：读取请求头的时限、请求头大小与 TLS 握手都只作用于 MCP 请求自己。
- **工具集合在进程的生命期内不变。** 运行期设置关掉的能力，它的工具仍在列表里，调用得到该操作自己的应答。

## 并发与事务边界

服务器与工具在 `Init` 建成、`Start` 定下，此后只读，多个协程可以并发读。每个 MCP 请求各建一个 SDK 服务器对象，彼此不共享；工具调用在该请求的处理协程里同步重放。

本模块不写存储，不开事务。重放是另一次请求，目标端点的链与 handler 在里面开的事务与 MCP 请求无关。

## 扩展点

**导出新的工具不修改本模块**：声明 operation 的模块给它加 `http.ExportTool` 选项、重新生成片段即可（见 [http](http/design-http.md) 的工具导出）。为服务器补充使用说明同样只需在模块的 `Resources` 里加一份 `Instructions`。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 模块、配置与服务器路由，批量消息的拒绝 | 已实现 | `pkg/mcp` |
| 从契约片段生成工具 | 已实现 | `pkg/mcp` |
| 重放与工具结果 | 已实现 | `pkg/mcp` |
| 租户寻址的工具：取限定租户、换名与写入判定 | 已实现 | `pkg/mcp` |
| 限定租户已删除时不发重放，提示重新授权 | 已实现 | `pkg/mcp` |
| 限定租户的换名或名册读取失败时不发重放，答 503 问题文档 | 已实现 | `pkg/mcp/tenant.go` `(*tool).tenantName`、`tenantLookupFailure` |
| 资源类型 `Instructions` 与服务器的使用说明 | 已实现 | `pkg/mcp` |
