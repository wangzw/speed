# credential

本[模块](../../../glossary.md)替[租户](../../../glossary.md)保管第三方凭据，并把它们交给平台里要用它们的各方。它拥有凭据的记录、谁在使用哪份凭据的记账、取值的续期与用户授权的取得，不拥有凭据的消费方式、第三方服务的访问控制与多个账号之间的轮转。平台的后端代码与其他模块经本模块直接取得取值；要把凭据送进一个执行环境的，经子模块 [credential.delivery](design-credential-delivery.md)，沙箱是它的一种载体；给租户管理员与成员用的管理路由由子模块 [credential.admin](design-credential-admin.md) 交付。读职责清单前应持有的一句话心智模型是：一份凭据有一个原件所在与一把锁，原件所在是数据库或一个由工具读写的目录，任何一方要刷新它都先拿锁、重读、必要时刷新、写回、放锁；谁要用一份凭据先登记为它的使用者，本模块按使用者记账、签发、续期与撤销，凭据变了就使它的使用者的变更序号加一。

第一遍的次序是职责、术语表、外部接口契约、核心数据结构与核心算法与流程：职责开头给出存放形态与决定形态的判据，外部接口契约给出凭据、取用与种类各有哪些动作，核心算法与流程开头的走查跟一份签发型凭据与一份目录型凭据各自的持久状态。依赖、错误与失败语义、并发与事务边界、扩展点属查阅用。竞态情形（续期与替换原件并发、多个副本同时续期、续期与释放并发、平台与工具同时刷新一个目录）是最后的自检项，与并发与事务边界一并核对。

## 职责

凭据属于租户：每一份凭据归一个租户，或归该租户里的一个用户，只在这个租户之内可见、可用。本能力在进程内经 `credential.Credentials`、`credential.Uses` 与 `credential.Authorizer` 使用；谁用哪份凭据是使用它的代码的判断，谁可以经接口管理凭据由 [credential.admin](design-credential-admin.md) 判定。

本模块不认识凭据的消费方式。它只认识**使用者**：一个要用凭据的一方，以“种类加标识”指明，种类由消费方式自己定。平台后端的一段代码、平台里的另一个模块、一个沙箱、主机上的一次运行，都是使用者。使用许可、每个使用者各自的取值、凭据变化的告知、不再使用时的撤销，都按使用者记账，对各种消费方式一样。

凭据交给使用者之后要面对的是：使用者长时间使用，拿到的取值会过期；工具自己刷新了凭据，别处的那一份随之作废。本模块以一条规则统一处理它们：**一份凭据有一个原件所在与一把锁，刷新只发生在原件所在，刷新者先拿锁、重读、确有必要才刷新、写回、放锁。** 原件放在哪里由一个判据决定：消费它的工具会不会自己刷新这份凭据。

- 不会。使用者拿到的只是不能刷新的取值，原件留在数据库里，锁是数据库行上的租约，刷新者只有本模块。这种凭据是取值型。
- 会。工具刷新之后的新值必须落在原件上，原件因此是一个由工具直接读写的目录，锁是工具自己的锁，刷新者是工具与本模块。这种凭据是目录型（[ADR-credential-directory-form](../../../adr/adr-credential-directory-form.md)）。

- **保管凭据。** 取值型凭据的秘密按具名字段加密落库；目录型凭据的目录由本模块在部署者配置的根之下建立，数据库里存它的快照。查询只交回不含秘密的描述。
- **为使用者记账并交出取值。** 使用者登记要用哪些凭据，本模块判断使用许可，记下每个使用者各自的取值，在它来取时交出此刻的取值（REQ-credential-071）。
- **在取值过期之前续上。** 剩余寿命低于使用者给定的比例时，本模块经续期器取得新的取值。
- **取得并续上用户的授权。** 本模块作 OAuth 客户端走授权码或设备码流程（[REF-rfc6749](../../../references.md)、[REF-rfc8628](../../../references.md)），得到的令牌链成为一份凭据，此后由本模块刷新。
- **维持目录型凭据。** 监听目录的变化并更新快照；目录闲置时，以及交给使用者之前令牌已不可用时，经种类刷新它（[ADR-credential-refresh-by-official-tool](../../../adr/adr-credential-refresh-by-official-tool.md)）。
- **在凭据变化时告知。** 凡是会改变一个使用者拿得到什么的变化，都使它的变更序号加一；原件被替换、续期到期未成、凭据失效、原件临期、凭据被收回、目录里的账号变了，另各发布一个事件。
- **在成员离开租户时清除他的凭据，在他被停用时停止使用。** 本模块交付成员关系与账户的生命周期钩子，订阅对应的事件，并定期核对（REQ-credential-010、REQ-credential-059、REQ-credential-067）。
- **不为已停用与已删除的租户续期、刷新或签发。** 它们只有一个入口，入口先经名册进入租户，进不去即不做（REQ-credential-011）；它的行与目录留在原处，账户被删除时它的个人租户除外。

### 非职责

- **不决定凭据怎样被消费。** 把取值写成文件、放进环境变量、交给助手程序、把目录挂进执行环境，是 [credential.delivery](design-credential-delivery.md) 与各使用者自己的事。
- **不保证使用者之外的代码读不到凭据。** 取值交出之后在使用者手里；送进执行环境的凭据，那里的任何进程都读得到（[ADR-credential-plaintext-delivery](../../../adr/adr-credential-plaintext-delivery.md)）。
- **不代理对第三方服务的请求。**
- **不向进程之外交出秘密。** 取值只经进程内的接口交出，没有交出秘密的 HTTP 路由。
- **不处理静态凭据的过期。** 没有续期器的凭据到期之后照旧交出，也不发布临期事件。
- **不保留原件的旧版本，不转移归属。** 替换之后旧的原件即被覆盖；一份凭据换主人须重新登记或重新授权。
- **不保管一次性秘密。**
- **不做多账号轮转。** 余量的探测与选号不在本模块之内；本模块只允许使用者把一个别名改指另一份凭据。
- **不运行交互式登录，不收取工具写在本模块目录之外的登录。**
- **不在主机之间搬迁目录型凭据。** 目录型凭据属于目录所在的那台主机。
- **不接管主机上已有的工具配置目录。** 用户在主机上自己登录、由工具或别的程序自行刷新的目录不登记为凭据，由业务模块直接挂进执行环境：本模块对目录型凭据做的建立、刷新、快照、重建与清空，对它不是不需要就是不能做。
- **不做终端用户授权判定，不挂 HTTP 路由，不导出 MCP 工具。** `Credentials` 与 `Authorizer` 的各方法不判断调用者的权限。
- **不向凭据的主人发通知。** 本模块只发布事件；把失效与临期告知主人由 [credential.admin](design-credential-admin.md) 经通知模块完成。
- **不清除已删除租户的行与目录，不撤销它在第三方那里的令牌。** 账户被删除时它的个人租户除外，见“租户与成员”。物理删除归合规处理（[ADR-tenant-deletion](../../../adr/adr-tenant-deletion.md)）。
- **不为调用方发起的动作写审计行。** 那些动作由发起它的一方留痕；本模块只为自己在后台发起的动作写（见“后台动作的审计”）。签名是例外：每一次使用私钥都由本模块留痕，见“签名型凭据”。

## 术语表

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 凭据 | credential | 本文档与 `pkg/credential` | 本模块保管的一份第三方登录材料，归属于一个租户或该租户里的一个用户。会刷新的凭据，单位是一次授权得到的那一串令牌；同一个账号授权多次得到多份互不影响的凭据。 |
| 种类 | kind | 本文档与 `pkg/credential` | 一种凭据的处理办法，决定它是取值型、目录型还是签名型、登记时要给哪些字段、交给使用者的有哪些字段，以及怎样续期。 |
| 取值型 | value form | 本文档与 `pkg/credential` | 原件是数据库里一组具名字段的凭据。 |
| 目录型 | directory form | 本文档与 `pkg/credential` | 原件是一个目录的凭据，目录由消费它的工具直接读写。 |
| 签名型 | signing form | 本文档与 `pkg/credential` | 原件是一把或一组私钥的凭据。使用者只能列出公钥、请求签名，拿不到私钥。 |
| 取值 | value | 本文档与 `pkg/credential` | 取值型凭据此刻可以交给使用者的一组具名字段。没有续期器时它就是原件；有续期器时它由续期器从原件得出，带签发与到期时刻。 |
| 续期器 | renewer | 本文档与 `pkg/credential` | 取值型种类的一部分：从原件得出一份新的取值。 |
| 使用者 | holder | 本文档与 `pkg/credential` | 要用凭据的一方，以种类与标识指明。种类由消费方式自己定，本模块不解释。 |
| 取用 | use | 本文档与 `pkg/credential` | 一个使用者以一个别名使用一份凭据的记录。 |
| 闲置 | idle | 本文档与 `pkg/credential` | 一个取用最近一次被要求取值的时刻距今超过了它的使用者登记时给的期限。闲置的取用不在后台续期。 |
| 变更序号 | sequence | 本文档与 `pkg/credential` | 使用者行上的一个只增的序号，凡是会改变这个使用者拿得到什么的写入都使它加一。 |

## 外部接口契约

### 交付的功能

凭据的管理：

```go
type Credentials interface {
    Create(ctx context.Context, s Spec) (Credential, error)
    Replace(ctx context.Context, id string, fields map[string][]byte) (Credential, error)
    Update(ctx context.Context, id string, p Patch) (Credential, error)
    Disable(ctx context.Context, id string) error
    Enable(ctx context.Context, id string) error
    Get(ctx context.Context, id string) (Credential, error)
    List(ctx context.Context, q ListQuery) ([]Credential, error)
    Holders(ctx context.Context, id string) ([]Holder, error) // 正在使用它的各使用者
    Delete(ctx context.Context, id string, o DeleteOptions) error
    Kinds(ctx context.Context) ([]KindInfo, error)
}

type Spec struct {
    ID          string            // 可省；给出时须是本租户里没有被引用的标识
    Name        string
    Description string
    CreatedBy   string            // 登记它的账户，可以为空
    Owner       Owner             // User 为空表示租户级
    Kind        string
    Fields      map[string][]byte // 取值型与签名型的原件；目录型不带
    Unattended  bool              // 用户级凭据可否在本人不在场时使用
}

type Owner struct {
    User string
}

type Patch struct { // 为 nil 的项不变
    Name        *string
    Description *string
    Unattended  *bool
}

type DeleteOptions struct {
    Force bool // 有使用者在用时仍然删除
}

type ListQuery struct {
    Owner *Owner // 为 nil 即不限归属
    Kind  string // 空即不限
}

type Credential struct {
    ID          string
    Name        string
    Description string
    Owner       Owner
    Kind        string
    Form        Form   // FormValue、FormDirectory、FormSigning
    Provider    string // 授权得到的凭据所用的提供方，其余为空
    Version     int64
    State       State  // StateEmpty、StateValid、StateInvalid
    Unattended  bool

    Account       string      // 种类读得出时非空
    ExpiresAt     *time.Time  // 原件的截止时刻：过了它，续期与刷新都延长不了；读不出时为 nil
    CreatedBy     string
    CreatedAt     time.Time
    UpdatedAt     time.Time
    RenewedAt     *time.Time  // 最近一次续期或刷新成功的时刻
    LastError     string      // 最近一次续期或刷新失败的归类原因，成功之后清空
    InvalidReason string      // State 为 StateInvalid 时的归类原因
    Unavailable   Unavailable // 非空表示此刻不可交出
}

type Unavailable string

const (
    UnavailableDisabled            Unavailable = "disabled"             // 被 Disable 停用
    UnavailableAccountDisabled     Unavailable = "account-disabled"     // 所归的账户被停用
    UnavailableMembershipSuspended Unavailable = "membership-suspended" // 所归的用户在这个租户里的成员关系被暂停
    UnavailableKindMissing         Unavailable = "kind-missing"         // 种类不在启用的模块里
    UnavailableProviderMissing     Unavailable = "provider-missing"     // 提供方不在配置里
)

type KindInfo struct {
    Name     string
    Form     Form
    Auth     bool     // 为真的种类只能经 Authorizer 建立
    FreeForm bool     // 为真时登记的字段任意，使用者拿到的就是登记的各字段
    Inputs   []string // FreeForm 为假时登记要给的字段
    OptionalInputs []string // 登记时可以另给的字段
    Outputs  []string // FreeForm 为假时取值里的字段
}
```

取用：

```go
type Uses interface {
    Preview(ctx context.Context, o HoldOptions, uses map[string]Use) (map[string]DirRef, error)
    Hold(ctx context.Context, h Holder, o HoldOptions, uses map[string]Use) error
    Value(ctx context.Context, h Holder, alias string) (Value, error)
    Refresh(ctx context.Context, h Holder) error
    Snapshot(ctx context.Context, h Holder) (Snapshot, error)
    Directory(ctx context.Context, h Holder, alias string) (DirRef, error)
    Release(ctx context.Context, h Holder) error
    Sequences(ctx context.Context, kind string, after Cursor, limit int) ([]HolderSequence, Cursor, error)
    Keys(ctx context.Context, h Holder, alias string) ([]PublicKey, error)
    Sign(ctx context.Context, h Holder, alias string, r SignRequest) ([]byte, error)
}

type PublicKey struct {
    Blob    []byte // SSH 线上格式的公钥
    Comment string
}

type SignRequest struct {
    Key     []byte // 用哪一把：公钥的线上格式
    Data    []byte // 待签的数据
    Flags   uint32 // SSH agent 协议的签名标志
    HostKey []byte // 发起方报告的服务器主机公钥，没有时为 nil；只进审计，未经验证
}

type HolderSequence struct {
    Tenant   string
    Holder   Holder
    Sequence int64
}

// Listener 由要立即跟上变化的消费方式交付；credential.manager 在 Init 里取用全部。
type Listener interface {
    HolderChanged(ctx context.Context, tenant string, h Holder)
}

type Holder struct {
    Kind string // 消费方式自己定的种类名
    ID   string // 该种类之内的标识，在一个租户之内唯一
}

type HoldOptions struct {
    OnBehalfOf string        // 发起这次调用的用户；空表示本人不在场
    User       *User         // 运行工具的身份；uses 里有目录型凭据时必填
    IdleAfter  time.Duration // 多久没有来取值即不再在后台续期；零取设置里的缺省值，NeverIdle 表示从不
}

const NeverIdle time.Duration = -1

type User struct {
    UID, GID int
}

type Use struct {
    Credential  string
    Params      map[string]string // 交给续期器，本模块不解释
    RenewBefore float64           // 剩余寿命低于这个比例时续期；零取设置里的缺省值
}

type Value struct {
    Fields    map[string][]byte
    Version   int64      // 所依据的凭据版本
    ExpiresAt *time.Time // 不到期时为 nil
}

type Snapshot struct {
    Sequence int64               // 读取那一刻的变更序号
    Uses     map[string]UseState // 别名 → 此刻的情形
}

type UseState struct {
    Outcome Outcome // OutcomeValue、OutcomeNone、OutcomeKeep、OutcomeDirectory、OutcomeSigner
    Value   Value   // Outcome 为 OutcomeValue 或 OutcomeKeep 时是现有的取值
    Reason  Reason  // 给不出取值、目录不可交出或不能签名时的原因，其余为空
}

type Reason string

const (
    ReasonPending             Reason = "pending"              // 凭据可用而还没有取值
    ReasonUpstream            Reason = "upstream"             // 续期失败而上一份取值已到期
    ReasonBadParams           Reason = "bad-params"           // 第三方拒绝这个取用的参数
    ReasonMissingField        Reason = "missing-field"        // 取值里没有所要的字段
    ReasonInvalid             Reason = "invalid"              // 凭据已失效
    ReasonDeleted             Reason = "deleted"              // 凭据已被删除
    ReasonDisabled            Reason = "disabled"
    ReasonAccountDisabled     Reason = "account-disabled"
    ReasonMembershipSuspended Reason = "membership-suspended"
    ReasonKindMissing         Reason = "kind-missing"
    ReasonProviderMissing     Reason = "provider-missing"
    ReasonTenantDisabled      Reason = "tenant-disabled"
)

type DirRef struct {
    Tenant     string
    Credential string
    Path       string // 目录在本进程文件系统上的位置
}
```

