# authn-workload

`authn.workload` 是认证[功能目录](../../../glossary.md)里受理[工作负载](../../../glossary.md)换取访问令牌的模块：它在令牌端点登记 RFC 8693（[REF-rfc8693](../../../references.md)）的令牌交换，校验配置里声明的签发方签出的身份令牌，交给宿主的挂钩决定承接的服务账户与要绑定的属性，再建一行 `workload` 种会话、签出一枚限定在该服务账户所属租户的访问令牌。它不签发刷新令牌，不记录用过的身份令牌，也不持有会话与账户。读职责清单之前应持有的一句话心智模型：签发方由部署者信任，账户由宿主指定，本模块只负责核对签名与把两者接起来。

第一遍的次序是“职责”“外部接口契约”“核心算法与流程”的[走查](#走查)；“依赖”与“核心数据结构”随读随查；“错误与失败语义”属查阅用。

## 职责

`pkg/authn/workload` 登记一个模块 `authn.workload`。取舍见 [ADR-authn-workload-identity](../../../adr/adr-authn-workload-identity.md)，对应的需求是 REQ-programmatic-access-008、REQ-programmatic-access-009 与 REQ-programmatic-access-023。

- **令牌交换 grant。** 向令牌端点登记 `urn:ietf:params:oauth:grant-type:token-exchange` 的处理器（登记点见 [design-authn-token](design-authn-token.md)）。
- **身份令牌的校验。** 签发方取自配置，签名、签发方、受众、有效期与算法由本模块核对；签发方的发现文档（[REF-openid-connect-discovery](../../../references.md)）与 JWKS（[REF-rfc7517](../../../references.md)）经受限出站客户端取得。
- **承接与绑定。** 把校验过的事实交给宿主交付的 `WorkloadResolver`，经 `ServiceAccounts` 核对它交回的账户是启用的服务账户并取得所属租户，按这个服务账户建 `workload` 种会话，把交回的属性写进会话；会话的[限定租户](../../../glossary.md)取该服务账户所属的租户（[ADR-authn-service-account-tenant](../../../adr/adr-authn-service-account-tenant.md)、[ADR-authn-bound-tenant](../../../adr/adr-authn-bound-tenant.md)）。
- **签发。** 经 `Tokens.Issue` 签出一枚访问令牌，方式 `workload`，单因素，没有刷新令牌。

### 非职责

- **不决定承接的账户。** 哪个服务账户承接一个工作负载、拒不拒绝，由宿主的挂钩按声明与宿主自己的状态决定。
- **不记录用过的身份令牌。** 同一枚身份令牌在有效期内可以换多次。
- **不接受内网签发方。** 发现文档与 JWKS 经受限出站客户端取得，它只连公网地址（[design-authn-sso](design-authn-sso.md) 的受限出站客户端）；开发开关 `authn.workload.allow-loopback` 只放开回环地址。
- **不做客户端认证。** 身份令牌本身就是凭据。
- **不持有会话与账户。** 会话归 `authn.session`，账户归 `authn.account`，服务账户与它的归属由 `authn.serviceaccount` 回答（[design-authn-serviceaccount](design-authn-serviceaccount.md)）；本模块经 `Sessions` 与 `ServiceAccounts` 取用。
- **不自己校验签名。** 签名校验经 go-oidc（[REF-go-oidc](../../../references.md)），令牌头经 go-jose 解析，按它的大小写规则取 `kid`。

## 外部接口契约

### 登记单元与名字

| 项 | 取值 |
|---|---|
| 子包 | `pkg/authn/workload`，导出 `ModuleName`，取值 `authn.workload`，配置命名空间取同一个取值 |
| 交付 | 无：只向令牌端点登记令牌交换 |
| 表 | 无 |
| 路由 | 无：请求经令牌端点 `POST B/token` 到达 |

本模块在 `Prepare` 里读 `authn.workload.issuers`：列表为空即表态关闭，启动诊断写一行，令牌端点对令牌交换答 `unsupported_grant_type`。列表非空时表态启用，`Requires` 里的 `WorkloadResolver` 或 `ServiceAccounts` 缺席即启动失败（[ADR-module-enablement](../../../adr/adr-module-enablement.md)）：声明了签发方而装配里没有 `authn.serviceaccount` 的命令以 `ErrMissingProvider` 终止启动（[ADR-authn-service-account-module](../../../adr/adr-authn-service-account-module.md)）。

### 宿主的挂钩

接口定义在根包 `pkg/authn`：

```go
// Workload 是一枚已校验的身份令牌给出的事实。
type Workload struct {
    Issuer  string
    Subject string
    Claims  map[string]any // 令牌的全部声明，含 iss、sub 与 aud
}

// WorkloadGrant 是宿主对一个工作负载的决定。
type WorkloadGrant struct {
    Account    AccountID
    Attributes map[string]string // 绑定到这次访问的事实；键不带前缀
}

// WorkloadResolver 由宿主排他交付，authn.workload 把它当必需依赖。
// 返回 ErrWorkloadRejected 即拒绝这次交换；其余 error 按依赖不可用处理。
type WorkloadResolver interface {
    Resolve(ctx context.Context, w Workload) (WorkloadGrant, error)
}
```

- `Claims` 是解出的 JSON 声明，宿主按签发方的声明名读取，例如 GitHub Actions 的 `repository`、`workflow_ref` 与 `run_id`（[REF-github-actions-oidc](../../../references.md)）。
- 同一个签发方为它服务的全部仓库签发令牌：受众相符只说明令牌是签给本系统的，不说明它来自哪个仓库，分辨由挂钩完成。
- `Attributes` 的键匹配 `^[a-z0-9][a-z0-9._-]*$`，本模块加上前缀 `authn.workload.` 写进会话载荷；前缀加键至多 48 字节，值至多 128 字节，至多 8 项。越界是宿主的缺陷：这次交换答 `temporarily_unavailable`，记 Error。
- 带这枚访问令牌的请求，身份的属性集里有这些键（[design-authn-token](design-authn-token.md) 的构造 `Principal`），宿主据此把访问限定在这次运行上。
- 挂钩不选择租户：访问限定在 `Account` 所属的租户，会话与令牌的限定租户取 `ServiceAccounts.ServiceAccount` 给出的所属租户（REQ-programmatic-access-023，[ADR-authn-service-account-tenant](../../../adr/adr-authn-service-account-tenant.md)）。一个承接账户只落在一个租户：为多个租户运行作业的宿主要在每个租户各备一个服务账户，由挂钩按声明选出其中一个。

### 配置

键表见 [design-authn-config](design-authn-config.md)。`authn.workload.issuers` 是签发方的列表，只取主配置源，每一项：

| 字段 | 取值 |
|---|---|
| `issuer` | 签发方标识，与身份令牌的 `iss` 逐字比较；https URL，不带查询与片段 |
| `audiences` | 可接受的受众，非空；身份令牌的 `aud` 与它有交集才接受 |
| `algorithms` | 可接受的签名算法，缺省 `["RS256"]`；只能取 `RS256`、`RS384`、`RS512`、`PS256`、`PS384`、`PS512`、`ES256`、`ES384`、`ES512` |

```yaml
authn:
  workload:
    issuers:
      - issuer: https://token.actions.githubusercontent.com
        audiences:
          - https://example.com
```

`authn.workload.allow-loopback` 与 `authn.workload.root-ca-file` 作用于取发现文档与 JWKS 的受限出站客户端，都只取主配置源。前者缺省 `false`，为真时放开对回环地址的拒绝，不放开明文 http，只用于开发与测试，开启时启动诊断写一行 `Warn`；后者缺省空，非空时文件里的 PEM 证书追加到系统根证书，不替换系统根，启动时须可读且含至少一张证书。

本模块另按路径读设置 `authn.token.access-ttl`，使会话与访问令牌取同一个期限，不重复声明。

### 令牌交换请求

令牌端点的表单字段：

| 字段 | 规则 |
|---|---|
| `subject_token` | 必填，受令牌端点的体上限 8 KiB 约束 |
| `subject_token_type` | 必填，取 `urn:ietf:params:oauth:token-type:jwt` 或 `urn:ietf:params:oauth:token-type:id_token` |
| `requested_token_type` | 可选，给出时必须是 `urn:ietf:params:oauth:token-type:access_token` |
| `resource`、`audience` | 可选，给出时必须是受众之内的地址（[REF-rfc8707](../../../references.md)；规则见 [design-authn-token](design-authn-token.md) 的 grant 登记点） |
| `actor_token` | 不支持，给出即 `invalid_request` |
| `scope` | 忽略 |

成功应答 200 `{access_token, issued_token_type: "urn:ietf:params:oauth:token-type:access_token", token_type: "Bearer", expires_in}`，没有 `refresh_token`。

| `error` | 条件 |
|---|---|
| `invalid_request` | 字段缺失或取值不在上表之内；身份令牌无效：签发方没有声明、签名不符、`kid` 缺失或未知、算法不在该签发方的列表里、受众无交集、过期、缺 `sub`；挂钩拒绝；承接的账户不是启用的服务账户（RFC 8693 §2.2.2 对这些情形都用 `invalid_request`） |
| `invalid_target` | `resource` 或 `audience` 不是受众之内的地址 |
| `unsupported_grant_type` | 本模块关闭，或不在装配里 |
| `temporarily_unavailable` | 签发方的发现文档或 JWKS 取不到；挂钩返回 `ErrWorkloadRejected` 之外的 error 或交回越界的属性；`ServiceAccounts` 答不出承接账户与它的归属；db 不可用；没有签名密钥 |

### 对外接口

下列名字被模块之外的程序读取，更名或改义是不兼容变更：grant 名与上表的字段和取值，属性前缀 `authn.workload.`，方式名 `workload`，配置键 `authn.workload.issuers` 及其字段、`authn.workload.allow-loopback` 与 `authn.workload.root-ca-file`，以及根包的 `Workload`、`WorkloadGrant`、`WorkloadResolver` 与 `ErrWorkloadRejected`。

## 依赖

| 依赖 | 形态 | 用途 |
|---|---|---|
| `grant.Registrar` | `Requires`，由 `authn.token` 排他交付 | 登记令牌交换 |
| `WorkloadResolver` | `Requires`，宿主排他交付 | 决定承接的账户与属性 |
| `ServiceAccounts` | `Requires`，由 `authn.serviceaccount` 排他交付 | 核对承接的账户是启用的服务账户，取它所属的租户 |
| `Sessions` | `Requires` | 建 `workload` 种会话 |
| `Tokens` | `Requires` | `Issue` |
| `settings.Store` | 可选 | 读 `authn.token.access-ttl`；缺席取它的声明缺省值 |
| `audit.Audit` | 可选 | 交换的尽力档审计 |
| `log.Logger` | 可选 | 诊断；出站请求的记录经 `log.Transport` |
| `go-oidc/v3`（[REF-go-oidc](../../../references.md)） | 库 | 发现文档、远程密钥集与身份令牌的校验 |
| `go-jose/v4` | 库 | 解析令牌头，读 `kid` |

本模块不 import `pkg/tenant` 与授权功能目录。

## UML 图

下图是一次成功的交换。图里看不出的约束：令牌端点只负责按 grant 分派与写出应答，身份令牌的解析与校验都在本模块；签发方的发现文档与 JWKS 只在第一次用到该签发方、或需要重取密钥集时经受限出站客户端取得，每个签发方的密钥集请求每分钟至多一次，不在每次交换里取；会话先于令牌建立，令牌签不出时撤销会话。

```mermaid
sequenceDiagram
    participant W as 工作负载
    participant I as 签发方
    participant T as authn.token
    participant M as authn.workload
    participant H as WorkloadResolver
    participant A as authn.serviceaccount
    participant S as authn.session
    W->>I: 取身份令牌（受众是本系统）
    I-->>W: 身份令牌
    W->>T: POST B/token grant_type=token-exchange
    T->>M: 交给登记的处理器
    M->>M: 按 iss 取签发方配置，校验签名、受众与有效期
    M->>H: Resolve（签发方、主体、声明）
    H-->>M: 服务账户与属性
    M->>A: ServiceAccount（承接的账户）
    A-->>M: 服务账户与所属租户
    M->>S: Create，workload 种，期限等于访问令牌，限定所属租户
    M->>T: Issue，方式 workload，限定所属租户
    T-->>W: 访问令牌
```

## 核心数据结构

本模块没有持久状态。进程内每个声明过的签发方一份：

```go
type issuerState struct {
    config      issuerConfig     // issuer、audiences、algorithms
    provider    *oidc.Provider   // 发现文档；第一次交换时取，成功后保留
    keys        oidc.KeySet      // 远程密钥集，外面包一层按签发方限频的 HTTP 客户端
    lastFetch   time.Time        // 上一次取密钥集的时刻
    lastFetchOK bool             // 上一次取密钥集是否成功
}
```

会话行的形态见 [design-authn-session](design-authn-session.md) 的 `workload` 种。

## 核心算法与流程

### 走查

一次 CI 运行换取访问令牌，随后以它调用接口。初始状态是配置里声明了签发方，进程还没有取过它的发现文档；挂钩要交回的服务账户属于组织 A。

| 步骤 | 事件 | 持久状态 |
|---|---|---|
| 1 | 工作负载带身份令牌请求令牌交换 | 本模块取签发方的发现文档与 JWKS，校验通过；挂钩交回服务账户与属性 `job=42`；`ServiceAccounts` 答它是启用的服务账户，属于组织 A |
| 2 | 建会话、签令牌 | `authn_sessions` 新增一行 `workload` 种会话：`expires_at` 是现在加 `access-ttl`，载荷里有方式 `workload`、属性 `authn.workload.job=42` 与限定租户组织 A；写审计 `authn.workload.exchange`，结果 `success` |
| 3 | 工作负载以访问令牌调用接口 | 令牌后端读会话行，身份带方式 `workload`、属性 `authn.workload.job=42` 与限定租户组织 A；无写入 |
| 4 | 访问令牌到期 | 会话行同时到期，过了 `authn.session.retention` 之后由清扫删除；工作负载向签发方再取身份令牌，重新交换 |

### 一次交换

1. 核对表单字段（令牌交换请求一节的规则）。
2. 不验签解出身份令牌的 `iss`，按它逐字取签发方配置；取不到即 `invalid_request`。
3. 第一次用到这个签发方时经 `oidc.NewProvider` 取发现文档，失败答 `temporarily_unavailable`，不保留失败的结果。
4. 以 go-oidc 的校验器验签并核对 `iss` 与 `exp`，算法限于该签发方的 `algorithms`，客户端标识的核对关闭。时间声明按 go-oidc 的内建规则：`exp` 必填，`nbf` 按它内建的 5 分钟时钟偏差校验，`iat` 不校验，`exp` 不设上限。之后本模块自己核对 `aud` 与 `audiences` 有交集、`sub` 非空。
5. 调 `WorkloadResolver.Resolve`。
6. 以 `ServiceAccounts.ServiceAccount` 读交回的账户与它所属的租户，核对它是启用的服务账户、属性在界限之内。
7. `Sessions.Create`：`workload` 种，方式 `[workload]`，`AssuranceSingle`，认证时刻取现在，属性加前缀，`BoundTenant` 取该服务账户所属的租户，`Client` 取请求的来源地址与用户代理，`AbsoluteTTL` 取 `access-ttl`。
8. `Tokens.Issue`：`ClientID` 取账户标识，`BoundTenant` 同上，`TTL` 取同一个 `access-ttl`。
9. 写审计；应答。

第 7 步之后失败即撤销刚建的会话，原因 `issue-failed`。被拒的交换写审计 `authn.workload.exchange`，结果是被拒的类别，取值与明细见 [design-authn-events](design-authn-events.md)。

### 密钥集与未知 `kid`

- 远程密钥集由 `oidc.NewRemoteKeySet` 以发现文档里的 `jwks_uri` 构造；它自己按 `kid` 缓存，缓存里没有这枚 `kid` 时重取。
- 本模块在它外面包一层 HTTP 客户端，限频落在密钥集请求本身上：每个签发方的密钥集请求，第一次放行；此后距上一次请求不足 1 分钟即直接失败，不发出请求。缓存里有的 key 照常验签，签名不符也会走到重取这一步，所以已知 `kid` 的坏签名同样受这条限制，不会每次触发重取。
- 限频拒绝后按上一次取密钥集的结果分类：上一次成功答 `ErrTokenInvalid`（密钥集里确实没有这枚 key），上一次失败答 `ErrUnavailable`（签发方还没恢复，不能当成令牌无效）。
- `kid` 从解析后的 JOSE 头读取，大小写敏感；没有 `kid` 的令牌一律拒绝。
- 取发现文档与 JWKS 的 `http.Client` 是受限出站客户端，回环开关与额外信任根取自 `allow-loopback` 与 `root-ca-file`，另设总期限 5 秒。密钥集以 `oidc.ClientContext(context.Background(), client)` 构造，重取不带调用方的期限与取消。客户端经 `oidc.ClientContext` 注入，未经注入的出站调用是缺陷。

## 错误与失败语义

| 哨兵 | 出处 | 令牌端点 |
|---|---|---|
| `ErrTokenInvalid` | 身份令牌的校验 | `invalid_request` |
| `ErrWorkloadRejected` | 挂钩拒绝；`ServiceAccounts` 给出的承接账户不存在、不是服务账户或未启用 | `invalid_request` |
| `ErrInvalidTarget` | `resource` 或 `audience` 的核对 | `invalid_target` |
| `ErrUnavailable` | 签发方不可达；密钥集取不到且限频期间上一次取失败；挂钩返回其余 error；`ServiceAccounts` 答不出承接账户与它的归属；db 不可用 | `temporarily_unavailable` |

**依赖不可用时一律拒绝**，方向表见 [design-authn-failure](design-authn-failure.md)。签发方不可达只影响这个签发方的交换。

**启动期。** `authn.workload.issuers` 的项缺 `issuer` 或 `audiences`，`issuer` 不是 https URL 或带查询与片段，`issuer` 重复，`algorithms` 含列表之外的取值，`authn.workload.root-ca-file` 非空而读不到或不含证书，都以 `ErrInvalidConfig` 终止启动。签发方的发现文档不在启动时取。

**非保证。** 挂钩是唯一分辨仓库与运行的地方；挂钩只看签发方而不看声明时，该签发方为任何仓库签出的、受众相符的令牌都能换到账户。身份令牌在过期之前可以重放。

## 并发与事务边界

- 每次交换建自己的会话行，交换之间不共享可写的状态；会话的建立与令牌的签发不在一个事务里，签发失败时撤销会话。
- `lastFetch` 与 `lastFetchOK` 按签发方加锁；远程密钥集自己合并并发的重取。发现文档的请求不在签发方的锁里进行，同时到达的等待者按自己的 ctx 返回。各副本各有一份，限频按副本计。

## 扩展点

- 内网签发方要一个为签发方单独放开地址限制的出站客户端，属于 ADR-authn-workload-identity 的失效条件，不是本模块的扩展点。
- 宿主改变承接规则只改 `WorkloadResolver`，本模块不变。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 令牌交换 grant 与请求字段的核对 | 已实现 | `pkg/authn/workload/module.go`（`Module`、`(*product).wire`）；`pkg/authn/workload/exchange.go`（`exchange`、`checkExchangeForm`）；`pkg/authn/token/grants.go`（`registeredGrantFailure`） |
| 签发方配置、发现文档、远程密钥集与未知 `kid` 的限频 | 已实现 | `pkg/authn/workload/config.go`（`schema`、`resolveIssuers`、`readConfig`）；`pkg/authn/workload/issuer.go`（`verifier`、`issuerState`、`keyFetchTransport`、`*issuerState.VerifySignature`） |
| `WorkloadResolver` 与属性的绑定 | 已实现 | `pkg/authn/workload/exchange.go`（`exchange`、`bindAttributes`）；`pkg/authn/internal/model/bounds.go`（`CheckWorkloadAttributes`）；`pkg/authn/session/sessions.go`（`checkNew`） |
| 经 `ServiceAccounts` 核对承接的服务账户，会话与令牌的限定租户取它所属的租户；`WorkloadGrant` 没有限定租户字段；声明了签发方而装配里没有 `authn.serviceaccount` 时启动失败 | 已实现 | `pkg/authn/workload/module.go`（`Module`、`newProduct`）；`pkg/authn/workload/exchange.go`（`exchange`、`bindAttributes`）；`pkg/authn/internal/model/workload.go`（`WorkloadGrant`）；`pkg/authn/workload/module_test.go`（`TestTheModuleRequiresServiceAccounts`、`TestADisabledModuleNeedsNoResolverOrServiceAccounts`）；`pkg/authn/workload/exchange_test.go` |
| `workload` 种会话与方式 `workload` | 已实现 | `pkg/authn/internal/model/session.go`（`SessionWorkload`）；`pkg/authn/internal/model/assurance.go`（`MethodWorkload`）；`pkg/authn/session/sessions.go`（`Create`、`checkNew`、`period`）；`pkg/authn/session/migrations/{postgres,sqlite}/0002_workload_kind.sql` |
| 发现文档与 JWKS 的出站客户端：回环开关与额外信任根 | 已实现 | `pkg/authn/workload/config.go`（`newEgressClient`、`newClient`）；`pkg/authn/internal/egress` `New` |
| 审计取值词汇的声明（`authn.workload.exchange` 与结果 `token`、`rejected`、`account` 带中英标题，类别都是 `failure`；`issuer` 借 `authn.sso` 的键与文案） | 已实现 | `pkg/authn/workload/audit.go` `vocabulary`；`messages.go` |
