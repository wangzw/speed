# hostguard

hostguard 是入口模块下的一个子包[模块](../../../glossary.md)，住在 [http](design-http.md) 的防护阶段：它按每个端点的策略检查请求的主机与 `Origin` 头，不合策略的请求经入口模块的 `Fail` 答 403。它拥有逐端策略的配置、校验与主机匹配，不拥有跨源放行、来源限流与认证，也不读路由。读职责清单前应持有的一句话心智模型是：它只回答“这个请求是不是发给本端点的主机、是不是浏览器发来的”，答案只有放行与 403 两种，与请求匹配了哪条路由无关。

## 职责

- 在配置列举的每个端点上登记一层中间件。端在配置里出现即受保护，未出现即本模块在那个端上不登记任何层。
- 按该端的 `allow-hosts` 检查请求的主机，主机不在清单内的请求以 403 拒绝，问题类型是 `TypeHostNotAllowed`。这一项挡的是 DNS 重绑定：网页经重新解析到本机或内网地址的域名发出请求时，浏览器按同源放行，请求带的主机却是那个域名。
- 按该端的 `reject-origin` 拒绝带 `Origin` 头的请求，问题类型是 `TypeOriginRejected`。`Origin` 由浏览器写出（[REF-whatwg-fetch](../../../references.md)），开了这一项的端点只服务非浏览器客户端。
- 拒绝经入口模块的 `Fail` 写出，结构是默认的问题文档（[REF-rfc9457](../../../references.md)）或宿主交付的 `ErrorResponder` 给出的结构。问题只填 `Status` 与 `Type`，不带标题与详情文本。
- 导出 `Responses`，给出这两类拒绝共用的 403 应答声明，供挂在受守端点上的模块并入自己的公共失败集（[ADR-http-failure-responses](../../../adr/adr-http-failure-responses.md)）。

### 非职责

- **不按路由拒绝。** 防护阶段的层不按请求匹配的路由决定拒绝与否（见 [http](design-http.md) 的各阶段的契约）。只对部分路由拒绝带 `Origin` 的请求，由登记那些路由的一方自己做：在类型化输入里以 `header:"Origin"` 声明这个头参数，operation 的应答集声明 403，handler 返回 `Fault`；或在 `Route` 的 handler 序列里自带一层，经 `Fail` 写出拒绝。
- **不把拒绝并入契约片段。** 片段由各模块的 operation 声明生成，一个端点上有没有本层取决于部署的配置。拒绝进不进契约，由路由的作者把 `Responses` 并入自己的公共失败集决定（[ADR-http-hostguard](../../../adr/adr-http-hostguard.md)）。
- **不放行跨源请求。** 写跨源响应头、应答预检归 [cors](design-http-cors.md)。
- **不读转发头。** 主机只取 `net/http` 放进 `Request.Host` 的值：HTTP/1.1 的 `Host` 头、HTTP/2 的 `:authority`，或绝对形式请求目标里的主机。`X-Forwarded-Host` 与 `Forwarded` 不读，反向代理改写了 `Host` 时检查的是代理写出的值。
- **不做来源限流，不认证，不解析租户。** 本层排在鉴别阶段之外，不读身份或租户。
- **不提供指标，也不写日志。** 层是否在位、在链的什么位置，读入口模块启动时写出的链清单；被拒的请求照常留在访问记录里。

## 外部接口契约

包名是 `hostguard`，模块名是 `http.hostguard`，模块名同时是配置命名空间。包导出 `ModuleName`、`ConfigNamespace`、`Module`、配置类型 `Config` 与 `Policy`、哨兵 `ErrInvalidPolicy`、问题类型常量 `TypeHostNotAllowed` 与 `TypeOriginRejected`，以及 `Responses`。根包即实现，不拆接口包与实现子包。

模块与它登记的层都不交付功能标识，`Provides` 为空，链清单里只出现层名 `http.hostguard`。模块不声明 `Requires`，在 `Init` 期经注册表取用入口模块的 `Router`。

```go
const (
    TypeHostNotAllowed = "urn:speed:http:host-not-allowed"
    TypeOriginRejected = "urn:speed:http:origin-rejected"
)

// Responses 给出本模块拒绝的应答声明：一条 403，结构是默认的问题文档。
func Responses() []http.Response
```

### 对外接口

- **模块名 `http.hostguard` 属于接口。** 宿主的命令树按它把本模块纳入一条命令。
- **配置项的键名与保留词属于接口，取值不是。** `http.hostguard.endpoints`、`allow-hosts`、`reject-origin` 这些名字与保留词 `any-ip`、`local-hostname` 保持；端名与清单随部署而变。
- **问题类型常量的取值属于接口。** 前端按 `urn:speed:<模块>:<码>` 把它们归一为 `http.host_not_allowed` 与 `http.origin_rejected`（见 [web-api-client](../web/design-web-api-client.md)）。
- **`Responses` 的签名与它声明的状态码属于接口，描述文字不是。**
- **链上层的 `Name` 不在接口内。** 它只用于诊断与链清单。