用户授权的取得：

```go
type Authorizer interface {
    Begin(ctx context.Context, r AuthRequest) (AuthSession, error)
    Complete(ctx context.Context, owner Owner, state, code string) (Credential, error)
    Poll(ctx context.Context, id string) (AuthSession, error)
    Session(ctx context.Context, id string) (AuthSession, error)
    Cancel(ctx context.Context, id string) error
    Providers(ctx context.Context) ([]string, error)
}

type AuthRequest struct {
    Provider    string   // 配置里声明的提供方
    Flow        Flow     // FlowCode、FlowDevice
    Name        string
    Description string
    CreatedBy   string
    Owner       Owner
    Scopes      []string
    Unattended  bool
    NewID       string   // 可省；新建的凭据取这个标识
    Credential  string   // 非空表示给这份凭据重新授权
}

type AuthSession struct {
    ID              string     // 不是秘密，可以出现在路径与日志里
    State           string     // 只在 Begin 的结果里非空；回调凭它找到会话
    Owner           Owner
    Flow            Flow
    Status          AuthStatus // AuthPending、AuthCompleted、AuthFailed
    Credential      string     // Status 为 AuthCompleted 时是得到的凭据
    URL             string     // 授权码流程：让用户打开的地址
    UserCode        string     // 设备码流程
    VerificationURL string     // 设备码流程
    Interval        time.Duration // 设备码流程：两次 Poll 之间至少隔这么久
    ExpiresAt       time.Time
    Reason          string        // Status 为 AuthFailed 时的归类原因
}
```

哨兵：

```go
var (
    ErrNotFound      error // 凭据、使用者、别名或授权会话不存在
    ErrInvalidUse    error // 取用的声明不合法
    ErrInvalidSpec   error // 凭据的声明或授权的请求不合法
    ErrNameTaken     error // 同一归属之内已有这个名字
    ErrIDTaken       error // 给定的 ID 仍被凭据、待回收行或取用行引用
    ErrUnknownKind   error // 种类不在启用的模块里
    ErrNotPermitted  error // 用户级凭据不允许这次使用
    ErrUnavailable   error // 此刻给不出取值：凭据不可交出、已失效而取值已到期，或正在删除
    ErrInUse         error // 还有使用者在用这份凭据
    ErrQuotaExceeded error // 凭据数已到上限
    ErrAccountChange error // 重新授权得到的是另一个账号，或账号读不出
    ErrUnsupported   error // 装配里没有这次调用所需的功能
    ErrPending       error // 设备码授权尚未完成，或会话正被另一次调用完成
    ErrAuthFailed    error // 这次授权已经失败
    ErrUpstream      error // 第三方服务不可达或暂时拒绝
    ErrAddressNotAllowed error // 提供方的地址是没有被允许的内网地址

    ErrUnknownKey    error // 这份签名型凭据里没有所要的那一把密钥
    // 由续期器交回
    ErrRejected  error // 第三方明确拒绝这份原件
    ErrBadParams error // 第三方明确拒绝这次的参数
)
```

各方法的行为：

- 全部方法在 `ctx` 的租户之内操作，凭据、使用者与取用对其他租户不可见（REQ-credential-007）；`ctx` 里没有租户答 `ErrNotFound`。
- `Create` 建一份凭据。取值型与签名型的种类要求 `Fields` 含种类声明的各输入字段，可以另带它声明的可选字段，状态为 `StateValid`；签名型的种类另经 `Signer.Check` 校验；目录型的种类不接受 `Fields`，本模块建出空目录，状态为 `StateEmpty`。授权专用的种类只能经 `Authorizer` 建立，在这里答 `ErrInvalidSpec`。`Name` 在同一归属之内唯一，重复答 `ErrNameTaken`；种类不在启用的模块里答 `ErrUnknownKind`；凭据数到了设置里的上限答 `ErrQuotaExceeded`（REQ-credential-065、REQ-credential-066）；`ID` 与一份现有的凭据相同、还在待回收表里、或取用表里还有指向它的行，答 `ErrIDTaken`（同时满足 `ErrInvalidSpec`，既有调用方照旧可用；要区分的调用方先判 `ErrIDTaken`，等持有者释放或另选标识）；`Owner.User` 不是这个租户的成员答 `ErrInvalidSpec`，装配里没有 `authn.Memberships` 时不查；目录型的种类而没有配置 `directory-root` 答 `ErrUnsupported`；其余不合法答 `ErrInvalidSpec`。
- `Replace` 以新的字段替换取值型或签名型凭据的原件，版本加一，状态回到 `StateValid`，随后按“原件变化之后”处理。没有续期器的种类没有可以撤销的取值，它的取用不进待撤销表：静态凭据被替换之后，旧的字段随凭据行的更新消失，使用者下一次取到的就是新的字段。它对目录型凭据与授权得到的凭据答 `ErrInvalidSpec`：授权得到的凭据只能重新授权。并发的两次 `Replace` 后到的生效。
- `Update` 改名字、说明与本人不在场的许可；名字重复答 `ErrNameTaken`。关掉本人不在场的许可不收回已有的取用，只影响此后的 `Hold`。
- `Disable` 停用一份凭据，`Enable` 恢复它，见“凭据的生命周期”。两者幂等。
- `Get` 与 `List` 交回的 `Credential` 不含秘密。
- `Holders` 交回正在使用这份凭据的各使用者（REQ-credential-051）。
- `Delete` 删除凭据。还有使用者在用而 `Force` 为假时答 `ErrInUse`（REQ-credential-056）。步骤与范围见“删除”。凭据已不存在答 `ErrNotFound`。
- `Kinds` 交回启用的模块声明的种类。
- `Preview` 不落下任何记录：照 `Hold` 的规则校验这组取用与使用许可，对其中的目录型凭据按“目录型凭据”刷新并交回目录的位置。要在使用者存在之前就知道目录位置的消费方式用它；`Preview` 之后、`Hold` 之前凭据被删除的，`Hold` 答 `ErrInvalidUse`。
- `Hold` 登记一个使用者要用的全部凭据，步骤见“登记取用”。它可以重复调用，每一次给出完整的集合；空集撤销它的全部取用而保留使用者行。
- `Value` 交回一个别名此刻的取值：没有取值、已到期或不足比例时先续期，见“续期”。给不出时答 `ErrUnavailable`，原因在包裹的错误里；第三方暂时不可达而没有未到期的取值答 `ErrUpstream`；第三方拒绝这个取用的参数答 `ErrBadParams`。它对目录型凭据答 `ErrInvalidUse`，对没有登记过的别名答 `ErrNotFound`。它从不交出已到期的取值。
- `Refresh` 对这个使用者的各别名里没有取值或不足比例的续期，不交回取值。个别别名失败不妨碍其余的，最后答第一处错误。
- `Snapshot` 不续期、不向第三方发请求，交回此刻的变更序号与各别名的情形，情形的判据见“各情形之下的行为”；已到期的取值一律不交出。它先读序号、再读各行：读到的情形不早于序号所对应的那一刻。
- `Directory` 交回一个别名所指的目录型凭据的目录，交回之前按“目录型凭据”刷新。凭据不可交出时答 `ErrUnavailable`；失效与空的凭据照常交回：失效的登录要交给工具才能重新登录。
- `Release` 在使用者不再存在时调用：撤销只为它签发的取值，删除它的使用者行与各取用行。没有这个使用者时返回 nil。
- `Sequences` 分页交回一个种类之下各使用者的租户、标识与变更序号，供消费方式自己的循环找出还没有跟上的使用者。它在 `tenant.CrossTenant(ctx)` 之下交回全部租户的，否则只交回 `ctx` 的租户的；次序是租户再标识，`after` 取上一页交回的游标。
- `Listener` 不是 `Uses` 的方法：一个使用者的变更序号加一并提交之后，做这次写入的那个进程调各 `Listener` 的 `HolderChanged`。它只是让跟上来得快：别的副本上的写入、进程在提交之后退出的，都不会调到，跟上的依据仍是 `Sequences`。`HolderChanged` 须立即返回，不做任何要等的事：它在 `Value`、`Hold` 这些调用的路径上被调到，实现只把这个使用者记进自己的队列，种类不归它管的使用者直接忽略。交给它的 `ctx` 不带调用方的取消。
- `Begin` 开始一次授权，交回要给用户的地址或设备码；提供方不在配置里答 `ErrInvalidSpec`，提供方的各地址解析出没有被允许的内网地址答 `ErrAddressNotAllowed`。`Complete` 以回调带回的 `state` 与 `code` 完成授权码流程：它先凭 `state` 找到会话，会话的归属不等于调用方给的 `owner` 即答 `ErrNotFound`，这一步在向提供方换取令牌之前，别人拿着 `state` 与自己的 `code` 来完成不了一次不是自己发起的授权。归属为租户的会话，`owner` 同为租户的调用都可以完成它：租户级凭据属于租户，不属于发起授权的那个人。`Poll` 向提供方问一次设备码流程是否完成：尚未完成答 `ErrPending`，离上一次不足 `Interval` 时不问提供方、同样答 `ErrPending`。`Complete` 与 `Poll` 成功即落一份状态为 `StateValid` 的凭据，把会话置为已完成；提供方交回的访问令牌连同它的签发与到期时刻一并落为这份凭据的取值，不必再签发一次。`Session` 只读会话，不问提供方。`Cancel` 删除一次未完成的授权。账号取自提供方的用户信息地址，读响应里的 `sub`，读不出时账号为空；用户在提供方页面上拒绝时，回调页以空的 `code` 调用 `Complete`，会话置为失败。
- `Complete` 与 `Poll` 在向提供方换取令牌之前，以条件更新在会话上写下本次调用的标记与期限；写不下即另一次调用正在完成它，后到的等它结束再读会话的结果，不再去换：回调页重复提交两次，`code` 只用一次。落凭据的事务以会话仍在、仍由本次占用为条件，条件不成立即丢弃刚换到的令牌。被占用的会话 `Cancel` 答 `ErrPending`。提供方拒绝、用户拒绝或设备码过期时会话置为失败。完成时名字已被占用、凭据数已到上限或账号不符的，会话同样置为失败；刚换到的令牌丢弃而不撤销：有的提供方撤销一枚令牌会把同一个账号的授权一并作废，连累已有的凭据。完成与失败的会话留到到期，供再次查询，失败的原因在 `AuthSession.Reason` 里；`Complete` 与 `Poll` 对已完成的会话交回同一份凭据，对已失败的会话答 `ErrAuthFailed`。
- `AuthRequest.Credential` 非空时结果写回那份凭据，版本加一，它的各取用不变。`Begin` 与完成各核对一次：那份凭据存在，归属等于 `Owner`，是经同一个提供方授权得到的，否则答 `ErrNotFound`。完成时两份账号都读得出且相同才写回；不同或任何一份读不出答 `ErrAccountChange`，原件不变（REQ-credential-035）。

### 直接取用

平台后端的代码与平台里的其他模块不经任何载体，直接以 `Uses` 取得取值：

```go
h := credential.Holder{Kind: "mail.smtp", ID: tenantID}
err := uses.Hold(ctx, h, credential.HoldOptions{}, map[string]credential.Use{
    "smtp": {Credential: id},
})
...
v, err := uses.Value(ctx, h, "smtp") // 每次用之前取，取值快过期时已经续上
```

- 使用者的种类取调用它的模块自己的名字，标识由它定；同一个种类之下的标识在一个租户之内唯一。各载体的种类名（`sandbox`、`local`）是保留的，直接取用的代码不用它们。
- **一个使用者只为一位用户做事。** 使用者行记着第一个不为空的 `OnBehalfOf`，此后换一位用户来 `Hold` 同一个使用者答 `ErrNotPermitted`；`OnBehalfOf` 为空的 `Hold` 不算换人，也不改记下的那一位。代不同用户做事的代码因此为每位用户各用一个使用者，标识里带上那位用户：两位用户共用一个使用者时，一位的 `Hold` 会改掉另一位的别名所指的凭据。
- 标识要能在进程重启之后重算出来，不取每次请求随机生成的值：使用者行落在库里，重启之后它还在。
- `Hold` 做一次，或在要用的凭据变了时再做；`Value` 每次用之前调：它交回的是此刻的取值，原件被替换、取值被续期之后下一次调用即是新值。把交回的取值长期留在内存里的代码拿不到这些变化。
- 代用户做事的代码在 `Hold` 时把 `OnBehalfOf` 填为那个用户，由后台任务做事的留空：用户级凭据在本人不在场时只在主人允许时可用，见“使用许可”。
- 要在凭据变化时立即反应的模块订阅“事件”一节的事件，或以 `Sequences` 比较变更序号。
- 使用者不再存在时调 `Release`：只为它签发的取值随之撤销。忘了释放的使用者留在库里，它的取用挡住不带强制的删除；超过 `IdleAfter` 没有来取过值的，本模块不再在后台为它续期，下一次 `Value` 时再签。管理者以 `Credentials.Holders` 找出这样的使用者，再 `Release`。
- `kind-missing` 与 `provider-missing` 的出现与解除不使变更序号加一；只用 `Value` 的代码不受影响，以 `Sequences` 跟进变化的代码要自己比较配置。

