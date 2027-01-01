# authn-serviceaccount

`authn.serviceaccount` 是认证[功能目录](../../../glossary.md)里交付[服务账户](../../../glossary.md)这项能力的模块：它建立服务账户并把它放进所属的租户，签发、校验与撤销[服务密钥](../../../glossary.md)，受理密钥的两种用法，并挂出服务账户与密钥的管理路由。账户行与成员关系仍在 `authn.account`，会话行在 `authn.session`，访问令牌由 `authn.token` 签发；本模块持有的状态只有服务密钥。读职责清单之前应持有的一句话心智模型：服务账户是一行种类为 `service` 的账户加一条不可更改的成员关系，本模块给它发钥匙、认钥匙、收钥匙。

第一遍的次序是“职责”“外部接口契约”“核心算法与流程”的[走查](#走查)；“依赖”与“核心数据结构”随读随查；“错误与失败语义”属查阅用。

## 职责

`pkg/authn/serviceaccount` 登记一个模块 `authn.serviceaccount`。它是可选的：装配里没有它，系统没有建立服务账户、签发服务密钥与以服务密钥认证的任何途径（REQ-service-account-001，[ADR-authn-service-account-module](../../../adr/adr-authn-service-account-module.md)）。

- **建立服务账户并确定归属。** 在一个租户里建立一行 `service` 种的账户，同一事务写下它在该租户的成员关系；这条成员关系就是归属（REQ-service-account-002、REQ-service-account-003，[ADR-authn-service-account-tenant](../../../adr/adr-authn-service-account-tenant.md)）。
- **签发、列出与撤销服务密钥。** 密钥只在签发的应答里出现一次，库里只存摘要；签发之前核对到期时刻与最长有效期，并询问签发的防提权判定（REQ-service-account-039、REQ-service-account-014、REQ-service-account-017、REQ-service-account-026、REQ-service-account-027）。
- **受理换令牌。** 向令牌端点登记 `client_credentials`（[REF-rfc6749](../../../references.md)）的处理器：校验客户端认证，取或建密钥的 `service` 种会话，签出一枚限定在所属租户的访问令牌（REQ-service-account-019、REQ-service-account-022）。
- **受理直接出示。** 向令牌后端登记服务密钥的前缀：带这个前缀的 `bearer`（[REF-rfc6750](../../../references.md)）凭据交给本模块校验，本模块交回账户、会话与所属租户（REQ-service-account-020，[ADR-authn-service-secret-presentation](../../../adr/adr-authn-service-secret-presentation.md)）。
- **挂出管理路由。** 平台作用域一组管理 `system` 租户的服务账户，租户作用域一组管理路径租户的服务账户（REQ-service-account-002、REQ-service-account-005 至 REQ-service-account-008、REQ-service-account-010、REQ-service-account-038、REQ-service-account-043）。
- **清理。** 账户删除之后删除它的密钥行；到期或撤销的密钥行过了保留期之后清扫。

### 非职责

- **不持有账户行与成员关系。** 账户、种类 `service` 与按种类成立的约束归 `authn.account`：服务账户恰有一条成员关系，成员关系的写入对它一律拒绝（[design-authn-account](design-authn-account.md)）。
- **不决定权限。** 服务账户在所属租户里的权限来自角色绑定，绑定与解绑走授权功能目录的同一套路由与防提权规则（[design-authz](../design-authz.md)）；本模块不读角色，密钥上也没有权限范围。
- **不认领凭据载体。** `bearer` 的唯一认领者是 `authn.token`（[design-authn-token](design-authn-token.md)）；本模块不登记校验后端。
- **不签发刷新令牌，不签发可以直接出示的用户凭据。** 用户账户不能持有服务密钥。
- **不跨租户管理。** 每组路由只管理本组租户的服务账户；平台运营者停用或删除别的租户的服务账户，走管理面的账户路由（[design-authn-admin](design-authn-admin.md)）。
- **不删除租户。** 租户删除时它的服务账户由账户存储在同一事务里写成墓碑（[design-tenant-ownership](../tenant/design-tenant-ownership.md)），本模块只在提交之后经钩子清自己的密钥行。

## 外部接口契约

### 登记单元与名字

| 项 | 取值 |
|---|---|
| 子包 | `pkg/authn/serviceaccount`，导出 `ModuleName`，取值 `authn.serviceaccount`，配置命名空间取同一个取值 |
| 交付 | `ServiceAccounts`（排他）；`AccountLifecycle`（非排他） |
| 表 | `authn_service_secrets` |
| 路由 | 平台作用域的 `B/service-accounts` 一组与租户作用域的 `Bt/:tenant/service-accounts` 一组，`B` 与 `Bt` 见 [design-authn-admin](design-authn-admin.md) |
| [特性](../../../glossary.md) | 静态特性 `authn.serviceaccount` |
| grant | `client_credentials`，配置接受换令牌时登记 |
| `bearer` 前缀 | `spd_cs_`，配置接受直接出示时登记 |

本模块的 `Prepare` 只表态 `StateEnabled`：是否运行是命令树上的决定（[ADR-module-enablement](../../../adr/adr-module-enablement.md)）。

### ServiceAccounts

接口声明在根包 `pkg/authn`：

```go
// ServiceAccount 是一个服务账户连同它的归属。
type ServiceAccount struct {
	Account Account // 账户行，Kind 恒为 KindService
	Tenant  string  // 所属租户的标识
}

type ServiceAccountQuery struct {
	Cursor string
	Limit  int // 缺省 100，上限 1000
}

type ServiceSecretInfo struct {
	ID         string
	Label      string
	IssuedBy   AccountID // 签发者的账户；经 Go 接口签发、没有签发者时为空
	CreatedAt  time.Time
	ExpiresAt  time.Time // 零值表示不过期
	RevokedAt  time.Time // 零值表示未撤销
	LastUsedAt time.Time // 零值表示从未
}

// ServiceAccounts 由 authn.serviceaccount 排他交付。
type ServiceAccounts interface {
	CreateServiceAccount(ctx context.Context, tenant, displayName string) (ServiceAccount, error)
	ServiceAccount(ctx context.Context, id AccountID) (ServiceAccount, error)
	TenantServiceAccounts(ctx context.Context, tenant string, q ServiceAccountQuery) (list []ServiceAccount, next string, err error)
	CreateServiceSecret(ctx context.Context, id, issuer AccountID, label string, expires *time.Time) (secretID, secret string, err error)
	ListServiceSecrets(ctx context.Context, id AccountID) ([]ServiceSecretInfo, error)
	RevokeServiceSecret(ctx context.Context, id AccountID, secretID string) error
}
```

| 方法 | 承诺 |
|---|---|
| `CreateServiceAccount` | 经 `AccountAdmin.Create` 建一行启用的 `service` 种账户，并在同一事务里写下它在 `tenant` 的成员关系；显示名至多 100 个字符。`tenant` 为空返回 `ErrInvalidArgument`。 |
| `ServiceAccount` | 读账户行与它唯一的成员关系。账户不存在、已删除或不是 `service` 种，返回 `ErrAccountNotFound`；`service` 种账户读不到恰好一条成员关系是数据缺陷，返回 `ErrUnavailable` 并记 Error。 |
| `TenantServiceAccounts` | 按账户标识升序分页列出 `tenant` 的服务账户，停用的在内，墓碑不在内；`next` 为空串表示没有下一页。 |
| `CreateServiceSecret` | 账户须是未删除的 `service` 种。`issuer` 记为密钥的签发者：路由取发起者的账户，宿主经 Go 接口签发时可以为空。密钥是 256 位随机数，前缀 `spd_cs_`，库里只存 SHA-256；明文只在返回值里出现一次。标签至多 100 字节；`expires` 须晚于当前时刻；最长有效期的核对见[签发](#签发)。 |
| `ListServiceSecrets` | 交回标识、标签、签发者、建立时刻、到期时刻、撤销时刻与最近使用时刻，从不含密钥。 |
| `RevokeServiceSecret` | 写 `revoked_at`，提交之后撤销该密钥的 `service` 种会话；幂等。会话撤销失败返回 `ErrCleanupIncomplete`，重试同一调用补完。密钥不存在或不属于该账户返回 `ErrSecretNotFound`。 |

接口本身不问权限，不问防提权判定，不写审计，也不拒绝个人租户：这些都在路由上，经接口的调用由宿主自己负责访问控制与审计（[ADR-authn-decision-seam](../../../adr/adr-authn-decision-seam.md)）。宿主的命令行与初始装配经它建立服务账户与密钥。取用它的模块是 `authn.workload`：承接工作负载的账户与它所属的租户由 `ServiceAccount` 回答（[design-authn-workload](design-authn-workload.md)）。

### 管理路由

两组路由的处理器相同，差别只在管理哪个租户与询问的动作。平台组不带租户路径段，管理承载平台域的 `system` 租户；租户组管理路径里的租户。`system` 租户的标识取根包常量 `authn.SystemTenant`，宿主用测试核对它与租户模块的系统租户标识相等。下文把一组路由管理的那个租户称作本组的租户。询问 `Decider` 时 `Decision.Tenant` 恒为本组租户的标识，在询问之前确定（[ADR-authn-decision-seam](../../../adr/adr-authn-decision-seam.md)）。`动作` 列是询问 `Decider` 的 `Action`，写常量值去掉 `authn.` 前缀的部分。

| 组 | 方法与路径 | 平台组的动作 | 租户组的动作 | 说明 |
|---|---|---|---|---|
| 服务账户 | `GET\|POST …/service-accounts` | `account.read`、`client.manage` | `tenant.client.manage` | 列表按账户标识升序分页；建立只收显示名，答 201 与视图；强制审计 |
| 服务账户 | `GET\|PATCH\|DELETE …/service-accounts/:id` | `account.read`、`client.manage` | `tenant.client.manage` | `PATCH` 只改显示名；删除要新鲜的本地多因素；强制审计 |
| 服务账户 | `POST …/service-accounts/:id/status` | `client.manage` | `tenant.client.manage` | 取值 `active` 或 `disabled`；新鲜的本地多因素；强制审计 |
| 服务密钥 | `GET\|POST …/service-accounts/:id/secrets` | `account.read`、`client.manage` | `tenant.client.manage` | 签发要新鲜的本地多因素，并过签发的防提权判定；密钥只在签发的应答里出现一次；强制审计 |
| 服务密钥 | `DELETE …/service-accounts/:id/secrets/:secret` | `client.manage` | `tenant.client.manage` | 新鲜的本地多因素；撤销后同步撤销该密钥的 `service` 种会话；强制审计 |

- **归属的核对先于 `Decider`。** 路径里的 `:id` 必须是本组租户的服务账户：账户不存在、已删除、不是 `service` 种，或属于别的租户，一律 404，不区分原因，也不询问 `Decider`。路径里的 `:secret` 不存在或不属于这个服务账户，同样 404。
- **租户组拒绝平台租户。** 路径租户是 `system` 租户时答 404，与授权功能目录的租户侧路由一致；`system` 租户的服务账户只经平台组管理。个人租户的 `tenant-admin` 允许集不含 `tenant.client.manage`，判定接口因此拒绝个人租户里的每一条路由（REQ-service-account-012）。
- **宿主的登记。** 租户组挂在受授权守卫的端上时，守卫的缺省关闭会先拒；宿主须在守卫的声明接口上把这组路由登记为开放，与管理面的租户管理路由相同（[design-authn-admin](design-authn-admin.md)）。宿主在租户作用域的端上挂的路径租户核对同样覆盖这组路由（[design-authz](../design-authz.md)）。
- **判定顺序与管理面相同**（[design-authn-admin](design-authn-admin.md) 的处理器的判定顺序）：身份、注册验证状态的门控、`Decider`、强度核验、防提权判定、强制档审计、动作。`Decider` 缺席即全拒。强度核验读 `authn.mfa.recent-window` 构造新鲜的本地多因素要求。删除的审计与其余写一样在动作之前写强制档；管理面的账户路由删除服务账户时也是如此（[design-authn-admin](design-authn-admin.md)），在提交之后补写只用于删除用户账户。
- **代为操作。** 租户组的判定域是该租户，路由登记为可代为操作；平台组不登记。签发与撤销密钥是例外：代为操作身份到达这两条路由时答 403 `impersonation-restricted`，不询问 `Decider`（REQ-service-account-030，[design-authn-impersonation](design-authn-impersonation.md)）。
- **审计记下所属组织**（REQ-service-account-034）。租户组挂在租户作用域的端上，行的租户列取租户解析放进上下文的路径租户。平台组挂在没有租户上下文的端上，而本模块不 import `pkg/tenant`，进不了 `system` 租户的上下文：平台组写的每一行审计在明细里带 `tenant`，取 `system` 租户的标识，行的租户列为空。
- **视图。** 服务账户的视图是 `id`、`tenant`、`display_name`、`status`、`created_at`，其中 `tenant` 是所属租户的名称，经可选的 `TenantNameResolver` 解析，解析不到时为空串，内部标识不进视图；密钥的视图是 `id`、`label`、`created_at`、`expires_at`、`last_used_at`、`status`，另带签发者的 `issued_by_name` 与 `issued_by_username`，签发的应答另带 `secret`。签发者的名字取自 `issued_by` 指向的账户，`issued_by_name` 与 `issued_by_username` 缺席的规则同邀请视图的 `invited_by_name` 与 `invited_by_username`（[design-authn-invite](design-authn-invite.md)），`issued_by` 为空时都缺席；签发者此后被降权或离开组织不影响它们。`status` 由服务端按当前时刻判定，取 `active`、`expired` 或 `revoked`，已撤销优先于已到期；`expires_at` 与 `last_used_at` 为 `null` 分别表示永不到期与从未使用。时间按带 `Z` 的 UTC ISO 8601 写出（[ADR-api-time-format](../../../adr/adr-api-time-format.md)）。
- **停用与删除经 `AccountAdmin`。** 停用、启用与删除调用 `AccountAdmin.SetStatus` 与 `AccountAdmin.Delete`，会话的清理、墓碑与事件都是账户存储的既有路径。

### 签发的防提权判定

持有一把密钥就能以服务账户的全部权限行事，所以签发者自己的权限必须覆盖目标账户的权限。判定由授权功能目录实现，接口在根包：

```go
// ServiceSecretPolicy 由授权功能目录实现；authn.serviceaccount 可选取用。
type ServiceSecretPolicy interface {
	// Issuable 报告 issuer 能否为 target 签发服务密钥：
	// target 在 tenant 的策略域里持有的每一项权限，都在 issuer 在同一策略域的持有集之内。
	Issuable(ctx context.Context, tenant string, issuer, target AccountID) error
}
```

不满足返回 `ErrSecretEscalation`，读不出返回 `ErrUnavailable`。装配里没有实现时，签发一律拒绝：没有判定不等于放行。撤销、停用与删除只收回权力，不过这道判定。

### 两种用法

**换令牌。** 请求到达令牌端点 `POST B/token`，`grant_type=client_credentials`；客户端标识是账户标识，密钥放 `Authorization: Basic` 或表单字段 `client_id` 与 `client_secret`，两处都给出时以 `Basic` 头为准，由令牌端点取出后交给本模块的处理器。成功应答 200 `{access_token, token_type: "Bearer", expires_in}`，没有 `refresh_token`。

| `error` | 条件 |
|---|---|
| `invalid_client` | 没有客户端认证；客户端标识与密钥不匹配，密钥不存在、已撤销或已到期，账户不是启用的服务账户；客户端标识正处于退避，此时另带 `Retry-After` |
| `invalid_grant` | 密钥的会话行已撤销 |
| `unsupported_grant_type` | 本模块不在装配里，或配置不接受换令牌 |
| `temporarily_unavailable` | db 不可用；没有签名密钥 |

**直接出示。** 请求带 `Authorization: Bearer <密钥>`。令牌后端见到登记的前缀即交给本模块校验；校验不成立时请求得 401，挑战是令牌后端的 `error="invalid_token"`。配置不接受直接出示时前缀不登记，这样的凭据按无效的访问令牌拒绝。

两种用法得到同一个身份：`Account` 是服务账户，`Methods` 为 `[client-secret]`，`Assurance` 为 `AssuranceSingle`，`Session` 是该密钥的 `service` 种会话，`BoundTenant` 是所属租户。

### 配置

键表见 [design-authn-config](design-authn-config.md)。

| 键 | 类型 | 缺省 | 说明 |
|---|---|---|---|
| `authn.serviceaccount.secret-uses` | 字符串列表 | `[exchange, direct]` | 部署接受服务密钥的哪些用法；取值的封闭集是 `exchange`（换令牌）与 `direct`（直接出示）；显式写成空列表表示两种用法都不接受，`client_credentials` 与密钥前缀都不登记；只取主配置源（REQ-service-account-021） |

### 设置

| 键 | 类型 | 缺省 | 取值域 | 说明 |
|---|---|---|---|---|
| `authn.serviceaccount.secret-max-ttl` | `time.Duration` | `0` | `0`，或 1h 到 87600h | 密钥的最长有效期；`0` 表示不设上限（REQ-service-account-027） |
| `authn.serviceaccount.secret-retention` | `time.Duration` | `720h` | 1h 到 8760h | 到期或撤销之后密钥行的保留期 |

这些键都只在全局层。设置存储缺席时取声明的缺省值。

### 对外接口

下列名字被模块之外的程序读取，更名或改义是不兼容变更：根包的 `ServiceAccounts`、`ServiceAccount`、`ServiceAccountQuery`、`ServiceSecretInfo`、`ServiceSecretPolicy`、`ErrSecretEscalation` 与 `ErrSecretNotFound`，表名 `authn_service_secrets`，密钥前缀 `spd_cs_`，特性名 `authn.serviceaccount`，上表的路由、配置键与设置键，以及动作 `authn.client.manage` 与 `authn.tenant.client.manage`。

## 依赖

| 依赖 | 形态 | 用途 |
|---|---|---|
| `db.Database` | `Requires` | 读写 `authn_service_secrets` |
| `mount.Mounter` | `Requires` | 挂管理路由 |
| `Accounts` | `Requires` | 读账户行与种类；读密钥签发者的显示名与用户名 |
| `AccountAdmin` | `Requires` | 建立服务账户，改显示名、状态与删除 |
| `Memberships` | `Requires` | 读归属，按租户列出服务账户 |
| `Sessions` | `Requires` | `ForCredential`、`RevokeCredential` |
| `Tokens` | `Requires` | `Issue` |
| `grant.Registrar` | `Requires`，由 `authn.token` 排他交付 | 登记 `client_credentials` |
| `bearer.Registrar` | `Requires`，由 `authn.token` 排他交付 | 登记密钥前缀 |
| `Throttle` | `Requires` | 换令牌的失败退避，范围 `ScopeClient` |
| `SignupVerification` | `Requires` | 管理路由的注册验证状态门控 |
| `audit.Audit` | `Requires` | 强制档与尽力档审计 |
| `Decider` | 可选，缺席即全拒 | 管理路由的授权判定 |
| `ServiceSecretPolicy` | 可选，缺席即拒绝签发 | 签发的防提权判定 |
| `settings.Store` | 可选 | 读本模块的设置键、`authn.mfa.recent-window` 与 `authn.session.check-ttl`；缺席取声明的缺省值 |
| `event.Bus` | 可选 | 订阅 `authn.account.deleted`，补做账户删除之后的密钥清理 |
| `TenantNameResolver` | 可选 | 把视图里的所属租户写成名称；缺席时视图的 `tenant` 为空串 |
| `log.Logger` | 可选 | 诊断 |

本模块不 import `pkg/tenant` 与授权功能目录。依赖只有一个方向：`authn.account`、`authn.session` 与 `authn.token` 不取用本模块。

## UML 图

下图是同一把密钥的两种用法。图里看不出的约束：令牌端点只按 grant 分派并写出应答，客户端认证的校验在本模块；网关不读凭据，`bearer` 凭据一律交给 `authn.token`，由它按前缀转交；两种用法落在同一行 `service` 种会话上，撤销密钥同时终结两者；直接出示的每个请求都读密钥行，会话只在本模块的缓存未命中时才去取。

```mermaid
sequenceDiagram
    participant C as 工具
    participant G as authn.gate
    participant T as authn.token
    participant M as authn.serviceaccount
    participant S as authn.session
    Note over C,S: 用法一，换取访问令牌
    C->>T: POST B/token grant_type=client_credentials
    T->>M: 交给登记的处理器，带客户端标识与密钥
    M->>M: 查退避，按摘要取密钥行，核对账户
    M->>S: ForCredential，带所属租户
    M->>T: Issue，方式 client-secret，限定所属租户
    T-->>C: 访问令牌
    Note over C,S: 用法二，直接出示
    C->>G: 请求带 Bearer 密钥
    G->>T: Verify
    T->>M: 前缀已登记，交给登记的处理器
    M->>M: 按摘要取密钥行，查缓存
    M->>S: 缓存未命中时 ForCredential，带所属租户
    M-->>T: 账户、会话与所属租户
    T->>S: Status
    T-->>G: Principal
```

## 核心数据结构

### 表 authn_service_secrets

```sql
CREATE TABLE authn_service_secrets (
    id           TEXT        NOT NULL PRIMARY KEY,
    account_id   TEXT        NOT NULL,
    secret_hash  TEXT        NOT NULL UNIQUE,                 -- SHA-256 十六进制；密钥本身是 256 位随机数（前缀 spd_cs_）
    label        TEXT        NOT NULL DEFAULT '',
    issued_by    TEXT        NOT NULL DEFAULT '',             -- 签发者的账户标识；经 Go 接口签发时为空串
    created_at   TIMESTAMPTZ NOT NULL,
    expires_at   TIMESTAMPTZ NULL,
    revoked_at   TIMESTAMPTZ NULL,
    last_used_at TIMESTAMPTZ NULL
);
CREATE INDEX authn_service_secrets_account ON authn_service_secrets (account_id);
```

- `account_id` 只是列，没有外键：账户删除之后的清理经 `AccountLifecycle` 钩子完成，事件作补偿。
- `issued_by` 在签发时写下，此后不改：签发者被降权、离开组织或删除，这一列照旧指向它，密钥照常有效（[design-authn-threats](design-authn-threats.md)）。
- `secret_hash` 的唯一约束是校验的取行键，也是并发签发的仲裁点。
- 密钥的值是 `spd_cs_` 加 32 字节随机数的 base64url（无填充），总长固定。前缀使日志脱敏与密钥扫描工具能识别它。
- 表里没有租户列：归属是账户的成员关系，不在密钥行上重复。
- 表在本模块自己的迁移集里（`migrations/postgres/` 与 `migrations/sqlite/`，序号自 `0001_` 起），新建与重建的库上都由它建出；`authn.account` 的 `0001` 不建它（[design-authn-account](design-authn-account.md)）。服务密钥表移入本模块之前建出的数据库重建，不迁移：已有的服务密钥行、服务账户与 `service` 种会话行都不保留（[ADR-no-stability-promise](../../../adr/adr-no-stability-promise.md)）。

### 状态一览

一把密钥的状态由 `revoked_at` 与 `expires_at` 读出，过期是读时判定，不写库。

| 状态 | 一句话含义 | 本模块的当前动作 | 直觉画面 |
|---|---|---|---|
| 有效 | 未撤销，且没有到期时刻或尚未到期 | 接受它的两种用法，校验成功时按至多每分钟一次更新 `last_used_at` | 一把还能开门的钥匙 |
| 已到期 | `expires_at` 已过 | 拒绝两种用法；行留到保留期满后清扫 | 过了有效期的门禁卡 |
| 已撤销 | `revoked_at` 非空 | 拒绝两种用法，并撤销它的会话行；行留到保留期满后清扫 | 挂失了的钥匙 |

账户停用不是密钥的状态：密钥行不动，两种用法因账户不是启用状态而被拒，账户重新启用后原样恢复。

## 核心算法与流程

### 走查

租户管理员在组织 A 为一个工具开服务账户，工具先直接出示密钥、再换令牌，最后密钥被撤销。初始状态是组织 A 没有服务账户，配置接受两种用法。

| 步骤 | 事件 | 持久状态 |
|---|---|---|
| 1 | 管理员建立服务账户 | 写审计 `authn.account.create`，对象是预先生成的账户标识；`authn_accounts` 新增一行 `kind = service`、`status = 1`；`authn_memberships` 新增（该账户，组织 A）一行，活跃 |
| 2 | 管理员签发一把密钥，不带到期时刻 | 写审计 `authn.secret.create`；`authn_service_secrets` 新增一行，`issued_by` 是管理员的账户，`expires_at`、`revoked_at`、`last_used_at` 为空 |
| 3 | 工具以密钥直接调用接口 | `authn_sessions` 新增一行 `service` 种会话，`credential_id` 是密钥标识，[限定租户](../../../glossary.md)是组织 A；密钥行写 `last_used_at` |
| 4 | 工具以同一把密钥换访问令牌 | 复用第 3 步的会话行，不写会话；写审计 `authn.secret.exchange`，结果 `success` |
| 5 | 管理员撤销密钥 | 写审计 `authn.secret.revoke`；密钥行写 `revoked_at`；会话行写 `revoked_at`。此后直接出示、换令牌与第 4 步换得的访问令牌都被拒 |
| 6 | 过了 `secret-retention` | 清扫删除密钥行；会话行由 `authn.session` 的清扫删除 |

### 建立

1. 确定本组的租户：平台组取 `system` 租户，租户组取路径租户并拒绝 `system` 租户。
2. 过判定顺序，生成账户标识，形态与账户存储生成的相同（UUIDv7 文本，[design-authn-account](design-authn-account.md)），再写强制档审计 `authn.account.create`，对象是这个标识（REQ-service-account-034）。
3. 调 `AccountAdmin.Create`：`ID` 取第 2 步的标识，`Kind` 取 `KindService`，`Via` 取 `admin`，`Membership` 给出本组租户的活跃成员关系，`Source` 取 `admin`，不带用户名、口令与外部绑定。账户行与成员关系在账户存储的一个事务里写入，任何一步失败都不留下没有归属的服务账户。

### 签发

1. 目标须是本组租户里未删除的服务账户；停用的账户可以签发，密钥要到账户启用后才可用。
2. 核对标签与到期时刻：标签至多 100 字节；到期时刻给出时须晚于当前时刻。读 `secret-max-ttl`：大于 0 时到期时刻必须给出，且不晚于当前时刻加它，否则分别返回 `ErrSecretExpiryRequired` 与 `ErrSecretExpiryTooLong`。上限只在签发时核对，改小设置不影响已签发的密钥。
3. 路由上询问 `ServiceSecretPolicy.Issuable`。
4. 取 32 字节随机数拼成密钥，并生成密钥标识。
5. 写强制档审计 `authn.secret.create`，明细带密钥标识。
6. 插入摘要行，`issued_by` 取发起者的账户；应答带明文一次。

### 换令牌

1. 请求没有客户端认证时返回 `invalid_client`，不查退避。
2. `Throttle.Check(ScopeClient, client_id)`：退避键是出示的 `client_id` 字符串，与该账户是否存在无关；退避中不做校验，返回 `invalid_client` 并带 `Retry-After`（[ADR-authn-throttling](../../../adr/adr-authn-throttling.md)）。
3. 按 `SHA-256(secret)` 取未撤销、未到期的行；行里的账户标识与出示的 `client_id` 常量时间相等，账户是启用的 `service` 种。任一不成立计 `Throttle.Fail`，返回 `invalid_client`，不区分未知客户端与错密钥；成立则 `Throttle.Succeed` 清零。
4. 读所属租户。
5. `Sessions.ForCredential(account, secretID, 到期时刻, 所属租户)` 取或建该密钥的 `service` 种会话；行已撤销返回 `ErrSessionRevoked`。
6. 复核密钥行：重读它的 `revoked_at`，已撤销即调 `Sessions.RevokeCredential` 并返回 `invalid_client`。撤销与这一次换取并发时，会话行可能建在撤销之后，这一步使它不留下未撤销的会话行。
7. `Tokens.Issue`：`Methods` 为 `[client-secret]`、`AssuranceSingle`、`AuthTime` 取签发时刻，`ClientID` 取账户标识，`BoundTenant` 取所属租户，`sid` 指向该行；没有刷新令牌。
8. 写尽力档审计 `authn.secret.exchange`；校验成功时更新 `last_used_at`。

被拒的换取同样写 `authn.secret.exchange`，结果取被拒的类别，客户端标识不对应任何服务账户时对象为空（REQ-service-account-035）。

### 直接出示

处理器收到令牌后端转来的凭据：

1. 核对长度与前缀，不符即 `ErrTokenInvalid`。
2. 按 `SHA-256` 取未撤销、未到期的行；取不到即 `ErrTokenInvalid`。这一步没有客户端标识可比，也不计失败退避。
3. 按密钥标识查进程内的缓存；命中即取缓存里的账户、会话标识与所属租户，跳到第 5 步。缓存的有效期取 `authn.session.check-ttl`，每个副本各有一份。
4. 未命中时读账户与它的所属租户：账户须是启用的 `service` 种，不是即 `ErrTokenInvalid`。再调 `Sessions.ForCredential(account, secretID, 到期时刻, 所属租户)` 取该密钥的会话，行不存在时建行，行已撤销即 `ErrTokenInvalid`；结果写进缓存。
5. 更新 `last_used_at`，同一把密钥至多每分钟写一次，写失败只记 Warn。
6. 交回账户、会话标识与限定租户。

缓存命中时，这一请求在本模块只读密钥行。撤销与到期在取行一步生效，不受缓存影响；账户停用由令牌后端的账户快照一步拦下。账户重新启用之后，会话行要等缓存过期、`ForCredential` 再次运行才恢复有效，这段时间直接出示被拒，至多一个 `check-ttl`。

其后的账户快照、会话核对与 `Principal` 的构造由令牌后端完成（[design-authn-token](design-authn-token.md) 的校验次序）。校验的结果由本模块记进指标 `authn.serviceaccount.presentations`（[design-authn-events](design-authn-events.md)）。直接出示不单独写审计：请求经过的路由照常写它自己的审计行，行动者是服务账户。

### 撤销

`RevokeServiceSecret` 以 `revoked_at IS NULL` 为条件写 `revoked_at`，提交之后调 `Sessions.RevokeCredential`；密钥不存在或不属于该账户时返回 `ErrSecretNotFound`，不写任何行。会话行一经撤销，该密钥换出的访问令牌在会话步骤上失效，直接出示在取行一步失败，换令牌在取行一步失败。重复撤销不改行，仍调一次 `RevokeCredential`，使上一次失败的清理补完。

### 账户停用、删除与租户删除之后

- **停用。** 密钥行与会话行都不动。两种用法因账户不是启用状态被拒，已签出的访问令牌在账户快照一步被拒。重新启用之后，仍然有效的密钥再次出示或换令牌时，`ForCredential` 使会话行恢复有效；停用之前签出的访问令牌因早于 `valid_after` 不再被接受（REQ-service-account-006）。
- **删除。** 本模块实现 `AccountLifecycle.AccountDeleted`：删除该账户的全部密钥行，幂等。钩子在账户删除提交之后运行；提交与钩子之间，密钥因账户已是墓碑而不可用。钩子失败或进程崩在提交与钩子之间时，由 `authn.account.deleted` 事件补偿：本模块订阅它，重做同一次删除。补偿的删除失败时记一行 Error，并把错误交还分发层；处理所用的上下文因取消而结束时这一行只记调试日志（见 [design-authn-failure](design-authn-failure.md#其他失败语义)）。其余钩子方法返回 nil。
- **租户删除。** 租户删除的事务把它的服务账户写成墓碑；提交之后，租户删除的调用方运行账户存储交回的闭包，逐个调用账户生命周期钩子，走的是同一个 `AccountDeleted`，补偿也是同一个事件（REQ-service-account-009）。

### 清扫

`Start` 起一个常驻协程，每小时批量删除 `expires_at` 或 `revoked_at` 早于 `now - secret-retention` 的行，每批至多 1000 行；每个副本都跑，条件删除互不冲突。删除一行之前先调 `Sessions.RevokeCredential` 撤销它的 `service` 种会话，调用失败只记 Warn，这一行留到下一轮；失败是因为 `Stop` 取消了清扫时不记 Warn，这一轮就此结束（见 [design-authn-failure](design-authn-failure.md#其他失败语义)）。密钥撤销时没能补完的会话撤销，最晚在清扫这一行时补完；到期密钥的会话行也由此转为已撤销，随后由 `authn.session` 的清扫删除。

### 必须由测试守住的性质

- 装配里没有本模块时，`client_credentials` 答 `unsupported_grant_type`，带密钥前缀的 `bearer` 凭据得 401，没有服务账户路由。
- 同一把密钥的两种用法交出相同的账户、方式集、等级、会话与限定租户。
- 属于租户 A 的服务账户，以两种用法请求租户 B 的路由都得 404。
- 撤销密钥之后，直接出示、换令牌与此前换出的访问令牌都被拒；同一账户的另一把密钥不受影响。
- 清扫删除到期或已撤销的密钥行之前，它的 `service` 种会话行已撤销；`RevokeCredential` 失败时这一行留到下一轮。
- 撤销与同一把密钥的首次换令牌并发时，不留下未撤销的会话行。
- 代为操作身份签发与撤销密钥得 403 `impersonation-restricted`。
- 未知客户端与错密钥的换令牌应答相同；退避键与账户是否存在无关。
- 密钥的明文只在签发的应答里出现一次，列表、审计与日志里都没有它。
- 最长有效期大于 0 时，不带到期时刻与超过上限的签发都被拒。
- `secret-uses` 是空列表时，`client_credentials` 答 `unsupported_grant_type`，带密钥前缀的 `bearer` 凭据得 401，此前换得的访问令牌被拒。
- 显示名去掉首尾空白后为空时，建立与改名都答 400 `bad-request`：建立不留下服务账户，改名不改动原显示名。
- 签发者不持有目标账户的某一项权限时签发被拒；`ServiceSecretPolicy` 缺席时签发被拒。
- 路径里的账户属于别的租户、不是服务账户或已删除，各路由一律 404。

## 错误与失败语义

| 哨兵 | 出处 | 对外 |
|---|---|---|
| `ErrAccountNotFound` | 目标不存在、已删除、不是服务账户，或不属于本组的租户 | 404 |
| `ErrSecretNotFound` | 路径里的密钥不存在，或不属于这个服务账户 | 404 |
| `ErrInvalidArgument` | 显示名去掉首尾空白后为空或超过 100 个字符，标签或到期时刻不合规 | 400 `bad-request` |
| `ErrSecretExpiryRequired` | 设置了最长有效期而签发不带到期时刻 | 400 `secret-expiry-required` |
| `ErrSecretExpiryTooLong` | 到期时刻晚于最长有效期 | 400 `secret-expiry-too-long` |
| `ErrSecretEscalation` | 签发者的权限不覆盖目标账户的权限，或防提权判定缺席 | 403 `secret-escalation` |
| `ErrContactRequired` | 发起者是邮箱未证明的用户账户 | 403 `contact-required` |
| `ErrImpersonationRestricted` | 代为操作身份签发或撤销密钥 | 403 `impersonation-restricted` |
| `ErrCleanupIncomplete` | 密钥已撤销而会话撤销失败 | 503，重试幂等 |
| `ErrTokenInvalid` | 直接出示的密钥不成立 | 401，挑战 `invalid_token` |
| `ErrSessionRevoked` | 换令牌时密钥的会话行已撤销 | 令牌端点 `invalid_grant` |
| `ErrUnavailable` | db 不可用，防提权判定读不出，服务账户读不到恰好一条成员关系 | 503；令牌端点 `temporarily_unavailable` |

**依赖不可用时一律拒绝**，方向表见 [design-authn-failure](design-authn-failure.md)。强制档审计写不成时动作不执行，写失败让 `authn.audit.write-failures` 的 `mandatory=true` 加一；尽力档审计写不成只记 Error 并让同一指标的 `mandatory=false` 加一，不影响换令牌。

**启动期。** `authn.serviceaccount.secret-uses` 含封闭集之外的取值，以 `ErrInvalidConfig` 终止启动；空列表合法，表示两种用法都不接受。

**非保证。**

- 直接出示的密钥没有持有人证明：截获之后，在撤销或到期之前可以重放。
- `last_used_at` 至多每分钟更新一次，写失败不重试。它回答一把密钥最近有没有人用，不是访问记录。
- 密钥的撤销提交之后、会话的撤销补完之前，此前用它换出的访问令牌仍被接受，至多到令牌自己到期；直接出示与换令牌在撤销提交时即被拒。
- 带登记前缀而不存在的密钥，每个请求都要查库一次；限制这类请求靠地址防护层，本模块不为它另设退避。
- 被拒的换取每次写一行尽力档审计（REQ-service-account-035），退避中的请求与客户端标识不对应任何服务账户的请求也写；这类行的数量本模块不设上界，限制靠覆盖令牌端点所在端的地址防护层。
- 平台运营者经管理面的账户路由停用或删除服务账户时，不经本模块的路由，也不过签发的防提权判定；那两个动作只收回权力。

## 并发与事务边界

- 建立服务账户的账户行与成员关系在账户存储的一个事务里；本模块在这一步不写自己的表。
- 签发是单行插入，`secret_hash` 的唯一约束是仲裁点。
- 撤销是对 `revoked_at IS NULL` 的条件更新；会话的撤销在提交之后，不在同一个事务里，失败由重试补完。
- 直接出示的校验路径不开事务；`last_used_at` 的更新与会话行的建立各是独立的语句，并发的首次出示经 `ForCredential` 的唯一约束只建一行。
- 账户删除与密钥行的删除不在一个事务里，见[账户停用、删除与租户删除之后](#账户停用删除与租户删除之后)。

## 扩展点

- 宿主在命令行或初始装配里经 `ServiceAccounts` 建立服务账户与密钥，不经路由。
- 宿主要改变签发的防提权判据时，换上自己的 `ServiceSecretPolicy`；本模块不变。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 模块登记、`ServiceAccounts` 与特性 `authn.serviceaccount` | 已实现 | `pkg/authn/serviceaccount/serviceaccount.go` `ModuleName`、`Module`、`Prepare`、`New`、`wire`；`pkg/authn/serviceaccount/accounts.go` `(*product).CreateServiceAccount`、`(*product).ServiceAccount`、`(*product).TenantServiceAccounts`、`(*product).CreateServiceSecret`、`(*product).ListServiceSecrets`、`(*product).RevokeServiceSecret`；`pkg/authn/serviceaccount/serviceaccount_test.go` `TestTheDescriptorDeclaresTheModuleSurface`；`pkg/authn/serviceaccount/openapi_generated_test.go` `TestTheFragmentIsGeneratedFromTheDeclarations`；`pkg/authn/serviceaccount/openapi/serviceaccount.json`、`serviceaccount.tenants.json` |
| 服务密钥的表、签发、列出、撤销与清扫 | 已实现 | `pkg/authn/serviceaccount/migrations/postgres/0001_authn_service_secrets.sql`、`pkg/authn/serviceaccount/migrations/sqlite/0001_authn_service_secrets.sql`；`pkg/authn/serviceaccount/store.go` `newSecret`、`digestSecret`、`lookupActiveSecret`、`touchLastUsed`；`pkg/authn/serviceaccount/accounts.go` `prepareSecret`、`insertSecret`、`RevokeServiceSecret`；`pkg/authn/serviceaccount/sweep.go` `start`、`sweepSecrets`；`pkg/authn/serviceaccount/store_test.go` |
| `client_credentials` 的处理与 `authn.secret.exchange` 审计 | 已实现 | `pkg/authn/serviceaccount/exchange.go` `handleClientCredentials`、`recordExchange`；`pkg/authn/serviceaccount/serviceaccount.go` `registerHandlers`；`pkg/authn/token/grants.go` `Handle`、`sealGrants`；`pkg/authn/token/issue.go` `checkBoundTenant`；`pkg/authn/token/verify.go` `serviceTokensAllowed`、`authenticate`；`pkg/authn/serviceaccount/exchange_test.go`、`assembly_test.go`；`starters/demo/server/e2e_serviceaccount_bound_test.go` `TestE2EServiceAccountBoundToItsTenantGets404InAnotherTenant` |
| 直接出示的校验 | 已实现 | `pkg/authn/serviceaccount/present.go` `handlePresentedSecret`、`presentCacheGet`、`presentCachePut`；`pkg/authn/serviceaccount/serviceaccount.go` `registerHandlers`、`takeMeter`、`recordPresentation`；`pkg/authn/serviceaccount/present_test.go`、`assembly_test.go`；`starters/demo/server/e2e_serviceaccount_bound_test.go` `TestE2EServiceAccountBoundToItsTenantGets404InAnotherTenant` |
| 平台组与租户组的管理路由 | 已实现 | `pkg/authn/serviceaccount/routes.go` `mountRoutes`、`answer`、`serviceAccountView`、`secretList`；`pkg/authn/serviceaccount/routes_accounts.go` `listAccounts`、`createAccount`、`getAccount`、`patchAccount`、`deleteAccount`、`statusAccount`；`pkg/authn/serviceaccount/routes_secrets.go` `listSecrets`、`createSecret`、`revokeSecret`；`pkg/authn/serviceaccount/views.go` `AuthnServiceAccount`、`AuthnServiceAccountSecret`、`AuthnServiceAccountSecretIssued`；`pkg/authn/serviceaccount/routes_test.go`；`starters/demo/server/e2e_serviceaccount_bound_test.go` `TestE2EServiceAccountBoundToItsTenantGets404InAnotherTenant` |
| 签发的防提权判定 `ServiceSecretPolicy` | 已实现 | `pkg/authn/serviceaccount/routes_secrets.go` `createSecret`；`pkg/authn/serviceaccount/routes_test.go` `TestIssuancePolicyAndPlaintextOnlyInTheAnswer`、`TestIssuanceRefusalsBeforeAudit` |
| 配置 `secret-uses` 与设置 `secret-max-ttl`、`secret-retention` | 已实现 | `pkg/authn/serviceaccount/config.go` `moduleConfig`、`resolve`、`schema`、`settingsSchema`、`settingReader`；`pkg/authn/serviceaccount/store_test.go` `TestSecretUsesConfiguration`、`TestPrepareRefusesAnInvalidSecretUsesValue`、`TestSettingsSchemaAndDomains` |
| 账户删除之后的密钥清理 | 已实现 | `pkg/authn/serviceaccount/accounts.go` `AccountDeleted`、`onAccountDeleted`；`pkg/authn/serviceaccount/serviceaccount.go` `wire`；`pkg/authn/serviceaccount/store_test.go` `TestAccountDeletedCleansEverySecretAndEventRetries` |
| 审计取值词汇的声明（`authn.account.*` 四个动作与 `authn.admin` 同名同键、文案在 `authn.admin`；`authn.secret.create`、`authn.secret.revoke`、`authn.secret.exchange` 与结果 `invalid`、`revoked` 带中英标题） | 已实现 | `pkg/authn/serviceaccount/routes.go` `vocabulary`；`pkg/authn/serviceaccount/messages.go`；`pkg/authn/serviceaccount/vocabulary_test.go` |
