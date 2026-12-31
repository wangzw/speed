# authn-authorize

`authn.authorize` 是认证[功能目录](../../../glossary.md)里让系统充当 OAuth 授权服务器的模块：它受理[客户端程序](../../../glossary.md)的授权请求，经已登录用户在浏览器里的批准签出授权码，在令牌端点把授权码兑换成挂在 `token` 种会话上的令牌对，并发布授权服务器元数据与受保护资源元数据。它不签发 ID 令牌，不设范围，不做客户端认证，也不持有会话与令牌。读职责清单之前应持有的一句话心智模型：批准等于用户把自己的一个登录会话交给这个客户端，可以限定在本人所属的一个租户内，撤销它就是撤销那个会话。

第一遍的次序是“职责”“外部接口契约”“UML 图”“核心算法与流程”的[走查](#走查)；“核心数据结构”与“状态一览”随读随查；“错误与失败语义”“并发与事务边界”属查阅用。授权码的并发兑换是最后的自检项。

## 职责

`pkg/authn/authorize` 登记一个模块 `authn.authorize`。取舍见 [ADR-authn-authorization-code](../../../adr/adr-authn-authorization-code.md)，对应的需求是 REQ-programmatic-access-001、REQ-programmatic-access-003、REQ-programmatic-access-004、REQ-programmatic-access-005 与 REQ-programmatic-access-007。

- **授权端点。** `GET B/authorize` 校验客户端、回跳地址、PKCE（[REF-rfc7636](../../../references.md)）与 `resource`（[REF-rfc8707](../../../references.md)），把待批准的请求写进 kv，再把浏览器送到前端的同意页。
- **同意接口。** 同意页经两条受守路由读出请求与用户所属的租户、提交批准或拒绝；批准时可以选定其中一个作[限定租户](../../../glossary.md)（[ADR-authn-bound-tenant](../../../adr/adr-authn-bound-tenant.md)）；批准签出授权码，应答给出客户端回跳地址的完整 URL，由前端导航过去。
- **授权码 grant。** 向令牌端点登记 `authorization_code` 的处理器：一次性消费授权码，核对 PKCE、客户端与回跳地址，建 `token` 种会话，签出令牌对。
- **客户端的来源。** 读配置里登记的客户端；设置开启时，以 https URL 为标识的客户端由本模块取它的客户端元数据文档。
- **元数据。** 在端的根路径上发布授权服务器元数据（RFC 8414，[REF-rfc8414](../../../references.md)）与受保护资源元数据（RFC 9728，[REF-rfc9728](../../../references.md)）。

### 非职责

- **不签发 ID 令牌，不提供 userinfo，不受理 `scope`。** 请求里的 `scope` 忽略，元数据不声明范围；令牌的权能等于批准它的用户，限定了租户时只能进入那个租户。
- **不做客户端认证，没有机密客户端。** 客户端都是公开客户端，授权码只靠 PKCE、客户端标识与回跳地址绑定到发起请求的客户端。
- **不支持动态客户端注册（RFC 7591，[REF-rfc7591](../../../references.md)）。** 客户端的来源只有配置与客户端元数据文档。
- **不持有会话、令牌与刷新令牌。** 会话归 `authn.session`，令牌与令牌端点归 `authn.token`（[design-authn-token](design-authn-token.md)）；本模块经它们的接口建会话、签令牌。撤销已授权的客户端就是撤销它的会话，路由归 `authn.session`（[design-authn-session](design-authn-session.md)）。
- **不渲染同意页。** 页面归前端（[auth-ui](../web/design-web-auth-ui.md)）；本模块只给出同意页读写的接口与送达同意页的地址。
- **不在 401 质询里写 `resource_metadata`。** 质询由校验后端按端一次建成（[design-authn-gate](design-authn-gate.md)），客户端经 well-known 路径发现元数据。

## 术语表

下列术语的含义限于本文档与 ADR-authn-authorization-code。

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 待批准请求 | pending request | 授权端点与同意接口 | 授权端点校验通过之后写进 kv 的一次授权请求，同意页以它的标识读出、提交决定；一次决定即消费它。 |
| 授权码记录 | code record | 授权码 grant | 批准时写进 kv 的一行，以授权码的 SHA-256 为键，带客户端、回跳地址、PKCE 挑战、限定租户与批准时的认证事实，以及兑换的阶段。 |
| 客户端元数据文档 | client ID metadata document | 客户端的来源 | 客户端以一个含路径的 https URL 作客户端标识，在这个 URL 上发布的 JSON 文档，写出客户端标识、名字与回跳地址（MCP 授权规范的用法，[REF-mcp](../../../references.md)）。 |
| 自述客户端 | self-described client | 客户端的来源 | 经客户端元数据文档接受的客户端：名字与回跳地址都由它自己发布，部署者没有登记。对照是登记客户端。 |
| 回环回跳地址 | loopback redirect URI | 回跳地址的比对 | 方案是 `http`、主机是 `127.0.0.1`、`[::1]` 或 `localhost` 的回跳地址；比对时不比端口（RFC 8252 §7.3，[REF-rfc8252](../../../references.md)）。 |

## 外部接口契约

### 登记单元与名字

| 项 | 取值 |
|---|---|
| 子包 | `pkg/authn/authorize`，导出 `ModuleName`，取值 `authn.authorize`，配置与设置的命名空间取同一个取值 |
| 交付 | 无：只挂路由，并向令牌端点登记 `authorization_code` |
| 表 | 无；待批准请求与授权码记录在 kv |
| 基路径下的路由 | `GET B/authorize`（Open，经 `mount.Mounter` 的 `Public`）；`GET B/authorize/requests/:id` 与 `POST B/authorize/requests/:id`（Required，经 `Guarded`，不登记 `Impersonable`） |
| 根路径的路由 | `GET /.well-known/oauth-authorization-server<签发方路径>` 与受保护资源的 `GET /.well-known/oauth-protected-resource`、`GET /.well-known/oauth-protected-resource/*path` 两条，挂在 `mount.Mounter.Endpoint()` 那个端上，经 `http.Router` 登记并以 `Gate.Exempt` 豁免 |

根路径的路由不经 `mount.Mounter`：`Mounter` 只挂在作用域基路径之下，RFC 8414 与 RFC 9728 的路径由签发方与资源的 URL 推出。本模块在 `Init` 里 `core.Resolve` 取 `http.Router` 与 `Gate`，路由与豁免成对登记，写法与宿主自己的路由相同（[design-authn-gate](design-authn-gate.md)）。

### 配置与设置

键表、类型与取值域见 [design-authn-config](design-authn-config.md)；本节说明它们的语义。

- **`authn.authorize.clients`**：登记客户端的列表，只取主配置源。每一项有 `id`、`name` 与 `redirect-uris`。`id` 不得以 `https://` 起头，那一类标识留给客户端元数据文档；`redirect-uris` 的每一项是回环回跳地址，或不带片段的 https 绝对 URL。
- **`authn.authorize.client-metadata`**：设置，布尔，缺省 `false`。为真时接受自述客户端。它是放宽开关，每次授权请求读当前值。
- **`authn.authorize.consent-path`**：设置，前端同意页的路径，缺省 `/oauth/consent`，按 `return_to` 的相对路径规则校验（[design-authn-login](design-authn-login.md)）。
- **`authn.authorize.allow-loopback`**：配置，布尔，缺省 `false`，只取主配置源。为真时，取客户端元数据文档的受限出站客户端放开对回环地址的拒绝，不放开明文 http；只用于开发与测试，开启时启动诊断写一行 `Warn`。
- **`authn.authorize.root-ca-file`**：配置，PEM 文件路径，缺省空，只取主配置源。文件里的证书追加到该出站客户端的系统根证书，不替换系统根；非空时启动时须可读且含至少一张证书。

本模块另在 `Prepare` 里读 `authn.gate.mount.public-url`、`authn.token.issuer` 与 `authn.token.audience`，不重复声明：签发方定出授权服务器元数据的路径与 `issuer`，受众定出受保护资源与 `resource` 的可接受取值（受众之内的地址，见 [design-authn-token](design-authn-token.md) 的 grant 登记点）。

```yaml
authn:
  authorize:
    clients:
      - id: example-cli
        name: Example CLI
        redirect-uris:
          - http://127.0.0.1/callback
          - http://localhost/callback
```

### 元数据

授权服务器元数据挂在 `/.well-known/oauth-authorization-server` 加签发方 URL 的路径（签发方没有路径时就是这个路径本身），应答 `application/json`，`Cache-Control: public, max-age=300`：

| 字段 | 取值 |
|---|---|
| `issuer` | `authn.token.issuer` |
| `authorization_endpoint` | `public-url` 加 `B/authorize` |
| `token_endpoint`、`revocation_endpoint`、`jwks_uri` | `public-url` 加 `B/token`、`B/token/revoke`、`B/jwks.json` |
| `response_types_supported` | `["code"]` |
| `grant_types_supported` | 令牌端点受理的全部 grant，取自 `grant.Registrar.Grants()` |
| `code_challenge_methods_supported` | `["S256"]` |
| `token_endpoint_auth_methods_supported` | `none` 恒在，用于授权码；`client_secret_basic` 与 `client_secret_post` 只在 `grant.Registrar.Grants()` 含 `client_credentials` 时列出，用于它（[design-authn-serviceaccount](design-authn-serviceaccount.md)） |
| `authorization_response_iss_parameter_supported` | `true`（RFC 9207，[REF-rfc9207](../../../references.md)） |
| `client_id_metadata_document_supported` | 设置 `authn.authorize.client-metadata` 的当前值 |

受保护资源元数据挂在 `/.well-known/oauth-protected-resource` 与它之下的任意路径上：去掉这个前缀之后剩下的路径接在 `public-url` 的来源之后，得到的 URL 是受众之内的地址时，答这个 URL 的元数据，否则 404。受众的路径是 `/` 或空时，这个资源就是来源，不带末尾斜杠，挂在裸的 well-known 路径上。MCP 客户端按服务地址推出的路径探测得到的因此就是该服务自己的元数据。不同源的受众属于外部资源服务器，不由本模块发布。文档的 `resource` 是推出的那个 URL，`authorization_servers` 是 `[issuer]`，`bearer_methods_supported` 是 `["header"]`。

### 授权端点

`GET B/authorize` 的查询参数：`response_type`、`client_id`、`redirect_uri`、`code_challenge`、`code_challenge_method`、`state`、`resource`，`scope` 忽略。`redirect_uri` 必填。处理分两段，以“客户端与回跳地址是否成立”为界：

| 失败 | 应答 |
|---|---|
| 客户端不成立：没有登记；或不是 https URL；或设置关闭；或文档取不到、不合规 | `303` 到同意页，片段 `#authn_error=client-unknown` |
| 回跳地址缺失或不在该客户端的回跳地址之列 | `303` 到同意页，片段 `#authn_error=redirect-uri-mismatch` |
| `response_type` 不是 `code` | `303` 到回跳地址，`error=unsupported_response_type` |
| 缺 `code_challenge`，或 `code_challenge_method` 不是 `S256`，或挑战不是 43 个 base64url 字符 | `303` 到回跳地址，`error=invalid_request` |
| `resource` 给出而不是受众之内的地址，或超过 1024 字节 | `303` 到回跳地址，`error=invalid_target` |
| kv 不可用 | `303` 到回跳地址，`error=temporarily_unavailable` |

前两种失败不回跳：回跳地址没有核实之前，把用户代理送过去就是开放重定向（REQ-programmatic-access-004）。同意页路径的设置读不出或不合规时退回问题文档，与回跳失败的落地规则相同（[ADR-authn-callback-failure-landing](../../../adr/adr-authn-callback-failure-landing.md)）。回跳到客户端的应答都带 `state`（请求给出时）与 `iss`。

本端点读取的每个参数（`scope` 也在内，尽管它不参与请求）至多出现一次（RFC 6749 §3.1）。`client_id` 或 `redirect_uri` 重复时按它各自的失败行落到同意页（`client-unknown`、`redirect-uri-mismatch`）；其余参数重复即视为该参数取值不合法，回跳 `invalid_request`。`state` 超过 1024 字节同样回跳 `invalid_request`，`resource` 超过 1024 字节回跳 `invalid_target`，都不写待批准请求，匿名请求因此不能用超大的 `state` 或 `resource` 占用 kv。回跳到客户端的应答保留登记回跳地址原有的查询串，`;` 也照原样保留，再把 `error` 或 `code`、`state` 与 `iss` 追加在后面（RFC 6749 §3.1.2）。

成功时写待批准请求，`303` 到 `public-url` 加同意页路径加 `?request=<标识>`。浏览器没有会话时，同意页所在的前端路由按宿主的路由守卫先去登录，登录后回到同一个地址。

### 同意接口

| 路由 | 请求 | 成功 | 失败 |
|---|---|---|---|
| `GET B/authorize/requests/:id` | 无 | 200 `{client: {id, name, self_described}, redirect_host, resource, tenants}` | 404 `authorize-request-invalid`：请求不存在、已过期或已决定；403 `browser-session-required` |
| `POST B/authorize/requests/:id` | `{decision, tenant}`：`decision` 取 `approve` 或 `deny`，`tenant` 可选 | 200 `{redirect_to}`：批准时带 `code`，拒绝时带 `error=access_denied`，都带 `state` 与 `iss` | 404 `authorize-request-invalid`；403 `browser-session-required`；400 `authorize-tenant-invalid`；400 `bad-request`；503 `unavailable` |

- 两条路由都要求身份的会话是 `browser` 种：令牌、服务与工作负载会话换来的身份答 403 `browser-session-required`。批准是用户在浏览器里的决定，持令牌的程序不能替用户批准另一个客户端。
- 两条路由都不登记 `Impersonable`，代为操作身份由网关拒绝（REQ-programmatic-access-001）。
- `POST` 经 `Mounter` 的跨源检查，带 CSRF 防护。
- `redirect_host` 是回跳地址的主机与端口；`self_described` 为真时同意页标明客户端是自述的。
- `tenants` 是账户有效成员关系所在租户的名称，按名称排序。名称经可选的 `authn.TenantNameResolver` 从标识换成，换不出名称的租户不列出；接口缺席时是空列表。
- `tenant` 是一个租户名称，只随 `approve` 生效，不给即不限定。名称经可选的 `authn.TenantDirectory` 换成标识，再以 `Memberships.IsMember` 核对账户是它的有效成员；名称解析不到、目录缺席、账户不是成员，都答同一个 400 `authorize-tenant-invalid`，同意接口因此不能用来探测租户是否存在。核对不成立时待批准请求不取走，用户可以改选。

### 授权码 grant

本模块在 `Init` 里经 `grant.Registrar.Handle("authorization_code", …)` 登记处理器（登记点见 [design-authn-token](design-authn-token.md)）。表单字段：`code`、`redirect_uri`、`client_id`、`code_verifier` 必填，`resource` 可选。成功应答与刷新令牌 grant 相同：`{access_token, token_type:"Bearer", expires_in, refresh_token}`。

| `error` | 条件 |
|---|---|
| `invalid_request` | 必填字段缺失，或 `code_verifier` 不是 43 到 128 个 RFC 7636 字符 |
| `invalid_grant` | 授权码不存在、已过期、不在 `issued` 阶段；客户端标识或回跳地址与记录不符；PKCE 校验不符；账户已不可用 |
| `invalid_target` | `resource` 与记录里的不同；记录没有 `resource` 时，给出的取值不是受众之内的地址 |
| `temporarily_unavailable` | kv、db 不可用，或没有签名密钥 |

### 客户端元数据文档的取用

设置为真且 `client_id` 是带路径、不带查询与片段、没有点段（`.` 或 `..`）且不带片段标记（`#`）的 https URL 时，本模块按下列规则取文档：

- 经受限出站客户端 `pkg/internal/egress` 取（规则见 [design-authn-sso](design-authn-sso.md) 的受限出站客户端；回环地址与额外信任根取自 `allow-loopback` 与 `root-ca-file`），期限 5 秒，文档上限 16 KiB，只接受 200 与 JSON。
- 文档的 `client_id` 与 URL 逐字相等；`client_name` 非空，展示时截到 100 个字符；`redirect_uris` 非空，每一项满足登记客户端的同一条规则；`token_endpoint_auth_method` 缺省或为 `none`。其余字段忽略。
- 合规的文档在进程内按 URL 缓存，时长取应答的 `max-age`，夹在 1 分钟到 1 小时之间，没有缓存头取 5 分钟；不合规与取不到的结果不缓存。同一 URL 的并发取用合并成一次，全进程同时进行的取用至多 8 个，满时按取不到处理。
- 缓存至多保留 1024 个文档。一次写入先丢弃已到期的条目；写完仍然满时，这次取到的文档只用于当前请求，不写入缓存，后续请求重新取用，同样受 8 个并发上限约束。

### 回跳地址的比对

请求的 `redirect_uri` 与客户端的某一项相等即成立。回环回跳地址比对方案、主机、路径与查询，不比端口；其余逐字比对。登记值与请求值都不做规范化：大小写、末尾斜杠与百分号编码的不同都算不同。

### 对外接口

下列名字被模块之外的程序读取，更名或改义是不兼容变更：同意接口的路由、请求与应答字段，问题码 `authorize-request-invalid`、`authorize-tenant-invalid` 与 `browser-session-required`，同意页片段里的 `client-unknown` 与 `redirect-uri-mismatch`，两份元数据的路径与字段，以及“配置与设置”一节列出的配置与设置的键名。

## 依赖

| 依赖 | 形态 | 用途 |
|---|---|---|
| `mount.Mounter` | `Requires` | 挂基路径下的路由；`Endpoint()` 定出根路径路由所在的端 |
| `grant.Registrar` | `Requires`，由 `authn.token` 排他交付 | 登记 `authorization_code`；列出受理的 grant |
| `kv.KV` | `Requires` | 待批准请求与授权码记录 |
| `Sessions` | `Requires` | 批准时读浏览器会话；兑换时建 `token` 种会话；判出重用时撤销 |
| `Tokens` | `Requires` | `NewRefresh` 与 `Issue` |
| `Accounts` | `Requires` | 兑换时核对账户仍是启用的用户账户 |
| `Memberships` | `Requires` | 同意接口列出账户所属的租户；批准时核对限定租户的成员关系 |
| `TenantNameResolver`、`TenantDirectory` | 可选 | 租户标识与名称的互换；缺席时同意接口不列租户，也不接受限定租户 |
| `http.Router`、`Gate` | `Init` 里 `core.Resolve` | 登记根路径的元数据路由与豁免 |
| `settings.Store` | 可选 | 读两项设置；缺席取声明的缺省值 |
| `event.Bus` | 可选 | 订阅 `settings.changed`，监视 `authn.authorize.client-metadata` 的放宽变更 |
| `audit.Audit` | 可选 | 批准、拒绝与授权码重用的尽力档审计 |
| `observability.MeterProvider` | 可选 | `authn.audit.write-failures` 计数，标记 `mandatory=false` |
| `log.Logger` | 可选 | 诊断；客户端元数据文档的取用记录 |

`authn.token` 之外交付 `Tokens` 的等价模块不交付 `grant.Registrar` 时，纳入本模块的装配在构造之前以 `core.ErrMissingProvider` 失败。本模块不 import `pkg/tenant` 与授权功能目录。

## UML 图

下图是一次成功的授权：客户端打开授权地址，用户在同意页批准，客户端在令牌端点兑换授权码。

```mermaid
sequenceDiagram
    participant C as 客户端程序
    participant B as 浏览器
    participant A as authn.authorize
    participant K as kv
    participant T as authn.token
    participant S as authn.session
    C->>B: 打开授权地址（带 PKCE 挑战与 state）
    B->>A: GET B/authorize
    A->>A: 解析客户端，比对回跳地址
    A->>K: 写待批准请求，有效 10 分钟
    A-->>B: 303 同意页 ?request=标识
    B->>A: GET B/authorize/requests/标识
    A-->>B: 客户端名字、回跳主机、是否自述
    B->>A: POST B/authorize/requests/标识 approve
    A->>K: 取走待批准请求，写授权码记录，有效 60 秒
    A-->>B: 200 redirect_to
    B->>C: 导航到回跳地址（code、state、iss）
    C->>T: POST B/token grant_type=authorization_code
    T->>A: 交给登记的处理器
    A->>K: 授权码记录 issued 改 exchanging
    A->>S: Create，token 种，记下客户端
    A->>T: NewRefresh、Issue
    A->>K: exchanging 改 redeemed，记下会话
    T-->>C: 访问令牌与刷新令牌
```

## 核心数据结构

两种记录都在 kv，值是 JSON，键在 `authn.authorize.` 之下。

```go
// 待批准请求：键 authn.authorize.request.<标识>，有效 10 分钟；标识是 32 字节随机数的 base64url。
type pendingRequest struct {
    ClientID      string
    ClientName    string
    SelfDescribed bool
    RedirectURI   string
    CodeChallenge string
    State         string
    Resource      string
}

// 授权码记录：键 authn.authorize.code.<SHA-256(授权码) 的 base64url>，自批准起 60 秒有效。
// 授权码是 32 字节随机数的 base64url，只出现在回跳地址里。
type codeRecord struct {
    Phase         string // issued、exchanging、redeemed、reused、spent
    ClientID      string
    ClientName    string
    RedirectURI   string
    CodeChallenge string
    Resource      string
    BoundTenant   string            // 批准时选定的限定租户的标识；空表示不限定
    Account       AccountID
    Methods       []Method
    Assurance     Assurance
    IDPAssured    bool
    AuthTime      time.Time
    Provider      string
    Attributes    map[string]string // 批准时浏览器会话载荷里的 idp.*
    Session       SessionID         // redeemed：兑换建立的 token 种会话
}
```

授权码记录的每次改写都以比较并交换完成，并保持原有的到期时刻：记录过期即消失，不再有阶段可读。

### 状态一览

| 阶段 | 一句话含义 | 当前动作（本模块） | 直觉画面 |
|---|---|---|---|
| `issued` | 已批准，尚未兑换 | 第一次兑换把它改成 `exchanging` | 一张没撕的取件单 |
| `exchanging` | 一次兑换正在建会话与签令牌 | 另一次兑换到来时改成 `reused` | 取件单已递进窗口 |
| `redeemed` | 已兑换，记下会话 | 再次兑换即撤销该会话 | 取件单已收回，再递一张同号的就报警 |
| `reused` | 兑换期间又来了一次兑换 | 进行中的兑换完成时发现它，撤销自己建的会话 | 窗口里同时出现两张同号单，两张都作废 |
| `spent` | 兑换的核对不符 | 之后的兑换一律 `invalid_grant` | 填错的取件单，撕掉不退 |

```mermaid
stateDiagram-v2
    [*] --> issued: 批准
    issued --> exchanging: 兑换开始
    exchanging --> redeemed: 会话与令牌就绪
    exchanging --> spent: 核对不符
    exchanging --> reused: 并发的又一次兑换
    redeemed --> redeemed: 再次兑换，撤销会话
    redeemed --> [*]: 到期
    reused --> [*]: 到期
    spent --> [*]: 到期
    issued --> [*]: 到期
```

## 核心算法与流程

### 走查

一个登记客户端的一次授权，以及授权码被重放一次。初始状态是用户在浏览器里已登录，kv 里没有本模块的记录。

| 步骤 | 事件 | 持久状态 |
|---|---|---|
| 1 | 客户端打开 `B/authorize`，客户端与回跳地址成立 | kv 写入待批准请求 |
| 2 | 同意页读出请求与用户所属的租户，用户选定 acme 并批准 | 待批准请求被取走；kv 写入授权码记录，阶段 `issued`，带浏览器会话的方式集、等级、认证时刻、提供方、`idp.*` 与 acme 的标识 |
| 3 | 客户端带授权码与 `code_verifier` 兑换 | 记录改成 `exchanging`；核对通过；`authn_sessions` 新增一行 `token` 种会话，载荷记下客户端标识、名字与限定租户 acme；`authn_refresh_tokens` 新增一行；记录改成 `redeemed` 并记下会话标识 |
| 4 | 同一授权码在 60 秒内再次兑换 | 记录在 `redeemed`：撤销第 3 步的会话，原因 `code-reuse`；写审计 `authn.authorize.code-reuse`；应答 `invalid_grant` |
| 5 | 客户端用第 3 步的刷新令牌换令牌 | 会话已撤销，`invalid_grant`（[design-authn-token](design-authn-token.md)） |

### 授权端点的处理

1. 解析客户端：`client_id` 命中登记表即取登记项；否则设置为真且是合格的 https URL 时取客户端元数据文档；都不成立即落到同意页，`client-unknown`。
2. 比对回跳地址，不成立即落到同意页，`redirect-uri-mismatch`。
3. 核对 `response_type`、PKCE 与 `resource`，不符即回跳带 `error`。
4. 写待批准请求，`303` 到同意页。

### 批准

1. 以身份的会话标识读 `Sessions.Status`：会话不是 `browser` 种即 403 `browser-session-required`。
2. 批准且给出 `tenant` 时按同意接口一节的规则核对，不成立即 400 `authorize-tenant-invalid`，待批准请求不动。
3. 以比较并交换取走待批准请求（读出并删除）：不存在即 404；一次决定之后，同一请求不能再决定。
4. 拒绝：应答回跳地址加 `error=access_denied`；写审计 `authn.authorize.decide`，结果 `denied`。
5. 批准：签出授权码，写授权码记录，认证事实取自第 1 步读到的会话行，限定租户取第 2 步得到的标识；应答回跳地址加 `code`；写审计 `authn.authorize.decide`，结果 `approved`。

批准时第 3 步已取走请求，第 5 步写记录失败即答 503，用户要从客户端重新发起。成员关系在第 2 步之后才被移除的，令牌照常签出，进入那个租户时由准入层拒绝。

### 兑换

1. 按 `SHA-256(code)` 读记录，阶段不是 `issued` 时按下表处理，都应答 `invalid_grant`：

   | 读到的阶段 | 动作 |
   |---|---|
   | 记录不存在 | 无 |
   | `exchanging` | 改成 `reused` |
   | `redeemed` | `Sessions.Revoke(记录的会话, "code-reuse")`，写审计 `authn.authorize.code-reuse` |
   | `reused`、`spent` | 无 |

2. 把 `issued` 改成 `exchanging`；比较并交换失败即回到第 1 步重读，直到读到稳定阶段。阶段只向前走，所以循环有界。
3. 核对 `client_id`、`redirect_uri` 与记录逐字相等，`BASE64URL(SHA-256(code_verifier))` 与挑战常量时间相等，`resource` 按授权码 grant 的错误表；不符即把记录改成 `spent`，应答对应的 `error`。
4. 读账户快照：账户须是启用的用户账户，否则改成 `spent`，`invalid_grant`。
5. `Sessions.Create`：`token` 种，账户、方式集、等级、`IDPAssured`、认证时刻、提供方与 `idp.*` 取自记录，`OAuthClient` 取记录里的客户端标识与名字，`BoundTenant` 取记录里的限定租户，`Client` 取这次令牌请求的来源地址与用户代理。
6. `Tokens.NewRefresh(会话)`；`Tokens.Issue`，`ClientID` 取客户端标识，`BoundTenant` 取记录里的限定租户。
7. 把 `exchanging` 改成 `redeemed` 并记下会话。比较并交换失败说明记录已是 `reused`：撤销第 5 步的会话，原因 `code-reuse`，写审计 `authn.authorize.code-reuse`，应答 `invalid_grant`。

第 6 步签发失败，或第 7 步因 kv 故障改写不成，都撤销第 5 步的会话，原因 `issue-failed`，再按失败应答；记录留在 `exchanging`，到期消失，客户端只能重新发起授权。

## 错误与失败语义

| 哨兵 | 出处 | 应答 |
|---|---|---|
| `ErrClientUnknown`、`ErrRedirectMismatch` | 授权端点解析客户端与比对回跳地址 | `303` 到同意页，片段 `client-unknown`、`redirect-uri-mismatch` |
| `ErrInvalidTarget` | 授权端点与兑换的 `resource` 核对 | 授权端点回跳 `invalid_target`；令牌端点 400 `invalid_target` |
| `ErrAuthorizeRequestInvalid` | 同意接口读不到待批准请求 | 404 `authorize-request-invalid` |
| `ErrBrowserSessionRequired` | 同意接口的身份不是浏览器会话 | 403 `browser-session-required` |
| `ErrBoundTenantInvalid` | 批准时给出的租户解析不到，或账户不是它的有效成员 | 400 `authorize-tenant-invalid` |
| `ErrInvalidGrant` | 兑换的核对与阶段 | 令牌端点 `invalid_grant` |
| `ErrUnavailable` | kv、db 不可用；客户端元数据文档取不到时不用它，按客户端不成立处理 | 503 `unavailable`；授权端点回跳 `temporarily_unavailable`；令牌端点 `temporarily_unavailable` |

**依赖不可用时一律拒绝。** kv 不可用时授权端点、同意接口与兑换都失败，不退回任何不经 kv 的路径；客户端元数据文档取不到即客户端不成立。哨兵的全集与方向表见 [design-authn-failure](design-authn-failure.md)。

**启动期。** `authn.authorize.clients` 的项缺字段、`id` 重复或以 `https://` 起头、某个回跳地址不合规，`authn.authorize.root-ca-file` 非空而读不到或不含证书，`authn.token.issuer` 不是 https URL（主机是回环主机时可以是 http）或带查询与片段，都以 `ErrInvalidConfig` 终止启动；客户端列表为空不算失败，启动诊断写一行，说明只有设置开启时的自述客户端能发起授权。

**非保证。** 自述客户端的名字是它自己写的，同意页的“自述”标记与回跳主机是用户能核对的全部；用户批准一个冒名的自述客户端，本模块分辨不出。

## 并发与事务边界

- 待批准请求的取走与授权码记录的每次改写都是 kv 的比较并交换，两次并发的决定只有一次取到请求，两次并发的兑换至多一次签出可用的令牌。
- 兑换跨 kv 与 db：会话行与刷新令牌行先于记录改成 `redeemed` 写入；记录改写失败时撤销会话，所以“记录不在 `redeemed`、会话却有效”只在两步之间存在，持续到撤销完成。
- 客户端元数据文档的缓存在进程内，各副本各取各的；文档改了之后，各副本在各自的缓存到期之后才看到。

## 扩展点

- 新的客户端来源（例如管理面登记的客户端）加在“解析客户端”一步，按同一组字段交出客户端，回跳地址的比对规则不变。
- 范围、按资源收窄的受众与机密客户端都不在本模块的扩展点里：加入它们改变的是令牌的权能与 ADR-authn-authorization-code 的判据。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 授权端点、待批准请求与同意页的送达 | 已实现 | `pkg/authn/authorize/endpoint.go`（`handleAuthorizeStart`、`landOnConsent`、`redirectToClient`）、`store.go`（`createPending`） |
| 同意接口与浏览器会话的要求 | 已实现 | `pkg/authn/authorize/consent.go`（`handleReadRequest`、`handleDecide`、`browserSession`） |
| 同意接口的租户列表与限定租户的核对 | 已实现 | `pkg/authn/authorize/consent.go`（`tenantNames`、`bindTenant`） |
| 授权码记录与兑换会话上的限定租户 | 已实现 | `pkg/authn/authorize/grant.go`（`handleCodeGrant` 的 `Sessions.Create` 与 `IssueToken`） |
| 授权码 grant、授权码记录的阶段与重用撤销 | 已实现 | `pkg/authn/authorize/grant.go`（`handleCodeGrant`、`auditCodeReuse`、`revokeSession`）、`store.go`（`beginExchange`、`finishExchange`、`markSpent`） |
| 登记客户端 | 已实现 | `pkg/authn/authorize/clients.go`（`registeredClientsOf`、`lookup`、`redirectMatches`）、`config.go`（`readConfig`） |
| 客户端元数据文档的取用 | 已实现 | `pkg/authn/authorize/cimd.go`（`chainedClients`、`metadataDocuments`、`clientMetadataDocument.client`、`cacheTTL`）、`config.go`（`settingReader.clientMetadata`） |
| 授权服务器元数据与受保护资源元数据 | 已实现 | `pkg/authn/authorize/metadata.go`（`mountMetadata`、`registerMetadata`、`authorizationServerMetadataPath`、`handleAuthorizationServerMetadata`、`handleProtectedResourceMetadata`）；`pkg/authn/authorize/metadata_test.go` `TestTheAuthorizationServerMetadataNamesEveryEndpoint`、`TestTheAuthorizationServerMetadataMembersMatchTheDesign`、`TestMetadataAdvertisesAClientCredentialsGrantRegisteredOnTheRegistrar` |
| `token_endpoint_auth_methods_supported` 随 `client_credentials` 是否登记取值 | 已实现 | `pkg/authn/authorize/metadata.go` `handleAuthorizationServerMetadata`；`pkg/authn/authorize/metadata_test.go` `TestTheClientSecretAuthMethodsFollowTheClientCredentialsGrant` |
| 客户端元数据文档的出站客户端：回环开关与额外信任根 | 已实现 | `pkg/authn/authorize/config.go`（`allow-loopback`、`root-ca-file`、`readConfig` 的 `egress.RootCAsFromFile`）、`module.go`（`egress.New`）、`relax.go`（`diagnose` 的回环 `Warn`） |
| 审计取值词汇的声明（`authn.authorize.decide`、`authn.authorize.code-reuse` 与结果 `approved`（类别 `success`）带中英标题；`detected` 借 `authn.token` 的键与文案） | 已实现 | `pkg/authn/authorize/module.go` `vocabulary`；`messages.go` |