### 事件

`credential.manager` 发布下列事件，载荷只有标识与归类的原因，不含秘密。装配里有事务发件箱（[event-outbox](../event/design-event-outbox.md)）时，事件在改变状态的那个事务里暂存，随它一同提交；没有时在提交之后直接发布，进程在两者之间退出即丢失。

| 事件 | 时机 | 载荷 |
|---|---|---|
| `credential.credential.changed` | 原件被 `Replace` 或重新授权替换 | 凭据标识、新版本、使用它的各使用者 |
| `credential.credential.invalidated` | 凭据变为 `StateInvalid` | 凭据标识、原因 |
| `credential.credential.expiring` | `ExpiresAt` 进入 `expiry-notice` 之内；同一个截止时刻只发一次 | 凭据标识、截止时刻 |
| `credential.credential.withdrawn` | 凭据被停用，或在有使用者时被强制删除 | 凭据标识、原因、受影响的使用者 |
| `credential.renewal.failed` | 一份取值到期时仍未续上；同一份取值只发一次 | 凭据标识、用到它的各使用者 |
| `credential.account.changed` | 目录型凭据里的账号与记下的不同 | 凭据标识 |

载荷是根包里的导出类型，每个事件常量旁边一个，订阅方以 `event.DecodePayload` 解码；租户在 `event.Event.TenantID` 里。`Holder` 的两个字段在载荷里写作 `kind` 与 `id`。

```go
const (
    EventCredentialChanged     = "credential.credential.changed"
    EventCredentialInvalidated = "credential.credential.invalidated"
    EventCredentialExpiring    = "credential.credential.expiring"
    EventCredentialWithdrawn   = "credential.credential.withdrawn"
    EventRenewalFailed         = "credential.renewal.failed"
    EventAccountChanged        = "credential.account.changed"
)

type CredentialChanged struct {
    CredentialID string   `json:"credential_id"`
    Version      int64    `json:"version"`
    Holders      []Holder `json:"holders"`
}

type CredentialInvalidated struct {
    CredentialID string `json:"credential_id"`
    Reason       string `json:"reason"` // rejected、logged-out、expired
}

type CredentialExpiring struct {
    CredentialID string    `json:"credential_id"`
    Deadline     time.Time `json:"deadline"`
}

type CredentialWithdrawn struct {
    CredentialID string   `json:"credential_id"`
    Reason       string   `json:"reason"` // disabled、deleted
    Holders      []Holder `json:"holders"`
}

type RenewalFailed struct {
    CredentialID string   `json:"credential_id"`
    Holders      []Holder `json:"holders"`
}

type AccountChanged struct {
    CredentialID string `json:"credential_id"`
}
```

凭据的建立、替换、修改、停用、启用、删除与授权没有由宿主发布的审计动作常量：经管理路由发起的由 [credential.admin](design-credential-admin.md) 写审计，直接调接口的代码由它自己留痕。

### 登记单元与名字

| 包 | 模块名 | 交付 | 排他 |
|---|---|---|---|
| `pkg/credential` | 不登记 | `Credentials`、`Uses`、`Authorizer`、`Runner`、`Listener` 接口，公共类型，种类的资源类型 `Kind`，事件的类型名常量，哨兵 | — |
| `pkg/credential/manager` | `credential.manager` | `Credentials`、`Uses`、`Authorizer`，排他；另交付 `authn.MembershipLifecycle` 与 `authn.AccountLifecycle`，不排他，与别的模块交付的并立 | 见左 |
| `pkg/credential/delivery` | `credential.delivery` | 见 [credential.delivery](design-credential-delivery.md) | 排他 |
| `pkg/credential/admin` | `credential.admin` | 管理路由，见 [credential.admin](design-credential-admin.md) | — |

模块名、配置与设置的命名空间取同一取值。`credential.manager` 不 import 任何消费方式的包，也不 import `pkg/sandbox`。

**不联系第三方的部署。** `static`、`ssh-key`、`ssh-agent` 与通用的 `directory` 种类从不向第三方发请求。不声明 `providers`、不给任何种类配置 `image`、也不装配带续期器的种类的部署，本模块不做任何续期与刷新；这不需要另设开关。

**`credential.manager` 不在依赖声明里列 `Runner` 与 `Listener`，在 `Init` 里动态取用。** 它们由消费方式交付，而消费方式自己依赖本模块，列进去即成环（[ADR-lifecycle-stages](../../../adr/adr-lifecycle-stages.md)）。由此失去与它们之间的启动与停止次序：本模块在后台循环的第一轮才第一次用 `Runner`。装配里没有 `Runner` 时，要运行官方工具才能刷新的目录型种类不由本模块刷新；平台本身就是 OAuth 客户端的种类不需要它。

```go
type Runner interface {
    Run(ctx context.Context, s RunSpec) (exitCode int, err error)
    Sweep(ctx context.Context) error // 清理以前的 Run 没有来得及清理的东西
}

type RunSpec struct {
    Image   string
    User    User
    Dir     DirRef // 要交给工具的那个目录
    Target  string // 目录在运行环境里的位置
    Argv    []string
    Env     map[string]string
    Timeout time.Duration
}
```

### 配置与设置

`credential.manager` 的配置：

| 键 | 含义 | 缺省 |
|---|---|---|
| `directory-root` | 目录型凭据的根，本进程文件系统上的一个绝对路径；各租户的目录在它之下各占一级 | 空，此时不接受目录型种类 |
| `providers` | OAuth 提供方的清单，每项含名字、授权地址、令牌地址、设备码地址、撤销地址、取用户标识的地址、客户端标识与客户端密钥、重定向地址、缺省的权限范围、是否允许内网地址（`allow-private`） | 空 |
| `kinds.<种类>.image` | 要运行官方工具的目录型种类刷新时所用的镜像 | 空，此时该种类不由本模块刷新 |
| `kinds.ssh-agent.agents.<名字>.socket` | 主机上一个 SSH agent 的套接字路径 | 无；没有声明任何名字时 `ssh-agent` 种类不可用 |
| `kinds.ssh-agent.agents.<名字>.tenants` | 可以引用这个 agent 的租户 | 空，即没有租户可以引用 |
| `kinds.<种类>.idle-after` | 目录型种类的目录闲置多久刷新一次 | 种类给出的值 |

`providers` 里的客户端密钥经日志的字面量匹配器脱敏（[ADR-log-secret-redaction](../../../adr/adr-log-secret-redaction.md)），登记在取具名 logger 之前。提供方决定谁的授权被本模块接受，是部署的信任根，只在配置里声明。提供方的各地址须是 https；缺省只连公网地址，“允许内网地址”为真的提供方可以连内网（REQ-credential-069）。放开的是 `10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`100.64.0.0/10`、`127.0.0.0/8`、`fc00::/7` 与 `::1/128`；链路本地整段（含云主机元数据地址 `169.254.169.254`）、未指定、组播、文档段与保留段仍拒；落在放开段里的已知云元数据主机（阿里云 `100.100.100.200`，AWS、GCP、OCI 的 IPv6 端点）也拒，未列出的元数据端点不在保证之内。

`credential.manager` 以 `settings.Schema` 声明自己的运行期参数：

| 键 | 含义 | 类型 | 默认值 | 取值域 | 何时取定 |
|---|---|---|---|---|---|
| `renew-before` | `Use.RenewBefore` 为零时的续期比例 | 小数 | 三分之一 | 大于 0，小于 1 | 每次判断是否续期 |
| `renew-interval` | 续期循环的间隔 | 时长 | `1m` | `10s` 到 `1h` | 下一轮循环 |
| `renew-timeout` | 一次续期的时限 | 时长 | `20s` | `1s` 到 `10m` | 每次续期 |
| `refresh-timeout` | 目录型凭据一次刷新的时限 | 时长 | `5m` | `10s` 到 `30m` | 每次刷新 |
| `lease-duration` | 续期租约的期限 | 时长 | `10m` | `10s` 到 `1h` | 每次取租约 |
| `use-idle-after` | `HoldOptions.IdleAfter` 为零时取的值：一个取用多久没有被要求取值即不再在后台续期 | 时长 | `24h` | 不为负；0 即从不 | 下一轮循环 |
| `revoke-attempts` | 一份须撤销的取值至多尝试撤销的次数 | 整数 | 10 | 不小于 1 | 每次撤销失败 |
| `scan-interval` | 目录扫描与成员核对的间隔 | 时长 | `5m` | `10s` 到 `1h` | 下一轮循环 |
| `snapshot-limit` | 一份快照的字节上限 | 整数 | 1 MiB | 必须为正 | 每次做快照 |
| `auth-session-ttl` | 授权会话的寿命 | 时长 | `10m` | `1m` 到 `1h` | 每次 `Begin` |
| `expiry-notice` | 原件截止之前多久发布临期事件 | 时长 | `168h` | 不为负；0 即不发布 | 下一轮循环 |
| `tenant-max-credentials` | 一个租户的租户级凭据数上限 | 整数 | 0 | 不为负；0 即不限 | 每次建立 |
| `user-max-credentials` | 一个用户在一个租户里的凭据数上限 | 整数 | 0 | 不为负；0 即不限 | 每次建立 |

只有 `tenant-max-credentials` 可以按租户取值。取租约时实际用的期限是 `lease-duration` 与“本次的时限加一分钟”里较大的一个：设置的取值域只看单项，`refresh-timeout` 被调得比 `lease-duration` 还长时互斥仍然成立。`Use.RenewBefore` 的取值域与 `renew-before` 相同，越域答 `ErrInvalidUse`。

### 装配契约

1. 命令树上点名 `credential.manager` 与 `tenant.catalog`，并为数据库模块配置字段级加密的密钥。
2. 要让凭据的变化随状态的写入一同发出，另点名事务发件箱与一个事件总线。
3. 多副本部署里，每个副本的 `directory-root` 都指向同一处目录；它所在的文件系统须支持工具所用的锁，通知到不了的文件系统上，变化靠 `scan-interval` 的扫描发现。
4. **本进程与读写目录型凭据的工具用同一个 uid。** 目录由本进程建立、归本进程的 uid，工具写下的登录也要本进程读得到。用同一份凭据的各使用者因此运行身份相同。`HoldOptions.User` 与本进程的 uid 不同答 `ErrInvalidUse`。
5. `kinds.<种类>.image` 所指的镜像里装有该种类的官方工具。
6. 目录型凭据交给多个使用者时，它们共用目录里的全部内容，工具放在同一个目录里的设置与会话历史也在内。使用它的代码只把它交给同一归属的使用者。
7. `OnBehalfOf` 由调用方如实填写，取自已认证的身份，不取自请求的内容：本模块据它判断用户级凭据可否使用，不另做认证。填错即让一个用户用上另一个用户的凭据。
8. 用到 `ssh-agent` 种类时，平台进程与配置里声明的各 SSH agent 以同一个用户编号运行：agent 只接受同一用户的连接。多副本部署里，每个副本所在的主机都在声明的路径上有一个加载了同样密钥的 agent。

### 对外接口

- `Credentials`、`Uses`、`Authorizer`、`Runner`、`Listener` 与 `Dir` 的方法集、公共类型的字段、`Form`、`State`、`Flow`、`AuthStatus`、`Unavailable`、`Outcome`、`Reason` 的取值、事件的类型名、全部哨兵、种类的资源类型，是与调用方及种类实现之间的接口。
- 目录之内由本模块自己写的文件是本能力的内部约定。
- 本包处于早期阶段，接口不做稳定性承诺（[ADR-no-stability-promise](../../../adr/adr-no-stability-promise.md)）。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/core` | 登记描述符、交付功能、声明与查询种类的资源、在 `Init` 里动态取用 `Runner` 与各 `Listener` |
| `pkg/config` | 声明输入项 |
| `pkg/settings` | 可选，声明并读取设置项 |
| `pkg/db` | 各表及其迁移，秘密各列的字段级加密 |
| `pkg/tenant` | 租户上下文、内嵌的 `tenant.Model`；必需的 `tenant.Catalog`，续期与刷新经它的 `Enter` 进入租户，收回与清除经它的 `EnterRegistered`；必需的 `pkg/tenant/catalog` 的 `TxCatalog`，以 `GetTx` 读租户表里此刻的状态，调用时给一个带着上下文的数据库句柄，不必开事务；`pkg/tenant/personal` 的 `TenantID` 与 `IsPersonalTenantID`，由账户标识得出它的个人租户、认出一个租户是不是个人租户 |
| `pkg/authn` | 根包的 `MembershipLifecycle` 与 `AccountLifecycle` 接口；可选的 `authn.Accounts` 与 `authn.Memberships`，据它们读当前的账户状态与成员关系 |
| `pkg/loop` | 续期循环与目录扫描循环 |
| `pkg/clock` | 可选，循环与到期判断的时钟 |
| `pkg/event` | 可选的事件总线与事务发件箱，发布事件；订阅 `authn.membership.changed`、`authn.account.status-changed` 与 `authn.account.deleted` |
| `pkg/audit` | 可选，为后台自行发起的动作与每一次签名写审计；声明审计词汇 |
| `pkg/i18n` | 审计动作标题的消息目录 |
| `pkg/observability` | 可选的 `observability.MeterProvider`，缺席时不报指标 |
| `pkg/log` | 可选，记诊断；登记配置里客户端密钥的脱敏匹配器 |
| `pkg/internal/egress` | 对提供方各地址的请求经它发出 |
| x/oauth2 | 授权码流程、设备码流程与刷新令牌经它与提供方交互（[REF-golang-x-oauth2](../../../references.md)）；只被 `credential.manager` import，根包的签名里没有它的类型，与 [authn](../authn/design-authn.md) 的库只在叶子包里的规则一致 |
| fsnotify | 监听目录的变化（[REF-fsnotify](../../../references.md)） |

根包依赖 `pkg/core`，不 import `pkg/db`、`pkg/tenant`、`pkg/sandbox` 与 `pkg/http`。受限出站客户端是 `pkg/internal/` 下的共享单元 `egress`，与 [authn](../authn/design-authn.md) 共用：它只连 https，缺省只连公网地址，按提供方的 `allow-private` 声明放开内网。依赖方向自下而上。

## UML 图

接口之间的关系，方法只列各接口有代表性的几个。图里看不出的约束：`Runner` 由载体交付，`credential.manager` 在 `Init` 里取用而不声明依赖；种类不是功能，是资源声明；各种消费方式都只经 `Uses` 触及凭据。