### 配置项

本模块以 `config.Schema` 声明自己的输入项，挂在 `http.hostguard` 命名空间下：

```go
// Config 是逐端点的防护策略，键是端名。
type Config struct {
    Endpoints map[string]Policy
}

// Policy 是一个端点的防护策略。
type Policy struct {
    AllowHosts   []string // 允许的主机；为空时不检查主机
    RejectOrigin bool     // 拒绝带 Origin 头的请求
}
```

**`endpoints` 只取主配置源。** `Origins` 是 `OriginPrimary`，理由与 [cors](design-http-cors.md) 相同：改这份清单就改变端点接受哪些请求，信任边界不从进程环境或命令行放宽。

**`allow-hosts` 的每个条目是下列之一，列举是封闭的：**

- 主机名：只由 ASCII 字母、数字、`-`、`_` 与 `.` 组成，国际化域名写成 punycode；比较时不分大小写，两侧都去掉末尾的一个点；不支持通配。
- IP 字面量：IPv6 不带方括号；按地址相等比较，IPv4 映射的 IPv6 地址与它的 IPv4 形式相等。
- `any-ip`：任何 IP 字面量。
- `local-hostname`：本机的主机名，`Prepare` 校验与 `New` 构造时由 `os.Hostname` 各读一次，按主机名的规则比较。

`localhost` 不是保留词，它是一个只匹配名字 `localhost` 的主机名条目；回环地址按 IP 字面量写。只允许回环地址与本机名的端点写 `[localhost, 127.0.0.1, "::1", local-hostname]`，允许任何 IP、`localhost` 与本机名的端点写 `[any-ip, localhost, local-hostname]`。

**一个端的策略至少开一项。** `allow-hosts` 为空且 `reject-origin` 为假的策略什么也不检查，启动时以 `ErrInvalidPolicy` 拒绝。

**层登记在防护阶段（`StageGuard`），`Order` 取 `OrderOutermost + 1`。** 它因而排在 cors 那一层（`OrderOutermost`）之内、`Order` 留零值的防护层之外，例如 [ratelimit](../design-ratelimit.md) 的来源地址层。cors 在外，本层的 403 带着跨源响应头抵达浏览器；来源地址层在内，主机不对的请求不消耗来源地址的配额。

## 依赖

| 依赖 | 用途 | 取用时机 |
|---|---|---|
| `pkg/core` | 注册描述符、声明资源 | 编译期 |
| `pkg/config` | 声明并读取本模块的输入项 | 声明在编译期，读取在 `Prepare` 与 `New` |
| `pkg/http` | `Middleware` 登记接口、`Stage`/`Order` 取值、`Fail`、`Response` | `Init` 期经注册表取用 |
| gin（[REF-gin](../../../references.md)） | 层是一个 `gin.HandlerFunc` | 编译期 |

**本模块是 `pkg/http` 下的子包，而非根包的一部分。** 入口模块不认识任何具体功能（见 [http](design-http.md) 的非职责），宿主 import 这个子包并在命令里纳入它，链上才有本层。子包只用入口模块根包已有的依赖闭包，不另加依赖预算。

**配置在 `Prepare` 与 `New` 各读一次。** `Prepare` 校验并终止不合法的启动，`New` 据同一份内容构造各端的层，`Init` 期逐端登记。取不到登记接口即启动失败，错误点名缺的功能。

## 核心算法与流程

### 一次请求的判定

1. 策略开了 `allow-hosts` 时，从 `Request.Host` 解析出主机：
   - 以 `[` 开头时，取到 `]` 为止的部分，它必须是不带 zone 的 IPv6 字面量；`]` 之后为空，或是 `:` 加端口。
   - 不以 `[` 开头时，不含冒号即整串是主机；恰有一个冒号即冒号之前是主机、之后是端口；多于一个冒号时整串必须是不带 zone 的 IPv6 字面量。
   - 端口是 0 到 65535 的十进制数字串。主机去掉末尾的一个点，只按 ASCII 转成小写。
   - 空串、方括号不配对、端口不合法、去掉点后为空、含非 ASCII 字节，都按不匹配处理。

   解析出的主机与清单逐项比对，命中任一项即通过；一项都不命中，以 403 拒绝，问题类型是 `TypeHostNotAllowed`。
2. 策略开了 `reject-origin` 且请求头里有 `Origin` 字段时，不论取值（含 `null` 与空值），以 403 拒绝，问题类型是 `TypeOriginRejected`。
3. 其余请求交给内侧。

主机检查在 `Origin` 检查之前：两项都不满足的请求得到主机的拒绝。

**进程内分派的请求同样经过本层。** `Dispatch` 交来的请求走同一条链，[mcp](../design-mcp.md) 重放工具调用时带着发起它的 MCP 请求的主机与请求头，本层按它们判定。

