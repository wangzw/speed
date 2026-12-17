# mcp

mcp 位于入口模块之上：它在配置点名的端点上挂具名的 MCP（[REF-mcp](../../references.md)）服务器，把启用模块导出的 operation 作为工具提供给 agent（REQ-programmatic-access-006）。它不实现任何操作，也不判定访问：它把一次工具调用构造成一个 HTTP 请求，经入口模块的进程内分派交给 operation 所在的端点，认证、租户解析、准入、审计与授权都在那个端点的链上发生（[ADR-mcp-tools-from-operations](../../adr/adr-mcp-tools-from-operations.md)）。成功应答为 `text/event-stream` 的 operation 建为推送工具：调用期间 mcp 持续读取目标事件流，把每条完整事件作为进度通知送到这次工具调用的应答流上（[ADR-mcp-push-tools](../../adr/adr-mcp-push-tools.md)、REQ-programmatic-access-010）。启用模块声明的 [MCP 事件](../../glossary.md)由 agent 经 MCP 的 events 扩展（[REF-mcp-events](../../references.md)）订阅：mcp 先以订阅者的凭据重放一次[把关接口](../../glossary.md)，获准之后从事件的来源读出事件，写在这次订阅的应答流上。读职责清单前应持有的一句话心智模型是：MCP 服务器是从 MCP 协议到 HTTP 接口的网关，每次工具调用都在进程内转成一次 HTTP 调用，这次调用受到的判定与以同一凭据直接调用时相同；能不能订阅一种 MCP 事件，也由一次这样的调用决定。