```mermaid
classDiagram
    class Credentials {
        <<interface>>
        +Create(ctx, Spec) Credential
        +Replace(ctx, id, fields) Credential
        +Disable(ctx, id) error
        +Holders(ctx, id) []Holder
        +Delete(ctx, id, DeleteOptions) error
    }
    class Uses {
        <<interface>>
        +Preview(ctx, HoldOptions, uses) DirRefs
        +Hold(ctx, Holder, HoldOptions, uses) error
        +Value(ctx, Holder, alias) Value
        +Snapshot(ctx, Holder) Snapshot
        +Directory(ctx, Holder, alias) DirRef
        +Release(ctx, Holder) error
        +Sequences(ctx, kind, after, limit) []HolderSequence
        +Keys(ctx, Holder, alias) []PublicKey
        +Sign(ctx, Holder, alias, SignRequest) bytes
    }
    class Listener {
        <<interface>>
        +HolderChanged(ctx, tenant, Holder)
    }
    class Authorizer {
        <<interface>>
        +Begin(ctx, AuthRequest) AuthSession
        +Complete(ctx, owner, state, code) Credential
        +Poll(ctx, id) AuthSession
    }
    class Signer {
        <<interface>>
        +Check(ctx, Support, owner, fields) error
        +Available(ctx, Support, state) Reason
        +Keys(ctx, Support, state) []PublicKey
        +Sign(ctx, Support, state, SignRequest) bytes
    }
    class Renewer {
        <<interface>>
        +Renew(ctx, Support, state, params) Renewed
        +Revoke(ctx, Support, state, fields) error
        +Discard(ctx, Support, state, value) error
        +PerHolder() bool
    }
    class DirKind {
        <<interface>>
        +Inspect(dir) DirState
        +Lock(ctx, dir) release
        +Refresh(ctx, Support, dir, Runner, RunSpec) error
    }
    class Runner {
        <<interface>>
        +Run(ctx, RunSpec) int
    }
    class Manager["credential.manager"]
    class Delivery["credential.delivery"]
    class Admin["credential.admin"]
    class Backend["平台后端与其他模块"]
    Manager ..|> Credentials
    Manager ..|> Uses
    Manager ..|> Authorizer
    Manager ..> Renewer : 取值型种类
    Manager ..> DirKind : 目录型种类
    Manager ..> Signer : 签名型种类
    Manager ..> Runner : Init 里取用
    Manager ..> Listener : Init 里取用
    Delivery ..|> Listener
    Delivery ..> Uses
    Backend ..> Uses
    Admin ..> Credentials
    Admin ..> Authorizer
```

凭据的状态。目录型凭据从 `empty` 起，取值型凭据从 `valid` 起。`valid` 到 `empty` 只发生在不带实现的通用目录型种类上。

```mermaid
stateDiagram-v2
    [*] --> empty : 建目录型凭据
    [*] --> valid : 建取值型、签名型凭据或完成授权
    empty --> valid : 目录里出现可用的登录
    valid --> invalid : 续期器答原件被拒，目录里的登录失效或消失，或过了截止时刻
    valid --> empty : 通用种类的目录变空
    invalid --> valid : 替换原件、重新授权，或目录里出现可用的登录
    valid --> [*] : 删除
    empty --> [*] : 删除
    invalid --> [*] : 删除
```

一个使用者取用一份带续期器的凭据的时序。图里看不出的约束：续期在凭据或取用行的租约之内进行；续期器交回新状态时，新状态先落库，再向任何一方交出新的取值。

```mermaid
sequenceDiagram
    participant H as 使用者
    participant M as credential.manager
    participant R as 续期器
    H->>M: Hold(holder, uses)
    M-->>H: 成功，变更序号加一
    H->>M: Value(holder, alias)
    M->>R: Renew(state, params)
    R-->>M: 取值、签发与到期时刻
    M-->>H: 取值
    Note over M: 剩余寿命低于 RenewBefore
    M->>R: Renew(state, params)
    R-->>M: 新的取值
    Note over M: 取用行换成新的取值，变更序号加一
    H->>M: Value(holder, alias)
    M-->>H: 新的取值
```

## 核心数据结构

除根表之外各表都内嵌 `tenant.Model`，索引以租户列打头，只有六条是例外：`credential_credentials` 的 `next_attempt_at` 与 `expires_at`，`credential_uses` 的 `next_attempt_at` 与 `requested_at`，`credential_revocations` 的 `next_attempt_at`，`credential_auth_sessions` 的 `expires_at`。这六条服务后台循环的跨租户粗筛：续期、撤销、临期检查和清除过期会话的循环都不分租户，按到点的时间列扫描全部租户的行，再逐租户处理，以租户列打头的索引在这里用不上。

凭据表 `credential_credentials`：

| 列 | 含义 |
|---|---|
| `id` | 凭据标识 |
| `owner_user` | 用户级凭据的用户标识，租户级存空串 |
| `name` | 名字，`(tenant_id, owner_user, name)` 唯一 |
| `kind`、`form`、`provider` | 种类、存放形态、授权所用的提供方 |
| `version` | 原件每变一次加一：`Replace`、重新授权、续期器交回新状态、目录里的内容变了 |
| `state`、`invalid_reason` | `empty`、`valid`、`invalid`，以及失效的归类原因 |
| `account`、`expires_at` | 账号与原件的截止时刻，读不出时为空 |
| `unattended` | 用户级凭据可否在本人不在场时使用 |
| `description`、`created_by`、`created_at`、`updated_at` | 说明、登记它的账户、建立与最近一次修改的时刻 |
| `disabled`、`account_disabled`、`membership_suspended` | 被 `Disable` 停用；所归的账户被停用；所归的用户在本租户的成员关系被暂停 |
| `deleting` | 正在删除，不接受新的取用 |
| `fields` | 取值型与签名型的原件，含续期器保存的状态；以 [db](../design-db.md) 的字段级加密落库 |
| `value`、`value_issued_at`、`value_expires_at` | 续期器不按使用者给取值时，各取用共用的那一份取值与它的签发、到期时刻；取值加密落库 |
| `snapshot`、`content_digest`、`content_changed_at` | 目录型的快照（加密）、目录里属于凭据的内容的摘要、摘要最近一次变化的时刻 |
| `run_uid`、`run_gid` | 目录型：首次交给使用者时记下的运行身份 |
| `lease_holder`、`lease_until` | 续期与刷新的租约 |
| `renewed_at`、`last_error`、`attempts`、`next_attempt_at`、`failure_notified` | 最近一次成功的时刻、最近一次失败的归类原因、连续失败的次数、下一次可以尝试的时刻、到期未续上的事件是否已发 |
| `expiry_notified` | 已经为它发布过临期事件的那个截止时刻 |

使用者表 `credential_holders`，一个使用者一行，键是 `(tenant_id, kind, id)`：变更序号 `sequence`，首次登记时的 `on_behalf_of`，闲置的期限，以及目录型取用的运行身份。

取用表 `credential_uses`，一个使用者的一个别名一行，键是使用者加别名：凭据标识、所指的凭据是否已被删除、取值所依据的凭据版本、`Params` 的摘要、这个别名的 `RenewBefore`、是否交出过、最近一次被要求取值的时刻、最近一次续期成功的时刻、续期器按使用者给取值时这一行当前的取值与它的签发、到期时刻（取值加密）、租约、连续失败的次数、下一次可以尝试的时刻、最近一次失败的归类原因、到期未续上的事件是否已发。`Params` 本身另存一份并加密落库：后台循环为按使用者签发的取用续期时要把它交给 `Renew`，摘要只用来判断它改没改。

待撤销表 `credential_revocations`，要撤销或等它到期的一份取值一行，有自己的标识：凭据标识、使用者、别名、凭据的种类、撤销所需的原件状态与取值（加密）、取值的到期时刻、是否须撤销、失败的次数与下一次可以尝试的时刻。不须撤销的行只等到期；须撤销的行由登记取用、停用、删除、替换、释放与续期循环去撤销，失败的按次数退避重试，满 `revoke-attempts` 次时记一条 `Error` 并删除；撤销所在的 `ctx` 已被取消时，即模块正在停止或前台的调用方已取消，失败的这一次不计次数、不退避、不删除这一行，只记 `Debug`；种类暂时不在启用的模块里的行跳过这一轮并计一次失败，不立即删除：滚动升级期间旧副本不认识新的种类。撤销成功或取值到期即删除这一行。

待回收表 `credential_reclaims`，已删除而目录尚未删掉的一份目录型凭据一行：租户标识、凭据标识、记下的时刻。目录要等取用表里再没有指向这份凭据的行才删。

根表 `credential_roots`，只有一行，不内嵌 `tenant.Model`：`directory-root` 的标记文件里的那个随机标识，以及标记文件是否已经写成。

授权会话表 `credential_auth_sessions`：会话标识、`state` 的摘要、提供方、流程、归属、要建或要更新的凭据的各项、流程所需的校验值与设备码（加密）、状态、得到的凭据、设备码流程的轮询间隔与上一次轮询的时刻、正在完成它的那次调用的标记与期限、到期时刻。设备码流程另记交给用户的用户码（加密）与验证地址，`Session` 与 `Poll` 据它们交回 `UserCode` 与 `VerificationURL`；授权码流程的地址带着 `state`，不存。到期的行由续期循环清除。

目录型凭据的目录是 `directory-root` 之下 `<租户标识>/<凭据标识>`，各级权限为 `0700`，归本进程的 uid。`directory-root` 之下另有一个标记文件，内容是一个随机的标识，同一个标识存在根表里。根表里没有时本模块生成一个并插入，这是这套部署第一次使用这个根；根表以唯一键保证只有一行，两个副本同时插入时后到的重读先到的那一行。行上另记着标记文件是否已经写成：没有写成时任何副本都按行里的标识把文件写下，再置上它。已经写成而文件不在或内容不符，即这个根没有挂上，本模块不监听、不扫描、不恢复、不建目录，`Directory` 答 `ErrUnsupported`，启动诊断写明：根目录没有挂上时不把全部凭据当作内容丢失，也不在别的位置按快照重建它们。这项判定在每一轮目录扫描时重做。快照是目录里属于凭据的各文件的路径、权限与内容；哪些文件属于凭据由种类给出，种类不给时是整个目录。内容超过 `snapshot-limit` 时只记摘要、不存快照，凭据照常可用。

### 状态一览

| 状态 | 一句话含义 | 本模块当前的动作 | 直觉画面 |
|---|---|---|---|
| `empty` | 目录型凭据的目录已建好，里面还没有登录 | 监听目录，等登录出现；可以交给使用者，不刷新 | 一个空的保险箱，等人把钥匙放进来 |
| `valid` | 原件可用 | 交出取值；取值到期前续期；目录闲置时刷新 | 钥匙在，按时配新的 |
| `invalid` | 原件已不能用：续期器答原件被拒，目录里的登录失效或消失，或过了截止时刻 | 不再续期与刷新；现有的取值到期之前照常交出，到期之后给不出；等替换原件、重新授权或目录里出现新的登录 | 钥匙断了，等人来换 |

## 核心算法与流程

### 走查

一份由根凭据签发的凭据，由使用者 H 取用：

| 步骤 | 调用或事件 | 之后的持久状态 |
|---|---|---|
| 1 | `Create`，种类的续期器按使用者给取值，`Fields` 为根凭据 | 凭据行：`version=1`、`state=valid`、`fields` 为根凭据 |
| 2 | `Hold(H, {gh: 这份凭据})` | 使用者行落下，`sequence=1`；取用行 `(H, gh)`，还没有取值 |
| 3 | `Value(H, gh)` | 取用行：经 `Renew` 得到的取值，依据版本 1，交出过；`sequence=2` |
| 4 | 取值的剩余寿命低于 `RenewBefore`，续期循环取到取用行的租约 | 取用行换成新的取值；旧取值进待撤销表，不标须撤销；`sequence=3` |
| 5 | 旧取值到期 | 待撤销表里那一行删除，没有向第三方撤销 |
| 6 | `Replace` 换根凭据 | 凭据行 `version=2`；取用行的取值清空，连同旧的根凭据进待撤销表，这份凭据在表里的各行标为须撤销并逐个撤销；`sequence=4`；发布 `credential.credential.changed` |
| 7 | `Value(H, gh)` | 取用行：由新的根凭据签发的取值，依据版本 2；`sequence=5` |
| 8 | `Release(H)` | 使用者行与取用行删除；取用行当前的取值移进待撤销表，表里属于 H 的各行标为须撤销，撤销后删除 |

一份目录型凭据，由两个使用者共用：

| 步骤 | 调用或事件 | 之后的持久状态 |
|---|---|---|
| 1 | `Create`，目录型种类 | 凭据行：`state=empty`、`snapshot` 为空；`directory-root` 下建出空目录 |
| 2 | `Hold(A, ...)` 带运行身份，再 `Directory(A, alias)` | 凭据行记下运行身份；使用者行与取用行落下；交回目录的位置 |
| 3 | 用户在 A 的环境里登录，工具把登录写进目录 | 监听到变化：`state=valid`，`account` 与 `expires_at` 由种类读出，`snapshot` 与摘要更新，`version` 加一；A 的 `sequence` 加一 |
| 4 | `Hold(B, ...)` 同样的运行身份，再 `Directory(B, alias)` | 另一组使用者行与取用行；目录不变 |
| 5 | B 那里的工具刷新了令牌，写回目录 | 监听到变化：`snapshot` 与摘要更新，`version` 加一；A 那里的工具下一次读目录时拿到新值 |
| 6 | 摘要连续不变超过闲置间隔 | 本模块取到凭据行的租约，经种类刷新；目录变化后 `snapshot` 更新 |
| 7 | A 那里的工具登出，登录文件被删 | 监听到变化：种类报告登录不存在，凭据此前是 `valid`，置为 `invalid`，原因 `logged-out`，发布 `credential.credential.invalidated`；快照清空 |

### 登记取用

`Hold` 依次做下面几件事，可以重复执行：