### 配置的校验

`Prepare` 与 `New` 都调用同一套校验。条目校验按配置项一节的封闭列举：一个条目既不是 IP 字面量、保留词，也不是合法的主机名，就以 `ErrInvalidPolicy` 拒绝，例如空串、带端口或方括号的写法、带 scheme 或路径的写法、含 `*` 的写法。策略里出现没有字段认领的键同样拒绝。用到 `local-hostname` 的策略在 `Prepare` 校验与 `New` 构造时各读一次本机主机名，任一次读不到或读到空串即启动失败；两次读到的值不同时，以 `New` 读到的为准。

## 错误与失败语义

### 启动期

| 情形 | 表现 |
|---|---|
| 取不到配置读取接口 | 缺提供者失败，点名 `config.Reader` |
| `endpoints` 一项都没有给出 | 终止启动，`config` 的 `ErrMissingRequired`，点名 `http.hostguard.endpoints` |
| 策略里出现没有字段认领的键 | 终止启动，`ErrInvalidPolicy`，点名该端与那个键 |
| `allow-hosts` 的某个条目不合法 | 终止启动，`ErrInvalidPolicy`，点名该端与那个条目 |
| 策略既没有 `allow-hosts` 也没有开 `reject-origin` | 终止启动，`ErrInvalidPolicy`，点名该端 |
| 策略用了 `local-hostname`，本机主机名读不到或为空 | 终止启动，`ErrInvalidPolicy`，点名该端并带上底层原因 |
| 配置里的端名在入口模块的配置里不存在 | 终止启动，错误由登记接口给出 |

本模块没有可降级的启动形态：一个端配了策略却配得不可用，构造一个不做判定的层并不比终止启动更诚实。

### 运行期

**拒绝经入口模块的 `Fail` 写出。** 状态码 403，问题类型是两个导出常量之一，结构随入口模块的错误响应结构。本层不捕获 panic，漏出的那一次由入口模块内建的兜底层接住（见 [http](design-http.md) 的 panic 兜底）。

### 哨兵错误

| 哨兵 | 含义 |
|---|---|
| `core` 的缺能力失败 | 配置读取接口或入口模块不在场 |
| `config` 的 `ErrMissingRequired` | `endpoints` 一项都没有给出 |
| `http` 的 `ErrUnknownEndpoint` | 配置里的端名在入口模块的配置里不存在 |
| `ErrInvalidPolicy` | 某个端的策略被本模块拒绝 |

### 非保证

- **未被写进 `endpoints` 的端点上没有本层，本模块未被纳入命令时链上也没有。** 觉察：把入口模块配置里声明的端集合与本模块 `endpoints` 里的端名相减，并读链清单。
- **本层读不到 cors 的配置。** 同一个端上既有允许某些来源的 cors 策略、又开了 `reject-origin` 时，cors 在外，允许来源的预检由 cors 答出，真实请求随后被本层拒绝；这一组合不报错。
- **与 cors 并存时，有两类请求拿到的是 cors 的应答。** cors 对既不在允许清单、也不与 Host 同源的 Origin 直接答一个不带问题文档的 403，这个应答在本层之外发出，即使请求的主机也不合规，客户端看到的也不是 `urn:speed:http:host-not-allowed` 或 `urn:speed:http:origin-rejected`；允许来源的预检对任何 Host 都由 cors 答出，不经主机检查。这两类请求都到不了处理器。
- **`local-hostname` 只认启动时 `os.Hostname` 给出的那一个名字。** 运行中改了主机名不生效；`os.Hostname` 给出全名时短名不匹配，反之亦然，要两者都允许就把另一个写成主机名条目。
- **403 出现在契约里，取决于路由的作者是否并入 `Responses`。** 未并入的模块，片段不描述这条拒绝。
- **主机检查不是认证。** 它只判定请求是否发给本端点接受的主机名或地址，不判定调用方是谁。

## 并发与事务边界

- 各端的策略在 `New` 期解析成不可变的匹配表，本机主机名在构造时读好，此后只读。
- 判定在请求协程上执行，不含共享可变状态，不发起 IO。
- 本模块不开事务，不持有连接，也不派生协程。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 配置类型与声明、逐端策略与条目校验 | 已实现 | `pkg/http/hostguard/hostguard.go` `Config`、`Policy`、`Config.validate` |
| 主机解析与匹配、`Origin` 拒绝 | 已实现 | `pkg/http/hostguard/guard.go` `newLayer` |
| 拒绝的问题类型与应答声明 | 已实现 | `pkg/http/hostguard/guard.go` `TypeHostNotAllowed`、`TypeOriginRejected`、`Responses` |
| 模块登记、产物与逐端登记层 | 已实现 | `pkg/http/hostguard/module.go` `Module` |
| 哨兵错误 | 已实现 | `pkg/http/hostguard/errors.go` `ErrInvalidPolicy` |