职责、术语表与外部接口契约是第一遍，契约给出 MCP 事件的声明、配置、MCP 端点、普通工具与推送工具的形态以及事件订阅的协议行为；核心算法与流程以[走查](#走查)开头，随后依次说明推送工具的调用、MCP 事件的一次订阅、工具的生成、普通工具的重放、推送工具的流式重放与订阅的运行；依赖、UML 图与核心数据结构供查阅；错误与失败语义里的非保证是最后的自检项。

## 职责

- 为每个 MCP 服务器在它点名的端点上挂一条 `POST` 路由，经官方 Go SDK（[REF-mcp-go-sdk](../../references.md)）的可流式 HTTP 传输在无状态模式下应答，提供工具与 MCP 事件（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）。
- 在 `Init` 读启用集里各模块的 `http.Spec` 片段，为每个导出的 operation 在它点名的服务器上建一个工具，定出名字、说明、注解、输入模式与输出模式；成功应答为 `text/event-stream` 的 operation 建为推送工具，不给输出模式；导出的 operation 不能成为工具时启动失败。
- 把工具清单的构造与按装配的筛选实现为纯子包 `pkg/mcp/manifest`，供本模块与离线生成器共用；这个包不读注册表、不取能力、不碰生命周期、不在 import 时登记模块。
- 把普通工具的参数构造成 HTTP 请求，带上 MCP 请求的凭据与连接属性，经 `http.Dispatcher` 交给 operation 所在端点的监听，再把应答转成工具结果。
- 为推送工具检查协议版本与进度令牌，调用期间经流式重放持续读取目标事件，把每条完整事件作为 `notifications/progress` 发在这次工具调用的应答流上；事件流结束、调用方关闭请求或服务端排空时结束调用，不存储、不补发事件（REQ-programmatic-access-010、012、013、014，[ADR-mcp-push-tools](../../adr/adr-mcp-push-tools.md)）。
- 为租户寻址的工具取得租户：`tenants` 作用域的 operation 导出的工具，以及目标端点由租户解析层守护的 operation 导出的工具，都是租户寻址的工具；调用时取 MCP 请求身份的[限定租户](../../glossary.md)，经 `tenant.NameResolver`（`NameOf`）换成租户名，再经 `tenant.Addresser` 写进重放的请求。限定租户不存在或已删除时在任何重放之前拒绝这次调用，答复提示客户端重新授权并选定租户；写入或换名不可用时不提供这些工具，并写一行诊断（REQ-programmatic-access-011）。
- 把启用模块为各服务器声明的使用说明合成一份，在应答 `initialize` 时交给客户端。
- 收集启用模块声明的 MCP 事件，交付登记来源的 `events.Registry`；启动时核对声明、把关接口与来源，有一项不成立时启动失败。
- 应答 `events/list` 与 `events/stream`：订阅打开之前重放一次把关接口，订阅期间每隔 5 分钟再重放一次，答复不允许时拒绝或结束订阅；获准的订阅从客户端给出的[事件位置](../../glossary.md)之后读起，把事件与心跳写在应答流上，服务端排空时结束。
- 取得到 `authz.Gate` 时把各服务器的路由登记为开放：MCP 请求本身不作授权，工具调用的授权落在重放上，事件订阅的授权落在把关接口的重放上。

### 非职责

- **不判定访问。** 一次工具调用是否获准，由重放经过的链判定，与以同一凭据经 HTTP 调用同一操作的判定相同。订阅 MCP 事件是否获准，由把关接口的重放经过的链判定，本模块只把它的答复换算成准许、拒绝或无法判定。本模块不读权限，从身份取限定租户，用来填写重放的租户，并在发出重放之前拒绝限定租户不存在或已删除的调用；打开订阅时另把账户与限定租户告诉事件的来源；账户是不是限定租户的成员，由目标端点的准入层核对。工具调用没有绕开那条链的路径。
- **不承担授权流程。** 未认证的 MCP 请求得到网关的 401，客户端经授权码模块发布的元数据找到授权入口，令牌由令牌端点签发（[authn-authorize](authn/design-authn-authorize.md)）。
- **不决定哪些 operation 是工具。** 这由声明 operation 的模块经 `http.ExportTool` 决定（见 [http](http/design-http.md) 的工具导出）。
- **不提供资源、提示与补全，不向客户端发起请求，不保存会话**（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）。推送工具发出的进度通知是这次工具调用应答的一部分，不是服务端发起的请求，也不是独立的推送通道；MCP 事件写在 `events/stream` 这次请求的应答上。两者都不需要会话。
- **不保存 MCP 事件与订阅。** 事件由提供它的模块从持久保存的数据里读出，断线之后的补送靠来源从事件位置重读；订阅的状态由客户端保存。
- **不持久化、不补发推送工具的事件。** 它们只在打开的工具调用期间转发；调用方断开、调用已结束或写入落在别的副本时产生的提示不保留，回读权威数据由调用方经其他工具完成（[ADR-mcp-push-tools](../../adr/adr-mcp-push-tools.md)）。

## 术语表

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| MCP 服务器 | MCP server | 本文 | `mcp.servers` 下的一个具名条目：挂在一个端点的一条路径上，提供导出声明里点了它名字的工具。 |
| 导出的 operation | exported operation | 本文 | 声明时带 `http.ExportTool` 选项的 operation。 |
| 重放 | replay | 本文 | 为一次工具调用或把关接口的一次执行构造的 HTTP 请求，以及经进程内分派把它交给目标端点所在监听的这一步。 |
| 目标端点 | target endpoint | 本文 | 导出的 operation 或把关接口所在 `http.Spec` 的 `Endpoint` 点名的端点。 |
| 租户寻址的工具 | tenant-addressed tool | 本文 | 由 `tenants` 作用域的 operation，或目标端点由租户解析层守护的 operation 导出的工具。 |
| 普通工具 | ordinary tool | 本文 | 成功应答为 JSON 或无体的导出 operation 建成的工具，与推送工具相对。 |
| 推送工具 | push tool | 本文 | 由成功应答为 `text/event-stream` 的 operation 导出的工具；一次调用持续到事件流结束、调用方取消或停机排空。 |
| 流式重放 | streaming replay | 本文 | 推送工具调用时构造的重放，逐条读取目标端点的 SSE 应答并转成进度通知，不缓冲整段应答体。 |

## 外部接口契约

本模块交付 `events.Registry`，供模块登记 MCP 事件的来源；它定义一种资源类型 `Instructions`，供模块为服务器声明使用说明，并以接口包 `pkg/mcp/events` 规定模块怎样提供 MCP 事件。它对外承诺的是模块名、配置键、资源类型 `Instructions`、导出包 `pkg/mcp/manifest` 的接口、接口包 `pkg/mcp/events` 的接口、MCP 端点的协议形态、工具的形态与事件订阅的协议行为。

### 模块

```go
core.Module{
    Name: "mcp",
    Requires: []core.Requirement{
        {Token: (*http.Router)(nil)},
        {Token: (*http.Dispatcher)(nil)},
        {Token: (*tenant.Addresser)(nil), Optional: true},
        {Token: (*tenant.EndpointTenancy)(nil), Optional: true},
        {Token: (*tenant.NameResolver)(nil), Optional: true},
        {Token: (*tenant.Catalog)(nil), Optional: true},
        {Token: (*log.Logger)(nil), Optional: true},
    },
    Provides: []core.Provision{
        {Token: (*events.Registry)(nil), Exclusive: true},
    },
    Resources: []any{schema()}, // mcp.max-result-bytes、mcp.max-event-bytes、mcp.servers
    Prepare: ..., Init: ..., Start: ...,
}
```

**`Requires` 约束的主体是把本模块纳入命令的每个宿主。** `Router` 与 `Dispatcher` 必需：挂路由与重放都经入口模块。`tenant.Addresser` 可选，缺席时租户寻址的工具不提供；它列进 `Requires`，是为了让租户解析模块在 `Start` 关闭取法的登记窗口、定下选定的取法之后，本模块的 `Start` 才判定写入是否可用。`tenant.EndpointTenancy` 可选，在场时据它认出目标端点在租户解析层守护清单里的 operation 也是租户寻址的工具；它列进 `Requires`，是为了让租户解析模块的 `Init` 先于本模块的 `Init`，本模块建工具时守护清单已经登记；缺席时只有 `tenants` 作用域的 operation 导出的工具租户寻址。`tenant.NameResolver` 可选，缺席时租户寻址的工具同样不提供：限定租户是内部标识，换不成名字就写不进重放。`tenant.Catalog` 可选，在场时据它认出名册里没有或已删除的限定租户；缺席的装配没有名册，也就没有已删除的租户。`Logger` 可选，在场时 SDK 的日志与本模块的诊断写进它；SDK 自身低于 Warn 的日志行按 Debug 写出，Warn 与 Error 保持原级别，无状态模式下每个请求的几条生命周期行因此不会涌进 Info。`authz.Gate` 不列入 `Requires`，在 `Init` 经 `core.Resolve` 取用。`events.Registry` 排他交付，依赖闭包因而不会把本模块带进参与集，宿主在命令树上点名 `mcp.ModuleName`。提供 MCP 事件的模块把它列为可选依赖，本模块的 `Init` 先于它们的 `Init`，它们登记来源时，MCP 事件的声明已经核对完毕。

### 导出包 `pkg/mcp/manifest`

工具清单的构造与按装配的筛选是一个导出的纯子包 `pkg/mcp/manifest`：本模块的 `Init` 与 `Start` 调它，离线生成工具清单的构建工具也调它。它不读注册表、不取能力、不碰生命周期、不在 import 时登记模块，只 import `pkg/core`、`pkg/http` 与官方 Go SDK。它对外给出：

```go
type Tool struct {
    Definition       *mcpsdk.Tool
    Module           string
    Endpoint         string
    Method           string
    Path             string
    PathParams       []string
    Query            []string
    Body             bool
    SuccessMediaType string
    Stream           bool
    Tenanted         bool
}

type Server struct {
    Name  string
    Tools []Tool
}

type Options struct {
    DeclaredEndpoints        []string
    TenantResolvingEndpoints []string
    Servers                  []string
    CheckEndpoint            func(endpoint string) error
    OnUnknownServer          func(module, operation, server string)
}

type Offering struct {
    TenantedReason string
    PathReason     func(method, path, pathParams []string) string
}

type Dropped struct {
    Reason string
    Tools  []string
}

func Build(specs []core.Resource[speedhttp.Spec], opts Options) ([]Server, error)
func BuildOperation(specs []core.Resource[speedhttp.Spec], operationID string, opts Options) (Tool, error)
func FilterForOffering(servers []Server, offering Offering) (kept []Server, dropped []Dropped)

var (
    ErrUnsupportedOperation = errors.New("mcp: an exported operation cannot be a tool")
    ErrToolConflict         = errors.New("mcp: two tools on one server share a name")
    ErrUnknownOperation     = errors.New("mcp: no operation has this identifier")
)
```

`Build` 按片段、路径、方法与服务器列出的次序为每个配置的服务器建工具，返回的服务器按名字升序，每个配置的服务器都有一项（没有工具的也有条目），服务器的工具保持运行期的次序。`Options` 的 `DeclaredEndpoints` 与 `TenantResolvingEndpoints` 分别是已声明的端名与解析租户的端名；`Servers` 是配置里的服务器名集合；`CheckEndpoint` 非空时，`Build` 在构造并校验工具之后调用它判断 `Spec` 的端点，返回非空错误时以既有的外层文本包装，为 nil 时按 `DeclaredEndpoints` 判断端点；`OnUnknownServer` 在每个导出 operation 点名未配置的服务器时被调用，本模块据它写出那行 Info，离线生成器可传 nil。`Build` 不按启用集筛选，调用方只传入要取材的 `Spec` 资源。`Tool.SuccessMediaType` 是成功应答的基媒体类型：推送工具为 `text/event-stream`，任一 2xx 应答声明了应答体时为 `application/json`，全部 2xx 应答都无体时为空串；`Stream` 表示推送工具，`Tenanted` 表示租户寻址的工具。

`Build` 对不能成为工具的 operation、两个工具同名与端点检查不通过，仍沿用原错误文本：`ErrUnsupportedOperation` 与 `ErrToolConflict` 由本包声明，`pkg/mcp` 以同一错误值转出，`errors.Is` 在两个包上都成立；本模块把 `Router.Endpoint` 交给 `Options.CheckEndpoint`，宿主自备的 `Router` 因而保留自己的接受范围与拒绝文本，内置 `Router` 的端点错误仍包装 `http.ErrUnknownEndpoint`。

`BuildOperation` 按标识取一个 operation，不论它有没有导出扩展，返回与 `Build` 为它建出的相同的 `Tool`，核对与错误也相同；本模块用它建把关接口的重放。片段里没有这个标识时返回包装 `ErrUnknownOperation` 的错误，出现不止一次时返回包装 `ErrUnsupportedOperation` 的错误。`Options` 的 `Servers` 与 `OnUnknownServer` 对它不起作用。

`FilterForOffering` 返回装配能提供的工具与按原因分组的被去掉的工具，不改动入参。`Offering.TenantedReason` 非空时去掉所有租户寻址的工具并忽略 `PathReason`；为空时对每个租户寻址的工具调用 `PathReason`，返回非空原因时去掉它。`Dropped` 按原因升序，同一原因下的工具名按升序；普通工具不受影响。离线生成器据此得到与运行期相同的工具清单；本模块的 `Start` 据返回的 `Dropped` 写出与原先相同的 Warn，并把保留的工具装回各服务器。

### 接口包 `pkg/mcp/events`

模块经这个[接口包](../../glossary.md)提供 [MCP 事件](../../glossary.md)。MCP 的 events 扩展（[REF-mcp-events](../../references.md)）定义 agent 怎样订阅事件、服务器怎样送出事件；接口包只规定模块声明什么、事件怎样读出。

提供一种 MCP 事件要做两件事：把声明 `Type` 放进模块的 `Resources`；在 `Init` 里取得 `Registry`，登记读取这种事件的来源 `Source`。声明在模块实例建成之前就要确定，来源依赖建成的实例，所以两者分开给出。模块把 `Registry` 列为可选的构造期依赖，取不到时不登记，模块的其他功能不受影响。

```go
type Type struct {
    Name               string          // 事件在协议上的名字，在启用集内唯一
    Title, Description string          // 给客户端展示；Description 必填
    Servers            []string        // 提供这种事件的 MCP 服务器名
    Arguments, Payload json.RawMessage // 订阅参数与事件内容的 JSON Schema，根是对象
    Guard              string          // 把关接口的 operation 标识
}

type Registry interface {
    Register(name string, source Source) error
}

type Caller struct {
    Account string
    Tenant  string
}

type Source interface {
    Open(ctx context.Context, caller Caller, arguments json.RawMessage) (Stream, error)
}

type Stream interface {
    Latest(ctx context.Context) (cursor string, err error)
    Read(ctx context.Context, after string, notBefore time.Time) (Page, error)
    Changed() <-chan struct{}
    Close()
}

type Page struct {
    Events    []Event
    Cursor    string // 来源检查到的事件位置
    Truncated bool   // 给定位置之后有事件丢失或被跳过
    More      bool   // 来源还没有读到末尾
}

type Event struct {
    ID      string
    Cursor  string // 这条事件之后的位置
    Time    time.Time
    Payload any // 序列化为符合 Type.Payload 的 JSON 对象
}

var (
    ErrEnded            = errors.New("events: the source has ended")
    ErrInvalidArguments = errors.New("events: the subscription's arguments are invalid")
)
```

`Register` 拒绝空的来源、已经登记过的名字，以及 `Init` 之后的调用。`Guard` 点名[把关接口](../../glossary.md)；`Open` 被调用时，调用方已经通过把关接口，来源不再判断权限。把关接口只收到与它的参数同名的订阅参数，其余参数只能在它准许的范围内缩小事件的范围。`Caller` 说明谁在订阅：请求所代表的账户，与访问令牌的[限定租户](../../glossary.md)；端点的链没有认定的一项为空。事件属于某个账户或租户时，来源只给出属于 `Caller` 的事件。

每个 `Source` 与它打开的 `Stream` 遵守下列约定：

- [事件位置](../../glossary.md)由来源定义，其他各方不解释它。来源给出的事件位置是合法的 UTF-8，长度在 1 到 4096 字节之间，服务重启之后仍然有效。只把事件留在内存里的来源做不到这一点，不能经这个接口提供事件。
- `Latest` 返回现有全部事件之后的事件位置。已经写入、`Read` 还不会给出的事件算在这个位置之后。
- `Read` 从给定的事件位置之后读起，由早到晚给出事件；`notBefore` 非零时不给出早于它的事件。从同一个事件位置重读时次序不变，重新订阅和服务重启之后也是如此。
- 一条事件的 `ID` 在每次送出时都相同，同一种事件里没有别的事件用它。客户端凭 `ID` 去重。
- `Page.Cursor` 是来源检查到的事件位置。被订阅参数筛掉的事件也算检查过，一页全被筛掉时它照样前进；`Read` 还不会给出的事件总在它之后。`Page.More` 为真时调用方不等信号，接着再读；还不会给出的事件不使 `More` 为真。置了 `Truncated` 或 `More` 的一页，`Cursor` 与给定的位置不同。
- 事件位置不认识或已经过期都不是错误。来源从仍然保留、不早于 `notBefore` 的第一条事件重新读起，并置 `Truncated`；`notBefore` 使它越过本该给出的事件时同样如此。位置比来源现有的还靠后、会把以后的事件挡住时，例如存储从备份恢复之后，也算不认识。某个位置之后的事件都还在时，这个位置没有过期。
- 置了 `Truncated` 的一页不带事件，它的 `Cursor` 是重新读起的位置，调用方随即从这里再读。调用方先把这个位置交给客户端再送事件，送到一半断开时客户端仍能从这里续读。
- `Changed` 返回的通道在 `Read` 可能有新内容可给，或来源已经结束时关闭，它只是信号，不带内容。调用方先取通道再读，读与等待之间发生的事件因此不会漏掉；没有信号时调用方也会隔一段时间读一次，丢失一次信号只造成延迟。
- `Open` 收到的订阅参数是符合 `Arguments` 的 JSON 对象，客户端没有给出时是 `{}`。
- `Open`、`Latest` 与 `Read` 的错误分三类：包装 `ErrInvalidArguments` 的表示模式允许而来源不接受的参数；包装 `ErrEnded` 的表示来源已经结束，也没有事件可读了；其他错误都是暂时的失败，调用方可以在同一个 `Stream` 上再次调用。来源结束时还有事件没有读完的，`Read` 先把它们给完；`Open` 不知道位置，只在来源没有为这次订阅保留任何事件时返回 `ErrEnded`。
- `Open` 的上下文在订阅结束时取消，来源可以留用；`Latest` 与 `Read` 的上下文只管这一次调用，可能早于订阅结束。同一个 `Stream` 的方法不会并发调用，`Close` 只调用一次。

### MCP 事件的声明与登记

`Init` 收集启用集里的 `events.Type`，`Start` 核对来源。下列情形使启动失败，错误包装 `ErrInvalidEventType` 并点名模块与 MCP 事件，这份清单是穷举的：

- 名字为空，或者与另一份声明重名；
- 说明为空；
- `Arguments` 或 `Payload` 不是合法的 JSON Schema（[REF-json-schema](../../references.md)），根没有直接写 `type: object`（根是 `$ref` 或者把类型写成数组都不算），或者引用了这份模式之外的模式；
- `Arguments` 带有 `x-mcp-header` 注解：events 扩展要求服务器据它核对请求头，本模块不支持；
- `Guard` 为空，没有 operation 以它为标识，它对应的 operation 不是以 JSON 应答的 `GET`，或者从它建不成重放；
- 把关接口有一个必填参数，它不是租户路径参数，也不是 `Arguments` 的属性；
- 声明了 MCP 事件而没有登记来源；
- 登记时来源为空，名字没有声明过或已经登记过，或者登记发生在本模块的 `Init` 之前、`Start` 开始之后。

`Servers` 点名的服务器不在配置里时记一行 Info，跳过。没有服务器可用的 MCP 事件不提供，来源仍须登记；它的把关接口所在端点也不必声明，端点核对只针对配置中的服务器会提供的 MCP 事件，如同它只针对配置中的服务器上的工具。把关接口是租户寻址的、而装配写不进租户名时，这种 MCP 事件与租户寻址的工具一样不提供，记一行 Warn。没有配置服务器时本模块关闭，声明不核对。

### 配置

```yaml
mcp:
  max-result-bytes: 1048576
  max-event-bytes: 1048576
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
- `max-result-bytes`：一次重放的应答体上限，用于普通工具的成功应答与任一工具缓冲的错误应答体，缺省 1 MiB，必须为正。
- `max-event-bytes`：一条事件的字节上限，缺省 1 MiB，必须为正。推送工具调用中单条 SSE 事件超过它时，调用以错误结果结束。一条 MCP 事件的内容写成 JSON 后超过它时，这条事件被跳过，订阅继续。

各项只从主配置源取值。取值错误在 `Prepare` 以 `ErrInvalidConfig` 失败，错误点名完整键路径与原值；服务器条目里认不出的键同样失败，错误点名可用的键。

### MCP 端点

- 每个服务器在点名的端点上以 `Endpoint.Route` 挂 `POST <path>`。`GET` 与 `DELETE` 得到该端点的 405 加 `Allow: POST`（见 [http](http/design-http.md) 的路由引擎）。
- 应答是 `application/json` 的 JSON-RPC 消息，不发 `Mcp-Session-Id`；协议版本在 SDK 支持的集合里协商。推送工具的 `tools/call` 例外：这次请求的应答是一段 `text/event-stream`，进度通知与最终的 JSON-RPC 结果都在它上面写出；获准的 `events/stream` 同样以一段 `text/event-stream` 应答，见[事件订阅](#事件订阅)。其余请求（包括 `tools/list`、`initialize` 与普通工具的调用）仍以 JSON 应答。判断一条请求是不是推送工具调用，看它的方法 `tools/call` 与工具名。
- 请求体是 JSON 数组，即一组批量消息时，经入口模块的 `Fail` 答 400，不交给 SDK（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)）。
- SDK 对不合适的 `Content-Type` 或 `Accept` 答纯文本的 415 或 400，这些是协议层的应答，沿用原样。
- 服务器信息的名字是服务器名，版本是宿主二进制的 main 模块版本，取 `runtime/debug.ReadBuildInfo` 的 `Main.Version`；没有版本信息的构建与取不到构建信息的构建都报 `(devel)`。应答 `initialize` 时带上该服务器的使用说明，没有说明时不带。服务器声明工具能力；请求的协议版本是 2026-07-28 或更晚、服务器又提供至少一种 MCP 事件时，另声明扩展 `io.modelcontextprotocol/events`。两者都不声明列表变更通知。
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
- **输出模式**只在成功应答体的模式是对象时给出，根上写 `type: object`：根是一个 `$ref` 时就地解引用，被引用的组件成为根。推送工具不给输出模式。
- 两种模式里经 `#/components/schemas/` 引用的模式搬进 `$defs`，引用改写为 `#/$defs/`，它们传递引用的模式一并搬入。

**推送工具由 SSE 成功应答建出。** operation 的 2xx 应答恰好一个、且它只声明 `text/event-stream` 一种媒体类型时，建为推送工具；输入模式与普通工具相同。调用要在 2026-07-28 或更晚的协议上，并在 `tools/call` 的 `_meta` 里带进度令牌（字符串或数字）；不满足的调用在重放之前以错误结果拒绝。调用期间，每条带 `data` 的完整 SSE 事件成为该工具调用应答流上的一条 `notifications/progress`：进度令牌按调用方给出的值回显（字符串逐字，数字为 SDK 解码后的值），`progress` 从 1 递增，`message` 是事件 `data` 原文（多行按换行连接），`_meta` 的保留键 `io.speed/sse` 带 `{event, id}`（没有 `event:` 时取 `message`，没有 `id:` 时省略）。`retry` 与注释忽略。工具调用保持到事件流结束、调用方关闭请求或服务端排空；事件不缓冲、不存储、不补发（[ADR-mcp-push-tools](../../adr/adr-mcp-push-tools.md)）。

工具分类与流式记录器判断媒体类型时都按基类型比较：用 `mime.ParseMediaType` 取小写媒体类型，参数与大小写不参与判定，例如 `text/event-stream; charset=utf-8` 仍是 SSE 应答。

**租户寻址的工具从令牌的限定租户取得租户。** `tenants` 作用域的 operation 路径以 `/{tenant}/` 开头，`tenant` 本就是一个路径参数；目标端点由租户解析层守护的 operation 路径里没有租户名，租户同样从令牌取得。两类工具的输入模式都去掉 `tenant` 属性（若有），调用方不能点名租户：租户取自 MCP 请求身份的限定租户（[ADR-authn-bound-tenant](../../adr/adr-authn-bound-tenant.md)），令牌没有限定租户时，调用得到错误结果。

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
| 推送工具：目标 SSE 事件流正常结束 | 不带内容（空成功结果） |
| 非 2xx | `isError` 为真，文本是应答体原文；应答体为空时是状态码与它的标准说明 |
| 未发出：参数不成立 | `isError` 为真，文本点名出错的参数 |
| 未发出：推送工具的调用协议版本早于 2026-07-28，或缺进度令牌，或令牌不是字符串或数字 | `isError` 为真，文本点名缺少或不合要求的条件 |
| 未发出：令牌没有限定租户 | `isError` 为真，文本说明这次访问没有限定租户，要重新授权并选定租户 |
| 未发出：限定租户换出空名、名册里没有它，或它已删除 | `isError` 为真，文本说明限定的租户不存在，要重新授权并选定租户 |
| 未发出：租户名写不进重放 | `isError` 为真，文本说明写入失败的原因 |
| 未发出：分派拒绝，或限定租户的换名、名册读取失败 | `isError` 为真，文本是状态为 503 的 RFC 9457（[REF-rfc9457](../../references.md)）问题文档 |
| 推送工具：2xx 应答的媒体类型不是 `text/event-stream` | `isError` 为真，文本点名媒体类型；不发出通知 |
| 推送工具：SSE 帧不合法，或单条事件超过 `max-event-bytes` | `isError` 为真，文本点名不合法或超限与上限；停止读取与重放 |
| 推送工具：目标 handler 以 `nethttp.ErrAbortHandler` 在应答头写出后中止 | `isError` 为真，文本说明事件流异常结束；已发出的通知不撤回 |
| 推送工具：目标 handler 以其他 panic 在应答头写出后中止 | 恢复层不再写应答，流被静默结束；工具得到空成功结果，与正常结束不可区分 |
| 推送工具：调用方关闭请求或 MCP 服务器所在端点排空 | 调用结束；调用方断开时结果无从送出，服务端排空时空成功结果 |
| 推送工具：客户端断流使进度通知写不出 | 调用停止、重放取消；客户端收不到结果 |
| 缓冲的应答体超过 `max-result-bytes`（普通工具的成功应答或任一工具的错误应答体） | `isError` 为真，文本写明超限与上限 |

参数不成立指：缺必填的路径参数，出现输入模式没有声明的参数，路径参数的取值不是标量或不能充当一个路径段（为空、为 `.` 或 `..`、含 `/`），查询参数的取值不是标量或标量的数组。请求体的校验交给 operation 自己：绑定失败的 400 与 422 照常成为错误结果；参数不成立与其余重放前拒绝返回纯文本错误结果，不合成问题文档。参数核对不按输入模式做完整的 JSON Schema 类型校验，标量按 JSON 字面量写入路径或查询，具体类型由 operation 的 HTTP 绑定校验。JSON-RPC 层面的错误，例如消息不合法、工具名不存在，由 SDK 按协议答出。

推送工具的事件流因调用方关闭请求或服务端排空而结束时，不产生错误结果：调用方断开时结果无从送出，服务端排空时调用以空成功结果结束。已经发出的通知不能撤回；中途失败的错误结果只说明事件流没有正常到终。推送工具只面向 2026-07-28 或更晚的协议。

本模块自己写出的结果文本是协议层的英文字面量，不是面向用户的产品文案，不随请求语言本地化。

### 事件订阅

服务器按 events 扩展应答 `events/list` 与 `events/stream`，送达方式只有推送。请求的协议版本早于 2026-07-28，或者服务器没有可提供的 MCP 事件时，扩展不声明，这两个方法按未知方法作答；`events/poll`、`events/subscribe` 与 `events/unsubscribe` 始终按未知方法作答。客户端没有声明这个扩展时照常应答，因为规范没有要求客户端声明。

`events/list` 在一页里按名字升序列出服务器提供的 MCP 事件，不随调用方变化；`cursor` 缺席、为 `null` 或为空串时视为没有游标，给出一页，其他游标得到 `-32602`。

`events/stream` 打开一次订阅。下表按核对的先后列出不打开订阅的情形，是穷举的；核对都在写出第一条消息之前完成：

| 核对 | 不成立时的应答 |
|---|---|
| `Content-Type` 是 `application/json` | 415，纯文本 |
| `Accept` 同时接受 `application/json` 与 `text/event-stream` | 400，纯文本 |
| 请求头 `MCP-Protocol-Version` 有且只有一个，`_meta` 里有协议版本，两者相同，并且是 `2026-07-28` | `_meta` 里没有时 `-32602`，版本不受支持时 `-32022`，其余 `-32020` |
| 请求头 `Mcp-Method` 有且只有一个，与消息的方法相同 | `-32020` |
| `_meta` 里有客户端能力，客户端能力与客户端信息都是对象 | `-32602` |
| 参数 `name` 是字符串 | `-32602` |
| 请求头 `Mcp-Name` 有且只有一个，解码之后与 `name` 相同 | `-32020` |
| `arguments`、`cursor`、`maxAgeMs` 与 `heartbeatMs` 的类型与取值范围合乎扩展的规定 | `-32602` |
| 服务器提供名为 `name` 的 MCP 事件 | `-32023` |
| `arguments` 只含 `Arguments` 声明过的属性（按名字精确比较，只差大小写的也算未声明），并且符合它的模式；没有给出时按 `{}` 核对 | `-32602` |
| 把关接口准许 | 见把关接口的答复表 |
| 来源打开订阅并给出起点 | 包装 `ErrInvalidArguments` 时 `-32602`，包装 `ErrEnded` 时 `-32023`，其他错误 `-32603` |

JSON-RPC 错误的 HTTP 状态码：`-32020`、`-32022` 与 `-32602` 为 400，其余为 200。

把关接口的重放与普通工具的重放构造相同。订阅参数里与把关接口的参数同名的属性，按工具参数的写法写进请求；其余属性不写。订阅参数只含声明过的属性，所以把关接口不会收到类型没有声明的参数。它的答复这样换算：

| 把关接口的答复 | 打开之前 | 订阅期间 |
|---|---|---|
| 2xx | 准许 | 订阅继续 |
| 403、404、410；租户寻址时，没有限定租户，限定租户不存在或已删除 | 拒绝，`-32024` | 终止，`-32024` |
| 401 | 拒绝，`-32024` | 结束，只写最终结果 |
| 400、422 | 拒绝，`-32602` | 终止，`-32602` |
| 其他答复、超时、分派被拒绝、限定租户的换名或名册读取失败 | 拒绝，`-32603` | 订阅继续，下一次照常核对 |

订阅期间的 401 表示打开订阅的凭据已经到期或被吊销，不表示账户失去访问，所以不写 `terminated`：客户端换上新的凭据重新订阅，吊销的凭据在重新订阅时由端点拒绝。

订阅打开之后，应答流上只有这次订阅的消息。每条消息是一个 SSE 的 `data:` 字段，不写 `event:`、`id:` 与注释，`_meta` 带订阅标识，即请求的 `id`：

| 消息 | 何时写出 |
|---|---|
| `notifications/events/active` | 订阅打开时的第一条；来源给出截断的一页，或者一条事件被跳过时，再写一条，`truncated` 为真 |
| `notifications/events/event` | 来源给出一条事件。时间按 UTC 写出（[REF-rfc3339](../../references.md)） |
| `notifications/events/heartbeat` | 距上一条消息满一个心跳间隔，带着来源已经检查到的事件位置 |
| `notifications/events/error` | 一次读取失败，`-32603`；订阅继续，稍后重读 |
| `notifications/events/terminated` | 订阅被终止：把关接口不再准许时按答复表，来源包装 `ErrInvalidArguments` 时 `-32602`，包装 `ErrEnded` 时 `-32023` |
| 请求的最终结果 | 紧接 `terminated`；服务端排空或凭据失效时单独写出，客户端据此得知可以重新订阅 |

`cursor` 为 `null` 或没有给出时从现有全部事件之后开始；给出时从它之后补送，`maxAgeMs` 是补送的时间下限，换算成 `notBefore`。应答里的事件位置从不为 `null`。心跳间隔缺省 30 秒，客户端的建议值收进 10 到 60 秒，结果写在 `active` 的 `heartbeatMs` 里。

应答与通知的文本只说明哪一项核对没有通过。把关接口的应答体、来源的错误与 panic 只写日志；日志不带订阅参数、事件位置与事件内容。

### 对宿主的要求

- **命令点名 `mcp` 与入口模块。** 要提供租户寻址的工具（含 `tenants` 作用域与目标端点解析租户的 operation），命令同时纳入租户解析模块与交付 `tenant.NameResolver` 的租户名册，且选定的取法支持写入；解析模块交付 `tenant.EndpointTenancy`，mcp 据它认出目标端点解析租户的操作。内建的 `header`、`subdomain` 与 `path` 都实现写入，但 `path` 只能替换配置的 `path-index` 段。`Start` 对每个租户寻址工具探测选定的 `Addresser`：路径不带租户段、而 `path` 取法会改写非租户段的工具（例如站内信推送订阅与收件箱读取）从服务器去掉并写一行 Warn；部署要提供这些工具须选 `header` 或 `subdomain` 取法。调用这些工具的令牌要带限定租户：授权码由用户在同意页选定，令牌交换由宿主的挂钩给出（见 [authn-authorize](authn/design-authn-authorize.md) 与 [authn-workload](authn/design-authn-workload.md)）。
- **服务器所在的端点受认证网关守卫。** MCP 客户端靠网关的 401 开始授权（REQ-programmatic-access-007）。本模块不核对这一条：不受守卫的端点上，不带凭据的请求也能列出工具，调用在重放时由目标端点拒绝。
- **服务器挂在专用的端点上，MCP 才是单独的限流单元。** 服务器与导出的 operation 在同一个端点上时，工具调用与直接调用落进同一份计数（见限流的记账）。
- **服务器所在的端点受配额层守卫，协议消息才受限。** 不受守卫时，只有重放在目标端点的配额层计数，`initialize`、`tools/list` 与没有走到重放的工具调用都不计数（见限流的记账）。
- **服务器所在的端点不解析租户。** 端点上装了租户解析时，读不出租户名的 MCP 请求在到达本模块之前得到 404。重放的租户由目标端点解析，成员关系由目标端点的准入层核对。
- **所在监听把服务器的路径交给点名的端点。** 服务器路径的字面前导路径落在该端点的认领之下，例如 `/mcp/agent` 落在认领 `/mcp` 之下；不满足时入口模块的 `Serve` 以 `http.ErrUnclaimedRoute` 终止启动（见 [http](http/design-http.md) 的分派 handler）。
- **服务器的 URL 是受众之内的地址。** 客户端以服务器的 URL 作 `resource`，地址不在 `authn.token.audience` 之内时，授权端点答 `invalid_target`；规则见 [authn-token](authn/design-authn-token.md) 的 grant 登记点。
- **MCP 服务器所在监听没有写出时限或时限足够长。** 推送工具的调用持续到事件流结束、调用方取消或排空；服务器所在监听的 `write-timeout` 须设为 0（无上限），或设成足以覆盖预期流时长的值。普通工具调用阻塞到重放应答为止，也受该时限约束。目标监听只在直接 SSE 客户端场景需要这一设置：重放是进程内调用，不经目标监听的套接字级写出时限（[ADR-mcp-scope](../../adr/adr-mcp-scope.md)、[ADR-mcp-push-tools](../../adr/adr-mcp-push-tools.md)）。
- **MCP 服务器所在监听的 `drain-timeout` 大于 5 秒。** 排空开始之后，一次订阅最多再用 5 秒结束。`write-timeout` 不影响订阅：本模块为订阅的每条消息另设写出时限。
- **MCP 服务器前面的反向代理不缓冲应答，空闲时限大于 60 秒。** 心跳间隔最长 60 秒，空闲时限更短的代理会切断没有事件的订阅。
- **服务器所在端点的请求体上限容得下最大的 `body` 参数。** MCP 请求整体受该端点的 `max-body-bytes` 约束，重放的请求体再受目标端点的约束。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/core` | 描述符、`Resources`、`Enablement`、`Resolve` |
| `pkg/config` | 声明并读取 `mcp.*` |
| `pkg/http` | `Router` 挂路由，`Dispatcher` 重放，`Spec` 读片段 |
| `pkg/mcp/manifest` | 本模块的纯子包：从 `http.Spec` 建工具并按装配筛选；本模块与离线生成器共用 |
| `pkg/mcp/events` | 接口包：MCP 事件的声明、登记与读取接口 |
| jsonschema-go（[REF-jsonschema-go](../../references.md)） | 启动时核对 MCP 事件的模式，订阅时按 `Arguments` 校验参数；已在官方 Go SDK 的依赖闭包里 |
| gin（[REF-gin](../../references.md)） | 路由的 handler 是 `gin.HandlerFunc`；已在 `pkg/http` 的依赖闭包里 |
| `pkg/authn` 根包 | 从 MCP 请求的上下文取身份，读它的限定租户 |
| `pkg/tenant` 根包 | 可选：`Addresser` 写入租户名，`EndpointTenancy` 判断目标端点是否解析租户，`NameResolver` 把限定租户换成名字，`Catalog` 读限定租户的行 |
| `pkg/authz` 根包 | 可选：`Gate`，登记开放 |
| `pkg/log` | 可选：SDK 的日志与启动诊断 |
| 官方 Go SDK（[REF-mcp-go-sdk](../../references.md)） | 协议、可流式 HTTP 传输、工具的登记与分发、进度通知的发送；events 扩展的声明、`events/list` 的分发与 JSON-RPC 消息的编解码 |

**依赖方向自上而下。** 本模块位于 `pkg/http`、`pkg/authn` 根包、`pkg/tenant` 根包与 `pkg/authz` 根包之上，它们都不 import `pkg/mcp`；`pkg/mcp` 不被任何模块 import。纯子包 `pkg/mcp/manifest` 只 import `pkg/core`、`pkg/http` 与官方 SDK，位于本模块之下；下面的模块同样不得 import 它。SDK 与它的依赖只进 import 本模块或 `pkg/mcp/manifest` 的包的依赖闭包：宿主、为取得 `Instructions` 类型而 import `pkg/mcp` 的模块，以及离线生成工具清单而 import `pkg/mcp/manifest` 的构建工具。`pkg/mcp/deps_test.go` 校验本模块与 `pkg/mcp/manifest` 的直接 import 都在设计的依赖集合内，并校验下面的模块的闭包不含这两者。接口包 `pkg/mcp/events` 只 import 标准库，提供 MCP 事件的模块都可以 import 它，SDK 不会因此进入它们的依赖闭包；`pkg/mcp/events/deps_test.go` 校验它的依赖闭包。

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
        -events []eventType
    }
    class eventType {
        -declared Type
        -arguments Resolved
        -guard tool
        -source Source
    }
    class Source {
        <<interface>>
        +Open(ctx Context, caller Caller, arguments RawMessage) Stream, error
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
        -stream bool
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
    class EndpointTenancy {
        <<interface>>
        +ResolvesTenant(endpoint string) bool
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
    server "1" --> "*" eventType : 提供
    eventType *-- tool : 把关接口的重放
    eventType ..> Source : 打开订阅
    tool *-- target : 重放的目标
    server ..> Instructions : 按服务器名合成
    tool ..> Spec : 生成自片段
    server ..> Router : 挂 POST 路由
    tool ..> Dispatcher : 重放
    tool ..> Identity : 读限定租户
    tool ..> NameResolver : 换成租户名
    tool ..> Catalog : 读限定租户的行
    tool ..> Addresser : 写入租户名
    tool ..> EndpointTenancy : 判断目标端点是否解析租户
```

`server`、`tool` 与 `eventType` 未导出，`Init` 建成、`Start` 定下之后只读。`eventType` 由一份 `events.Type` 声明建成，带着解析好的参数模式、把关接口的重放与登记的来源；`Source` 由提供 MCP 事件的模块实现。`tool` 由一条导出的 operation 与它所在的 `Spec` 建成：`Spec` 给出目标端点与 API 根，片段给出路径模板、参数与模式。`Instructions` 由各模块声明，本模块按服务器名合成为 `server` 的说明。`Router`、`Dispatcher` 与 `Spec` 属于入口模块；`Addresser` 与 `EndpointTenancy` 由租户解析模块交付，`NameResolver` 与 `Catalog` 由租户名册交付，`Identity` 是认证根包的类型。`tool` 的 `catalog` 字段是 `tenant.Catalog`：本模块在 `Init` 取得可选的名册时设进每个工具，缺席时为空，租户寻址的调用据它读限定租户的行。`target.stream` 为真表示成功应答是 `text/event-stream`，调用按推送工具处理。工具清单的构造与按装配的筛选在 `pkg/mcp/manifest`（见外部接口契约的导出包一节），上图只画本模块运行期的结构。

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

推送工具调用的消息次序不同：应答是 SSE 流，目标事件在事件流期间逐条经这次调用的应答流转成进度通知。图里事件流每次事件都触发一条进度通知；调用方关闭请求后重放上下文取消，目标 SSE 路由退出并注销连接。目标流正常结束时本模块以空成功结果结束调用。

```mermaid
sequenceDiagram
    participant C as MCP 客户端
    participant M as 服务器所在端点的链
    participant S as 本模块
    participant D as 进程内分派
    participant A as 目标端点的链
    participant H as SSE operation 的 handler

    C->>M: POST /mcp/agent，tools/call（带进度令牌）
    M->>M: 网关校验令牌、配额层计数、授权层放行
    M->>S: SDK 以 SSE 应答分发到推送工具
    S->>S: 核对协议版本与进度令牌，构造流式重放
    S->>D: Dispatch(MCP 请求的上下文, 目标端点, 流式记录器, 重放)
    D->>A: 按认领前缀选端
    A->>A: 网关、租户解析、准入、审计、授权
    A->>H: 调用 SSE operation 的路由
    H-->>S: 200 text/event-stream
    loop 每条完整 SSE 事件
        H-->>S: event: message / data: {…}
        S-->>C: notifications/progress（message 为 data 原文）
    end
    C->>M: 关闭这次 HTTP 请求
    M->>S: 请求上下文取消
    S->>D: 重放上下文取消
    D->>A: 目标路由退出，注销连接
```

事件订阅的消息次序与工具调用不同：把关接口的重放只取答复，事件从来源直接读出。图里省去心跳；客户端关闭请求、服务端排空、凭据失效、失去访问或来源结束时循环结束。

```mermaid
sequenceDiagram
    participant C as MCP 客户端
    participant M as 服务器所在端点的链
    participant S as 本模块
    participant A as 目标端点的链
    participant E as 事件的来源

    C->>M: POST /mcp/agent，events/stream
    M->>M: 网关校验令牌、配额层计数、授权层放行
    M->>S: 交来请求
    S->>S: 核对请求头、协议版本与订阅参数
    S->>A: 重放把关接口
    A-->>S: 2xx
    S->>E: Open(账户与限定租户, 订阅参数)
    S->>E: Latest 或 Read，得到起点
    S-->>C: 200 text/event-stream，active
    loop 订阅期间
        S->>E: Changed，Read
        E-->>S: 一页事件
        S-->>C: event，每条一个
        E-->>S: Changed 的通道关闭
    end
    loop 每 5 分钟
        S->>A: 重放把关接口
        A-->>S: 答复
    end
```

## 核心数据结构

**工具**在 `Init` 由一条导出的 operation 建成，此后只读：

```go
type tool struct {
    def              *mcpsdk.Tool   // 名字、标题、说明、注解、输入与输出模式
    target           target         // 重放的目标
    successMediaType string         // 成功应答的基媒体类型：application/json、text/event-stream 或空
    tenanted         bool           // 租户寻址：租户取自身份的限定租户
    catalog          tenant.Catalog // 可选的名册，读限定租户的行；缺席为 nil
    call             func(call) (*mcpsdk.CallToolResult, error) // 重放；接通前为 nil
}
type target struct {
    module     string   // 声明 Spec 的模块
    endpoint   string   // Spec.Endpoint
    method     string
    path       string   // 绝对路径模板，取自 Spec.ResolvePath
    pathParams []string // 路径参数名，按模板里的次序
    query      []string // 查询参数名
    body       bool     // 取 "body" 属性作 JSON 请求体
    stream     bool     // 成功应答是 text/event-stream，调用按推送工具处理
}
type call struct {
    request       *nethttp.Request       // 本次 MCP HTTP 请求，取头、来源地址与连接属性
    args          json.RawMessage        // tools/call 的参数
    ctx           context.Context        // SDK 传给 ToolHandler 的处理上下文，通知路由依赖它
    session       *mcpsdk.ServerSession  // 本次调用的会话
    progressToken any                    // 调用元数据里的进度令牌
}
```

完整路径模板是 `Spec` 的 API 根接上片段里的 path（见 [http](http/design-http.md) 的 API 声明资源）。**服务器**持有名字、端点、路径、合成后的使用说明与它提供的工具；租户寻址的工具在 `Start` 判定写入不可用时从中去掉。

推送工具的流式重放另有一个记录器与一个 SSE 增量解析器：

```go
type streamRecorder struct {
    limitResult int64                     // 非 2xx 或 2xx 非 SSE 应答体的上限
    limitEvent  int64                     // 单条 SSE 事件的字节上限
    status      int
    header      nethttp.Header
    streaming   bool                      // 已确认应答是 2xx 的 text/event-stream
    parser      sseParser
    emit        func(sseEvent) error      // 每解析出一条完整事件调用一次
}
type sseEvent struct {
    Event string // event 字段，缺省为 "message"
    ID    string // id 字段，可空
    Data  string // data 字段，多行按换行连接
}
type sseParser struct {
    event string // 当前事件的 event 字段
    id    string // 当前事件的 id 字段
    data  []byte // 当前事件的 data 行，按行连接
    n     int    // 当前事件已读字节，空行派发后归零
}
func (p *sseParser) feed(chunk []byte, emit func(sseEvent) error) error
```

`streamRecorder` 实现 `nethttp.ResponseWriter` 与 `nethttp.Flusher`，目标 SSE 路由经 gin 的 `Flush` 找到它；`emit` 把一条完整事件转成这次工具调用的 `notifications/progress` 并同步写出。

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

### 推送工具的调用

初始状态：服务器 `agent` 上有推送工具 `notification.stream.subscribe`（成功应答为 `text/event-stream`）与普通工具 `notification.inbox.listMessages`；客户端按 2026-07-28 协议连接，调用元数据带进度令牌 `p1`；alice 的令牌限定在租户 acme；端点 `api` 在 `tenant.resolve.endpoints` 里，解析选定 `header` 取法。

1. `Init`：读出两个导出的 operation。`notification.stream.subscribe` 的 2xx 只有 200 与 `text/event-stream`，`target.stream` 为真；`notification.inbox.listMessages` 的 200 是 JSON 对象，建普通工具。两条 operation 的目标端点 `api` 都登记在租户解析模块的守护清单里，`tenant.EndpointTenancy.ResolvesTenant("api")` 为真，导出的工具都按租户寻址；两条路径都不带租户名。
2. 客户端送 `POST /mcp/agent`，消息是 `notification.stream.subscribe` 的 `tools/call`，`params._meta.progressToken` 为 `p1`，请求头带 2026-07-28 的协议版本与 `Authorization: Bearer <令牌>`。MCP 端点的网关认定 alice，取得限定租户 acme；配额层计一次；`mount` 从消息认出这是推送工具调用，选择 SSE 应答的 SDK handler。
3. 工具核对协议版本与进度令牌通过；参数为空；`tenantName` 从限定租户换出名字 `acme`，名册确认存在且未删除；构造重放 `GET /api/v1/notifications/stream`，复制请求头（含 `Authorization`，设 `Accept: text/event-stream`），`Address` 按 `header` 取法把租户头设为 `acme`。
4. `Dispatch(MCP 请求的上下文, "api", 流式记录器, 重放)`：目标端点链认定 alice、解析租户 acme、准入核对限定租户与成员关系；SSE 路由按（acme, alice）向 Hub 订阅并答 200，写 `Content-Type: text/event-stream`。
5. 本副本为 alice 写入一条站内信，未读数随之加一，收件箱发事件；Hub 给这条连接写出 `event: message` 与 `data: {"message_id":"...","recipient_user_id":"...","type_key":"..."}`。流式记录器解析出完整事件，用 SDK 传给工具处理器的上下文调用 `NotifyProgress`：进度令牌 `p1`，`progress` 为 1，`message` 是那份 JSON 文本，`_meta` 的 `io.speed/sse` 为 `{"event":"message"}`。客户端在这一调用上收到通知，凭 `message_id` 调用 `notification.inbox.listMessages` 读取消息内容，再调用 `notification.inbox.getUnreadCount` 确认未读数。
6. 客户端关闭第 2 步的 HTTP 请求。请求上下文取消，重放上下文取消；目标 SSE 路由从 Hub 注销并返回；目标请求的链返回后审计层写行；工具调用结束。站内信行不受 MCP 影响，本模块没有保存事件。

### MCP 事件的一次订阅

初始状态：一个宿主模块为服务器 `agent` 声明 MCP 事件 `orders.order_shipped`，订阅参数是可选的 `warehouse`，把关接口 `orders.listOrders` 是目标端点 `api` 上的 `GET /api/v1/orders`，有同名的查询参数；它的来源以订单出库记录的序号作事件位置，现有的最后一条是 41。alice 的令牌限定在租户 acme。本模块在下面各步都不写持久状态。

1. 客户端以 2026-07-28 的协议送 `events/stream`，`id` 为 7，参数是名字 `orders.order_shipped`、`{"warehouse": "north"}` 与为 `null` 的 `cursor`。请求头、协议版本与订阅参数核对通过。
2. 重放把关接口 `GET /api/v1/orders?warehouse=north`，目标端点的链认定 alice、解析租户 acme，答 200。访问记录多一行，应答体不保留。
3. 来源以账户 alice、租户 acme 与订阅参数打开订阅，`Latest` 返回 `41`。应答流写出 `active`：`cursor` 为 `41`，`truncated` 为假，`heartbeatMs` 为 30000，订阅标识为 7。
4. 序号 42 的记录提交，`Changed` 的通道关闭；从 `41` 之后读出这一条，写出 `event`，`cursor` 为 `42`。
5. 30 秒没有别的消息，写出 `heartbeat`，`cursor` 为 `42`，随后再读一次，没有新事件。
6. 服务停机。排空信号到来，写出 `id` 为 7 的最终结果，没有 `terminated`，来源的订阅关闭。停机期间提交了 43 与 44。
7. 服务恢复后，客户端以 `cursor` 为 `42`、`maxAgeMs` 为 3600000 重新订阅。把关接口再执行一次；从 `42` 之后读，没有截断，`active` 的 `cursor` 是 `42`，随后写出 43 与 44。
8. alice 被移出 acme。距打开满 5 分钟时的重放得到准入层的 404，写出 `terminated`，错误码 `-32024`，再写最终结果，订阅结束。

### 工具的生成

`Init` 把启用集里各模块的 `http.Spec` 片段交给 `pkg/mcp/manifest` 的 `Build`，依次：

1. 取 `core.Resources[http.Spec](reg)`，只留启用集里的模块的（见取材域），把留下的片段连同已声明的端名、解析租户的端名与配置的服务器名交给 `Build`。
2. 解析每份 `Document`，逐条读 `paths` 下的 operation，没有 `x-speed-mcp` 的跳过。
3. 对扩展点名的每个服务器：配置里没有这个服务器时记一行 Info（由 `Options.OnUnknownServer` 写出），跳过；有时按工具的形态建工具（成功应答是 `text/event-stream` 时 `Stream` 为真，并记下成功媒体类型），建不成即以 `ErrUnsupportedOperation` 失败。`Spec` 的 `Endpoint` 过不了 `Options.CheckEndpoint`（本模块传 `Router.Endpoint`；为 nil 时看它是否在 `DeclaredEndpoints` 里）时，返回包装该错误的错误；内置 `Router` 的该类错误包装 `http.ErrUnknownEndpoint`。
4. 同一服务器上两个工具同名时以 `ErrToolConflict` 失败。

`Build` 返回的服务器按名字升序，每个配置的服务器都有一项，工具保持遍历片段、路径、方法与服务器列表得到的运行期次序。

**导出的 operation 在下列情形下建不成工具**，这份清单是穷举的：

- 有参数在请求头或 cookie 里；
- 请求体的媒体类型不是 `application/json`；
- 有一个 2xx 应答既不是 `application/json`、也不是 `text/event-stream`、也不是无体，或者一个 2xx 都没有；
- 成功应答含 `text/event-stream` 时，2xx 应答不止一个，或同一应答还声明了其他媒体类型：推送工具只接唯一的 `text/event-stream` 成功应答；
- 查询参数的模式不是标量或标量的数组；
- 有参数名为 `body`，或者路径参数与查询参数同名；
- operation 的标识不合 MCP 的工具名写法：1 到 128 个字符，只含字母、数字、`_`、`-` 与 `.`；
- 路径项自带 `parameters`，或者一个参数、请求体、应答写成 `$ref`；
- 模式的 `$ref` 指向 `#/components/schemas/` 之外，或者模式自带 `$defs`；
- 路径参数与模板里的名字不一致或重名，或者参数的 `in` 不是路径、查询、请求头、cookie；
- 租户寻址的工具所对应的 operation 把 `tenant` 声明成非路径参数，调用方仍能点名租户；
- 导出扩展的形态不对。

**`Build` 把工具一次建成并校验**：每个建成的工具在一个一次性的 SDK 服务器上登记一次，登记 panic 或出错都以 `ErrUnsupportedOperation` 失败。SDK 对不合法的模式在登记时 panic，对不合法的工具名只记日志，而请求期每条请求都新建服务器；启动时校验过的工具，请求期登记不会失败。

`Start` 把装配能提供的租户能力整理成 `manifest.Offering` 交给 `FilterForOffering`：`tenant.Addresser` 缺席、`Addressable()` 为假或 `tenant.NameResolver` 缺席时，`TenantedReason` 写原因，去掉租户寻址的工具（含目标端点解析租户的），记一行 Warn 点名它们。取法在场时 `PathReason` 对每个租户寻址工具的重放路径做本节下一段的探测；探测给出原因时（例如 `path` 取法碰到没有租户路径段的路径，或取法无法把名字写进该路径），`FilterForOffering` 去掉这个工具，本模块按返回的 `Dropped` 记 Warn。随后逐个服务器写一行 Info：服务器名、端点、路径与工具名；没有工具的服务器记 Warn。

`path` 取法的探测对路径模板填占位参数后调用 `Addresser.Address`，确认调用前后的路径不变；`header` 与 `subdomain` 取法不改路径，因而不受影响。本模块把这项探测包成 `Offering.PathReason`，`FilterForOffering` 只按回调给的原因筛选。

### 取材域

工具的生成按类型收集 `http.Spec`，取**启用集**，做减法（架构不变量 15）：工具调用在本进程里重放，只有本次运行的模块在本进程挂着路由，消解落选与自行关闭的模块不提供工具。**`AllResources` 覆盖不影响工具**：它点名的模块不在本进程运行，本进程没有它的路由，为它建的工具每次调用都会得到 404。使用说明按类型收集 `Instructions`，取材域与工具相同，覆盖同样不影响它：说明描述的是本进程提供的工具。MCP 事件按类型收集 `events.Type`，取材域也与工具相同：来源由启用的模块在 `Init` 登记，没有运行的模块登记不了来源。`manifest.Build` 自身不读启用集，调用方传入哪些片段就取哪些；运行期与离线生成器各自按参与集筛选后传入。

### 普通工具的重放

一次普通工具调用依次：

1. 按输入模式核对参数，不成立时返回错误结果，不发重放。
2. 租户名：租户寻址的工具经 `authn.FromContext` 从 MCP 请求的上下文取身份，读 `BoundTenant()`；没有限定租户时返回错误结果，不发重放。限定租户是内部标识，经 `NameOf` 换成租户名，换出空名时返回限定租户不存在的错误结果，不发重放。已删除租户的名字照样换得出，所以名册在场时另经 `Catalog.Get` 读它的行：名册里没有这一行或它已删除，返回同一个错误结果，不发重放，客户端据此重新授权；停用的租户照常重放，由请求侧作答（[ADR-tenant-deletion](../../adr/adr-tenant-deletion.md)）。`NameOf` 或 `Catalog.Get` 返回错误时不发重放，按分派拒绝作答：错误结果的文本是状态为 503 的问题文档，不要求重新授权。目标端点由租户解析层守护时，路径里没有 `{tenant}` 要填，租户名只经 `Addresser` 写进重放。
3. 路径：把模板里的 `{名}` 换成参数值，逐段转义。字符串原样，数字按 JSON 的字面写法，布尔写 `true` 或 `false`。租户名同样填进 `{tenant}`。
4. 查询：标量写一次；数组按元素各写一次同名参数。
5. 请求体：operation 声明了请求体时，重放总带 `Content-Type: application/json`；`body` 参数按 JSON 写出为请求体，给出且不为 `null` 时发送请求体字节，没有给出或为 `null` 时不带请求体。
6. 请求头：复制 MCP 请求的请求头，去掉描述 MCP 消息本身的 `Content-Type`、`Content-Length`、`Content-Encoding`、`Accept`、`Accept-Encoding`、`Last-Event-ID` 与以 `Mcp-` 开头的头，去掉逐跳头 `Connection` 及它点名的头、`Keep-Alive`、`Proxy-Authenticate`、`Proxy-Authorization`、`TE`、`Trailer`、`Transfer-Encoding` 与 `Upgrade`；再设 `Accept: application/json`。`Authorization` 与 `Cookie` 留下，重放以 MCP 请求的同一凭据认证；`Accept-Language` 留下，错误文本的语言与 MCP 请求一致；`Origin` 与来源地址头留下，跨源层与限流看到同一个来源。
7. 连接属性：`RemoteAddr`、`Host`、`TLS` 与协议版本取自 MCP 请求。
8. 租户：租户寻址的工具调用 `Addresser.Address(重放, 租户名)`，失败时返回错误结果，不发重放。
9. 上下文：新建一个上下文，随 MCP 请求的上下文取消，带同一期限，不带它的任何值。身份、租户、logger 与排空信号都由目标端点的链重新建立；带上 MCP 请求的值，目标端点的层会读到另一条链写下的事实。接入记录也不经这个上下文传递，由分派从 MCP 请求的上下文取得。
10. 分派：`Dispatch(MCP 请求的上下文, 目标端点, 记录器, 重放)`，重放的接入端点是 MCP 请求的接入端点。记录器收下状态码、响应头与应答体，应答体收到 `max-result-bytes` 为止，超出的写入返回错误。它不实现 `Flusher` 与 `Hijacker`：这条路径只接非流式应答。随后按工具结果一节的表转换。

### 推送工具的流式重放

推送工具调用与普通工具调用共用参数核对、租户名、重放构造与派发，差别在应答的记录与送达：

1. 在主流程构造重放之前，工具先核对协议版本为 2026-07-28 或更晚，且调用元数据里有字符串或数字的进度令牌；不满足时返回错误结果，不发起重放（REQ-programmatic-access-012）。
2. 参数、租户名、路径、查询、请求体、请求头、连接属性与上下文按普通工具重放的第 1 至 9 步构造；租户寻址的工具同样经 `Addresser` 写入租户名。流式重放的请求头把 `Accept` 设为 `text/event-stream`，普通工具保持 `application/json`。
3. 分派时交给 `streamRecorder`。它实现 `nethttp.ResponseWriter` 与 `nethttp.Flusher`：目标 SSE 路由经 gin 的 `Flush` 找到它。目标写出响应头时，若状态是 2xx 且基媒体类型是 `text/event-stream`，它进入流式模式；否则按普通工具的记录器处理——2xx 非 SSE 以媒体类型不符返回错误结果，非 2xx 缓冲应答体至 `max-result-bytes` 后按错误结果作答。
4. 流式模式下，每次写入的字节交给增量 SSE 解析器。解析器识别 CRLF、LF 与 CR 行尾、开头 BOM、注释行、`data`、`event`、`id`、`retry` 与未知字段；空行处派发一条事件，没有 `data` 字段的事件不派发。`max-event-bytes` 只累计当前事件从上一空行之后到这一空行的字节（含字段名、冒号、空格与行尾），空行派发后重置，不跨事件累计；超限记为超限错误，不继续读取。流中的数据不是合法 UTF-8，或流在一条事件未以空行结束时结束，记为不合法帧，不继续读取。只在读到完整事件时调用通知回调，不缓冲整段应答体。
5. 通知回调用 SDK 传给 ToolHandler 的 `ctx` 与 `request.Session` 调用 `ServerSession.NotifyProgress`：这个 `ctx` 带 SDK 的请求标识，通知才落到本次 `tools/call` 的 POST 流；不得用 `r.Context()`、重放上下文或 `context.Background()` 发通知。进度令牌取自调用元数据，`progress` 从 1 起按事件递增，`message` 为事件 `data` 原文（多行以换行连接），`_meta` 的保留键 `io.speed/sse` 带 `{event, id}`（`event` 缺省为 `message`，没有 `id:` 时省略）。发送与事件写入在同一条链上同步，慢的客户端通过 HTTP 背压影响自己的流；通知写不出时停止读取、取消重放并结束调用。
6. 结束条件：目标 SSE 流正常结束时返回空成功结果；目标 handler 以 `nethttp.ErrAbortHandler` 在应答头写出后中止时，入口恢复层原样放行的 panic 由 `Dispatch` 外层接住，返回事件流异常结束的错误结果；调用方关闭请求时请求上下文取消，推送工具所用的 SSE handler 设置 `StreamableHTTPOptions.PropagateRequestCancellation: true`（只对 2026-07-28 及更晚生效），重放上下文随之取消，目标 SSE 路由退出；MCP 服务器所在端点排空时，在 MCP 请求的上下文（`Dispatch` 的 `from`）上取 `speedhttp.Draining`，它关闭即取消重放，目标路由退出，调用以空成功结果结束。因调用方取消或排空结束的调用不产生错误结果。
7. 取消或超限时，已发出的进度通知不能撤回；本模块不保存事件、不重试、不补发。工具结果按工具结果一节的表转换。

### 订阅的运行

**打开。** 把关接口准许之后打开来源。`cursor` 为 `null` 时以 `Latest` 为起点；给出 `cursor` 时先读一页：没有截断，起点是客户端给出的位置；截断了，起点是这一页的 `Cursor`。起点写进第一条 `active`。补送完成之前不把更靠后的位置交给客户端，客户端在补送途中断开时，保存的位置不会越过没有收到的事件。整个打开过程限 60 秒。

**循环。** 每一轮先取 `Changed` 的通道，再从当前位置读一页，写出页里的事件；这一页截断或者 `More` 为真时立即读下一页，否则等通道关闭或心跳到期。心跳到期时先写出心跳，再读一次来源，所以来源漏发的信号至多让事件晚到一个心跳间隔；心跳到期时上一次读取还没有返回的，这次读取在它返回之后立刻开始。来源阻塞也不会耽误心跳。信号触发的两次读取至少相隔 100 毫秒，来源反复返回已经关闭的通道时，循环不会空转。心跳带的位置，在一页的事件全部写出之后是这一页的 `Cursor`，在此之前是最后写出的那条事件的位置。

**核对来源给出的内容。** 一页里有事件位置为空、超过 4096 字节或不是合法的 UTF-8，截断的一页带有事件，或者要求接着读却没有移动位置，都按一次读取失败处理。一条事件超过 `max-event-bytes`，没有标识或时间，或者内容写不成 JSON 对象时，跳过它，写一条 `truncated` 为真、`cursor` 在它之后的 `active`。内容不按 `Payload` 校验。

**读取失败。** 写出 `error`，1 秒后重读，连续失败时间隔加倍，至多 30 秒，成功一次之后回到 1 秒。等待重读期间，信号与心跳都不触发读取，心跳照常写出。

**把关接口的重新执行。** 从打开起每满 5 分钟执行一次，与读取互不等待。执行使用打开订阅的那次请求的凭据。

**慢的一方不拖住别的。** `Latest`、`Read` 与把关接口的一次执行各限 30 秒，超时按这一次失败处理；把关接口与来源的调用各在自己的协程里执行，同一时刻各至多一个。来源的调用超时之后仍不返回时，在它返回之前不再调用这个来源的订阅，心跳照常写出，请求也要等它返回才能结束。一条消息写出并刷新限 30 秒，客户端来不及收时订阅结束，来源随之关闭。客户端收得慢时，后面的读取跟着推迟，事件不在内存里堆积。HTTP/2 上有一处例外：客户端不再读取自己的套接字时，写期限只排入一个重置帧，排在写不出去的帧后面，处理请求的协程会一直等到连接结束，排空的 5 秒也一样。这是监听层对所有 HTTP/2 处理都有的空隙，不在本模块解决；两处时限在 HTTP/1.1 上，以及对不给流控窗口的 HTTP/2 客户端，都成立。

**排空。** MCP 服务器所在端点排空时，正在执行的来源调用与把关接口随上下文取消，还没写完的内容从排空信号起共有 5 秒，之后写出不再等待。还没有打开的订阅答 `-32603`。

### 限流的记账

一次工具调用在配额层只计一次，记在服务器所在端点名下（[ADR-ratelimit-dimension](../../adr/adr-ratelimit-dimension.md)）。推送工具调用按一次 MCP 请求计一次，事件流上发出的通知不另计数：

- 服务器所在端点受配额层守卫时，MCP 请求在那里计数。MCP 请求没有租户上下文，租户段取令牌的限定租户，按限定租户在这个端点上的额度判定；令牌没有限定租户时不带租户段，按全局层判定。重放的接入端点受守卫，目标端点的配额层不再计数。`initialize`、`tools/list` 与没有走到重放的工具调用同样各计一次。
- 服务器所在端点不受守卫时，重放在目标端点的配额层计数，记在接入端点即服务器所在端点名下，租户取重放解析出的租户；不派生重放的消息不计数。

一次订阅按一次 MCP 请求计一次，事件与心跳不计数。把关接口的重放与工具调用的重放同样对待：服务器所在端点受配额层守卫时不再计数，不受守卫时每次执行各计一次。配额层答 429 的那一次执行属于无法判定。

服务器所在端点的额度与窗口可以经 `ratelimit.endpoint-limits` 单设，也可以按租户调（见 [ratelimit](design-ratelimit.md) 的设置项）。批量消息答 400，一个 MCP 请求因而只带一条消息，按 MCP 请求计数也就是按消息计数。地址防护层对待重放：服务器所在端点受它守卫时，重放不再占令牌，应答照常按状态码加罚（见 [ratelimit](design-ratelimit.md) 的地址防护层）。

### 阶段行为

| 阶段 | 行为 |
|---|---|
| `Prepare` | 读配置并校验；`servers` 为空时表态关闭。 |
| `Init` | 取 `Router` 与 `Dispatcher`；经 `manifest.Build` 按工具的生成建工具（经 `tenant.EndpointTenancy` 判定目标端点解析租户的 operation 导出的工具也是租户寻址的工具），收集并合成各服务器的使用说明；收集并核对 MCP 事件的声明，开始接受来源的登记；为每个服务器取端点、以 `Route` 挂 `POST` 路由；取得到 `authz.Gate` 时以 `Open(POST, path)` 登记各服务器的路由。 |
| `Start` | 按 `tenant.Addresser` 与 `tenant.NameResolver` 定下租户寻址的工具（经 `manifest.FilterForOffering` 筛选）；停止接受来源的登记，核对每种 MCP 事件都有来源，按同样的条件定下把关接口租户寻址的 MCP 事件；写诊断。 |

其余阶段无动作。请求由入口模块的监听交来，本模块不持有需要停止的资源；打开的订阅在入口模块的排空信号到来时结束。

## 错误与失败语义

启动期的失败一律终止启动：

| 错误 | 判据 | 错误点名 |
|---|---|---|
| `ErrInvalidConfig` | 配置取值错误：服务器名不合写法、缺 `endpoint` 或 `path`、路径不是规整写法或带动态段、`max-result-bytes` 或 `max-event-bytes` 不为正、条目里有认不出的键 | 完整键路径与原值，认不出的键另带可用的键 |
| `Router.Endpoint` 的错误（内置 `Router` 包装 `http.ErrUnknownEndpoint`） | 服务器或导出 operation 所在的 `Spec` 点名的端点未被 `Router` 接受 | 服务器名或模块名，与 `Router` 给出的原因及可用的端名 |
| `ErrUnsupportedOperation` | 导出的 operation 建不成工具 | 模块名、operation 标识与建不成的原因 |
| `ErrToolConflict` | 同一服务器上两个工具同名 | 服务器名、工具名与两处来源的模块名 |
| `ErrInvalidInstructions` | 一份使用说明的 `Server` 不合服务器名的写法，或 `Text` 为空 | 声明它的模块名与不合之处 |
| `ErrInvalidEventType` | 一种 MCP 事件的声明、把关接口或来源不成立（见 MCP 事件的声明与登记一节） | 声明或登记它的模块名、MCP 事件的名字与不成立的一项 |

`Init` 要为一个服务器登记开放时，先问授权门 `(POST, path)` 是否已有声明。授权门只按方法与路径记，不论端点，所以别的模块在另一个端点上声明过同一方法同一路径也算；此时登记开放会抹掉那份声明，`Init` 以 `ErrInvalidConfig` 失败，点名服务器、端点与路径。本模块自己的两个服务器挂同一路径不在其列。

两个服务器在同一端点上挂同一路径，或服务器的路径与端点上的其他路由冲突，由入口模块在 `Serve` 以 `http.ErrRouteConflict` 报出。

一次工具调用的失败都写成工具结果，不改变 MCP 请求的状态码（见工具结果一节）。MCP 请求的上下文取消时，重放随之取消，客户端收不到结果；本模块自身的 panic 由所在端点的兜底层接住，应答头尚未写出时答 500，已经写出后恢复层不再改写应答。推送工具调用在应答头写出后目标 handler 以 `nethttp.ErrAbortHandler` 中止时，入口恢复层原样放行的 panic 由分派调用处接住并转成错误结果；以其他 panic 中止时恢复层静默结束流，工具得到空成功结果。因调用方取消或服务端排空而结束的调用按取消处理，不报错误。

订阅的失败在打开之前答 JSON-RPC 错误，打开之后写成 `error` 或 `terminated` 通知（见[事件订阅](#事件订阅)）。来源的调用或把关接口的重放发生 panic 时，按那一次调用失败处理，不影响其他订阅。客户端关闭请求或来不及收时，订阅结束，不再写出任何消息。

### 非保证

以下各条落在本模块的承诺之外，按例举列出：

- **错误结果不表示操作没有生效。** 应答体超限、MCP 请求中途断开时，操作可能已经执行完毕。
- **重放不经目标监听的套接字级限制**：读取请求头的时限、请求头大小与 TLS 握手都只作用于 MCP 请求自己。
- **工具集合在进程的生命期内不变。** 运行期设置关掉的能力，它的工具仍在列表里，调用得到该操作自己的应答。
- **MCP 事件可能重复送达。** 连接断开时客户端还没有保存位置的事件，重新订阅之后再送一次，标识不变。
- **失去访问之后，订阅至多再持续到下一次核对得出答复。** 核对的间隔是 5 分钟，把关接口无法判定时顺延到再下一次。
- **访问令牌到期之后，订阅在下一次核对时结束。** 客户端要以新的令牌重新订阅，中断期间的事件在这时补送。
- **订阅的数量与时长没有上限。** 每次订阅占用一个连接或一个 HTTP/2 流。
- **opencode 会丢弃较大的事件。** opencode（[REF-opencode](../../references.md)）把事件内容与用户的提示词拼成一段文本交给模型，这段文本超过 32 KiB 时跳过这条事件，不再重新读取。`max-event-bytes` 的缺省值是 1 MiB，拦不住这样的事件，提供 MCP 事件的模块要自己把内容控制在这个限度之内。
- **推送工具的推送是提示，不保证送达与顺序。** 事件不存储、不重试、不补发；调用方断开、调用已结束或写入落在别的副本时收不到提示，事件到达的先后不构成业务顺序（[ADR-mcp-push-tools](../../adr/adr-mcp-push-tools.md)）。
- **已发出的通知不能撤回。** 事件流中途因帧不合法、事件超限或目标中止而失败时，错误结果只说明流没有正常到终。
- **推送工具的流打开之后不再重做访问判定。** 认证、租户解析、准入与授权在重放进入目标端点链时判定一次，与直接调用同一 SSE 接口相同；这之后成员关系或授权的变化不结束已打开的流。
- **推送工具的调用门槛由调用方满足。** 客户端须使用 2026-07-28 或更晚的协议、支持 `notifications/progress`，并在调用元数据里给出进度令牌；本模块不核对客户端能力，不满足条件的调用得到错误结果，不进入流式重放（REQ-programmatic-access-012）。
- **长连接的调用只计一次。** 推送工具调用与普通工具调用一样按一次 MCP 请求计限流，事件本身不计数。

## 并发与事务边界

服务器与工具在 `Init` 建成、`Start` 定下，此后只读，多个协程可以并发读。每个 MCP 请求各建一个 SDK 服务器对象，彼此不共享；工具调用在该请求的处理协程里同步重放。推送工具调用里，目标 SSE 路由的事件写出与进度通知的转发在同一条同步调用链上，每次事件在通知写出后才返回给目标路由；慢客户端通过 HTTP 背压拖慢自己的流，不阻塞其他连接。目标 SSE 路由在调用方关闭 MCP 请求（请求上下文取消）或 MCP 服务器所在端点排空时看到上下文取消，注销连接并返回。

一次订阅在静止时有两个协程：请求的处理协程，它运行循环并写出全部消息；另一个等待排空信号，到时收紧写出时限。来源的调用与把关接口的执行另各占一个协程，执行完即结束。处理协程在这些协程都结束、来源的 `Close` 调用过一次之后才返回；来源没有打开成功时不调用 `Close`。各订阅之间不共享状态。

本模块不写存储，不开事务。重放是另一次请求，目标端点的链与 handler 在里面开的事务与 MCP 请求无关。

## 扩展点

**导出新的工具不修改本模块**：声明 operation 的模块给它加 `http.ExportTool` 选项、重新生成片段即可（见 [http](http/design-http.md) 的工具导出）。成功应答为 `text/event-stream` 的 operation 同样经这个选项导出为推送工具，不另加导出选项；`notification.stream.subscribe` 与站内信收件箱的只读操作声明为导出给服务器 `agent` 的工具。为服务器补充使用说明同样只需在模块的 `Resources` 里加一份 `Instructions`。

**提供新的 MCP 事件不修改本模块**：模块在 `Resources` 里加一份 `events.Type`，点名一个已有的读取接口把关，并在 `Init` 登记来源。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 模块、配置与服务器路由，批量消息的拒绝 | 已实现 | `pkg/mcp` |
| 从契约片段生成工具 | 已实现 | `pkg/mcp/manifest` `Build`；`pkg/mcp/build.go` `buildTools` |
| 离线工具清单与按装配筛选 | 已实现 | `pkg/mcp/manifest` `Build`、`FilterForOffering` |
| 重放与工具结果 | 已实现 | `pkg/mcp` |
| 租户寻址的工具：取限定租户、换名与写入判定 | 已实现 | `pkg/mcp` |
| 限定租户已删除时不发重放，提示重新授权 | 已实现 | `pkg/mcp` |
| 限定租户的换名或名册读取失败时不发重放，答 503 问题文档 | 已实现 | `pkg/mcp/tenant.go` `(*tool).tenantName`、`tenantLookupFailure` |
| 资源类型 `Instructions` 与服务器的使用说明 | 已实现 | `pkg/mcp` |
| 接口包：MCP 事件的声明、登记与读取接口 | 已实现 | `pkg/mcp/events` `Type`、`Registry`、`Source`、`Stream` |
| 推送工具：从 SSE 成功应答建工具、流式重放与进度通知 | 已实现 | `pkg/mcp/stream.go` `(*tool).streamCall`、`streamRecorder`、`sseParser`；`pkg/mcp/manifest/unsupported.go` `successShape`；`pkg/mcp/server.go` `(*server).serve`、`(*server).mount`；`pkg/mcp/build.go` `buildTools`、`(*tool).makeCall` |
| 目标端点解析租户的 operation 导出的工具租户寻址（`tenant.EndpointTenancy`） | 已实现 | `pkg/tenant/capabilities.go` `EndpointTenancy`；`pkg/tenant/resolve/tenancy.go`；`pkg/mcp/build.go` `buildTools` |
| `mcp.max-event-bytes` 配置 | 已实现 | `pkg/mcp/config.go` `maxEventBytesItem`、`moduleConfig.resolve` |
| MCP 事件的声明核对与来源的登记 | 已实现 | `pkg/mcp/events.go` `eventType`；`pkg/mcp/errors.go` `ErrInvalidEventType` |
| 按标识取一个 operation | 已实现 | `pkg/mcp/manifest/operation.go` `BuildOperation` |
| `events/list` 与 events 扩展的声明 | 已实现 | `pkg/mcp/events_serve.go`；`pkg/mcp/server.go` `(*server).serve` |
| `events/stream` 的请求核对 | 已实现 | `pkg/mcp/events_request.go` `checkStreamRequest` |
| 把关接口的重放与答复换算 | 已实现 | `pkg/mcp/events_guard.go` `(*tool).makeGuard` |
| 订阅的运行：起点、补送、心跳、重读、核对与排空 | 已实现 | `pkg/mcp/events_subscription.go` `(*subscription).run`；`pkg/mcp/events_source.go` `sourceCalls`；`pkg/mcp/events_frames.go` `streamFrames` |