1. 校验：别名所指的凭据存在、在本租户之内，或这个别名的取用行已标为所指的凭据已被删除且凭据标识没有变；续期器不按使用者给取值的凭据，`Params` 须为空；`RenewBefore` 在取值域之内；有目录型凭据时 `HoldOptions.User` 须给出、等于本进程的 uid，并等于凭据行上记下的运行身份。任何一项不符答 `ErrInvalidUse`。
2. 校验使用许可，见“使用许可”；不允许答 `ErrNotPermitted`。使用者行上已有 `on_behalf_of` 而这次的 `OnBehalfOf` 不为空、是另一位用户，同样答 `ErrNotPermitted`。
3. 在一个事务里：按标识的次序锁住所引用的各凭据行，新出现或改指的别名指向正在删除的凭据答 `ErrInvalidUse`，原有而没有改指的别名原样保留；没有使用者行时插入一行，两次调用同时插入时后到的重读先到的那一行；行上的 `on_behalf_of` 为空而这次的不为空时填上；闲置的期限每次以这次给出的为准；使取用行与给出的集合一致；`sequence` 加一。新出现的别名插入一行；已有的别名只改了 `RenewBefore` 时更新它。已不在集合里的别名，以及所指凭据或 `Params` 的摘要变了的别名，把它名下的取值全部交给待撤销表并标为须撤销：当前的那一份移进去，此前续期留在表里的各份一并改标；再删除或重置这一行。重置即清空这一行的租约、取值与它的各时刻、是否交出过、连续失败的次数、`next_attempt_at`、失败的原因与事件是否已发，换上新的凭据标识、版本与 `Params` 的摘要。目录型凭据首次被取用时把运行身份记在凭据行上。
4. 撤销待撤销表里第 3 步标为须撤销的各行。

`Hold` 不签发：取值在 `Value` 或 `Refresh` 时才取得。所指的凭据已被删除的别名留在集合里时原样保留，不算错误；使用者把它从集合里去掉，那一行即删除。

### 使用许可

用户级凭据的使用许可在 `Preview` 与 `Hold` 判断，规则是：`HoldOptions.OnBehalfOf` 等于凭据的用户，或凭据的 `Unattended` 为真。重复 `Hold` 时只判断新出现的别名与改指了别的凭据的别名：已经允许过而没有变的取用不因这一次由别人或由后台任务发起而被拒。取用落下之后，续期循环、`Value`、`Refresh`、`Snapshot` 与 `Directory` 不再判断：它们延续的是 `Hold` 时已经允许的使用。由此，一个使用者的取用落下之后，以这个使用者来取值的任何调用都拿得到，不论是谁发起的；凭据的主人此后关掉本人不在场的许可也不收回它。要收回，使用者以去掉该凭据的集合再 `Hold`，或主人停用这份凭据。`Credentials` 的各方法不判断使用许可，谁可以管理一份凭据由调用方决定。

### 续期

续期、签发与目录型凭据的刷新只经这一个入口。入口先经 `tenant.Catalog.Enter` 进入凭据所属的租户，答 `ErrTenantDisabled` 或 `ErrTenantDeleted` 即不做；凭据不可交出或已失效同样不做。前台的调用（`Value`、`Refresh`、`Preview`、`Directory`）与后台的循环都经它。`Value` 与 `Refresh` 在进入入口之前先记下这个别名被要求取值的时刻：这一次签发即使失败，后台循环也会接着为它签。

判断是否要续，对象是有续期器、可交出且有效的凭据的取值：还没有取值的要签发；有取值的，带到期时刻且剩余寿命与它整个寿命之比低于比例的要续；取值的到期时刻不早于原件的截止时刻时不续，那是续不了的取值，到期即随原件失效。整个寿命是到期时刻减签发时刻。比例取这份取值的 `RenewBefore`：按使用者的取值取该别名的，共用的取值取引用它的各别名里最大的一个，零先换成设置里的缺省值再比；没有任何别名引用的凭据不签发、不续期。到期时刻为零值的取值不到期，不续。

步骤：

1. `next_attempt_at` 晚于当前时刻即不向第三方发请求，直接结束：上一份取值尚未到期时照常使用它；没有未到期的取值时前台的调用答上一次失败的那种错误，`ErrUpstream` 或 `ErrBadParams`。
2. 取租约：把行上的 `lease_holder` 换成本次的随机标记、`lease_until` 设为当前时刻加 `lease-duration`，条件是原来的期限已过。取不到时，后台的调用跳过；前台的调用每隔一小段时间重读，至多等 `renew-timeout`，等到别的副本续完即用它的结果，没等到的有未到期的取值即交出它，否则答 `ErrUpstream`。`Directory` 与 `Preview` 没等到刷新的照常交回位置。
3. 重读行。取值已被换成足够新的即结束；凭据此刻已被停用、正在删除、已失效或不可交出的同样结束：入口的检查与取租约之间这些都可能发生。
4. 以 `renew-timeout` 为时限调 `Renewer.Renew`；目录型凭据的刷新以 `refresh-timeout` 为时限。
5. 成功之后在一个事务里提交。提交时按行此刻的样子依次判定，取第一个成立的：
   1. 凭据行已不存在，或凭据正在删除：不写任何行。按使用者的取值，对续期器交回的新状态调 `Discard`，对新签的那一份调 `Revoke`；共用的取值，把新状态连同新签的那一份一起交给 `Discard`。
   2. 本次租约所在的那一行已不存在，或它的 `lease_holder` 已不是本次的标记：结果作废，不写任何行。按使用者的取值，租约在取用行上，新签的那一份经 `Revoke` 撤销；共用的取值，租约在凭据行上，新签的那一份只丢弃、不撤销：有的提供方撤销访问令牌时把同一份授权的刷新令牌一并作废，会连累刚替换上去的原件。
   3. 其余一律写下：新的取值与它的签发、到期时刻，最近一次续期成功的时刻（取用行与凭据行的 `renewed_at` 都写），清空失败的各列；续期器交回了新状态时把它写进凭据行的 `fields` 并使 `version` 加一；续期器交回了账号与截止时刻时写进凭据行的 `account` 与 `expires_at`，没有交回的不动；续期器按使用者给取值的，把上一份取值移进待撤销表，不标须撤销；使用到这份取值的各使用者的 `sequence` 加一。凭据在这期间被停用、所归的账户被停用或成员关系被暂停的也照此写下：交不交出由“各情形之下的行为”决定，而原状态在第三方那里已经作废，丢掉新状态就丢掉了这份授权。
6. 失败：同样以标记仍是本次的为条件。`ErrRejected` 使凭据变为 `StateInvalid`；`ErrBadParams` 只把原因记在这个别名的取用行上，凭据的状态不变，这一次的调用答 `ErrBadParams`；其余错误使连续失败的次数加一，原因记在租约所在的那一行上，凭据行的 `last_error` 记它名下最近一次失败的原因。三者都设 `next_attempt_at`：第一次失败之后等 `10s`，此后每次加倍，至多 `5m`。模块正在停止时被打断的后台调用不算一次尝试：判断看续期循环或目录扫描这一轮的 `ctx` 在调用失败返回时是否已被取消，不看续期器答的错误，期限已过不算。这一次只放租约，不改 `attempts`、`next_attempt_at`、`last_error` 与 `failure_notified`，不发布 `credential.renewal.failed`，日志只记 `Debug`，`credential.renewals` 记 `canceled`，目录型凭据的刷新在 `credential.refreshes` 记 `canceled`。续期器在取消之后交回了结果的照第 5 步提交，提交不在这一轮的 `ctx` 上做。前台的调用不在此列，调用方取消之后的失败照常计入。
7. 放租约，条件是标记仍是本次的。上一份取值已到期而仍没有新的取值时，发布一次 `credential.renewal.failed`，载荷里是用到它的各使用者。

续期循环每隔 `renew-interval` 依次：对没有取值或到了续期比例的取用行与凭据行续期；撤销待撤销表里标为须撤销的行，删除已到期的行；接着做置为正在删除而没有做完的删除；做临期的检查。每隔 `scan-interval` 另做一次成员与账户的核对，见“租户与成员”。循环只为被要求过取值而没有闲置的取用续期：登记了而从没来取过值的别名不签发；最近一次被要求取值的时刻距今超过使用者的闲置期限的不再续，它下一次 `Value` 或 `Refresh` 时再签。共用的取值在引用它的各取用里有一个没有闲置时就续。

**续期时不撤销上一份取值。** 拿着它的使用者还在用它，它留在待撤销表里，不标须撤销，到期即清除。待撤销表里一行被标为须撤销的时机只有这些：别名离开使用者的集合，别名改指别的凭据或改了 `Params`，凭据被停用或删除，原件被替换，使用者被释放。每一次都把那个取用或那份凭据名下的各行全部改标，当前的取值与此前续期留下的都在内（REQ-credential-068）。

第 4 步成功而第 5 步的事务没有提交时，续期器交回的新状态丢失，新签的取值也无从撤销。原状态在第三方那里可能已经作废，这份凭据的下一次续期会被拒绝并变为 `StateInvalid`，要重新授权。

### 原件变化之后

`Replace` 与重新授权在一个事务里：使版本加一；把 `account`、`expires_at`、`invalid_reason` 与 `expiry_notified` 置为新原件的，新原件没有给出的清空：旧原件的截止时刻不留给新原件；清空共用的取值；清空凭据行与它的各取用行上的租约，在途的续期提交时条件不成立而作废；清空连续失败的次数、`next_attempt_at` 与 `last_error`，新的原件不沿用旧原件的退避；把各取用行当前的取值连同旧的原件状态移进待撤销表，并把这份凭据在表里的各行全部标为须撤销；使用它的各使用者的 `sequence` 加一。随后：

- 撤销待撤销表里须撤销的各行。共用的取值不进待撤销表，也不撤销，任它到期：有的提供方撤销访问令牌时把同一个账号的授权一并作废，会连累刚换上的原件。`Disable` 同此。
- 调各 `Listener`。

- 发布 `credential.credential.changed`，载荷里是使用这份凭据的各使用者。

替换之后由旧原件得出的取值不再交出：新的取值在使用者下一次来取时由新的原件得出，一时得不出时这个别名给不出取值。

### 各情形之下的行为

行是凭据的情形，几种情形同时成立时依表里自上而下的次序取第一个。“交出过”指这个别名的取值曾经经 `Value` 或 `Snapshot` 交给使用者，记在取用行上。

| 情形 | `Hold` | `Snapshot` 里的结果 | `Value` | `Directory`、`Preview` | 续期与刷新 |
|---|---|---|---|---|---|
| 租户已删除 | `ErrNotFound` | `OutcomeNone` | `ErrUnavailable` | `ErrUnavailable` | 不做 |
| 凭据已被删除，取用行还在 | 留在集合里的原样保留 | `OutcomeNone`，原因 `deleted` | `ErrUnavailable` | `ErrUnavailable` | 不做 |
| 凭据正在删除 | 新出现或改指的别名：`ErrInvalidUse`；原有的原样保留 | `OutcomeNone`，原因 `deleted` | `ErrUnavailable` | `ErrUnavailable` | 不做 |
| `disabled` | 照常落下 | `OutcomeNone` | `ErrUnavailable` | `ErrUnavailable` | 不做；按使用者签发的取值须撤销 |
| `account-disabled`、`membership-suspended`、`kind-missing`、`provider-missing` | 照常落下 | 取值型：交出过而取值未到期为 `OutcomeKeep`，否则 `OutcomeNone`。目录型：`OutcomeDirectory` 带原因 | 交出过而取值未到期：照给；否则 `ErrUnavailable` | `ErrUnavailable` | 不做 |
| 租户已停用 | 照常落下 | 取值未到期：`OutcomeValue`；否则 `OutcomeNone`，原因 `tenant-disabled`。目录型：`OutcomeDirectory` | 取值未到期：照给；否则 `ErrUnavailable` | 照常交回位置，不刷新 | 不做 |
| `invalid` | 照常落下 | 取值未到期：`OutcomeValue`；否则 `OutcomeNone`，原因 `invalid`。目录型：`OutcomeDirectory` 带原因 | 取值未到期：照给；否则 `ErrUnavailable` | 照常：失效的登录要交给工具才能重新登录 | 不做 |
| `empty` | 照常落下 | `OutcomeDirectory` | 不适用 | 照常 | 不刷新 |
| `valid` | 照常 | 取值型：有未到期的取值为 `OutcomeValue`；还没有取值为 `OutcomeNone`，原因是 `pending`，上一次签发被第三方拒绝了参数的是 `bad-params`；续期失败而上一份已到期为 `OutcomeNone`、原因 `upstream` 或 `bad-params`。目录型：`OutcomeDirectory` | 照常 | 照常 | 照常 |

`Preview` 没有使用者：凭据不存在或正在删除时它照 `Hold` 答 `ErrInvalidUse`，其余各行与 `Directory` 相同。

没有到期时刻的取值恒为未到期：账户被停用的用户，他的静态凭据在已经拿到它的使用者那里留着，不进新的使用者。

`OutcomeKeep` 的含义是：使用者手里已有的那一份可以继续用，本模块不给新的。`OutcomeDirectory` 的含义是：这个别名所指的是一份目录型凭据，原因为空时它可以照常使用。`Value` 与 `Snapshot` 交出一份取值时把那一行标为交出过。`disabled`、`account-disabled` 与 `membership-suspended` 的出现与解除、凭据失效与恢复，都使使用它的各使用者的 `sequence` 加一，它据此再来取；`kind-missing`、`provider-missing` 与租户的停用不使它加一。

### 凭据的生命周期

**不可交出。** `Credential.Unavailable` 给出原因，同时成立时依 `disabled`、`account-disabled`、`membership-suspended`、`kind-missing`、`provider-missing` 的次序取第一个：

| 原因 | 成因 | 解除 |
|---|---|---|
| `disabled` | 调用了 `Disable` | `Enable` |
| `account-disabled` | 所归的账户被停用 | 账户被启用 |
| `membership-suspended` | 所归的用户在这个租户里的成员关系被暂停 | 成员关系恢复 |
| `kind-missing` | 种类不在启用的模块里 | 该模块重新启用 |
| `provider-missing` | 授权所用的提供方不在配置里；签名型种类所依赖的声明不在配置里，或不再允许这个租户 | 配置里重新声明 |

`kind-missing` 与 `provider-missing` 不落库，在读取凭据时按当时的装配与配置判定；它们的出现与解除不使变更序号加一，要跟上它们的消费方式自己比较配置。

`Disable` 在一个事务里置上标记，清空它的各取用行上的租约（凭据行上的不清，见“并发与事务边界”），把各取用行当前的取值移进待撤销表，把这份凭据在表里的各行全部标为须撤销，使用它的各使用者的 `sequence` 加一；随后撤销它们，并发布 `credential.credential.withdrawn`（REQ-credential-054、REQ-credential-068）。共用的取值留在凭据行上，不交出也不撤销。已经交给使用者的目录收不回：停用之后工具仍读写得到它，本模块只是不再把它交给新的使用者、不再刷新。`Enable` 清除标记并使各使用者的 `sequence` 加一（REQ-credential-055）。

**数量上限。** `Create` 与新建凭据的 `Begin` 在落行之前数出同一归属之下的凭据数：租户级的与 `tenant-max-credentials` 比，用户级的与 `user-max-credentials` 比，到了上限答 `ErrQuotaExceeded`。完成授权时再数一次，超限即丢弃刚换到的令牌而不撤销，会话置为失败。

