# authn-sso

`authn.sso` 及其子包持有租户自有身份提供方的登记、邮箱域的所有权证明与发现，以及 SAML 断言与企业 OIDC 身份令牌的校验和这些校验使用的受限出站客户端。它把一次回跳证明了什么交给登录引擎，自己不决定账户、不建会话、不合成保障等级。它不运行登录流程，不执行租户级强制 SSO，也不写管理面路由。职责清单之前的一句话心智模型：本模块回答“这个提供方属于哪个租户、这次[外部身份](../../../glossary.md)断言是否可信”，账户与会话的后果生在别处。

第一遍的次序是“职责”“非职责”“外部接口契约”“UML 图”“核心数据结构”“核心算法与流程”；“核心算法与流程”从[走查](#走查)开始，依次是提供方行的写入、域所有权与发现，SAML 断言消费与受限出站客户端供接入一个提供方时细查。“错误与失败语义”与“并发与事务边界”属查阅用；“扩展点”供新增协议或钩子时查。“实现状态”供核对上文承诺。竞态与边界情形是最后的自检项。

## 职责

企业单点登录由下列登记单元承担：`authn.sso`（包 `pkg/authn/sso`）、`authn.sso.saml`（包 `pkg/authn/sso/saml`）与 `authn.sso.oidc`（包 `pkg/authn/sso/oidc`）。它们持有租户自有身份提供方（IdP）的登记、邮箱域的所有权证明与发现、SAML（[REF-saml2](../../../references.md)）断言与企业 OIDC（[REF-openid-connect-core](../../../references.md)）的 ID 令牌的校验，以及这些校验用到的受限出站客户端。取舍见 [ADR-authn-sso](../../../adr/adr-authn-sso.md)，包与模块的划分见 [ADR-authn-packaging](../../../adr/adr-authn-packaging.md)。

本功能包括下列部分（封闭集合，不在其内的事项归非职责一节点名的模块）：

- **登记提供方。** `SSOProviders` 由 `authn.sso` 排他交付，读写 `authn_idps`；提供方是表里的数据，不是模块，不进设置也不进配置：运行期才出现、数量不定、带秘密的配置是数据（[ADR-authn-sso](../../../adr/adr-authn-sso.md)）。`client_secret` 在加密列里，读取接口不交出它。
- **证明域所有权并回答发现。** 受理租户为提供方声明邮箱域，经 DNS TXT 证明所有权；已验证且未释放的域全局唯一；`POST B/sso/discover` 按这些域返回入口列表。数据在 `authn_idp_domains`。
- **组织删除时释放租户的 SSO。** `authn.sso` 排他交付 `provisioning.TenantSSOReleaser`，在组织删除的那条事务里停用该租户的全部提供方、释放它的全部域声明；两张表的行都保留到合规删除，已释放的声明不占域名（[ADR-tenant-deletion](../../../adr/adr-tenant-deletion.md)）。
- **提供 SAML 登录方式。** `authn.sso.saml` 交付 `LoginMethod`（名 `saml`）：发起、SP 元数据、断言消费与逐项补充校验。断言标识的去重由 `authn.sso` 承担：`authn.sso` 经 `RememberAssertion` 把 `authn.sso.saml` 在断言消费时交来的断言标识写入 `authn_saml_assertions`，撞唯一约束即返回 `ErrAssertionReplay` 拒绝重放；清扫删除 `not_on_or_after` 已过的行。
- **提供企业 OIDC 登录方式。** `authn.sso.oidc` 交付 `LoginMethod`（名 `oidc`），与社交登录的 Google 走同一条校验代码路径，差别只在配置来源。
- **刷新元数据。** `authn.sso.saml` 交付 `SSOMetadataRefresher`，由管理员或宿主触发，不在后台自动运行。
- **提供受限出站客户端。** `pkg/internal/egress` 提供发现文档（[REF-openid-connect-discovery](../../../references.md)）、JWKS（[REF-rfc7517](../../../references.md)）、元数据与 userinfo 一类出站请求共用的 `http.Client`，因为这些 URL 来自租户管理员的输入。
- **清扫过期数据。** `authn.sso` 在 `Start` 起有界协程，清扫已过期的断言标识与久未验证的域声明。

### 非职责

- **不运行登录流程。** 流程记录、状态机迁移、比较并交换、账户解析、会话与令牌的发放归登录引擎（[design-authn-login](design-authn-login.md)）；方法只回答“这次回跳证明了什么”，交出 `Proof`。
- **不决定账户。** 外部身份的绑定键、首登开户、预置账户匹配与需先绑定的判定归 `authn.account`（[design-authn-account](design-authn-account.md)）。本模块只提供其输入：提供方的 `provisioning`、`username_strategy`、`username_claim`、`merge_existing`、所属租户、声明地址的验证状态与邮箱域的验证状态。即时开通的用户名由提供方的策略决定：`claim` 从断言的 `preferred_username` 或邮箱本地部分取值，`user-confirm` 在建户前向用户取得；两者都由登录引擎执行，本模块只保存并交出配置（[design-authn-login](design-authn-login.md)、[ADR-authn-username-required](../../../adr/adr-authn-username-required.md)）。
- **不合成保障等级。** 方法只报 `Proof.IDPAsserted` 这一事实，是否采信、等级是多少只在 `authn.mfa` 一处合成（[design-authn-mfa](design-authn-mfa.md)）。
- **不执行租户级强制 SSO。** `tenant.admission.require-sso` 在请求期由租户准入层执行，只约束建立时刻不早于该要求起算时刻的会话（[design-tenant-admission](../tenant/design-tenant-admission.md)）；本模块只回答“这个提供方属于哪个租户”。
- **不写管理面路由，不做判定。** 提供方、域与元数据刷新的 HTTP 路由、`Decider` 的判定与强制审计归 `authn.admin`（[design-authn-admin](design-authn-admin.md)）。
- **不创建会话，不计算会话期限。** `Provider` 非空的会话的期限规则由 `authn.session` 统一计算（[design-authn-session](design-authn-session.md)）。
- **不映射角色与组。** IdP 的组声明不转成任何角色或属性，角色归授权。`attr.<名>` 只是给宿主读的只读属性。
- **不做单点登出，不做元数据的后台自动刷新，不做每租户的 SP 密钥，不支持经出站代理访问 IdP，不支持按租户子域名的回调。** 对应的否决理由见 ADR。
- **不认识租户上下文。** 提供方行带 `tenant_id` 字符串，但 `authn` 的任何子包都不 import `pkg/tenant`，这些表都不嵌入 `tenant.Model`，所以租户插件不触及它们。回调路径上的租户由提供方行得出，不由请求一侧得出。
- **不承载社交登录。** Google、GitHub 与微信的方法归 [design-authn-login](design-authn-login.md)；企业 OIDC 与它们共用的 OAuth（[REF-rfc6749](../../../references.md)）与 OIDC 共同事务也写在那里，本文只写企业 IdP 特有的部分。

## 外部接口契约

### 登记单元与名字

| 包 | 模块名 | 交付 | 排他 | 构造期依赖 | 其余取用（缺席合法） | 表 |
|---|---|---|---|---|---|---|
| `pkg/authn/sso` | `authn.sso` | `SSOProviders`、`provisioning.TenantSSOReleaser` | 是 | `db.Database`、`mount.Mounter` | `LoginMethodSwitch`、`settings.Store`、`event.Bus`、`log.Logger` | `authn_idps`、`authn_idp_domains`、`authn_saml_assertions` |
| `pkg/authn/sso/saml` | `authn.sso.saml` | `LoginMethod`（名 `saml`）、`SSOMetadataRefresher` | 否 | `SSOProviders`、`Accounts`、`mount.Mounter` | `settings.Store`、`event.Bus`、`audit.Audit`、`observability.MeterProvider`、`log.Logger` | 无 |
| `pkg/authn/sso/oidc` | `authn.sso.oidc` | `LoginMethod`（名 `oidc`） | 否 | `SSOProviders`、`Accounts` | `settings.Store`、`event.Bus`、`audit.Audit`、`observability.MeterProvider`、`log.Logger` | 无 |

`SSOProviders`、`SSOMetadataRefresher` 与 `LoginMethod` 的接口定义在 `pkg/authn` 根包，根包自身不登记模块；`TenantSSOReleaser` 带事务句柄，与成员关系的事务内写面同在 `pkg/authn/provisioning`。每个登记模块的包导出 `ModuleName`，配置命名空间取同一个取值。`authn.sso` 的 `Prepare` 只表态 `StateEnabled`。两个协议模块各读自己的启用开关（`authn.sso.saml.enabled`、`authn.sso.oidc.enabled`，缺省都关闭）：关闭时 `Prepare` 表态 `StateDisabled`，方法不交付；开启时 `Prepare` 校验本模块其余的配置，不合法即启动失败，合法则表态 `StateEnabled`。三个模块都不表态 `StateAuto`。

- **排他与并立。** `SSOProviders` 排他：宿主点名 `authn.sso.saml` 或 `authn.sso.oidc` 而漏点名 `authn.sso`，在 `Requires` 消解阶段以 `core.ErrMissingProvider` 失败。`TenantSSOReleaser` 同样排他，`tenant.ownership` 可选取用它。`LoginMethod` 与 `SSOMetadataRefresher` 并立，由使用方 `ResolveAll` 取用，从不写进 `Requires`（[ADR-authn-wiring](../../../adr/adr-authn-wiring.md)）。
- **一个模块一个方法名。** `authn.sso.saml` 的 `LoginMethod.Name()` 恒为 `saml`，`authn.sso.oidc` 的恒为 `oidc`；全局重名即 `ErrMethodConflict`。
- **方法名两两不相交。** `authn.sso.saml` 交付的接口方法名为 `Name`、`Begin`、`Answer` 与 `Protocol`、`Refresh`，互不相交；包内为每个交付的接口加 `var _ authn.X = (*product)(nil)` 编译期断言。
- **库只在叶子包里。** gosaml2（[REF-gosaml2](../../../references.md)）与 goxmldsig（[REF-goxmldsig](../../../references.md)）只被 `authn.sso.saml` import；`authn.sso` 不 import 任何协议库，宿主只纳入 `authn.sso.oidc` 时 gosaml2 不进它的依赖闭包。**在 `authn.sso` 模块内**，go-oidc（[REF-go-oidc](../../../references.md)）只被 `authn.sso.oidc` import，x/oauth2（[REF-golang-x-oauth2](../../../references.md)）同样只被它 import；**在 `pkg/authn` 全树内**这两个库另被社交登录方式 import（go-oidc 另被 `authn.login.google` import，x/oauth2 另被 `authn.login.google` 与 `authn.login.github` import），因为它们与 Google 走同一条 OAuth/OIDC 共同事务（见 [design-authn-login](design-authn-login.md) 的“社交登录与企业 OIDC 的共同事务”）。
- **命名空间约束。** `authn.sso` 的配置与设置叶子不得叫 `saml`、`oidc`，否则与协议模块的命名空间相撞（[design-authn-config](design-authn-config.md)）。

### SSOProvider 与 SSOProviders

```go
type SSOProvider struct {
	ID                string
	Tenant            string
	Protocol          string // oidc、saml
	Name              string
	Enabled           bool   // 零值视为停用
	Provisioning      string // jit、preprovisioned
	UsernameStrategy  string // claim、user-confirm；preprovisioned 为空
	UsernameClaim     string // claim 模式：preferred_username、email
	TrustIDPMFA       bool
	AllowIDPInitiated bool
	AllowSHA1         bool
	MergeExisting     bool   // 字段存在；取值不打开并入，JIT 从不并入现有账户
	Config            json.RawMessage // 读出时不含密钥
	Version           int
}

type SSOProviderDomain struct {
	Domain   string // 规范化后的邮箱域
	Verified bool   // 有一条命中的 DNS TXT 记录
}

type SSOProviders interface {
	Get(ctx context.Context, id string) (SSOProvider, error)
	Secret(ctx context.Context, id string) (string, error)
	List(ctx context.Context, tenant string) ([]SSOProvider, error)
	Tenant(ctx context.Context, id string) (string, error)
	Discover(ctx context.Context, emailDomain string) ([]SSOProvider, error)
	Put(ctx context.Context, p SSOProvider, secret *string) (SSOProvider, error)
	Delete(ctx context.Context, id string) error
	ClaimDomain(ctx context.Context, idpID, domain string) (verifyToken string, err error)
	VerifyDomain(ctx context.Context, idpID, domain string) error
	RemoveDomain(ctx context.Context, idpID, domain string) error
	ReverifyDomains(ctx context.Context, idpID string) error
}
```

`SSOProviders` 由 `authn.sso` 排他交付。各方法的契约：

| 方法 | 契约 |
|---|---|
| `Get`、`List`、`Tenant` | 读提供方行。读出的 `SSOProvider` 不含 `client_secret`，`Config` 里也没有任何秘密；应答里只有“是否已设置”。`List` 按租户列出，含停用的行。`Tenant` 只回答所属租户，供租户准入层核对会话的提供方是否属于请求所在的租户。 |
| `Secret` | 单独取 `client_secret`，只给协议模块用。取用者是 `authn.sso.oidc`；管理面、日志、审计、事件与指标都不经它。OIDC 以外的提供方没有秘密。 |
| `Discover` | 只在“域已验证、未释放且提供方已启用”的行里找，规范化与失败应答的结构见“域所有权与发现”一节。 |
| `Put` | 新建或更新。`secret` 为 `nil` 表示保持原值，非 `nil` 表示写入该值。校验 `Config`（写入时校验，未知键拒绝）；更新时 `Tenant` 不可变，与已存的不同即 `ErrInvalidConfig`；创建时 `Tenant` 取调用方给的值，管理面要求它与路径里的租户一致。`Provisioning` 无默认值，取值不在 `jit`、`preprovisioned` 之内即 `ErrInvalidConfig`。`username_strategy` 与 `username_claim` 按“即时开通的用户名”一节校验，不完整的组合即 `ErrInvalidConfig`。每次写入使 `version` 加一。 |
| `Delete` | 删除提供方行及其域声明，在同一个事务里完成。 |
| `ClaimDomain` | 为提供方声明一个邮箱域，写入一行未验证的声明并返回 `verifyToken`；该域已被另一个提供方验证且未释放时返回 `ErrDomainClaimed`。未验证的声明可以并存。声明本身不改变发现所依据的已生效状态，所以不发 `authn.idp.changed`（`change` 闭集里没有 `domain-added`）；验证命中时才发 `domain-verified`。提供方不存在或已释放返回 `ErrProviderNotFound`，域无法规范化返回与 `ErrInvalidArgument` 匹配的错误，两者都不写任何行。 |
| `VerifyDomain` | 查 `_speed-authn.<域>` 的 TXT 记录，内容为 `speed-authn=<token>`；命中则置 `verified_at`。提供方对该域没有声明返回 `ErrDomainClaimNotFound`，已释放的提供方或声明、无法规范化的域同样按没有声明应答，不查 TXT。查询解析成功而没有一条记录持有 `speed-authn=<token>` 返回 `ErrDomainVerificationFailed`，解析器答该名字或它的 TXT 数据不存在也算解析成功；查询本身失败（超时、服务端错误）返回 `ErrUnavailable`。该域已被另一个提供方验证且未释放，或并发验证败于唯一约束，返回 `ErrDomainClaimed`。失败不改状态，不写任何行。 |
| `RemoveDomain` | 移除一条域声明，已验证或未验证的都可以。提供方对该域没有声明，或域无法规范化，不移除任何行并返回 nil。 |
| `ReverifyDomains` | 对该提供方全部已验证、未释放的域重查 TXT。解析成功而没有匹配记录的域撤回验证（`verified_at` 置空）并发 `authn.idp.changed`，`change` 取 `domain-unverified`；解析器答该名字或它的 TXT 数据不存在，按解析成功而没有匹配记录处理。查询本身失败（超时、服务端错误）的域保持已验证，调用以错误返回。不自动运行，由宿主调度或经管理面触发。 |

`Put`、`Delete`、`ClaimDomain`、`VerifyDomain`、`RemoveDomain`、`ReverifyDomains` 是写入接口，只经 `authn.admin` 由 `Decider` 放行后作为 HTTP 路由对外提供（动作 `authn.idp.manage`，强制审计，见 [design-authn-admin](design-authn-admin.md)）；本模块自己不判定调用者有无权限。

`Get`、`Secret`、`Tenant`、`Delete`、`ClaimDomain` 对不存在的行返回 `ErrProviderNotFound`，`Put` 更新一条不存在或已释放的行同样返回它，`ClaimDomain` 对已释放的提供方也返回它；该哨兵由根包声明，管理面按行不存在答裸 404（见 [design-authn-failure](design-authn-failure.md)）。

**断言重放行的写入接口。** 断言标识的去重表 `authn_saml_assertions` 归本模块，写这一行是登记方的活，所以协议方法不直接持有 `db.Database`。`authn.sso` 除 `SSOProviders` 外另行交付 `RememberAssertion(ctx, idpID, assertionID, notOnOrAfter)`：插入断言标识，撞唯一约束即 `ErrAssertionReplay`。`authn.sso.saml` 在构造期把它取到的 `SSOProviders` 值断言到这个扩展结构上，断不上即构造失败：没有它一条断言可在有效期内被重放，所以这是构造期要求而非可选。`SSOProviders` 的公开方法集不变：这个扩展是登记方必须额外满足的结构，宿主换用自写实现时同样要交付它。

**域声明的读取接口。** 管理面的提供方视图要列出该提供方声明过的邮箱域及其验证状态：运营者必须看清哪些域还在等 DNS 记录、哪些已经验证，而只有已验证的域参与按邮箱域的登录发现，未验证的声明若不出现在读取结果里就无从看到。`SSOProviders` 的公开方法集不含域读，所以 `authn.sso` 除 `SSOProviders` 外另行交付两个读取方法：`Domains(ctx, idpID)` 读一个提供方的全部声明，`DomainsMany(ctx, ids)` 一次读多个提供方的声明，供列表一次取回整页。两者都返回 `authn.SSOProviderDomain`（`domain` 是规范化后的域，`verified` 是该域是否已验证），按域升序；`Domains` 对不存在的提供方返回 `ErrProviderNotFound`，`DomainsMany` 为每个点名的提供方都给一个条目，没有声明时为空切片。`authn.admin` 在 `Init` 接线时把交付的 `SSOProviders` 值断言到这个扩展结构上，断不上即不挂 SSO 提供方组：管理面的提供方读必须带域，缺了它的登记方不能提供这一组。`SSOProviders` 的公开方法集不变，宿主换用自写实现时同样要交付这个扩展。

### TenantSSOReleaser

```go
// TenantSSOReleaser 在组织删除的事务里释放该租户在 SSO 里占着的东西。
type TenantSSOReleaser interface {
    // ReleaseTenantSSOTx 停用租户的全部提供方，把它的提供方与域声明都标为已释放；after 在提交之后运行。
    ReleaseTenantSSOTx(ctx context.Context, tx *gorm.DB, tenant string) (after func(context.Context) error, err error)
}
```

调用方是 `tenant.ownership` 的组织删除，它在写墓碑的同一条事务里调用一次（[design-tenant-ownership](../tenant/design-tenant-ownership.md)）。`ReleaseTenantSSOTx` 在交来的事务里依次写三条更新：该租户 `released_at` 为空的提供方写 `released_at`，`version` 与 `updated_at` 不动；该租户启用的提供方改为停用，`version` 加一，`updated_at` 写当时；该租户 `released_at` 为空的域声明写 `released_at`，`verified_at` 与其余列不动。两张表的行都不删除，留到合规删除。对同一个租户重复调用什么也不改。任一条更新失败即返回错误，调用方据此回滚整条删除。`after` 为每个由启用改为停用的提供方发 `authn.idp.changed`，`change` 取 `disabled`，各副本据此丢弃缓存；发布失败只记 `Warn`，`version` 已变，缓存照样失效。

释放之后，那些域可以由别的租户的提供方声明并验证；已删除租户的提供方在发起与回调路径上按已停用处置（见“错误与失败语义”）。只靠这些提供方登录的账户从此不能经 SSO 登录；其中没有登记通行密钥的账户也没有自助找回途径：即时开通建出的账户，登录凭据只有（提供方，主体）绑定，不写提供方声明的邮箱，不设口令，也没有手机（[design-authn-account](design-authn-account.md) 的 A5，REQ-signup-048），没有口令的预置账户处境相同；匿名口令重置只替换已有的口令，经 `PUT B/password` 设置首个口令要求新鲜认证，而这类账户只能经 SSO 取得新鲜认证。登记了通行密钥的账户仍可凭通行密钥登录（[design-authn-mfa](design-authn-mfa.md)），取得新鲜认证后经 `PUT B/password` 自设首个口令。没有登记通行密钥的这类账户由平台管理员核实当事人身份后，经 `POST B/accounts/:id/password` 设一个登录后必须更换的临时口令（`must_change`）恢复（[design-authn-admin](design-authn-admin.md)）；如何核实身份由运营者决定。恢复必须有人介入，这是组织删除接受的代价（[ADR-tenant-deletion](../../../adr/adr-tenant-deletion.md)）。

### SSOMetadataRefresher

```go
type SSOMetadataRefresher interface {
	Protocol() string // saml
	Refresh(ctx context.Context, idpID string) (SSOProvider, error)
}
```

`SSOMetadataRefresher` 非排他，由使用方 `ResolveAll` 取用，按 `Protocol` 分派，由 `authn.sso.saml` 交付，`authn.sso.oidc` 不交付；企业 OIDC 的发现文档由 go-oidc 按需取，没有刷新动作。`Refresh` 取该提供方 `metadata_url`（经受限出站客户端、限大小），解析出 `idp_certs`、`idp_sso_url`、`idp_entity_id`，经 `SSOProviders.Put` 写回，使 `version` 加一。解析或校验失败时保留旧配置、记 `Warn`、返回错误；成功返回新的提供方。`metadata_url` 为空的提供方不能刷新。

### 路由

下表是本功能登记的路由（封闭集合）。“访问”一列是 `Mounter` 登记路由时同时声明的访问级别，`Bp` 是 `public` 作用域的基路径（缺省 `/api/v1/auth`）。

| 方法 路径 | 访问 | 模块 | 说明 |
|---|---|---|---|
| `POST B/sso/discover` | Open | `authn.sso` | 邮箱域发现，应答的结构与耗时一致，只回答与域有关的公开信息 |
| `GET B/sso/saml/:provider/metadata` | Open | `authn.sso.saml` | 该提供方的 SP 元数据，`entityID` 即本地址 |
| `GET\|POST B/callback/:provider` | Open | 引擎处理；`GET` 分发给 `authn.sso.oidc`，`POST` 不分发 | `:provider` 是提供方标识；POST 是 SAML 的 ACS，体上限 512 KiB，登记跨源检查旁路，只答把表单原样转交续接路由的转投页（[design-authn-login](design-authn-login.md) 的“跨站回跳 POST 的转投”） |
| `POST B/callback/:provider/resume` | Open | 引擎处理，分发给 `authn.sso.saml` | 续接路由：处理转投页提交的 ACS 表单，体上限 512 KiB，过跨源检查 |

提供方、域与元数据刷新的管理路由挂在 `authn.admin` 名下，路径与附加要求写在 [design-authn-admin](design-authn-admin.md)。`authn.sso` 挂路由时经 `mount.Mounter` 成对登记路由与访问级别；`authn.sso.saml` 的元数据路由同理，所以 gosaml2 的类型只在叶子包里，基础包只挂发现路由。

### 输入项的语义

输入项的键、类型、缺省值、取值范围与来源限制只在 [design-authn-config](design-authn-config.md) 给全，本节只写语义，所列的是与本功能有关的输入项，不是全部输入项的清单。

- **`authn.sso.saml.enabled`、`authn.sso.oidc.enabled`**：两个协议模块各自的启用开关，缺省关闭，只决定本次运行是否交付该协议的方法；语义见“SAML：SP 元数据与发起”与“企业 OIDC”。
- **`authn.sso.allow-private-egress`**：放开受限出站客户端对回环地址的拒绝，只用于开发。只取主配置源，环境变量与命令行都改不了；开启时启动诊断写一行 `Warn`。
- **`authn.sso.dns-resolver`**：域所有权证明查 TXT 记录所用的解析器地址（`host:port`），只取主配置源。缺省为空，用系统解析器；配置后由这个解析器作答，TXT 记录的内容与比对不随之改变。
- **`authn.sso.oidc-ca-file`**：企业 OIDC 出站客户端在系统根证书之外额外信任的 PEM（[REF-rfc7468](../../../references.md)）根证书文件，只取主配置源。缺省为空，只用系统根证书；配置后文件里的证书追加到系统根证书，证书校验本身不关闭。
- **`authn.sso.saml.sp-key-file`、`sp-cert-file`、`sp-next-cert-file`**：整个部署共用的 SP 私钥、当前证书与下一张证书的文件路径，可缺省。私钥只在提供方要求签名 AuthnRequest（`sign_requests` 为真）时用到；加密断言一律拒收（见“SAML：断言消费”），所以解密路径不启用。`sign_requests` 为真而私钥未配置，以 `ErrInvalidConfig` 拒绝。
- **`authn.sso.assertion-max-age`**：SAML 断言的 `IssueInstant` 允许早于当前时刻的最大间隔。设置，请求期读。
- **`authn.sso.provider-cache-ttl`**：进程内缓存的 `*oidc.Provider`、`*oauth2.Config` 与 SAML `ServiceProvider` 的有效期。设置，请求期读。
- **`authn.sso.egress-timeout`**：出站调用的期限。设置，请求期读；`http.Client` 不设总 `Timeout`，每次调用用 `context` 的期限。
- **`authn.session.sso-absolute-timeout`**：`Provider` 非空的会话的绝对期限上限，归 `authn.session`，语义见“会话期限”一节。

### 对外接口

- `SSOProvider` 的字段、`SSOProviders` 与 `SSOMetadataRefresher` 的方法集、`Protocol` 的取值（`oidc`、`saml`，封闭集）是接口的一部分，增删字段或方法是不兼容变更。
- 提供方标识是不透明的 UUID 文本，调用方不解析、不构造、不比较格式。
- 回调路径 `B/callback/<提供方标识>` 与元数据路径 `B/sso/saml/<提供方标识>/metadata` 的结构，以及据它们派生的 ACS 地址、`redirect_uri` 与 `entityID`，已登记在租户的 IdP 一侧，改动会使全部已登记的 IdP 失效，是破坏性变更。
- 外部身份的绑定键格式 `oidc:<提供方标识>`、`saml:<提供方标识>` 改动是破坏性变更：它使已有绑定全部失配。
- `POST B/sso/discover` 的应答结构 `{"providers":[{id, name, protocol}]}`，无匹配时恒为空数组；改应答结构是破坏性变更。
- `authn_idps` 的 `config` 对未知键拒绝；`claims` 的目标集是封闭集，增加目标会改变接口。
- 指标 `authn.sso.assertions` 与审计动作 `authn.sso.reject` 的属性取值是闭集，新增取值是兼容的，改名或删除既有取值是破坏性变更；取值表归 [design-authn-events](design-authn-events.md)。
- `authn_idps`、`authn_idp_domains`、`authn_saml_assertions` 的表结构只经迁移集演进，宿主不直接读写。

## 依赖

| 依赖 | 方式 | 用途 | 缺席时 |
|---|---|---|---|
| `db.Database` | `authn.sso` 的 `Requires` | 本模块的表的读写、加密列、迁移集 | 构造失败 |
| `mount.Mounter` | `authn.sso`、`authn.sso.saml` 的 `Requires` | 成对登记路由与访问级别 | 构造失败 |
| `SSOProviders` | `authn.sso.saml`、`authn.sso.oidc` 的 `Requires`（排他功能） | 读提供方行、取 `client_secret`、校验域的验证状态 | 构造失败 |
| `Accounts` | `authn.sso.saml`、`authn.sso.oidc` 的 `Requires`（排他功能） | 账户读取接口 | 构造失败 |
| `settings.Store` | 取用，缺席合法 | `assertion-max-age`、`provider-cache-ttl`、`egress-timeout` | 取声明的缺省值 |
| `event.Bus` | 取用，缺席合法 | `authn.sso` 发布 `authn.idp.changed`；协议模块订阅它以丢弃本地缓存 | 不发布、不订阅；缓存只靠 `version` 与有效期失效 |
| `audit.Audit` | 取用，缺席合法 | 协议模块记尽力档的 `authn.sso.reject` | 只写日志与指标 |
| `observability.MeterProvider` | 取用，缺席合法 | `authn.sso.assertions` | 静默跳过 |
| `log.Logger` | 取用，缺席合法 | 脱敏规则在 `New` 里先于任何 logger 绑定登记；日志；出站调用的记录经 `log.Transport` 走操作上下文里的 logger | 脱敏规则不登记；出站记录照常写，落在 `Default()` 的引导链上 |
| `LoginMethod` | `authn.sso` 在 `Init` 阶段经 `ResolveAll` 取用全部，缺席合法 | 以每个登录方法的名称作本运行交付的协议集，发现应答只列出集合内协议的提供方 | 发现应答恒为空列表 |
| `LoginMethodSwitch` | `authn.sso` 在 `Init` 阶段可选取用，缺席合法 | `authn.login.disabled-methods` 在运行期关闭的登录方式名，发现应答据此排除对应协议的提供方 | 发现应答不按运行期开关过滤 |

非模块的依赖（封闭集合）：

- `pkg/internal/egress`：受限出站客户端，`authn.sso`、协议模块与登录方式叶子包共用。
- `pkg/authn/internal/clock`：写入数据库与绑定为查询参数的时间的来源，一律 UTC。
- 第三方库（版本写在 `pkg/go.mod`，import 边界由 `pkg/authn/deps_test.go` 的封边守卫守住）：`authn.sso.saml` 用 gosaml2 v0.12.0 与 goxmldsig 不低于 v1.6.1；`authn.sso.oidc` 用 go-oidc v3.22.0 与 x/oauth2 不低于 v0.37.0。goxmldsig 与 x/oauth2 是下限（对应签名绕过与畸形输入的历史缺陷，见 [design-authn-threats](design-authn-threats.md)），gosaml2 与 go-oidc 固定到精确版本。go-oidc 与 x/oauth2 另被社交登录方式 import，见“登记单元与名字”。

依赖方向满足架构不变量：

- `Requires` 只写排他功能与 `db.Database`；`LoginMethod`、`SSOMetadataRefresher` 并立，由使用方 `ResolveAll` 取用（[ADR-authn-wiring](../../../adr/adr-authn-wiring.md)）。`authn.login` 与 `authn.admin` 是本功能的使用方；域发现另经根包接口 `LoginMethodSwitch` 可选取用 `authn.login` 交付的运行期开关，缺席合法，取用不写进 `Requires`，因此两边不成环；`authn.sso` 自己的域发现也经 `ResolveAll` 取用 `LoginMethod`，这是本功能领域内的使用。
- `authn.sso.saml` 与 `authn.sso.oidc` 依赖 `SSOProviders`，反向不成立；`authn.sso` 不 import 任何协议库。
- 本模块不用 kv：断言标识去重与域所有权丢失会放宽校验，进 db；流程记录归登录引擎（[ADR-authn-state-placement](../../../adr/adr-authn-state-placement.md)）。
- 不 import `pkg/tenant`。回调处理器不依赖租户解析：校验后端在租户解析之前运行、看不到租户，是平台的既有约束，提供方标识放进回调路径绕开了它，所以 [ADR-tenant-ordering](../../../adr/adr-tenant-ordering.md) 的失效条件不被触发。
- 构造阶段（`New`）不读写自己的表；加密列探针、表存在性探测与清扫协程放在 `Start`。

## UML 图

### 结构

类图固定模块与能力的对应：`SsoEngine` 是 `authn.sso` 的产物，只实现 `SSOProviders`；`SamlMethod` 同时实现 `LoginMethod` 与 `SSOMetadataRefresher`；`OidcMethod` 只实现 `LoginMethod`；协议模块经构造期依赖取 `SSOProviders`，经 `pkg/internal/egress` 出站。

```mermaid
classDiagram
    class SSOProviders {
        <<interface>>
        +Get(ctx, id) SSOProvider
        +Secret(ctx, id) string
        +Tenant(ctx, id) string
        +Discover(ctx, emailDomain) SSOProvider
        +Put(ctx, p, secret) SSOProvider
        +ClaimDomain(ctx, idpID, domain) verifyToken
        +VerifyDomain(ctx, idpID, domain) error
        +ReverifyDomains(ctx, idpID) error
    }
    class LoginMethod {
        <<interface>>
        +Name() string
        +Begin(ctx, s) Step
        +Answer(ctx, f, in) Step
    }
    class SSOMetadataRefresher {
        <<interface>>
        +Protocol() string
        +Refresh(ctx, idpID) SSOProvider
    }
    class SSOProvider {
        +ID string
        +Tenant string
        +Protocol string
        +Enabled bool
        +Provisioning string
        +UsernameStrategy string
        +UsernameClaim string
        +Version int
    }
    class SsoEngine
    class SamlMethod
    class OidcMethod
    class Egress
    SsoEngine ..|> SSOProviders
    SamlMethod ..|> LoginMethod
    SamlMethod ..|> SSOMetadataRefresher
    OidcMethod ..|> LoginMethod
    SamlMethod ..> SSOProviders : Requires
    OidcMethod ..> SSOProviders : Requires
    SamlMethod ..> Egress : 元数据刷新
    OidcMethod ..> Egress : 发现 JWKS 令牌端点
    SSOProviders ..> SSOProvider
```

域所有权的验证走 DNS 解析，不是 HTTP 出站，所以 `SsoEngine` 不经 `Egress`。

### SAML 登录的交互

时序图固定一次 SAML 登录涉及的模块与同步边界：IdP 跨站投到 ACS 的表单不带 `SameSite=Lax` 的流程 cookie，ACS 只答转投页，断言由续接路由在绑定比对之后交给方法；断言的一次性由引擎在调用 `Answer` 之前先交换记录保证，重放的最后防线是 db 的唯一约束，方法自己不写流程记录。

```mermaid
sequenceDiagram
    participant B as 浏览器
    participant E as authn.login 引擎
    participant S as authn.sso.saml
    participant P as authn.sso SSOProviders
    participant D as db.Database
    participant I as IdP
    B->>E: POST B/flows method=saml provider
    E->>S: Begin
    S->>P: Get 提供方
    S-->>E: StepRedirect 含请求标识与 RelayState
    E-->>B: redirect 到 IdP
    B->>I: AuthnRequest
    I-->>B: 带 SAMLResponse 的表单
    B->>E: 跨站 POST B/callback/provider 不带流程 cookie
    E-->>B: 200 转投页
    B->>E: 同源 POST B/callback/provider/resume 带流程 cookie
    E->>E: 核对绑定并置 processing
    E->>S: Answer
    S->>S: 逐项校验并验签
    S->>D: INSERT 断言标识
    D-->>S: 成功或唯一约束冲突
    S-->>E: StepProven 或 StepRefused
    E-->>B: 303 到 return_to
```

### 域声明的状态

状态图固定一条域声明的去向。已验证的域全局唯一，由 `authn_idp_domains` 上对已验证行的唯一索引保证；未验证的声明可以并存。

```mermaid
stateDiagram-v2
    [*] --> 未验证 : ClaimDomain
    未验证 --> 已验证 : VerifyDomain 命中 TXT 且无他处已验证
    已验证 --> 未验证 : ReverifyDomains 解析成功而无匹配记录
    未验证 --> [*] : RemoveDomain 或清扫
    已验证 --> [*] : RemoveDomain 或 Delete
    未验证 --> [*] : Delete
    未验证 --> 已释放 : 组织删除
    已验证 --> 已释放 : 组织删除
```

`ReverifyDomains` 撤回验证只置空 `verified_at`，行保留，`created_at` 不变；清扫按 `created_at` 计，所以声明早于 7 天的行在撤回验证后的下一轮清扫即被删除。已释放是终态：行保留到合规删除，不受唯一索引约束，不参与发现，清扫也不删它。

## 核心数据结构

### 表

本模块的表由 `authn.sso` 的一份迁移集声明，带各方言的 `migrations/<方言>/*.sql`。所有写入的时间一律经 `internal/clock` 取、一律 `.UTC()`。

```sql
-- authn.sso
CREATE TABLE authn_idps (
    id                  TEXT        NOT NULL PRIMARY KEY,   -- UUIDv7 文本，出现在回调路径里
    tenant_id           TEXT        NOT NULL CHECK (tenant_id <> ''),   -- 没有租户模块的部署用任意固定字符串
    protocol            TEXT        NOT NULL CHECK (protocol IN ('oidc', 'saml')),
    name                TEXT        NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    status              SMALLINT    NOT NULL DEFAULT 0 CHECK (status IN (0, 1)),   -- 0 停用（零值）
    provisioning        TEXT        NOT NULL CHECK (provisioning IN ('jit', 'preprovisioned')),   -- 无默认值
    username_strategy   TEXT        NOT NULL DEFAULT '',   -- 空：preprovisioned；jit 必填 claim 或 user-confirm
    username_claim      TEXT        NOT NULL DEFAULT '',   -- claim 模式：preferred_username 或 email
    trust_idp_mfa       BOOLEAN     NOT NULL DEFAULT FALSE,
    merge_existing      BOOLEAN     NOT NULL DEFAULT FALSE, -- 列存在；取值不打开并入，JIT 从不并入现有账户
    allow_idp_initiated BOOLEAN     NOT NULL DEFAULT FALSE,
    allow_sha1          BOOLEAN     NOT NULL DEFAULT FALSE, -- 个别遗留 IdP 要求 SHA-1；开启即接受降级
    config              TEXT        NOT NULL CHECK (length(config) <= 65536),   -- JSON，写入时校验，未知键拒绝
    client_secret       TEXT        NULL,                   -- 加密列，仅 OIDC
    version             INTEGER     NOT NULL DEFAULT 1,     -- 变更使各副本缓存的 Provider 与 ServiceProvider 失效
    created_at          TIMESTAMPTZ NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL,
    released_at         TIMESTAMPTZ NULL                    -- 组织删除时写入；非空即已释放
);
CREATE INDEX authn_idps_tenant ON authn_idps (tenant_id);

CREATE TABLE authn_idp_domains (
    domain       TEXT        NOT NULL,                      -- 小写 ASCII（punycode 形式）
    idp_id       TEXT        NOT NULL,
    tenant_id    TEXT        NOT NULL CHECK (tenant_id <> ''),
    verify_token TEXT        NOT NULL,                      -- 随机，放进 DNS TXT 记录
    verified_at  TIMESTAMPTZ NULL,
    released_at  TIMESTAMPTZ NULL,                      -- 组织删除时写入；非空即已释放
    created_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (domain, idp_id)
);
-- 已验证且未释放的域全局唯一；未验证的声明可并存，使抢注占不了名额
CREATE UNIQUE INDEX authn_idp_domains_verified ON authn_idp_domains (domain) WHERE verified_at IS NOT NULL AND released_at IS NULL;

CREATE TABLE authn_saml_assertions (                        -- 断言标识去重集，唯一约束即重放防线
    idp_id          TEXT        NOT NULL,
    assertion_id    TEXT        NOT NULL CHECK (length(assertion_id) <= 256),
    not_on_or_after TIMESTAMPTZ NOT NULL,
    seen_at         TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (idp_id, assertion_id)
);
CREATE INDEX authn_saml_assertions_expiry ON authn_saml_assertions (not_on_or_after);
```

- 表之间没有外键：跨表的一致由 `Delete` 的事务与应用层维护，迁移顺序因此不成为隐含契约。
- `status` 的零值是停用：一行被构造而没有显式启用，视为停用。
- `authn_idps` 不嵌入 `tenant.Model`：域名发现与回调路由没有租户上下文，租户插件对“没有租户上下文的受约束语句”直接拒绝；取舍理由见 [ADR-authn-sso](../../../adr/adr-authn-sso.md)；该表的读写不依赖租户上下文。
- `client_secret` 与 `authn_idps` 的其他列同表，读取接口不选它；它是加密列，必须走模型路径写入，序列化器只对模型字段起作用。审计的语句级明细是否带列值未经核实，见“假设与守住它们的测试”。
- `authn_idp_domains.tenant_id` 记录声明所属提供方的租户；邮箱“已验证”的判定按它取该租户的已验证域。
- `authn_idps.released_at` 是提供方的释放标记，组织删除时与该租户域声明的 `released_at` 在同一个事务里写入；`ClaimDomain`、`VerifyDomain` 的写入语句与 `Put` 的更新语句都带“它为空”这一条件（见“并发与事务边界”）。

### config 的 JSON 结构

`config` 在写入时校验，未知键拒绝，总长不超过 65536 字符。

| 协议 | 键 | 含义与校验 |
|---|---|---|
| oidc | `issuer`、`client_id`、`scopes`、`algs` | `issuer` 必须是具体的 `https` issuer，与发现文档的 `issuer` 逐字相等（含末尾斜杠，go-oidc 的要求），拒绝 `common`、`organizations` 这类聚合地址，所以不用库注释自称不安全的 `InsecureIssuerURLContext`；`scopes` 缺省 `["openid","email","profile"]`，`openid` 是取回 ID 令牌所必需；`algs` 缺省 `["RS256","ES256"]`（[REF-rfc7518](../../../references.md)），不得含 `none` 与 `HS*` |
| oidc、saml | `claims` | 声明名到目标的映射，目标只许 `email`、`display_name`、`subject`（缺省 OIDC 取 `sub`、SAML 取 `NameID`）与至多 8 个 `attr.<名>`（写入属性集时加 `idp.` 前缀）。只有 `subject` 有缺省；`email` 与 `display_name` 没有缺省，未映射即留空：`jit` 开户不要求 `email` 映射，缺它只是没有可匹配的现有账户。取值只从字符串声明填充，非字符串（数组、数字）的声明值被丢弃。映射到 `subject` 的声明必须是该提供方给出的稳定标识；值取自标准邮箱声明名（`email`）的映射不得指向 `subject`，校验按 `ErrInvalidConfig` 拒绝：邮箱会变，作主体会让提供方侧换邮箱后的登录找不到原绑定。其他声明名是否承载会变的资料，校验看不到，由配置书写者保证 |
| oidc、saml | `mfa_acr_values` | `trust_idp_mfa` 为真时，哪些 `acr` 或 `AuthnContextClassRef` 取值算多因素；空表即不信任任何取值 |
| saml | `idp_entity_id`、`idp_sso_url`、`idp_certs` | 以下键必填：`idp_entity_id` 为空时库跳过颁发者校验；`idp_sso_url` 为 https 且无用户信息；`idp_certs` 是 IdP 签名证书的 PEM 列表，1 到 4 个，任一可验签（证书轮换时当前与下一张并存），证书是公钥，不加密 |
| saml | `metadata_url`、`name_id_format`、`subject_attribute`、`sign_requests` | `metadata_url` 可空，只在刷新时取一次；`name_id_format` 缺省 `persistent`，`transient` 一律拒绝（没有稳定标识），`emailAddress` 格式不稳定、须配置 `subject_attribute` 改取别的属性；`subject_attribute` 不得指向被映射为 `email` 的属性，校验拒绝；该属性本身是否承载会变的资料，校验看不到，由配置书写者保证；`sign_requests` 为真时必须配了 SP 密钥 |

`claims` 的目标集是封闭集（`email`、`display_name`、`subject`、`attr.<名>`）。`attr.<名>` 里的名字与 `idp.` 前缀拼成的键须满足会话载荷里 `idp.*` 的分项上限（键含前缀至多 32 字节，所以名字至多 28 字节；界限只在 [design-authn-gate](design-authn-gate.md#出口检查) 写一份），名字超出的映射在 `config` 校验时按 `ErrInvalidConfig` 拒绝；`idp.` 与 `authn.` 是保留前缀，账户属性不得使用，`idp.` 只能由本映射写入。

### 属性映射的使用规则

- `subject` 是绑定键的主体，绑定键永远是（提供方，主体）：`oidc:<提供方标识>` 或 `saml:<提供方标识>` 加主体，不用邮箱。
- `email` 只在匹配预置账户与判断社交登录、企业即时开通是否需先绑定时读取，不写入账户：新开立的账户不带提供方声明的地址（REQ-signup-048；[ADR-authn-contact-and-login-ways](../../../adr/adr-authn-contact-and-login-ways.md)）。映射缺邮箱不是错误，只是没有可匹配的线索，开户照常进行。
- `display_name` 只在首登开户时写入：取提供方给出的名字，去掉无效文本与控制字符、去首尾空白并截断到 100 个字符；没有给出时账户以用户名作显示名（REQ-signup-051）。
- `attr.<名>` 经根包的界限校验后写进该次登录会话的载荷，键加 `idp.` 前缀，值在 UTF-8 字符边界截断到 128 字节（分项上限，见 [design-authn-gate](design-authn-gate.md#出口检查)）；随该会话终结，不写入账户。
- `provisioning` 为 `jit` 时，开户只取提供方的显示名与（提供方，主体）绑定，不要求 `email` 映射：没有声明地址只是没有可匹配的现有账户，开户照常进行。`ErrNotProvisioned` 只用于 `preprovisioned` 的提供方匹配不到预置账户。即时开通建出的账户不设口令：口令既不在属性映射里，也不在即时开通的开户一步取得；需要口令登录时由持有人在账户界面设置首个口令。

### 即时开通的用户名

即时开通的账户必须在建户时持有一个合法用户名，个人租户的名称就是它（[design-tenant-personal](../tenant/design-tenant-personal.md)）。用户名如何确定由提供方在写入时选定，登录路径不设回退：

| `username_strategy` | `username_claim` | 含义 |
|---|---|---|
| `claim` | `preferred_username` | 从断言的 `preferred_username` 取值。OIDC 读 ID 令牌的标准声明，不经 `claims` 映射；SAML 读 `Name` 或 `FriendlyName` 为 `preferred_username` 的属性。 |
| `claim` | `email` | 从 `claims` 映射交给 `email` 的地址取 `@` 前的本地部分；没有映射或映射不到值时按声明缺失处理。 |
| `user-confirm` | 空 | 首次登录在建户之前停到待建号，由当事人确认或填写用户名。 |
| 空 | 空 | 只允许 `preprovisioned` 的提供方；它从不建户，不需要策略。 |

写入时按上表的组合校验：`jit` 必须给出策略；`claim` 必须给出两个取值之一；`user-confirm` 不带 `username_claim`；`preprovisioned` 的策略与 `username_claim` 都为空；`username_claim` 不得在没有策略时出现。任一不成立即 `ErrInvalidConfig`。

**claim 模式。** 取值经与用户名、租户名称同一套规范化（NFKC、转小写、`^[a-z0-9][a-z0-9-]{2,62}$`）后作为用户名。断言没有该声明、取值规范化为空或不合法、落在保留用户名清单内、已被另一个账户作为用户名持有，或已是名册上任一租户的名称（含业务组织与已删除账户的个人租户墓碑），都拒绝登录：依次为 `ErrJITUsernameMissing`、`ErrJITUsernameInvalid`、`ErrJITUsernameTaken`，对外一律 401 `login-failed`，成因进日志。前三类与账户已被占用的那一类都发生在任何写入之前；名称冲突只在账户事务写入租户行时判定，事务回滚后不留下任何行。无论哪一种，账户、绑定、成员关系与个人租户都不存在；claim 模式不向用户索取输入，当事人无法自行纠正，错误文案指向联系管理员。

**user-confirm 模式。** 首次登录停在登录引擎的待建号步骤，流程记录里只有开户所需的事实，没有任何账户行。当事人提交的用户名经同一套规范化与保留字校验通过后才开户。用户名此后不可删除、不可更换（[ADR-authn-username-permanent](../../../adr/adr-authn-username-permanent.md)）。

**开户是一个事务。** 两种模式取得合法用户名之后，账户、用户名标识、个人租户、（提供方，主体）外部绑定与该提供方所属租户的成员关系在账户模块的同一事务里写入，一同提交、一同回滚（[ADR-authn-external-binding](../../../adr/adr-authn-external-binding.md)，写法见 [design-authn-account](design-authn-account.md#首登开户)）。任一写入失败或进程在提交之前崩溃，这些行一行也不留下，所选用户名不被占用。

**存量行。** 迁移前写入的即时开通提供方没有策略。这类行在登录时以 `ErrJITUsernameStrategy` 拒绝，不建账户；管理员补全策略后才能使用。平台不设派生名称或空用户名回退。

### 进程内缓存

| 缓存 | 键 | 有效期 | 失效 |
|---|---|---|---|
| OIDC 的 `*oidc.Provider` 与 `*oauth2.Config` | （提供方标识，`version`） | `authn.sso.provider-cache-ttl` | `version` 变化即不同键；收到 `authn.idp.changed` 丢弃该提供方的条目 |
| SAML 的 `ServiceProvider` | （提供方标识，`version`） | `authn.sso.provider-cache-ttl` | 同上 |

`oidc.NewProvider` 每次都发一次发现请求且库不缓存，所以缓存是必须的。构造失败只让这一个提供方答 503，不影响其他提供方，也不终止启动。缓存是进程内的、每个副本各一份，租户很多时内存随之增长。

### 状态一览

一条域声明的状态由 `verified_at` 与 `released_at` 推出，取值是封闭集；提供方行另有两条轴，都不是域声明的子状态：`status` 分停用与启用，`authn_idps.released_at` 分未释放与已释放；已释放的提供方不受理域的声明与验证，`Put` 也不更新它。下表说明域声明每个取值的运行含义。

| 状态 | 一句话含义 | 当前动作（本模块） | 直觉画面 |
|---|---|---|---|
| 未验证 | `verified_at` 与 `released_at` 都为空，只是一个占位声明 | 不把它列入发现结果，允许同一域有多条并存的声明 | 门上贴了一张没盖章的认领条 |
| 已验证 | `verified_at` 非空、`released_at` 为空，域归这个提供方 | 按它回答发现，并用全局唯一索引保证一个域只有一个主人 | 认领条盖了章，别人再贴也不算 |
| 已释放 | `released_at` 非空，所属租户已删除 | 不列入发现，不占唯一索引，清扫不删，行留到合规删除 | 认领条作废归档，门让给后来者 |

## 核心算法与流程

### 走查

一条邮箱域声明从写下到复验撤回的持久状态。初始状态是 `authn_idp_domains` 里没有这个域。

| 步骤 | 事件 | 持久状态 |
|---|---|---|
| 1 | `ClaimDomain` | 新增一行 `(domain, idp_id)`，`verify_token` 为随机值，`verified_at` 为空，`created_at` 写入；同一域的其他未验证声明可以并存。 |
| 2 | 租户管理员把 `speed-authn=<token>` 写进 `_speed-authn.<域>` 的 TXT 记录后调 `VerifyDomain` | 解析命中即把该行 `verified_at` 置为当前时刻；已验证的域受全局唯一索引约束，另一个提供方并发验证同一个域会得到 `ErrDomainClaimed`。 |
| 3 | 域名易主，`ReverifyDomains` 的查询解析成功而没有匹配记录（解析器答该名字或它的 TXT 数据不存在也算） | 只把 `verified_at` 置空，行保留，`created_at` 不变。 |
| 4 | 清扫协程 | 该行 `verified_at` 为空且 `created_at` 早于 7 天，被删除，域释放给别的提供方。 |

复验撤回验证时固定了一条边界：撤回不改 `created_at`，所以撤回后的声明在下一轮清扫即被回收，不会长期占着未验证声明。

### 提供方行的写入

`Put` 在一个事务里完成，走模型路径（加密列的序列化器只对模型字段起作用），顺序如下：

1. 校验：`name` 长度；`protocol` 在封闭集内；`provisioning` 显式给出；更新时 `Tenant` 与已存相同；`username_strategy` 与 `username_claim` 按“即时开通的用户名”一节给出的组合校验；`config` 按上一节的结构逐项校验，OIDC 以外的协议带非空 `secret` 一律拒绝；失败即 `ErrInvalidConfig`，点名不合法之处。
2. 写入，`version` 创建时为 1、更新时加一；`secret` 为 `nil` 时不动 `client_secret`；更新只写 `released_at` 为空的行，没有写到行即返回 `ErrProviderNotFound`。
3. 提交之后发布 `authn.idp.changed`，使各副本的协议模块丢弃缓存；`change` 取：新建为 `created`，启用态由 0 变为 1 为 `enabled`、由 1 变为 0 为 `disabled`，其余更新为 `updated`（值集是封闭集，见 [design-authn-events](design-authn-events.md)）；发布失败只记 `Warn`，从不令写入失败（事件是提示，不是权威）。

`allow_idp_initiated` 或 `allow_sha1` 为真的行，`Put` 每次写入时为其中每个为真的开关各写一行 `Warn`，启动诊断不涉及提供方行；管理面应答里的警告归 [design-authn-admin](design-authn-admin.md)。

### 域所有权与发现

**域的规范化。** 邮箱的域取小写 ASCII 的 punycode（[REF-rfc3492](../../../references.md)）形式，规范化规则与标识的规范化同一套（[design-authn-account](design-authn-account.md)）；含非 ASCII 字符而无法规范化的域，发现请求以 400 `bad-request` 拒绝。无法规范化的域，`ClaimDomain` 以 `ErrInvalidArgument` 拒绝（管理面 400 `bad-request`），`VerifyDomain` 与 `RemoveDomain` 按没有这条声明处置。

**声明与验证。** `ClaimDomain` 写一行未验证声明，生成随机 `verify_token`，由租户管理员写进 `_speed-authn.<域>` 的 TXT 记录，内容为 `speed-authn=<token>`。`VerifyDomain` 经 `net.Resolver.LookupTXT` 查该记录，超时 5 秒，命中则置 `verified_at`；解析成功而没有一条记录持有该令牌即 `ErrDomainVerificationFailed`，解析器答该名字或它的 TXT 数据不存在也算解析成功，查询本身失败（超时、服务端错误）是 `ErrUnavailable`。解析器缺省是系统解析器，配置 `authn.sso.dns-resolver` 时改为该地址上的解析器；记录的内容与比对不随之改变。验证不要求 DNSSEC，解析器被投毒时验证可被骗过，写进非保证；验证失败不改状态。

**已释放的提供方不受理声明与验证。** `ClaimDomain` 读到的提供方已释放，即返回 `ErrProviderNotFound`；`VerifyDomain` 读声明时，已释放的提供方的声明按没有这条声明应答（`ErrDomainClaimNotFound`）；两者都不写任何行。这两次读取只决定应答，与组织删除交错的调用由写入语句自己的条件挡住：`ClaimDomain` 写声明的语句与 `VerifyDomain` 置 `verified_at` 的语句都带所属提供方的 `released_at` 为空这一条件；`ClaimDomain` 的语句遇到这个提供方对同一个域已有的声明时，还带这条声明的 `released_at` 为空这一条件。一次调用在组织删除提交之前读过、在提交之后才写，这条语句不写任何行，应答同上。删除的事务提交之前就执行的写入语句怎样处置，见“并发与事务边界”。

**已验证且未释放的域全局唯一**，由 `authn_idp_domains_verified` 唯一索引保证，所以并发地为同一个域验证两个提供方，败者得到 `ErrDomainClaimed`。未验证的声明可以并存，抢注占不了名额，久未验证的声明由清扫回收。

**复验。** 已验证的域不做周期性复验：域名易主后旧认领继续有效，直到管理者移除或重验失败。`ReverifyDomains` 是重验的入口，对该提供方已验证且未释放的域重查 TXT；解析成功而没有匹配记录的域撤回验证，解析器答该名字或它的 TXT 数据不存在也算解析成功；解析本身失败（超时、服务端错误）的域状态不变，调用以错误返回。它默认不自动运行，由宿主按需调度，或经管理面的 `reverify-domains` 路由触发，避免 `authn` 在后台无界地发 DNS 请求。

**发现。** `POST B/sso/discover {email}`（Open）取邮箱的域，在 `authn_idp_domains` 里只查已验证、未释放、且所属提供方已启用的行。应答再排除协议的登录方式在本次运行没有交付、或已被 `authn.login.disabled-methods` 在运行期关闭的提供方；交付了哪些协议，模块在 Init 阶段经 `ResolveAll[LoginMethod]` 得知。`Discover` 接口本身不按协议过滤，因为域归属判定也用它。运行期开关每次发现请求读一次，读在查询之前、不按提供方逐个读，读到的关闭集合与交付集合一起在内存里过滤，所以改值立即生效；开关读失败时发现答 503 `unavailable`，与域是否匹配无关，不回退成全部列出。邮箱的本地部分不被查询，所以不泄露账户存在性。应答恒为 `{"providers":[{id, name, protocol}]}`，无匹配时为空数组，匹配与否的应答结构与耗时一致。发现只返回“有哪些入口”，不决定登录。

### SAML：SP 元数据与发起

**是否交付由 `authn.sso.saml.enabled` 决定，缺省关闭。** 提供方是运行期的行，注册表为空不表示部署不要 SAML 登录，所以判据只能来自显式开关。关闭时方法、元数据路由与 `SSOMetadataRefresher` 都不交付，登录发现里不出现 `saml`；开启后 SP 密钥与证书文件在 `Prepare` 里读取并校验，不合法即启动失败。增删提供方不改变这项开关。

**SP 元数据** `GET B/sso/saml/:provider/metadata`（Open）由 `authn.sso.saml` 挂载：

- `entityID` 即该元数据地址（`public-url + B/sso/saml/<id>/metadata`），每个提供方独立，IdP 一侧因此是不同的 SP。
- ACS 为 `public-url + B/callback/<id>`，HTTP-POST 绑定。投到 ACS 的表单经转投页同源转交续接路由 `B/callback/<id>/resume` 处理，IdP 一侧只登记 ACS。
- `WantAssertionsSigned="true"`；`AuthnRequestsSigned` 取 `sign_requests`。
- 有 SP 证书时写入当前与下一张（`sp-cert-file`、`sp-next-cert-file`）：轮换时先把新证书放进 `sp-next-cert-file` 发布到元数据，IdP 一侧更新后换位。
- 全部由配置的 `public-url` 派生，不从 `Host` 或 `X-Forwarded-*` 推。

gosaml2 没有元数据解析辅助函数，`authn.sso.saml` 用标准库 `encoding/xml` 解进 `gosaml2/types.EntityDescriptor`，供 `Refresh` 使用。

**发起** `POST B/flows {method:"saml", input:{provider:"<id>"}}`。`Begin` 要求提供方行存在、已启用、协议为 `saml`，构造 AuthnRequest（库的 `BuildAuthURL`），把请求标识与 `RelayState`（16 字节随机数的十六进制）与提供方标识存入 `method_state`，返回 `StepRedirect`；流程 cookie 由引擎设立。

### SAML：断言消费

续接路由 `POST B/callback/:provider/resume` 收到的表单是 IdP 投到 ACS 的那一份，经转投页原样转交，带 `SAMLResponse` 与 `RelayState`；两条路由的体上限都是 512 KiB。**方法不能直接调用 gosaml2 的 `RetrieveAssertionInfo`**：它只用第一条断言、不查 `InResponseTo`、对空的颁发者与目的地跳过校验。校验按下表自上而下的顺序进行，顺序是契约；每一项在失败时都拒绝，对外统一为 `login-failed`，成因只进日志与指标 `authn.sso.assertions`，审计动作 `authn.sso.reject` 记同一取值。“指标取值”是失败落入的 `outcome`，取自 `authn.sso.assertions` 的闭集。

| 校验项 | 判据 | 来源与理由 | 指标取值 |
|---|---|---|---|
| 流程与提供方 | 流程绑定匹配；流程存在、处于 `processing`（引擎已在调用本方法前置好）、方法为 `saml`；引擎在分发之前已核对路径里的提供方标识等于记录里的 `provider`（`Begin` 时由 `input.provider` 写定）；SP 发起时要 `RelayState` 与 `Begin` 存入 `method_state` 的那个相等，IdP 发起路径没有 `Begin`，不比对 | 登录 CSRF 的防线；提供方取自流程而非表单 | `other` |
| SP 的构造 | 提供方行已启用；构造 SP 时 `IdentityProviderIssuer`、`AssertionConsumerServiceURL`、`AudienceURI` 均非空；`MaximumDecompressedBodySize` 取 1 MiB、`MaximumXMLTokens` 取 50000；`SkipSignatureValidation` 为假 | gosaml2 对 `IdentityProviderIssuer` 为空时跳过颁发者比较、对 `Destination` 为空时跳过比较 | `other` |
| SHA-1 预检 | 调用库验签之前，扫描解码后的 XML 里全部 `Algorithm` 属性，出现 `rsa-sha1`、`ecdsa-sha1`、`#sha1` 即拒绝，除非该提供方 `allow_sha1` 为真；以误拒为代价 | goxmldsig 的 `ValidationContext` 只有 `CertificateStore`、`IdAttribute`、`Clock` 字段，没有拒绝算法的开关，验签接口接受 SHA-1 | `signature` |
| 单次解析并验签 | `ValidateEncodedResponse` 得到验过签的 `types.Response`，不对同一字节做第二次解析；要求响应或断言至少一个 `SignatureValidated` | 签名包装类攻击的根源是被验的元素与被用的元素不是同一个；gosaml2 用验过签返回的元素解码 | `signature` |
| 目的地 | `Response.Destination` 非空且等于 ACS 地址 | 库只在非空时比较 | `destination` |
| 请求标识 | `Response.InResponseTo` 与每个断言的 `SubjectConfirmationData.InResponseTo` 等于流程记录里的请求标识；IdP 发起（两者都空）仅当该提供方 `allow_idp_initiated` 为真 | 库对 `InResponseTo` 完全不检查 | `in-response-to` |
| 断言个数 | `len(Response.Assertions) == 1` 且没有残留的 `EncryptedAssertions` | `RetrieveAssertionInfo` 只用第一条，多断言是 CVE-2022-41912（[REF-cve-2022-41912](../../../references.md)）（crewjam/saml，[REF-crewjam-saml](../../../references.md)）一类的途径 | `other` |
| 断言条件 | `VerifyAssertionConditions` 的 `WarningInfo` 里 `InvalidTime` 或 `NotInAudience` 任一为真即拒；`ProxyRestriction` 非空即拒；`Conditions` 里至少一个 `AudienceRestriction` 且含本 SP 的 `entityID` | 库不报错只置位，没有受众限制的断言库放行；时间条件取严格判定、不设容差，`SubjectConfirmationData.NotOnOrAfter` 同样严格 | 时间不符为 `time`，其余为 `audience` |
| 颁发者与确认 | 断言的 `Issuer` 等于 `idp_entity_id`；`Status` 为 Success；`SubjectConfirmation` 方法为 bearer；`Recipient` 等于 ACS 地址；`IssueInstant` 不早于当前减 `authn.sso.assertion-max-age`（只比较过去方向，未来方向由“断言条件”对 `NotBefore` 的严格判定承担）；`NotOnOrAfter` 距 `IssueInstant` 不超过 10 分钟 | 对库的复核；限制断言可被重放的窗口 | 颁发者与状态不符为 `issuer`，接收者不符为 `destination`，时刻不符为 `time`，其余为 `other` |
| 断言标识去重 | `INSERT INTO authn_saml_assertions (idp_id, assertion_id, not_on_or_after, seen_at)`，撞唯一约束（`gorm.ErrDuplicatedKey`，[REF-gorm](../../../references.md)）即重放，返回 `ErrAssertionReplay`；`not_on_or_after` 取断言与 `SubjectConfirmationData` 里较小的那个 | 库不做；用 db 而不是 kv，因为 kv 丢键则重放窗口重开 | `replay` |
| 主体与属性的提取 | 见下文 | | `other` |

**可达域。** 第 4 步的 `ValidateEncodedResponse` 内部会先调用库的 `sp.Validate`，它在本方法第 5 步起的逐项校验之前就拒绝若干情形：`Destination` 与 ACS 不符、`Issuer` 为空或不符、`Status` 非 Success、`SubjectConfirmation` 非 bearer、`Recipient` 与 ACS 不符、`SubjectConfirmationData.NotOnOrAfter` 已过期。这些被库先拦下的情形计入第 4 步的 `signature`，而不是表里给目的地、颁发者与时间各行的 `destination`、`issuer`、`time`。所以那几行的取值只在库跳过该比较（如 `Destination`、`Issuer` 为空）或本方法在库之外另行判断时才真正产出；库返回成功而本方法补充拒绝的每一项仍按表里的取值计数。

**时间条件不设容差。** 库的时间比较没有容差字段，另造一个带容差的版本会绕过库已做的校验，所以部署要求各副本与 IdP 时间同步（[design-authn-failure](design-authn-failure.md)）；没有 `authn.sso.clock-skew` 设置。

**一次性。** 引擎在调用 `Answer` 之前已把记录交换成 `processing`，并发的第二个 POST 败于那一步；处理完引擎置 `done`，被拒置 `failed`。方法自己不写流程记录。断言标识去重是纵深：即便引擎的一次性被绕过，同一断言也不能第二次通过。

**主体与属性的提取。** 校验全部通过之后：

- 主体取 `NameID`（格式为 `persistent` 或 `unspecified`）或 `subject_attribute` 指定的属性；`transient` 与邮箱格式的 `NameID` 不作主体。
- 属性按 `claims` 取，值与条数设界。
- 邮箱“已验证”的含义是：其域在该提供方所属租户的已验证域之内。SAML 本身没有这个概念，由 `authn_idp_domains` 判定。
- `trust_idp_mfa` 为真，且 `AuthnContextClassRef` 在 `mfa_acr_values` 里时，置 `Proof.IDPAsserted`，否则不置；等级由 `MFA.Assurance` 合成。
- 交出 `Proof`：`External` 的 `Provider` 为 `saml:<提供方标识>`、`Subject` 为主体、`Tenant` 为提供方所属租户、`Attributes` 为带 `idp.` 前缀的映射结果；`Methods` 为 `MethodSAML`；`Provider` 为提供方标识。

NameID 里夹带 XML 注释会被截断是一类已知的 SAML 攻击，gosaml2 对它的处理未经核实，见“假设与守住它们的测试”。

### SAML：IdP 发起登录

`allow_idp_initiated` 为真时，转投之后的 `POST B/callback/:provider/resume` 可以没有绑定，即没有流程 cookie，或流程 cookie 指向的流程接不了这次回跳（记录不存在、读不出或绑定不符，流程已离开 `first`，或属于另一提供方）：引擎当场新建一条 `purpose=login`、`delivery=session` 的流程记录并置 `processing`（[design-authn-login](design-authn-login.md)），方法随后按“断言消费”校验，其中“请求标识”一项要求 `InResponseTo` 为空。断言消费要先取提供方行（构造 SP、取 `idp_certs` 与 `issuer`），这条路径没有 `Begin`，提供方标识只来自回跳路径，所以引擎把提供方标识经 `FlowState.Provider` 交给方法：它在新建流程时把该标识写进记录，也写进交给方法的流程状态（[design-authn-login](design-authn-login.md)）。没有流程就没有可比对的绑定，所以这一路径防不了登录 CSRF（攻击者把自己的断言投给受害者的浏览器）；能做的是：断言必须新鲜（`IssueInstant` 在 2 分钟内）、标识唯一、受众与接收者精确、已签名。SP 发起的应答带着非空的 `InResponseTo`，只能经绑定分支被接受，带着陈旧流程 cookie 的浏览器接受的应答与不带 cookie 的浏览器相同。该路径没有可比对的绑定，登录 CSRF 防线不成立，所以该开关缺省关闭，开启时在管理应答里作为警告，写入该行时写一行 `Warn`。

### 企业 OIDC

通用事务（`state`、PKCE、`nonce`、授权码交换、ID 令牌校验，[REF-rfc7636](../../../references.md)）写在 [design-authn-login](design-authn-login.md) 的“社交登录与企业 OIDC 的共同事务”一节，本节只写企业 IdP 特有的部分：

- 每个提供方一份缓存的 `*oidc.Provider` 与 `*oauth2.Config`，见“进程内缓存”；`client_secret` 由 `SSOProviders.Secret` 取。
- 是否交付由 `authn.sso.oidc.enabled` 决定，缺省关闭。提供方是运行期的行，注册表为空不表示部署不要企业登录，所以判据只能来自显式开关；开启后网关公开地址与出口项照常校验，不合法即启动失败。增删提供方不改变这项开关。
- 回调地址 `public-url + B/callback/<提供方标识>`；每个提供方的路径不同，把 A 的回跳投给 B 因路径不同而不可能。
- `iss` 必须逐字等于 `config.issuer`；`aud` 含 `client_id`；多受众时 `azp` 等于 `client_id`；`nonce`、`state`、PKCE 都发都校验；`sub` 非空。
- 不调 userinfo，只取 ID 令牌里的声明。企业 OIDC 与 SAML 一样按域判定邮箱：企业提供方的账户解析不据 `email_verified` 判定，地址的可信来源见 [design-authn-account](design-authn-account.md) 的 A5。
- `trust_idp_mfa` 为真时，断言的 `acr` 落在 `mfa_acr_values` 才置 `Proof.IDPAsserted`，`amr` 不参与比对；`auth_time` 只在加强认证里核对新鲜度。
- `Proof` 的 `External.Provider` 为 `oidc:<提供方标识>`，`Methods` 为 `MethodOIDC`。
- 所有出站调用经 `oidc.ClientContext(ctx, client)` 注入受限客户端，`oidc.NewProvider` 的 `ctx` 也要带它：go-oidc 未注入时用无超时的 `http.DefaultClient`，未经注入的出站调用本身是缺陷。
- 指标 `authn.sso.assertions` 的 `outcome` 按自做判定归类：`iss` 不符记 `issuer`；验签、`aud`、`exp` 的拒绝因库把这些错误压成同一个字符串，改按 ID 令牌自身未验证的声明归类（只决定指标标签，不决定放行）；`nonce`、`state`、`sub`、`code` 的问题记 `other`；多受众而 `azp` 不符记 `audience`。用户在提供方处取消（回跳带 `error`）既不是断言也不是不可用，不记 `outcome`。
- 方法持有 `Accounts` 以满足装配契约，但不从它读任何东西：账户解析（开户与关联）是登录引擎的活（[design-authn-account](design-authn-account.md)）。

Google 与企业 OIDC 走同一条代码路径，差别在配置来源与启用判据：Google 的客户端标识与密钥来自配置项，两项都空时自行关闭；企业 IdP 的提供方来自表，方法由 `authn.sso.oidc.enabled` 显式开关决定是否交付（缺省关），因为运行期的注册表为空不表示部署不要企业登录。

### 受限出站客户端

`pkg/internal/egress` 提供的 `http.Client` 用于全部由租户输入决定 URL 的出站请求，下表是它的规则：

| 项 | 做法 |
|---|---|
| 目的地址 | `net.Dialer.Control` 在**实际连接的地址**上判，每次连接尝试都判，所以 DNS 重绑定与多记录无从绕过。白名单思路：只放行 `netip.Addr.IsGlobalUnicast()` 为真、且不落在下列特殊用途段的地址，IPv6 地址另须落在已分配给全球单播的 `2000::/3` 内；IPv4 映射的 IPv6 先还原再判；NAT64（[REF-rfc6052](../../../references.md)）的 `64:ff9b::/96` 与 6to4（[REF-rfc3056](../../../references.md)）的 `2002::/16` 抽出内嵌的 IPv4 再按 IPv4 判（IPv6-only 网络里经 DNS64 合成的真实公网地址因此仍可达，[REF-rfc6147](../../../references.md)）；Teredo（[REF-rfc4380](../../../references.md)）的 `2001::/32` 与 `64:ff9b:1::/48` 一律拒绝 |
| 方案与重定向 | 只许 `https`，其他方案在建立连接之前失败；不跟随重定向，3xx 应答原样返回，发现文档不应重定向。不跟随是包的缺省，包另有只跟随同源重定向的选项 `RedirectSameOrigin`，authn 的客户端不用它 |
| 超时与大小 | 总期限取 `authn.sso.egress-timeout`，每次调用用 `context` 的期限，调用方必须带期限：不带期限的调用只受握手超时与对端约束。名称解析与每次连接尝试随调用的期限与取消而结束，每次尝试分得剩余期限的均分份额，第一个不可达的地址耗不尽后面的地址要用的时间；连接按地址逐个尝试，不做并行回退。响应体上限 1 MiB，超出的读失败，不静默截断；1 MiB 是包的缺省，选项 `MaxBodyBytes` 可改，authn 的客户端不改；响应头上限 64 KiB |
| TLS 与代理 | 信任根缺省是系统根证书；配置 `authn.sso.oidc-ca-file`、`authn.login.google.root-ca-file`、`authn.login.github.root-ca-file`、`authn.authorize.root-ca-file` 或 `authn.workload.root-ca-file` 时，文件里的证书追加到系统根证书，不替换系统根。从不关闭校验，TLS 1.2 为下限；`Proxy` 置空：经代理时 `Control` 看到的是代理地址，目的地判断失效，所以不支持经出站代理访问 IdP |
| 额外信任根 | `authn.sso.oidc-ca-file`（仅主配置源，缺省空）给企业 OIDC 的出站客户端追加根证书；`authn.login.google.root-ca-file` 与 `authn.login.github.root-ca-file`（缺省空）给对应社交方法的出站客户端追加根证书；`authn.authorize.root-ca-file` 与 `authn.workload.root-ca-file`（仅主配置源，缺省空）给客户端元数据文档与工作负载签发方的出站客户端追加根证书。空值都只用系统根证书；文件读不到或没有证书时启动失败，不回退到系统根证书 |
| 观测 | 追踪头由调用方在客户端的 `Transport` 外自行套 `observability.Transport` 注入，`pkg/internal/egress` 不提供这层包装；`authn.sso.oidc` 与 `authn.sso.saml` 的客户端在 `observability.Transport` 之内再套 `log.Transport`，每次出站请求写一条记录（方法、主机、不含 query 的路径、对端状态、`outcome`、耗时，无应答时带底层成因），不记 query、请求头与正文；微信（[REF-wechat-website-login](../../../references.md)、[REF-wechat-oa-web-auth](../../../references.md)）客户端同样套这两层，它 query 里的 `secret` 与授权码不进记录 |
| 开发开关 | `authn.sso.allow-private-egress`（仅主配置源，缺省假）放开回环；`authn.login.google` 与 `authn.login.github` 的 `allow-loopback`（缺省假）同样只放开回环地址；`authn.authorize.allow-loopback` 与 `authn.workload.allow-loopback`（仅主配置源，缺省假）也只放开回环地址；包另有选项 `AllowPrivate`，只供凭据的提供方使用，authn 的配置项不接它，范围见 `pkg/internal/egress/AGENTS.md` |

**每次出站调用都留下一条记录。** `authn.sso.oidc` 与 `authn.sso.saml` 建客户端时把 `log.Transport` 套在 `observability.Transport` 之内：发现文档、密钥集、令牌与 SAML 元数据的每一次请求，成功与失败各写一条记录，经操作上下文里的 logger 写出，上下文没有 logger 时落在 `Default()` 的引导链上。记录包含方法、主机、不含 query 的路径、对端状态、`outcome` 与耗时，无应答时记 `url.Error` 之下的底层成因；授权码、令牌、`state`、断言与正文都不进记录。

**特殊用途段**（封闭集，取自 IANA 特殊用途地址登记表，与登记表的一致是假设，见“假设与守住它们的测试”，[REF-iana-ipv4-special-registry](../../../references.md)、[REF-iana-ipv6-special-registry](../../../references.md)）：

- IPv4：`0.0.0.0/8`、`10.0.0.0/8`、`100.64.0.0/10`、`127.0.0.0/8`、`169.254.0.0/16`、`172.16.0.0/12`、`192.0.0.0/24`、`192.0.2.0/24`、`192.88.99.0/24`、`192.168.0.0/16`、`198.18.0.0/15`、`198.51.100.0/24`、`203.0.113.0/24`、`224.0.0.0/4`、`240.0.0.0/4`。
- IPv6：`::/128`、`::1/128`、`100::/64`、`2001::/23`、`2001:2::/48`、`2001:db8::/32`、`3fff::/20`、`fc00::/7`、`fe80::/10`、`ff00::/8`。`2001::/23` 是登记表里整块不可全局到达的 IETF 协议分配段，含 Teredo 与基准测试段，其中登记为可全局到达的任播与覆盖网前缀没有 IdP 在那里，随整块拒绝；`3fff::/20` 是文档段（RFC 9637，[REF-rfc9637](../../../references.md)）。`2000::/3` 之外的整块（`::/128`、`::1/128`、`100::/64`、`fc00::/7`、`fe80::/10`、`ff00::/8`）同时被 `2000::/3` 的要求拒绝，仍照登记表列出；登记表里的 `100:0:0:1::/64`（RFC 9780，[REF-rfc9780](../../../references.md)）与 `5f00::/16`（RFC 9602，[REF-rfc9602](../../../references.md)）也在 `2000::/3` 之外，只由这条要求拒绝，不在表里；`2001::/32`（Teredo）与 `64:ff9b:1::/48` 在查表之前即被拒绝。IPv4 的 `192.0.0.0/24` 里登记为可全局到达的 `192.0.0.9`、`192.0.0.10` 随父块一起拒绝，是保守的读法。

表与 IANA 的 IPv4 与 IPv6 特殊用途地址登记表逐条核对，一致的版本是 2026-10-11 取得的那一份，含 RFC 9637、RFC 9780、RFC 9602 的新增项；表按登记表的整块列，登记表新增整块时表随之增补。`pkg/internal/egress` 不保留登记表的副本，向量测试是每一整块核对过什么的记录；复核的时机见 [design-authn-threats](design-authn-threats.md)。

只靠 `IsGlobalUnicast()` 不够：它对 `64:ff9b::a9fe:a9fe`（内嵌 `169.254.169.254`）、`2002:a9fe:a9fe::1`、Teredo 地址、`198.18.0.1`、`240.0.0.1`、`192.0.0.1`、`100.64.0.1` 都返回真，所以只拒私网、回环与链路本地不足以挡住服务端请求伪造。负向测试向量覆盖这些写法，以及十六进制、八进制与十进制写法的 IPv4 字面量。

该客户端是标准库加一张地址表，不桥接现成的出站防护库；地址表是自写的安全部件，守住它的测试见“假设与守住它们的测试”。

### 租户强制 SSO 的承接

租户级强制 SSO 只在请求期由 `tenant.admission` 执行（[design-tenant-admission](../tenant/design-tenant-admission.md)）：租户设置 `require-sso` 为真时，要求该租户内请求所用会话是经**这个租户**的某个提供方登录的。该要求只约束建立时刻不早于 `require-sso` 起算时刻的会话：开启要求之前建立的会话在自身到期或被撤销之前继续可用，开启要求不使其失效；此后的每一次登录受约束。判据是会话上的提供方标识（`Identity.Provider()`），再经 `SSOProviders.Tenant` 核对其租户；不看 `Methods`，因为加强认证会把方式集换成新那次事件的方式集，而提供方标识不随之丢失。不满足则 `401 insufficient_user_authentication`（[REF-rfc9470](../../../references.md)），`acr_values` 取 `sso`。

账户全局，强制只作用于该租户内的请求，账户仍可用口令登录并访问别的租户。`authn_memberships.sso_exempt` 为真的成员可以不经 SSO，该开关的设置、审计与残余风险归 [design-authn-account](design-authn-account.md) 与 [design-authn-admin](design-authn-admin.md)。`authn.sso` 在 `Start` 里若 `core.Registry.Participating("tenant.admission")` 为假，写一行 `Warn`：租户级强制 SSO 无人执行。

### 会话期限

SSO 不做单点登出：IdP 一侧的登出与停用都不终止 speed 的会话。上界由会话自己的期限给出：凡 `Provider` 非空的会话，不论种类（含 `delivery=token` 的会话及其刷新令牌），绝对期限取该种会话的缺省与 `authn.session.sso-absolute-timeout` 中的较小者，由会话创建统一计算（[design-authn-session](design-authn-session.md)）。所以员工在 IdP 被停用后，其访问令牌与刷新令牌至多再存活该设置给出的期限。

### 清扫与启动检查

`authn.sso` 是 `authn_idp_domains` 与 `authn_saml_assertions` 的持有者，下表是它清扫的全部表（封闭集合）；它在 `Start` 起有界协程，每个副本都跑，条件删除互不冲突；一轮以一批至多 1000 行为单位（各方言通用的子查询加 `LIMIT` 写法）连续删到不足一批为止；`Stop` 以自带的 5 秒为界等它退出。

| 表 | 删什么 | 周期 |
|---|---|---|
| `authn_idp_domains`（未验证的声明） | `verified_at` 与 `released_at` 都为空，且 `created_at` 早于 7 天 | 1 小时 |
| `authn_saml_assertions` | `not_on_or_after < now` | 10 分钟 |

`Start` 的检查（封闭集合），任一失败即终止启动：

- 表存在性探测，探测不到以 `ErrNotMigrated` 失败，点名施加迁移的命令；
- 加密列的写读往返（事务内回滚），`db` 缺根密钥以 `ErrNoEncryptionKey` 失败，因为缺根密钥不是 db 的启动失败，到第一条触及加密列的语句才失败。

## 错误与失败语义

### 哨兵

下表是本功能产生、或其交出的事实所触发的哨兵（封闭集合）；全部哨兵的判据与状态码在 [design-authn-failure](design-authn-failure.md)。

| 哨兵 | 产生处 | 含义 | 对外 |
|---|---|---|---|
| `ErrInvalidConfig` | `Put`、构造 | `config` 格式不合法、含未知键、`provisioning` 缺失、用户名策略与声明的组合不完整、更新时 `Tenant` 与已存的不同、`sign_requests` 为真而没有 SP 密钥 | 管理面 400，点名不合法之处；启动期启动失败 |
| `ErrInvalidArgument` | `ClaimDomain` | 声明的域无法规范化 | 管理面 400 `bad-request` |
| `ErrDomainClaimed` | `ClaimDomain`、`VerifyDomain` | 该域已被另一个提供方验证过 | 409 |
| `ErrDomainClaimNotFound` | `VerifyDomain` | 提供方对该域没有声明，含已释放的提供方或声明与无法规范化的域 | 管理面裸 404（不带问题码），不记 `Error` |
| `ErrDomainVerificationFailed` | `VerifyDomain` | `_speed-authn.<域>` 的查询解析成功而没有一条记录持有 `speed-authn=<token>`；解析器答该名字或它的 TXT 数据不存在也算解析成功 | 409 `domain-verification-failed`，不记 `Error` |
| `ErrAssertionReplay` | SAML 断言消费 | 断言标识已见过 | 登录失败，统一 `login-failed`；记 `Warn` 与指标 |
| `ErrProviderNotFound` | `Get`、`Secret`、`Tenant`、`Put`（更新路径）、`Delete`、`ClaimDomain` | 点名的提供方行不存在；对 `Put` 的更新路径与 `ClaimDomain` 还包括提供方已释放 | 管理面裸 404（不带问题码） |
| `ErrNotProvisioned` | 引擎的账户解析，取自本模块交出的提供方 | `preprovisioned` 的提供方没有预置账户 | 401 `login-failed`，成因进日志 |
| `ErrDomainMismatch` | 引擎的账户解析 | 断言邮箱的域不属于该提供方所属租户的已验证域 | 401 `login-failed`，成因进日志 |
| `ErrJITUsernameMissing` | 引擎的账户解析，读本模块交出的策略与声明 | claim 模式下断言没有配置的声明，或邮箱没有本地部分 | 401 `login-failed`，成因进日志 |
| `ErrJITUsernameInvalid` | 引擎的账户解析 | claim 值规范化后不是合法用户名，或是保留用户名 | 401 `login-failed`，成因进日志 |
| `ErrJITUsernameTaken` | 引擎的账户解析 | claim 值已被另一个账户作为用户名持有 | 401 `login-failed`，成因进日志 |
| `ErrJITUsernameStrategy` | 引擎的账户解析 | 即时开通的提供方没有策略，或策略取值本构建不认识 | 401 `login-failed`，成因进日志 |
| `ErrUnavailable` | 构造提供方、发现与 JWKS 取回、元数据刷新、域验证的 TXT 查询、db | IdP 不可用，TXT 查询失败（超时、服务端错误），或 db 不可用 | 503；对外不区分是哪个依赖 |
| `ErrNoEncryptionKey` | `Start` | `db` 没有根密钥 | 启动失败 |
| `ErrNotMigrated` | `Start` | 探测不到自己的表 | 启动失败，点名施加迁移的命令 |

提供方已停用（含已删除组织的提供方）、提供方行不存在（`Get` 返回 `ErrProviderNotFound`）、提供方的协议与路径不符，三种成因作同一处置，对外不作区分，也不按 IdP 不可用处置：SAML 与企业 OIDC 的 `Begin` 与 `Answer` 都交 `StepRefused`，引擎在发起与回调路径上都答 401 `login-failed`，不答 503，也不按故障记 `Warn`。读提供方行本身失败（`Get` 返回 `ErrProviderNotFound` 之外的错误，例如存储不可用）仍是暂时不可用：方法交 `StepUnavailable`，引擎在发起与回调路径上都答 503 `unavailable`，SAML 与企业 OIDC 都按故障记 `Warn`；暂时的故障不变成登录失败。IdP 发起的回跳由引擎先读提供方行并核对它已启用：行不存在或已停用答 `flow-invalid`，读提供方行本身失败同样答 503 `unavailable`，两种情形都不调用方法（[design-authn-login](design-authn-login.md)）。在管理面路径上，提供方行不存在按行不存在应答。SAML 断言与 OIDC ID 令牌的每一项校验失败，对外都是 `login-failed`，成因只进日志、指标与审计。

### 失败方向

- **依赖不可用时拒绝。** db 不可用时发现、域验证、断言去重与提供方读取都返回 `ErrUnavailable`，不放行；断言去重写不进去就不放行断言。
- **IdP 不可用时只拒这一个提供方。** OIDC 的发现、JWKS 或令牌端点不可达，其他提供方不受影响。回跳阶段不可达，该提供方的登录答 503，流程作废，用户重新开始（授权码已用，见 [design-authn-login](design-authn-login.md) 的迁移表）；开始阶段（`Begin` 的发现失败）答 503，流程仍处 `first`。
- **元数据刷新失败时保留旧配置。** 解析或校验失败保留旧的 `idp_certs`、`idp_sso_url`、`idp_entity_id`，记 `Warn`，返回错误。这是有界的放宽：被 IdP 撤销的旧证书继续被接受，直到管理员更新；放宽的上界是“管理员触发刷新或手工更新”，不自动刷新。
- **证书轮换没有跟上时拒绝。** IdP 换了证书而管理员没有更新，该提供方的登录全部失败。
- **缺省拒绝。** IdP 发起登录缺省关；`provisioning` 无默认值；即时开通必须显式给出用户名策略，取不到合法用户名就不建户；JIT 从不并入现有账户；未验证的域不参与发现；声明地址的域不属于该提供方所属租户时拒绝；SHA-1 签名缺省拒绝；`transient` 的 `NameID` 一律拒绝。
- **出站拒绝非公网地址。** 受限出站客户端拒绝的连接（目的地不是公网地址、方案不是 `https`、响应体超出上限，各有一个哨兵，见 [design-authn-failure](design-authn-failure.md)）按 IdP 不可用处理：该提供方的登录答 503，成因只进日志。

### 幂等

`Put` 每次调用使 `version` 加一，不是幂等的。`ClaimDomain` 对已被另一个提供方验证的域返回 `ErrDomainClaimed`，不改变状态。`ReverifyDomains` 与清扫幂等。SAML 断言至多通过一次：引擎的 `processing` 交换与 `authn_saml_assertions` 的唯一约束各自独立地拦住重复。

### 非保证

下列是不保证的事项，列表是封闭集，各项的代价与取舍见 [ADR-authn-sso](../../../adr/adr-authn-sso.md)（与组织删除交错的几项见 [ADR-tenant-deletion](../../../adr/adr-tenant-deletion.md)），威胁与对应的缓解见 [design-authn-threats](design-authn-threats.md)：

- **IdP 一侧停用不立即生效。** 员工在 IdP 被停用后，其会话要到空闲或绝对期限才失效；`sso-absolute-timeout` 给出上限，只是缓解，不是消除。
- **IdP 发起登录无法防登录 CSRF。** 开启后攻击者可把自己的断言投给受害者的浏览器；缓解只有断言新鲜度、标识唯一、受众与接收者精确、已签名。
- **租户的 IdP 管理员对自己租户新建的账户有登录控制权。** 这是企业 SSO 的信任边界；IdP 声明的多因素只在该提供方所属租户内算数。
- **域所有权转手后有窗口。** 旧认领继续有效，直到管理者移除或重验失败；DNS TXT 验证不要求 DNSSEC，解析器被投毒时验证可被骗过。
- **配置的解析器与额外信任根把校验交给部署。** `authn.sso.dns-resolver` 让域所有权证明采信该解析器的 TXT 答案，`authn.sso.oidc-ca-file` 让企业 OIDC 出站客户端采信文件里的根证书；恶意解析器或自签根证书等价于部署自己击败了它的校验，信任属于部署，不属于平台。两者的缺省都是系统解析器与系统根证书，所以两项都不配置的部署行为不变（[ADR-authn-sso-trust-root](../../../adr/adr-authn-sso-trust-root.md)）。
- **证书轮换靠管理员。** 手工更新或触发元数据刷新；刷新失败期间旧证书继续被接受。
- **时间条件不设容差。** 副本与 IdP 的时钟偏差超过几秒就会零星拒掉合法断言，部署必须保证时间同步。
- **整个部署共用一组 SP 密钥对。** 租户的 IdP 要登记统一 `public-url` 下的 ACS 与 `redirect_uri`；不支持按租户子域名的回调，不支持经出站代理访问 IdP。
- **补充校验的每一项都是 speed 自写的安全部件。** 漏一项就是静默放行，所以每一项都要有负向测试；库的新缺陷在发现到升级之间有窗口，版本固定，升级走专门变更。
- **受限出站客户端是自写的安全部件。** 特殊用途段表与登记表的一致要靠核对与测试；连接按地址逐个尝试，不做并行回退，多地址主机的首个地址不可达时多花一份期限；每个提供方在进程内缓存一份库实例，租户很多时内存随之增长。
- **SHA-1 预检可能误拒。** 预检扫描 XML 文本，保守的判断会拒掉不含 SHA-1 签名的少数文档，靠测试向量守住边界。
- **组织删除与未完成的企业登录交错时，可能留下一条成员关系。** 一次登录在删除提交之前读到启用的提供方，在提交之后即时开通，会在已删除的租户里写下一条成员关系；请求侧对已删除的租户答 404，这条成员关系进不了那个租户，与该租户的其余数据一起留到合规删除。
- **组织删除与管理员新建提供方交错时，可能留下一个未释放的提供方。** 一次 `Put` 新建请求在删除提交之前通过了请求侧的检查，写入却落在删除的事务写释放标记之后，写下的提供方行不带释放标记，可以是启用的。它属于已删除的租户，请求侧对已删除的租户答 404，该租户的管理面路由再也够不到它，它与该租户的其余数据一起留到合规删除。
- **发现的耗时只能证否，不能证真。** 应答结构与耗时的差别由统一路径压到最小，对照不出差别不构成证明。

### 假设与守住它们的测试

以下行为未经运行核实。依赖它们的断言写作假设，对应的测试失败即视为该断言的前提不成立：

- **goxmldsig 没有别的途径拒绝 SHA-1 签名。** 测试：用 SHA-1 签名的样本做负向测试，预检必须拒绝。若库提供按算法拒绝的开关，预检与库的开关择一保留，不并存。
- **gosaml2 的 `ValidateEncodedResponse` 返回验过签的响应，且不要求对同一字节再解析。** 测试：对固定版本 v0.12.0 的签名与返回类型做编译期断言，并以单元测试断言验过签的响应可直接用于后续校验；断言失败即“单次解析并验签”的前提不成立。
- **gosaml2 对 NameID 中夹带 XML 注释的截断攻击已有防护。** 测试：构造含注释的 NameID，断言取得的主体不被截断。
- **gosaml2 的 `SPKeyStore` 不同时接受两把解密密钥。** 测试：用旧钥加密的断言，在 `SPKeyStore` 只交出新钥时必须解密失败而被拒绝。该测试失败即说明库已支持双钥，SP 证书的轮换步骤可以简化；在假设成立期间，SP 证书的轮换要在 IdP 元数据刷新的重叠期内完成。
- **特殊用途地址段的清单与 IANA 登记表一致。** 测试：向量测试对登记表的每一整块断言边缘地址的判定，覆盖 NAT64、6to4、Teredo 的嵌入写法，以及十六进制、八进制与十进制写法的 IPv4 字面量。包内没有登记表的机器可读副本，所以这条断言守住的是核对那一天的状态，随登记表的更新而漂移，复核的时机见 [design-authn-threats](design-authn-threats.md)。
- **审计的语句级明细不带加密列的值。** 测试：写入 `client_secret` 之后，审计行里不得出现任何秘密字节。
- **时区无关。** 假设 `not_on_or_after` 与 `verified_at` 等时间列在非 UTC 的 `time.Time` 写入下比较结果仍正确。SQLite 夹具在 `TZ=America/New_York` 下断言清扫与重放判定的条件。

## 并发与事务边界

- **提供方行与域声明的写走模型路径。** 加密列的序列化器只对模型字段起作用；写入在本模块自己的事务里，对账户事务不可见。例外只有组织删除的释放：它在 `tenant.ownership` 经 `TenantSSOReleaser` 交来的事务里写，与墓碑一同提交或回滚。本模块只写自己的表。
- **断言标识去重是单语句插入。** 并发提交同一个断言，只有一条插入成功，败者撞唯一约束得到 `ErrAssertionReplay`；这条插入在其余校验通过之后、主体提取之前执行。
- **域的全局唯一由唯一索引裁决。** `VerifyDomain` 的并发败者得到 `ErrDomainClaimed`，不靠应用层的先读后写。
- **已释放的提供方由写入语句自己的条件拒绝。** `ClaimDomain`、`VerifyDomain` 的写入语句与 `Put` 的更新语句都带提供方的 `released_at` 为空这一条件，不靠应用层的先读后写，组织删除提交之后执行的这些语句不写任何行。这些语句若在删除的事务提交之前执行，PostgreSQL 上，`ClaimDomain` 写声明的语句对提供方行加共享锁，该行已被删除的事务写过时，它等事务结束，再按提交后的行判定；`VerifyDomain` 与 `Put` 要写的行已被删除的事务改过时，同样等它结束再判定。语句先于删除的事务写到这一行时，删除的事务等它提交，随后的更新照样释放它写下的声明、停用它启用的提供方。SQLite 只容一个写者，删除的事务从开启起就占着写锁（默认以 `IMMEDIATE` 开启），之后执行的这些语句都等它结束。所以组织删除提交之后，删除的事务写释放标记时已经提交的提供方都已释放，没有未释放的声明，也不会经 `Put` 的更新再被启用；与删除交错的新建不在此列，见“非保证”。
- **多副本。** 本模块的表在 db，所有副本共享；协议模块的缓存在进程内，每个副本各一份，靠 `version`、有效期与 `authn.idp.changed` 失效；事件不保证次序与次数，订阅处理函数幂等，只做丢弃本地缓存。清扫每个副本都跑。
- **时钟。** 所有时间经 `internal/clock` 取、一律 UTC，作为参数绑定的时间同样；SAML 的时间条件取严格判定，依赖各副本与 IdP 的时间同步。
- **协程的生命周期。** 清扫协程在 `Start` 起，`Stop` 以自带的 5 秒为界等它退出；对 db、DNS 与 IdP 的每个调用都带请求上下文并受预算约束，登录方式的单次调用另受引擎的 `call-budget` 约束。
- **方法的 panic 由引擎 `recover`。** 按该方法故障收口 503，记 `Error` 与调用栈。

## 扩展点

- **`SSOMetadataRefresher` 是并立功能。** 某一协议的元数据刷新由交付它的模块提供，使用方 `ResolveAll` 后按 `Protocol` 分派；由 `authn.sso.saml` 交付，`authn.sso.oidc` 不交付。
- **协议集不是扩展点。** `authn_idps.protocol` 的 `CHECK` 约束、`config` 的校验与 `Protocol` 的取值是封闭集，增加协议是修改契约与迁移集。
- **单点登出、每租户的 SP 密钥、按租户子域名的回调、后台自动刷新不是扩展点。** 它们在 ADR 中被否决，要引入须先有新的决策记录。

## 实现状态

`pkg/authn/sso` 交付提供方登记 `SSOProviders` 与它的迁移、域所有权与校验、发现与清扫；`pkg/authn/sso/saml` 交付 SAML 的 `LoginMethod`、SP 元数据路由与 `SSOMetadataRefresher`；`pkg/authn/sso/oidc` 交付企业 OIDC 的 `LoginMethod` 与提供方缓存。受限出站客户端 `pkg/internal/egress`，以及 `pkg/go.mod` 里的 gosaml2、goxmldsig、go-oidc 与 x/oauth2，俱在。

| 能力 | 状态 | 代码 |
|---|---|---|
| 根包接口：`SSOProvider`、`SSOProviders`、`SSOMetadataRefresher` 与对应哨兵、`authn.idp.changed` 事件类型 | 已实现 | `pkg/authn/sso.go` `SSOProviders`、`SSOMetadataRefresher`；`pkg/authn/internal/model/sso.go` `SSOProvider`；`pkg/authn/errors.go` `ErrDomainClaimed`、`ErrAssertionReplay`；`pkg/authn/events.go` `EventIDPChanged`、`IDPChanged` |
| `authn.sso` 提供方登记：`Put`、`Get`、`List`、`Secret`、`Tenant`、`Delete`、`config` 校验、`version` | 已实现 | `pkg/authn/sso/providers.go` `Get`、`Secret`、`List`、`Tenant`、`Put`、`Delete`、`checkPutShape`；`pkg/authn/sso/register.go` `readIDP`、`readSecret`、`insertIDP`、`saveIDP`；`pkg/authn/sso/config_validate.go` `validateConfig` |
| `authn_idps`、`authn_idp_domains`、`authn_saml_assertions` 迁移集 | 已实现 | `pkg/authn/sso/migrations/{postgres,sqlite}/0001_authn_idps.sql` |
| 域所有权：`ClaimDomain`、`VerifyDomain`、`RemoveDomain`、`ReverifyDomains` | 已实现 | `pkg/authn/sso/providers.go` `ClaimDomain`、`VerifyDomain`、`RemoveDomain`、`ReverifyDomains`、`normalizeDomain`、`txtName` |
| 域请求的应答：`VerifyDomain` 没有声明返回 `ErrDomainClaimNotFound`，解析成功而无匹配记录返回 `ErrDomainVerificationFailed`；`ClaimDomain` 以 `ErrInvalidArgument` 拒绝无法规范化的域，`RemoveDomain` 对它返回 nil；`VerifyDomain` 与 `ReverifyDomains` 把解析器答该名字或它的 TXT 数据不存在当作解析成功而无匹配记录 | 已实现 | `pkg/authn/sso/providers.go` `VerifyDomain`、`ClaimDomain`、`RemoveDomain`、`ReverifyDomains`、`noRecords`；`pkg/authn/sso/domain_answers_test.go` `TestVerifyDomainAnswersNoClaimForAMalformedDomainWithoutALookup`、`TestClaimDomainRefusesAMalformedDomainAsInvalidArgument`、`TestRemoveDomainIgnoresAMalformedDomain`、`TestReverifyWithdrawsADomainTheResolverNoLongerFinds` |
| 提供方的释放标记：`authn_idps.released_at`，`ClaimDomain`、`VerifyDomain` 不为已释放的提供方写入，`Put` 不更新已释放的提供方 | 已实现 | `pkg/authn/sso/migrations/{postgres,sqlite}/0003_authn_idp_domains_released.sql`；`pkg/authn/sso/release.go` `ReleaseTenantSSOTx`；`pkg/authn/sso/register.go` `claimDomain`、`markVerified`、`saveIDP`；`pkg/authn/sso/providers.go` `ClaimDomain`、`VerifyDomain`、`Put` |
| 域声明的读取接口：`Domains`、`DomainsMany` 与 `SSOProviderDomain` | 已实现 | `pkg/authn/ids.go` `SSOProviderDomain`；`pkg/authn/sso/providers.go` `Domains`、`DomainsMany`；`pkg/authn/admin/sso.go` `domainClaims`、`providerViewOf` |
| 域所有权证明的解析器来源：`authn.sso.dns-resolver` | 已实现 | `pkg/authn/sso/config.go` `moduleConfig`、`validateResolverAddress`；`pkg/authn/sso/module.go` `resolverLookup`、`lookupTXT` |
| 企业 OIDC 出站客户端的额外信任根：`authn.sso.oidc-ca-file` | 已实现 | `pkg/authn/sso/oidc/config.go` `trustRoots`；`pkg/authn/sso/oidc/oidc.go` `newProduct` |
| 发现：`Discover` 与 `POST B/sso/discover`，含按运行期开关过滤 | 已实现 | `pkg/authn/sso/providers.go` `Discover`；`pkg/authn/sso/routes.go` `handleDiscover`、`mountRoutes`；`pkg/authn/sso/module.go` `(*product).wire` 的 `optional` 取用、`deliveredProtocols`；`pkg/authn/login.go` `LoginMethodSwitch` |
| 组织删除时的释放：`provisioning.TenantSSOReleaser`、`released_at` 列与它的迁移、唯一索引只约束未释放的已验证声明 | 已实现 | `pkg/authn/provisioning/provisioning.go` `TenantSSOReleaser`；`pkg/authn/sso/release.go` `ReleaseTenantSSOTx`；`pkg/authn/sso/module.go` `Module`；`pkg/authn/sso/migrations/{postgres,sqlite}/0003_authn_idp_domains_released.sql` |
| 发现、声明、验证、复验与清扫避开已释放的声明 | 已实现 | `pkg/authn/sso/register.go` `discover`、`domainVerifiedElsewhere`、`verifiedDomains`、`markVerified`、`withdrawVerification`、`removeStaleClaims` |
| 清扫：未验证的域声明与过期的断言标识 | 已实现 | `pkg/authn/sso/sweep.go` `startSweep`、`sweepClaims`、`sweepAssertions`；`pkg/authn/sso/register.go` `removeStaleClaims`、`removeExpiredAssertions` |
| `Start` 的表存在性探测与加密列探针 | 已实现 | `pkg/authn/sso/start.go` `start`；`pkg/authn/sso/register.go` `probe`、`roundTrip` |
| 租户准入层缺席时的 `Warn` | 已实现 | `pkg/authn/sso/start.go` `start`（`reg.Participating(admissionModule)`） |
| `pkg/internal/egress` 受限出站客户端与特殊用途地址表 | 已实现 | `pkg/internal/egress/egress.go` `New`、`Options`；`pkg/internal/egress/address.go` `Permitted` |
| `authn.sso.saml`：SP 元数据路由与 SP 构造 | 已实现 | `pkg/authn/sso/saml/metadata.go` `mountMetadata`、`serveMetadata`、`metadataEntity`；`pkg/authn/sso/saml/sp.go` `buildServiceProvider`、`spCache` |
| `authn.sso.saml`：`LoginMethod` 的发起与断言消费（SHA-1 预检、单次解析验签、逐项补充校验、断言标识去重、主体与属性提取） | 已实现 | `pkg/authn/sso/saml/method.go` `Begin`、`Answer`、`serviceProvider`；`pkg/authn/sso/saml/assertion.go` `consume`、`checkResponseTo`、`checkConditions`、`checkConfirmation`、`extract`；`pkg/authn/sso/saml/sha1.go` `usesSHA1` |
| `authn.sso.saml`：IdP 发起登录的方法侧校验 | 已实现 | `pkg/authn/sso/saml/assertion.go` `consume`、`checkResponseTo`（`idpInitiatedMaxAge` 与提供方的 `AllowIDPInitiated`） |
| 断言标识去重的写入接口：登记的 `RememberAssertion` 与方法侧的构造期断言 | 已实现 | `pkg/authn/sso/assertions.go` `RememberAssertion`；`pkg/authn/sso/saml/assertion.go` `assertionLog`、`consume`；`pkg/authn/sso/saml/saml.go` `newProduct` |
| 提供方行不存在的哨兵 `ErrProviderNotFound` | 已实现 | `pkg/authn/errors.go` `ErrProviderNotFound`；`pkg/authn/sso/providers.go` |
| `authn.sso.saml`：`SSOMetadataRefresher.Refresh` 与元数据解析 | 已实现 | `pkg/authn/sso/saml/refresh.go` `Protocol`、`Refresh`、`fetchMetadata`、`mergeMetadata`；`pkg/authn/sso/saml/metadata.go` `parseIDPMetadata` |
| `authn.sso.oidc`：`LoginMethod` 与提供方缓存 | 已实现 | `pkg/authn/sso/oidc/method.go` `Begin`、`Answer`、`exchange`；`pkg/authn/sso/oidc/cache.go` `providerCache` `get`、`drop` |
| `authn.sso.saml`：已停用、行不存在、协议与路径不符的提供方在发起路径与 SP 发起的回跳上答 `login-failed`，读提供方行失败答 503 | 已实现 | `pkg/authn/sso/saml/method.go` `Begin`、`Answer`；`pkg/authn/sso/saml/reject.go` `reject`、`stepUnavailable` |
| `authn.sso.saml`：读提供方行失败时按故障记 `Warn` | 已实现 | `pkg/authn/sso/saml/method.go` `Begin`、`Answer`；`pkg/authn/sso/saml/metadata.go` `serveMetadata`；`pkg/authn/sso/saml/reject.go` `warnProviderRead`；`method_test.go` `TestBeginLogsAProviderReadError`、`TestAnswerLogsAProviderReadError`；`metadata_test.go` `TestTheMetadataRouteLogsTheRegisterFailure` |
| `authn.sso.oidc`：已停用、行不存在、协议与路径不符的提供方在发起与回调路径上答 `login-failed`，不按不可用处置 | 已实现 | `pkg/authn/sso/oidc/method.go` `Begin`、`Answer`、`reject`；`method_test.go` `TestBeginRefusesAnUnusableProvider`、`TestAnswerRefusesAnUnusableProvider`、`TestAnUnreadableProviderIsAnOutage`；`review_test.go` `TestProtocolMismatchIsRefused` |
| 企业登录方式的启用开关：`authn.sso.saml.enabled`、`authn.sso.oidc.enabled` | 已实现 | `pkg/authn/sso/saml/saml.go` `prepare`；`pkg/authn/sso/saml/config.go` `readEnabled`；`pkg/authn/sso/oidc/oidc.go` `prepare`；`pkg/authn/sso/oidc/config.go` `readEnabled` |
| `authn.idp.changed` 的发布与缓存失效订阅 | 已实现 | `pkg/authn/sso/providers.go` `publishChange`、`events.go`；`pkg/authn/sso/oidc/subscribe.go` `subscribe`、`onIDPChanged`；`pkg/authn/sso/saml/events.go` `subscribe`、`onIDPChanged`、`spCache.flush` |
| 指标 `authn.sso.assertions` 与审计动作 `authn.sso.reject` 的写入点 | 已实现 | `pkg/authn/sso/saml/reject.go` `newMeters`、`actionSSOReject`；`pkg/authn/sso/oidc/metrics.go` `assertionsName`；`pkg/authn/sso/oidc/method.go` `reject`、`logRefusal`、`actionReject` |
| goxmldsig 版本下限与依赖的 `pkg/go.mod` 条目 | 已实现 | `pkg/go.mod`（gosaml2、goxmldsig、go-oidc、x/oauth2）；`pkg/authn/deps_test.go` `TestEachBridgeLibraryIsConfinedToItsLeaf`、`TestTheMultiLeafBridgesAreConfinedToTheirLeaves`（import 封边） |
| operation 声明与对外契约片段生成：`openapi/sso.json` | 已实现 | `pkg/authn/sso/operations.go`；`pkg/authn/sso/openapi_generated_test.go`；片段 `pkg/authn/sso/openapi/sso.json` |
| `authn.sso.saml` 的 operation 声明与对外契约片段生成：`openapi/saml.json` | 已实现 | `pkg/authn/sso/saml/operations.go`；`pkg/authn/sso/saml/openapi_generated_test.go`；片段 `pkg/authn/sso/saml/openapi/saml.json` |
| 审计取值词汇的声明（`authn.sso` 声明 `authn.sso.reject` 与八个被拒类别并承载中英标题，类别都是 `failure`；`authn.sso.oidc` 与 `authn.sso.saml` 各自声明写出的类别，键相同、不带文案；结果 `issuer` 也由 `authn.workload` 以同一个键声明） | 已实现 | `pkg/authn/sso/module.go` `vocabulary` 与 `messages.go`；`pkg/authn/sso/oidc/oidc.go`；`pkg/authn/sso/saml/reject.go` `vocabulary` |