**临期。** 续期循环每一轮查看 `expires_at` 不为空的凭据：截止时刻落在 `expiry-notice` 之内而 `expiry_notified` 不等于它的，发布 `credential.credential.expiring` 并记下；过了截止时刻而状态仍是 `valid` 的置为 `invalid`，原因 `expired`。`expires_at` 是续期与刷新都延长不了的截止时刻，由种类给出：取值的到期时刻与目录里令牌的到期时刻都不是它。没有续期器的取值型凭据不带 `expires_at`。

**后台动作的审计。** 续期、刷新、凭据失效没有发起它的调用。装配里有 `audit.Audit` 时，本模块自己为它们各记一行。后台循环里写的行上下文里没有身份，主体为空，由动作的名字表明出自本模块；在一次调用里写的行带着那次调用的身份：`Value` 里的首次签发是发起它的一方，钩子里删除凭据是发起那次移除或删除的操作者。明细只有标识：

| 动作 | 时机 |
|---|---|
| `credential.manager.value.issued` | 一个别名首次得到取值 |
| `credential.manager.value.renewed` | 一份取值经续期器换新 |
| `credential.manager.directory.refreshed` | 目录型凭据经种类刷新 |
| `credential.manager.credential.invalidated` | 凭据变为 `StateInvalid` |
| `credential.manager.credential.removed` | 因成员关系被移除或账户被删除而删除凭据 |
| `credential.manager.signature.made` | 一个使用者请求一份签名型凭据签名一次，成功或失败 |

这些审计行是尽力而为的：写不进时只记 `Error`，动作照常进行。

### 删除

`Delete` 依次做下面几件事，中途失败或进程退出之后由续期循环接着做，再调一次 `Delete` 也接着做：

1. 还有使用者在用它而 `Force` 为假，答 `ErrInUse`。否则在一个事务里把凭据置为正在删除：此后以新的别名或改指的别名引用它的 `Hold` 答 `ErrInvalidUse`，原有的别名照常留着，它的别名在 `Snapshot` 里是 `OutcomeNone`。同一个事务清空它的各取用行上的租约（凭据行上的不清），把各取用行当前的取值连同原件的状态移进待撤销表，把这份凭据在表里的各行全部标为须撤销，使用它的各使用者的 `sequence` 加一，并删除以它为对象的授权会话。
2. 有使用者受影响时发布 `credential.credential.withdrawn`。
3. 撤销待撤销表里它的各行；原件连同共用的取值经 `Renewer.Discard` 交给续期器处置。删除时撤销与处置各只试一次，失败只记日志，这些行随凭据一并删除，不留着重试。
4. 目录型凭据：在待回收表里记下这个目录与此刻，再清空目录里的内容，留下空目录。清空由本模块自己做，不经种类：不跟随符号链接，符号链接、管道等任何类型的条目都删。清空之前拿工具的锁至多等 `renew-timeout`，等不到照样清。此后目录扫描每一轮都把待回收的目录再清空一遍：仍拿着它的使用者那里，工具可能又往里写。待回收的目录在取用表里再没有指向这份凭据的行时删除，待回收表里的行随之删除：还拿着它的使用者被释放、或重新登记时去掉了这个别名之后。
5. 删除凭据行。指向它的各取用行留着，标为所指的凭据已被删除，取值清空：这个使用者的别名还在，只是给不出东西，直到它被释放或重新登记时去掉这个别名。

删除即物理删除它的凭据行（含原件、共用的取值与快照）、各取用行里的取值、待撤销行与授权会话，不留墓碑（REQ-credential-057）；取用行本身留到使用者去掉它。目录型凭据不登出：登出要运行工具，本模块清空目录即止；还有使用者拿着的目录清空之后留着，是一个空目录。内置的 OAuth 续期器在 `Discard` 里对刷新令牌与当前的访问令牌各撤销一次，提供方配置了撤销地址时才做（[REF-rfc7009](../../../references.md)）。

### 签名型凭据

签名型凭据的私钥不离开平台（[ADR-credential-signing-without-key](../../../adr/adr-credential-signing-without-key.md)）。它与取值型凭据同样登记与替换：`Create` 与 `Replace` 给出种类声明的字段，状态恒为 `StateValid`，`Replace` 之后下一次 `Keys` 交回的就是新的公钥。它没有取值，不续期，不进待撤销表。

| 方法 | 对签名型的别名 |
|---|---|
| `Value` | `ErrInvalidUse` |
| `Directory`、`Preview` | 不交回目录；`Directory` 答 `ErrInvalidUse` |
| `Snapshot` | 可以签名时 `OutcomeSigner`；不能时 `OutcomeNone` 带原因 |
| `Keys`、`Sign` | 见下；对取值型与目录型的别名答 `ErrInvalidUse` |

- `Keys` 交回这份凭据此刻能用来签名的各把公钥。
- `Sign` 以 `SignRequest.Key` 指明的那一把对 `Data` 签名，交回 SSH agent 协议里的签名（[REF-rfc9987](../../../references.md)）。凭据里没有这一把答 `ErrUnknownKey`。
- 下列情形之下两者都答 `ErrUnavailable`：凭据被停用、正在删除或已被删除，所归的账户被停用，成员关系被暂停，种类不在启用的模块里，种类所依赖的配置已不在，租户已停用或已删除。每一次签名都重新判断，停用即刻生效；取值型凭据“交出过的可以继续用”的规则对它不适用。
- 使用许可照常在 `Hold` 判断。
- 本模块不解释也不限制 `Data`：签的是一次 SSH 登录、一个 git 提交还是别的什么，由持有签名入口的一方决定。

**每一次使用私钥都留痕，不论由谁发起。** 装配里有 `audit.Audit` 时，每一次 `Sign` 记一行 `credential.manager.signature.made`，成功与失败都记；明细是使用者、凭据标识、那把密钥的指纹与结果，不含待签的数据与签名。行的对象是使用者，写作“类别:标识”，与交付模块应答行的对象同形，按对象一次能查出同一环境的应答与签名。审计写不进只记 `Error`，不挡签名。协议里的签名请求不带目标主机；`SignRequest.HostKey` 不为空时明细另有服务器主机公钥的指纹，它出自发起的一方，本模块不验证，查的人拿它到自己的 known_hosts 里反查主机名。

种类经 `Kind.Signer` 实现：

```go
type Signer interface {
    // Check 在 Create 与 Replace 时调用；字段不合用答错误，凭据不落下。
    Check(ctx context.Context, s Support, owner Owner, fields map[string][]byte) error
    // Available 说明这份凭据此刻可否用来签名；不可时给出原因。它只看字段与配置。
    Available(ctx context.Context, s Support, state map[string][]byte) (Reason, bool)
    Keys(ctx context.Context, s Support, state map[string][]byte) ([]PublicKey, error)
    Sign(ctx context.Context, s Support, state map[string][]byte, r SignRequest) ([]byte, error)
}
```

准入条件：`Keys` 与 `Sign` 不把私钥写进交回的任何东西、日志与错误里；`Sign` 对不认识的 `Flags` 答错误，不忽略；`Check` 与 `Available` 不联系第三方，也不连任何套接字。

`Get`、`List` 与 `Snapshot` 经 `Available` 得出签名型凭据的 `Unavailable` 与别名的原因，`Keys` 与 `Sign` 在动手之前同样先问它：查到的与签名时得到的因此一致。

内置的签名型种类：

- `ssh-key` 的 `Check` 解析私钥，解不开、口令不对即答 `ErrInvalidSpec`。
- `ssh-agent` 的 `Check` 核对 `agent` 是配置里声明的名字、凭据所在的租户在它的 `tenants` 里、`fingerprints` 各项合格式，并且只接受归租户的凭据：归用户的答 `ErrInvalidSpec`。`fingerprints` 是各把密钥指纹的文本，以空白或逗号分隔，每项写作 `SHA256:` 加不带填充的 base64。主机上的密钥属于部署，登记它因此要有管理凭据的权限，不经给成员自己的途径。归租户的凭据不按成员限制使用：部署者把一个租户列进 `tenants`，这个租户里任何成员发起的工作都可以用这把密钥签名，哪些工作可以用它由业务模块判断。它的 `Available` 重查名字与 `tenants`，已不符合的原因是 `provider-missing`，`Keys` 与 `Sign` 随之答 `ErrUnavailable`：部署者收回许可之后，已登记的凭据随即不能再签，查询凭据也看得到。套接字连不上、agent 里没有所要的密钥时凭据的状态不变，`Keys` 与 `Sign` 答 `ErrUpstream` 或 `ErrUnknownKey`。
- 以 `ssh-add -h` 限定了目标主机的密钥不在支持之列：那样的密钥要 agent 自己收到 `session-bind@openssh.com` 才肯签，本模块不向它转发这个扩展。

### 目录型凭据

**交给使用者。** `Directory` 交回目录在本进程文件系统上的位置，使用者把它交给工具：挂进执行环境，或让工具直接以它为配置目录。一份凭据可以交给任意多个使用者，它们与本模块共用这一个目录。凭据不可交出时答 `ErrUnavailable`：停用的凭据不进新的使用者。凭据的目录不存在时，`Directory` 与 `Preview` 先把它建回来：有快照按快照，没有快照建空目录。建回之前先核对根的标记文件，标记不符即这个根没有挂上，不建。按快照建回时先在旁边的一个临时目录里写好全部文件，再把它改名到位：监听不会看到一个建到一半、里面没有登录的目录。

**目录里的内容是不可信的输入。** 目录由执行环境里不受信任的代码读写，它可以把其中的文件换成符号链接、管道或任意大的文件。本模块与种类对目录的每一次访问都守这几条：

- 经 `credential.Dir` 访问：它是本模块对一个凭据目录的受限句柄，逐级打开而不跟随任何一级符号链接，路径上有符号链接即失败，解析不出目录之外的位置；
- 只读写普通文件，符号链接、管道、设备与套接字都跳过，快照里不收它们；
- 先看大小再读，属于凭据的内容合计超过 `snapshot-limit` 即不读入内存；
- 一份凭据的一次扫描以 `renew-timeout` 为时限。

**监听与快照。** 本模块监听 `directory-root` 之下各凭据的目录，另按 `scan-interval` 扫描。发现变化时调种类的 `Inspect`，算出属于凭据的内容的摘要：

- 凭据正在删除的跳过：清空目录不是登出。
- 摘要与凭据行上的相同即结束。多个副本看到同一次变化时，以“摘要仍是我读到的旧值”为条件更新，只有一个副本生效。
- 凭据的目录本身不存在：不改状态，不动快照，照上面的办法把目录建回来。
- 种类报告登录可用：状态为 `valid`，更新账号与截止时刻，版本加一，保存新的快照。账号与记下的不同时另发布 `credential.account.changed`。
- 种类报告登录已失效，或登录不存在而凭据此前是 `valid`：状态为 `invalid`，原因分别是 `rejected` 与 `logged-out`，发布 `credential.credential.invalidated`，并清空快照：那份登录在第三方那里已经作废，目录此后丢失时不把它建回来。
- 登录不存在而凭据此前是 `empty`：不变。
- 通用种类不调 `Inspect`：目录非空即 `valid`，变空即 `empty`，不判断失效。

状态变了的，使用它的各使用者的 `sequence` 加一。读目录时文件正在被工具改写的，下一次通知或扫描会再读一次。

**刷新。** 刷新经“续期”的入口进行，时机是：`Directory` 时种类报告令牌已不可用；目录闲置超过闲置间隔。闲置间隔取 `kinds.<种类>.idle-after`，没有配置时取种类给出的值。闲置从摘要最近一次变化的时刻与最近一次刷新成功的时刻里较晚的一个算起：变化不久的目录有工具在用，工具自己会续；刚刷新过而工具没有改写文件的目录不在下一轮又被刷新。`Directory` 时的刷新不看它。刷新在凭据行的租约之内调种类的 `Refresh`，由种类决定怎样做：

- 要运行官方工具的种类（`DirKind.NeedsRunner` 为真）经 `Runner`，以凭据行上记下的运行身份把目录交给工具，运行一条让工具自己续上登录的命令。互斥由工具自己的锁完成，本模块在此期间不持有工具的锁。
- 平台本身就是这份登录的 OAuth 客户端的种类先经 `Lock` 拿工具的锁，重读目录，令牌仍然不可用才刷新，把新值写进目录后放锁。

刷新失败不改变凭据的状态，`Directory` 照常交回位置；模块正在停止时被打断的后台刷新不算一次尝试，见“续期”的第 6 步；刷新之后 `Inspect` 报告登录已失效的，凭据变为 `StateInvalid`。`credential.manager` 在每一轮目录扫描时调 `Runner.Sweep`。

**本模块写目录。** 按快照把目录建回来，以及删除时清空目录，先经种类的 `Lock` 拿工具的锁；通用种类没有锁。写入逐个文件以“写临时文件再改名”完成，不整个替换目录：整个目录改名之后，已经拿着它的使用者看到的仍是旧的那一个。目录被删除之后再建回，已经拿着它的使用者仍停在已删除的那一个上，写入失败，直到重新挂上它；在沙箱载体上，这要等沙箱下一次恢复。

### 租户与成员

**租户的边界。** 除根表之外各表都内嵌 `tenant.Model`，目录按租户分开。一个使用者只能取用本租户的凭据。

**后台循环逐个租户进行。** 续期循环与目录扫描在 `tenant.CrossTenant(ctx)` 下读出到期的行与各目录所属的租户，再进入那个租户做事。续期、签发与刷新经 `Enter` 进入，进不去的租户跳过。撤销的重试、没有做完的删除、待回收目录的再清空与删除、成员离开的清除经 `EnterRegistered` 进入，租户停用期间照常进行：它们只收回，不向第三方取任何新的东西。`EnterRegistered` 对已删除的租户同样放行，因此这些动作事先以 `TxCatalog.GetTx` 排除已删除的租户，账户被删除时它的个人租户里的清除除外。

**已删除的租户，本模块不为它做任何事。** 后台循环整个跳过它的凭据、取用与待撤销行；`Release` 对它的使用者直接返回 nil，行留在原处，不撤销：已删除的租户不再引起对第三方的任何请求。唯一的例外是账户被删除时它的个人租户，见“成员离开”。停用的租户恢复启用之后，过期的取值在下一轮续上。

**成员离开。** `MembershipRemoved` 删除该用户在这个租户里的用户级凭据与他新建凭据而尚未完成的授权会话，`AccountDeleted` 对该账户在各租户里的同样处理，步骤与 `Force` 为真的 `Delete` 相同。两者幂等，账户在租户里已无凭据时返回 nil；`AccountCreated` 不做任何事。**账户被删除时，它的个人租户里的凭据全部清除并撤销，归用户的与归租户的都在内。** 平台在删除账户的同一个事务里给个人租户写下墓碑，钩子运行时这个租户已是已删除；这些凭据是注销者本人在第三方的登录，不随“已删除的租户不做任何事”留在库里。个人租户由 `personal.TenantID` 从账户标识得出。`AccountDeleted` 对它经 `EnterRegistered` 进入，不查租户的状态，并且一次做完：指向这些凭据的取用行一并删除，目录当场删除而不进待回收表；待回收表里这个租户此前留下的各行连同目录也一并删除。`EnterRegistered` 答 `tenant.ErrInvalidTenant` 即这个账户没有个人租户，服务账户就是这样，钩子按无事可做返回 nil。这个租户的执行环境随租户的删除而销毁，不必为它们留着空目录。对别的已删除的租户仍然跳过。钩子在成员关系与账户的事务提交之后被调用，它失败时那次调用答清理未完成，重试补完。

进程在钩子执行之前退出的，由事件的订阅补上，订阅与钩子共用同一段清除。订阅另守这几条，因为事件至少投递一次、先后不定，组织删除时平台也为每个成员发布同样的事件：

- `authn.membership.changed` 只处理 `removed`、`suspended` 与 `resumed`。
- 事件所属的租户已删除即不做任何事：已删除租户的凭据留在原处。组织删除时成员关系与租户的墓碑在同一个事务里写下，而名册的 `Get` 与 `Enter` 读的是本副本的快照，可能还是删除之前的；因此订阅在删除凭据之前经 `TxCatalog.GetTx` 读租户表里此刻的状态。读不出时不删。
- 处理 `removed` 之前经 `authn.Memberships.Membership` 读该账户此刻在这个租户里的成员关系：有成员关系的不删，被暂停的也算有；读不出时不删。

**停用与暂停。** `AccountDisabled` 把该账户在各租户里的用户级凭据标为 `account-disabled`，`AccountEnabled` 清除标记（REQ-credential-059）。成员关系的暂停与恢复没有钩子，由 `authn.membership.changed` 的 `suspended` 与 `resumed` 置上与清除 `membership-suspended`（REQ-credential-067）。`authn.account.status-changed` 的订阅补上钩子没有做完的部分。订阅在置上或清除标记之前经 `authn.Accounts` 与 `authn.Memberships` 读当前的状态，以当前的状态为准，不以事件里的为准。完成授权与 `Create` 落行时同样读一次，账户已停用或成员关系已暂停的新行带着标记落下。标记每一次改动都使用它的各使用者的 `sequence` 加一。装配里没有 `authn.Accounts` 与 `authn.Memberships` 时，订阅以事件里的状态为准。

**定期核对。** 事件总线不重投处理失败的事件，暂停与恢复又只有事件这一条途径，因此事件只是使处置来得快，不是处置成立的依据。续期循环每隔 `scan-interval` 取出有用户级凭据的各（租户，用户），经 `TxCatalog.GetTx` 跳过已删除的租户，账户已被删除者的个人租户除外：核对另外取出已删除、还有凭据行或待回收行、并且 `personal.IsPersonalTenantID` 为真的各租户，照上面的办法清除，归租户的凭据也在内；个人租户的墓碑只由账户的删除写下，不必再去查账户；再经 `authn.Memberships.Membership` 与 `authn.Accounts.Get` 读当前的成员关系与账户状态：没有成员关系的按“成员离开”清除，有成员关系而不在活动的置上 `membership-suspended`，标记与当前状态不符的改正。成员关系要用 `Membership` 读，它分得清没有与被暂停；`IsMember` 把两者都答作不是成员，照它做会删掉被暂停成员的凭据。读不出时不删、不改。出自口令表的主体没有成员关系的行，核对与 `removed` 的处理都跳过它们。核对是幂等的，各副本各做各的，不设租约；它与钩子并发时可能以读到的旧状态覆盖钩子刚写下的标记，下一次核对改正，偏差至多持续一个 `scan-interval`。装配里没有这两个功能时不做核对，漏掉的事件无从补上，启动诊断写明。

### 诊断与指标

**日志。** `credential.manager` 取可选的 `log.Logger`。任何一条日志都不含字段的取值与授权的 `state`、`code` 与设备码（REQ-credential-004），凭据、使用者与授权会话以标识出现。第三方交回的错误只取归类之后的原因写进日志、`LastError` 与 `InvalidReason`，不取它的正文。它在这些时刻各写一行，字段名固定：

| 事件 | 级别 | 字段 |
|---|---|---|
| 启动诊断：没有 `Runner`、没有事务发件箱、没有 `authn.Accounts` 或 `authn.Memberships`、没有配置 `directory-root`、标记文件不在 | `Info` | `missing` |
| 一次续期失败 | `Warn` | `credential_id`、`holder_kind`、`holder_id`、`cause`、`attempts` |
| 取值到期仍未续上 | `Error` | `credential_id`、`holder_kind`、`holder_id` |
| 凭据变为失效 | `Warn` | `credential_id`、`tenant_id`、`reason` |
| 目录型凭据刷新失败 | `Warn` | `credential_id`、`cause` |
| 目录里的账号变了 | `Warn` | `credential_id` |
| 目录里有被跳过的符号链接或特殊文件 | `Warn` | `credential_id` |
| 内容超过 `snapshot-limit` 而没有保存快照 | `Warn` | `credential_id`、`bytes` |
| 向第三方撤销失败 | `Warn` | `credential_id`、`cause` |
| 一份须撤销的取值到了尝试的上限而放弃 | `Error` | `credential_id` |
| 续期循环处理不了一行 | `Error` | `tenant_id`、`credential_id`、`cause` |
| 删除时清空或删除目录失败，留给目录扫描 | `Warn` | `tenant`、`credential_id`、`cause` |
| 没拿到工具的锁就清空目录 | `Warn` | `credential_id`、`cause` |
| `Runner.Sweep` 失败 | `Warn` | `cause` |
| 进不去一个租户，它的待回收行这一轮不处理 | `Warn` | `tenant_id`、`cause` |
| 一条待回收行处理不了 | `Warn` | `credential_id`、`tenant_id`、`cause` |
| 核对读不出一个用户的成员关系或账户 | `Warn` | `tenant_id`、`user` |
| 处理一个 `authn` 事件失败，错误交还分发层 | `Warn` | `event`、`tenant_id`、`cause` |
| 模块正在停止时一次后台续期或刷新被打断，不计入 | `Debug` | `credential_id` |
| 撤销所在的 `ctx` 已被取消时一次撤销失败，不计入 | `Debug` | `credential_id`、`cause` |
| 续期循环处理一份凭据时发现它已被别的途径删除，不算处理不了一行 | `Debug` | `tenant_id`、`credential_id`、`step` |
| 跳过已停用或已删除的租户 | `Debug` | `tenant_id` |
| 续期循环的一轮结束 | `Debug` | `duration_ms`、`renewed`、`failed` |

模块正在停止或调用方已取消时，下列失败只记 `Debug`。判断都看所在的 `ctx` 是否已被取消，期限已过不算。

- 续期循环处理不了一行；删除时清空或删除目录失败；没拿到工具的锁就清空目录；`Runner.Sweep` 失败；进不去一个租户，它的待回收行这一轮不处理；一条待回收行处理不了；核对读不出成员关系或账户。
- 向第三方撤销失败，并且这一次不计入次数，见“核心数据结构”里的待撤销表。
- 一次续期失败、取值到期仍未续上、目录型凭据刷新失败，并且这一次不计入次数，见“续期”的第 6 步。这一条只管后台的调用在模块正在停止时的失败；前台的调用方取消之后的失败照常记 `Warn` 或 `Error` 并计入。
- 处理一个 `authn` 事件失败，错误照常交还分发层。所在的 `ctx` 是投递所用的上下文，事件总线 `Stop` 的宽限期耗尽时它被取消，判据与分发层处理订阅者错误的相同（见 [design-event](../event/design-event.md#投递承诺的下界)）。

接口各方法返回给调用方的错误不另写日志。

**指标。** 装配里有 `observability.MeterProvider` 时报下列指标，标签里没有凭据与使用者的标识：

| 指标 | 类型 | 标签 |
|---|---|---|
| `credential.credentials` | 当前值 | `form`、`state`、`unavailable` |
| `credential.holders` | 当前值 | `kind` |
| `credential.renewals` | 计数 | `kind`、`outcome`（`ok`、`retry`、`rejected`、`bad-params`，模块正在停止而续期被打断时的 `canceled`） |
| `credential.refreshes` | 计数 | `kind`、`outcome`（`ok`、`failed`、`invalid`，模块正在停止而后台刷新被打断时的 `canceled`） |
| `credential.signatures` | 计数 | `kind`、`outcome` |
| `credential.revocations.pending` | 当前值 | 无 |
| `credential.renewal.duration` | 分布 | `kind` |

## 错误与失败语义

| 情形 | 结果 |
|---|---|
| 新出现或改指的别名引用不存在或正在删除的凭据，共用取值的凭据带了 `Params`，`RenewBefore` 越域，运行身份与本进程的 uid 或凭据记下的不同 | `ErrInvalidUse`，取用不落下 |
| 用户级凭据在本人不在场时使用而 `Unattended` 为假 | `ErrNotPermitted`，取用不落下 |
| 续期失败，上一份取值未到期 | 使用者无感知；照旧交出上一份取值 |
| 续期失败，上一份取值已到期 | `Value` 答 `ErrUpstream`，`Snapshot` 里是 `OutcomeNone`；发布 `credential.renewal.failed` |
| 续期器答 `ErrRejected` | 凭据变为 `StateInvalid` |
| 续期器答 `ErrBadParams` | 凭据的状态不变；这个别名给不出取值，原因在 `Snapshot` 与 `Value` 的错误里 |
| 凭据不可交出、已失效而取值已到期，或正在删除 | `Value` 与 `Directory` 答 `ErrUnavailable` |
| `Complete` 的 `state` 找不到会话，会话已过期，或归属不符 | `ErrNotFound` |
| 重新授权的目标凭据不存在、归属不同或不是经同一个提供方授权得到的 | `ErrNotFound` |
| 重新授权得到另一个账号，或账号读不出 | `ErrAccountChange`，原件不变 |
| 删除还有使用者在用的凭据而没有要求强制 | `ErrInUse` |
| 建立凭据时数量已到上限 | `ErrQuotaExceeded` |
| 名字在同一归属之内重复 | `ErrNameTaken` |
| 给出的 `ID` 仍被凭据、待回收行或取用行引用 | `ErrIDTaken`，同时满足 `ErrInvalidSpec` |
| 目录型凭据的根没有配置或没有挂上 | `Directory` 答 `ErrUnsupported` |

`Hold`、`Release`、`Disable`、`Enable` 与 `Delete` 是幂等的。

### 非保证

- **拿着取值不放的使用者用不上新值。** 原件被替换、取值被续期之后，要再调一次 `Value` 才拿得到。
- **续期器交回的新状态可能丢失。** 第三方已经应答而事务没有提交时，这份凭据要重新授权，那一次新签的取值也无从撤销。
- **撤销是尽力而为的。** 进程在签发之后、落库之前退出，第三方的撤销接口一直失败，或到了尝试的上限，对应的取值在第三方那里有效到它自己过期。共用的取值从不单独撤销，只在凭据被删除时随原件一并处置。
- **停用收不回已经交出的目录。** 拿着它的工具照常读写，直到使用者不再使用它。
- **忘了释放的使用者一直留着。** 它挡住不带强制的删除，直到有人释放它。
- **共用一份取值的凭据，第三方在刷新时作废上一份取值的，各使用者在再来取之前拿着已作废的值。**
- **取用落下之后，以这个使用者来取值的调用不再判断使用许可。** 见“使用许可”。
- **数量上限在并发的建立之下可能被越过。** 先数后插之间没有锁。
- **目录型凭据只能在同一台主机上共用。** 工具的锁只在同一个文件系统上有效。
- **共用一个目录的使用者里，任何一处登出，登录对所有使用者失效；它们看得到彼此留在该目录里的全部内容。**
- **有截止时刻的登录，刷新不能延长。** 到期之后凭据变为 `StateInvalid`，只能重新登录。
- **快照不是原件的实时副本。** 目录损坏时按快照恢复得到的可能是工具已经刷新掉的旧令牌，此时凭据在下一次使用时变为 `StateInvalid`；内容超过 `snapshot-limit` 的凭据没有快照可恢复。
- **收回与删除收不回使用者已经拿到的值。** 按使用者签发的取值在撤销时失效；其余的值在第三方那里继续有效，直到凭据的主人作废它。
- **成员与账户的标记可能短暂地与事实不符。** 见“定期核对”。
- **没有事务发件箱时，本模块的事件在进程退出时可能丢失。** 变更序号不受影响：它随状态的写入落库。

## 并发与事务边界

- **续期的租约。** 凭据行与取用行各带随机的持有者标记 `lease_holder` 与期限 `lease_until`。续期的成功与失败都只在标记仍是本次的时才落库，放租约同样以它为条件：持有者停顿到租约过期、别的副本已经续过之后，它的结果作废，不覆盖别人的。`renew-timeout` 与 `refresh-timeout` 都小于 `lease-duration`。
- **清空租约。** 清空一行的租约即把 `lease_holder` 与 `lease_until` 一并清空，此后任何一方可以立即取得它。只清标记而留着期限，后来的续期要等到期限过去。
- **使在途的续期作废。** 作废的手段是清空行上的租约，在途的续期提交时落入“续期”第 5 步的第 2 种情形。清哪些行按操作定，因为共用取值的凭据续期时第三方已经把旧的原件状态作废，丢掉这次的结果就丢掉了授权：
  - `Replace` 与重新授权清空凭据行与它的各取用行：原件已经换了，旧原件的续期结果没有用，旧原件被拒也不会把新原件标为失效。作废的共用取值只丢弃，不撤销。
  - `Release` 只清空这个使用者自己的取用行，不碰凭据行：别的使用者还在用这份凭据。
  - `Disable` 清空它的各取用行，不清凭据行：凭据行上在途的续期照常把新状态与新取值写下，取值不交出。
  - `Delete` 清空它的各取用行，不清凭据行；凭据行上在途的续期提交时落入第 1 种情形，新状态交给 `Discard`。
  - `Hold` 重置一个别名的取用行时清空它的租约：在途的续期是为原来的凭据或原来的 `Params` 做的，结果不能写进已改指的行。
- **事务。** 取用行与变更序号的改动在一个事务里；续期器的新状态、新取值、移进待撤销表与变更序号在一个事务里；对第三方的撤销在事务之外，失败由续期循环补上。
- **`Release`。** 在一个事务里清空这个使用者各取用行的租约，把各取用行当前的取值移进待撤销表，把表里属于它的各行全部标为须撤销，删除取用行与使用者行；随后撤销。
- **成员离开与 `Hold` 并发。** 凭据先被置为正在删除；`Hold` 在自己的事务里锁住凭据行并重查，新出现或改指的别名答 `ErrInvalidUse`。
- **目录。** 目录的内容不在任何数据库事务之内。本模块对目录的写入在工具的锁之内逐个文件以改名替换完成；快照以摘要为条件更新。

## 扩展点

种类是模块以资源声明的（[ADR-module-resources](../../../adr/adr-module-resources.md)），资源类型是 `credential.Kind`，`credential.manager` 是消费点。取材域是启用的模块：一个模块被编进二进制而没有启用时，它声明的种类不可用，属于它的凭据是 `kind-missing`。启用的模块里有同名的种类，启动失败。

```go
type Kind struct {
    Name     string
    Form     Form
    Auth     bool     // 为真的种类只能经 Authorizer 建立
    FreeForm bool     // 为真时登记的字段任意，使用者拿到的就是登记的各字段
    Inputs   []string // FreeForm 为假时登记要给的字段
    OptionalInputs []string // 登记时可以另给的字段
    Outputs  []string // FreeForm 为假时取值里的字段
    Renewer  Renewer  // 取值型：为 nil 即静态凭据
    Dir      DirKind  // 目录型：为 nil 即通用种类
    Signer   Signer   // 签名型
}
```

资源在 `init` 期登记，取不到日志、时钟与出站客户端，这些由 `credential.manager` 在每次调用时经 `Support` 交给种类：

```go
type Support struct {
    HTTP *http.Client // 受限出站客户端
    Now  func() time.Time
    Log  log.Logger   // 可能为 nil
    // Config 与 ConfigList 读本种类在 kinds.<种类> 之下的配置，键是其下的路径；后者读列表。
    Config     func(key string) (string, bool)
    ConfigList func(key string) ([]string, bool)
    Tenant string // 这次调用所在的租户
}

type Renewer interface {
    Renew(ctx context.Context, s Support, state map[string][]byte, params map[string]string) (Renewed, error)
    Revoke(ctx context.Context, s Support, state map[string][]byte, fields map[string][]byte) error
    // Discard 在原件被删除时调用；value 是共用的那一份取值，没有时为 nil。
    Discard(ctx context.Context, s Support, state, value map[string][]byte) error
    PerHolder() bool
}

type Renewed struct {
    Fields    map[string][]byte // 交给使用者的取值
    IssuedAt  time.Time         // 零值取调用返回的时刻
    ExpiresAt time.Time         // 零值表示不到期
    State     map[string][]byte // 非空表示原件变了
    Account   string            // 读得出时非空
    Deadline  *time.Time        // 原件的截止时刻，读得出时非 nil
}
```

续期器的下列性质决定它在使用一侧的全部差别：

| 性质 | 取值 | 例子 |
|---|---|---|
| `PerHolder` 为真，`State` 恒为空 | 每个使用者的每个别名各得一份取值，不再使用时撤销 | 以应用的私钥为每个使用者签一枚短期令牌 |
| `PerHolder` 为假，`State` 随刷新变化 | 一份凭据的全部取用共用一份取值，取用不能带 `Params` | OAuth 的刷新令牌换访问令牌 |

目录型的专用种类实现：

```go
type DirKind interface {
    Files() []string                                        // 目录里属于凭据的路径，空表示整个目录
    Inspect(dir Dir) (DirState, error)
    Lock(ctx context.Context, dir Dir) (release func(), err error) // 工具的锁
    Refresh(ctx context.Context, s Support, dir Dir, run Runner, spec RunSpec) error
    IdleAfter() time.Duration                               // 闲置多久刷新一次的缺省值
    NeedsRunner() bool                                      // 刷新要不要运行官方工具
}

// Dir 是对一个凭据目录的受限句柄。name 是目录之内的相对路径；路径上任何一级是符号链接、
// 末级不是普通文件，各方法都失败。它不给出目录在主机上的路径。
type Dir interface {
    List() ([]fs.FileInfo, error)                             // 目录里的普通文件，带相对路径与大小
    ReadFile(name string, limit int64) ([]byte, error)        // 超过 limit 即失败，不读入
    WriteFile(name string, mode fs.FileMode, data []byte) error // 写临时文件再改名
    Remove(name string) error
    Mkdir(name string) error                                  // 建目录式的锁用它
    Rmdir(name string) error
    Touch(name string) error
    Flock(ctx context.Context, name string) (unlock func(), err error) // 对目录里的一个普通文件加 flock(2) 文件锁，与 fcntl 记录锁互不可见
}

type DirState struct {
    Login    LoginState // LoginAbsent、LoginUsable、LoginDead
    Stale    bool       // 令牌已过期或即将过期，要刷新才可用
    Account  string
    Deadline *time.Time // 登录的截止时刻，刷新延长不了
}
```

本模块内置这些种类：

| 名字 | 形态 | 登记的字段 | 交给使用者的字段 | 续期 |
|---|---|---|---|---|
| `static` | 取值型 | 任意具名字段 | 与登记的相同 | 无 |
| `oauth` | 取值型，只能经 `Authorizer` 建立 | 无 | `access_token`、`token_type` | 按 `providers` 的配置以刷新令牌换访问令牌，各取用共用。提供方不交回到期时刻时取值不到期、不续。保存的状态里没有刷新令牌时，访问令牌的到期时刻就是原件的截止时刻，到了即失效。一次刷新的应答里没有新的刷新令牌，即沿用原来的那一枚（[REF-rfc6749](../../../references.md)）。保存的原件状态有 `provider` 与（有时）`refresh_token` 两个键，`provider` 是授权所用的提供方的名字。 |
| `directory` | 目录型，通用 | 无 | 不适用 | 不刷新 |
| `ssh-key` | 签名型 | `private_key`，OpenSSH 格式的私钥；可选的 `passphrase` | 不适用 | 私钥加密存库，由本模块签名；见“签名型凭据” |
| `ssh-agent` | 签名型 | `agent`，配置里声明的一个 agent 的名字；可选的 `fingerprints`，只用其中列出的各把 | 不适用 | 不存任何秘密，只接受归租户的凭据。`Keys` 与 `Sign` 转给那个 agent 的套接字，本模块读不到私钥；见“签名型凭据” |

由根凭据签发短期令牌的种类与认识某种工具登录的目录型种类不在本模块之内，由别的模块声明。

准入条件：

- `Renew` 不保留调用之间的内存状态，要保存的都经 `Renewed.State` 交回。
- `Renew` 把第三方明确拒绝这份原件答作 `ErrRejected`，明确拒绝这次的参数答作 `ErrBadParams`，其余一律按暂时的失败交回；客户端自己的配置错误不答 `ErrRejected`。
- `Renew`、`Revoke` 与 `Discard` 交回的错误不带第三方应答的正文。
- `Revoke` 与 `Discard` 尽力而为，可以重复调用；它们失败不阻止后续的步骤。
- `DirKind` 的各方法只经交给它的 `credential.Dir` 访问目录。
- `Discard` 对交给它的取值与原件各撤销一次；它是唯一会撤销共用取值的地方。
- `Inspect` 只读目录，不改动它；读到不合格式的内容按登录不存在处理，不 panic。
- `Lock` 与工具自己的锁互斥，并在持有期间使工具把它看作有效的锁。
- `Refresh` 运行官方工具时不经 `Lock`，以交给它的 `RunSpec` 里的镜像与运行身份运行。
- `Deadline` 只在第三方或工具明确给出一个刷新延长不了的时刻时给出。

**新增一种消费方式不必改本模块。** 它给自己取一个使用者种类名，以 `Uses` 登记与取值；要跟上凭据的变化时，以 `Sequences` 比较变更序号，要跟得快时另交付一个 `Listener`。[credential.delivery](design-credential-delivery.md) 是这样的一种。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 接口与根包类型、种类的资源类型、哨兵 | 已实现 | `pkg/credential/credential.go` `Credentials`、`Spec`、`Owner`、`Patch`、`DeleteOptions`、`ListQuery`、`Credential`、`Form`、`State`、`Unavailable`、`KindInfo`；`pkg/credential/uses.go` `Uses`、`PublicKey`、`SignRequest`、`HolderSequence`、`Listener`、`Holder`、`HoldOptions`、`NeverIdle`、`User`、`Use`、`Value`、`Snapshot`、`UseState`、`Outcome`、`Reason`、`DirRef`、`Cursor`；`pkg/credential/authorizer.go` `Authorizer`、`AuthRequest`、`AuthSession`、`Flow`、`AuthStatus`；`pkg/credential/kind.go` `Kind`、`Support`、`Renewer`、`Renewed`、`Signer`、`DirKind`、`Dir`、`DirState`、`LoginState`；`pkg/credential/runner.go` `Runner`、`RunSpec`；`pkg/credential/events.go` `EventCredentialChanged`、`EventCredentialInvalidated`、`EventCredentialExpiring`、`EventCredentialWithdrawn`、`EventRenewalFailed`、`EventAccountChanged`、`CredentialChanged`、`CredentialInvalidated`、`CredentialExpiring`、`CredentialWithdrawn`、`RenewalFailed`、`AccountChanged`；`pkg/credential/errors.go` `ErrNotFound`、`ErrInvalidUse`、`ErrInvalidSpec`、`ErrNameTaken`、`ErrIDTaken`、`ErrUnknownKind`、`ErrNotPermitted`、`ErrUnavailable`、`ErrInUse`、`ErrQuotaExceeded`、`ErrAccountChange`、`ErrUnsupported`、`ErrPending`、`ErrAuthFailed`、`ErrUpstream`、`ErrAddressNotAllowed`、`ErrUnknownKey`、`ErrRejected`、`ErrBadParams` |
| 凭据的保管 | 已实现 | `pkg/credential/manager/module.go` `Module`；`pkg/credential/manager/config.go` `ModuleName`、`schema`；`pkg/credential/manager/create.go` `Create`；`pkg/credential/manager/replace.go` `Replace`；`pkg/credential/manager/modify.go` `Update`；`pkg/credential/manager/query.go` `Get`、`List`、`Kinds`、`Holders`；`pkg/credential/manager/models.go` `credentialRow`；`pkg/credential/manager/builtin_kinds.go` `builtinStaticKind` |
| 取用、变更序号与续期 | 已实现 | `pkg/credential/manager/uses_directory.go` `Preview`；`pkg/credential/manager/uses_hold.go` `Hold`；`pkg/credential/manager/uses_value.go` `Value`、`Refresh`；`pkg/credential/manager/uses_snapshot.go` `Snapshot`；`pkg/credential/manager/uses_release.go` `Release`；`pkg/credential/manager/uses_sequences.go` `Sequences`；`pkg/credential/manager/changes.go` `bump`、`notifyListeners`；`pkg/credential/manager/renew.go` `renew`、`renewDue`；`pkg/credential/manager/renew_commit.go` `commitRenewal`；`pkg/credential/manager/round.go` `renewRound`；`pkg/credential/manager/revoke.go` `revokeMarked` |
| 用户授权 | 已实现 | `pkg/credential/manager/auth.go` `Begin`、`Session`、`Cancel`、`Providers`；`pkg/credential/manager/auth_complete.go` `Complete`、`Poll`；`pkg/credential/manager/oauth.go` `oauthRenewer`；`pkg/credential/manager/builtin_kinds.go` `builtinOAuthKind`；`pkg/credential/manager/providers.go` `checkProviderAddresses` |
| 停用与启用、删除、数量上限、临期事件 | 已实现 | `pkg/credential/manager/modify.go` `Disable`、`Enable`；`pkg/credential/manager/withdraw.go` `credentialWithdraw`；`pkg/credential/manager/delete.go` `Delete`；`pkg/credential/manager/reclaim.go` `reclaimRound`；`pkg/credential/manager/create.go` `createCheckQuota`；`pkg/credential/manager/auth.go` `authCheckQuota`；`pkg/credential/manager/round.go` `renewRoundExpire` |
| 目录型凭据 | 已实现 | `pkg/credential/manager/builtin_kinds.go` `builtinDirectoryKind`；`pkg/credential/manager/uses_directory.go` `Directory`；`pkg/credential/manager/dirstore.go` `dirKeeper`、`ensure`、`rebuild`；`pkg/credential/manager/dir.go` `dirHandle`、`Flock`；`pkg/credential/manager/inspect.go` `inspectCredential`；`pkg/credential/manager/refresh.go` `refreshDirectory`；`pkg/credential/manager/snapshot.go` `snapshotCollect`；`pkg/credential/manager/scan.go` `scanRound`；`pkg/credential/manager/watch.go` `watchStart` |
| 成员关系与账户的钩子、定期核对 | 已实现 | `pkg/credential/manager/members.go` `MembershipRemoved`、`AccountCreated`、`AccountDeleted`；`pkg/credential/manager/markers.go` `AccountDisabled`、`AccountEnabled`；`pkg/credential/manager/members_events.go` `subscribeMembers`、`onMembershipChanged`、`onAccountStatusChanged`、`onAccountDeleted`；`pkg/credential/manager/reconcile.go` `reconcileMembers` |
| 后台动作的审计、诊断与指标 | 已实现 | `pkg/credential/manager/audit.go` `vocabulary`；`pkg/credential/manager/shared.go` `writeAudit`、`recordAudit`；`pkg/credential/manager/metrics.go` `newInstruments`、`recordRenewal`、`recordRefresh`、`recordSignature`；`pkg/credential/manager/gauges.go` `registerGauges` |
| 签名型凭据与内置的 `ssh-key`、`ssh-agent` 种类 | 已实现 | `pkg/credential/manager/kind_sshkey.go` `sshKeySigner`；`pkg/credential/manager/kind_sshagent.go` `sshAgentSigner`；`pkg/credential/manager/builtin_kinds.go` `builtinSSHKeyKind`、`builtinSSHAgentKind`；`pkg/credential/manager/signing.go` `Keys`、`Sign`；`pkg/credential/manager/signing_audit.go` `signingRecord` |
| 共享的受限出站客户端 `pkg/internal/egress` | 已实现 | `pkg/internal/egress/egress.go` `New`、`Options`；`pkg/internal/egress/address.go` `Permitted`、`admit` |
