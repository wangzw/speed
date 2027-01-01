# credential.delivery

本[模块](../../../glossary.md)把 [credential](design-credential.md) 保管的凭据送进执行环境，供其中的命令行工具使用。它拥有投放计划、沙箱或主机上实际写下了什么的记录、使两者一致的收敛流程、助手程序与它的调用约定，以及承接各种执行环境的载体接口；不拥有凭据本身、取值的续期与撤销、执行环境的生命周期。它是 `credential.Uses` 的一个使用者：每个执行环境是一个使用者，取值从核心取。读职责清单前应持有的一句话心智模型是：一个执行环境里应有什么由计划与此刻的取值算出，实际写下了什么另有记录，本模块反复使实际写下的追上应有的；送进去的内容那里的任何进程都读得到。

第一遍的次序是职责、术语表、外部接口契约、核心数据结构与核心算法与流程。载体、依赖、错误与失败语义、并发与事务边界、扩展点属查阅用。竞态情形（续期之后的重写与应用计划并发、多个副本同时收敛一个环境、恢复时的重写与进行中的收敛并发）是最后的自检项，与并发与事务边界一并核对。

## 职责

工具以什么形态、在什么位置取凭据由工具决定，调用方照工具的要求声明，本模块不取舍。凭据以明文进执行环境，本模块不在执行环境与第三方服务之间做代理（[ADR-credential-plaintext-delivery](../../../adr/adr-credential-plaintext-delivery.md)）。

- **按投放计划把凭据送进执行环境。** 调用方为一个环境给出完整的计划，本模块算出那里应有的文件与助手程序，记下实际写下的每一个路径，使两者一致；不一致的由后台循环继续收敛。
- **在取值变化之后重写。** 取值被续期、原件被替换、凭据被停用或恢复时，核心使这个环境的变更序号加一，本模块据此重写用到它的文件。
- **回答助手程序。** 工具运行助手程序取凭据时，本模块按工具的调用约定作答，交出此刻的取值。
- **把目录型凭据的目录交给环境。** 由载体决定怎样交：挂载，或给出位置。
- **经载体接口触达执行环境。** 写文件、删文件、问状态都经 `delivery.Carrier`；沙箱与主机上的一次运行各是一种载体。

### 非职责

- **不保证环境里的代码读不到凭据。**
- **不重启环境里的进程。** 取值变化之后，以环境变量拿着旧值的运行中的命令拿不到新值；要不要重启它由调用方决定。
- **不恢复环境里对已投放文件的改动。** 本模块写的文件整份归本模块，下一次重写时覆盖工具对它的改动。
- **不判断使用许可，不续期，不撤销。** 这些归核心，本模块经 `credential.Uses` 得到结果。
- **不创建、不销毁执行环境。** 环境由调用方或载体所属的模块管理；本模块只在它不存在之后清理自己的记录。
- **不为调用方发起的动作写审计行。** 根包声明审计动作的类型名，由宿主发布事件。助手程序的应答没有发起它的调用方，由本模块自己写，见“助手程序的调用约定”。

## 术语表

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 执行环境 | environment | 本文档与 `pkg/credential/delivery` | 命令行工具在其中运行、本模块可以往里写文件的一处地方，以载体的种类与标识指明。它同时是核心里的一个使用者。 |
| 载体 | carrier | 本文档与 `pkg/credential/delivery` | 一种执行环境的接入办法：怎样往里写文件、怎样把目录交给它、助手程序怎样连回来。 |
| 投放计划 | plan | 本文档与 `pkg/credential/delivery` | 调用方为一个环境给出的完整声明：用哪些凭据，各以什么形态出现在环境里的什么位置。 |
| 投放项 | item | 本文档与 `pkg/credential/delivery` | 投放计划里的一项：一个环境变量、一个文件或一个助手程序。 |
| 存活核对 | liveness check | 本文档与 `pkg/credential/delivery` | 本模块定期向载体问每个环境是否还存在，清理已不存在的环境留下的记录与取用。 |
| 助手程序 | helper | 本文档与 `pkg/credential/delivery` | 本模块放进环境的一个可执行文件。工具在需要凭据时按自己的调用约定运行它，它把这次调用原样转给本模块，再把本模块的应答原样交还工具。 |
| 收敛 | converge | 本文档与 `pkg/credential/delivery` | 使一个环境里实际写下的文件与助手程序同计划算出的应有内容一致的那一段流程。 |

## 外部接口契约

### 交付的功能

```go
type Deliveries interface {
    Prepare(ctx context.Context, kind string, p Plan) (Prepared, error)
    Apply(ctx context.Context, env Environment, p Plan) error
    Env(ctx context.Context, env Environment) (EnvResult, error)
    Sync(ctx context.Context, env Environment) error
    Forget(ctx context.Context, env Environment) error
    Status(ctx context.Context, env Environment) (PlanStatus, error)
    Withdraw(ctx context.Context, env Environment) error
}

// Environment 就是核心里的一个使用者：Kind 是载体的种类，ID 是环境在该载体之内的标识。
type Environment = credential.Holder

type Plan struct {
    OnBehalfOf string                    // 发起这次调用的用户；空表示本人不在场
    User       *credential.User          // 环境的运行身份；首次带 Dirs 时必填，此后为 nil 即沿用记下的
    Use        map[string]credential.Use // 别名 → 取用哪份凭据
    Items      []Item
    Dirs       []DirMount                // Apply 时为 nil 表示与这个环境已有的相同
}

type Item struct {
    Env    string        // Env、File、Helper 恰有一个非零
    File   *FileTarget
    Helper *HelperTarget
    Value  string        // Env 与 File 的模板
}

type FileTarget struct {
    Path string
    Mode fs.FileMode // 零取 0600
}

type HelperTarget struct {
    Path     string
    Protocol string  // 见“助手程序的调用约定”
    Socket   string  // Protocol 为 ssh-agent 时必填：签名入口的套接字在环境里的位置
    Routes   []Route
}

type Route struct {
    Host  string            // 空表示任意主机
    Slots map[string]string // 调用约定里的槽位 → 模板
}

type DirMount struct {
    Alias  string // Use 里的一个别名，所指须是目录型凭据
    Target string // 目录在环境里的位置
}

type Prepared struct {
    Dirs   []DirDeclaration
    Helper bool // 计划里有助手项；载体对环境的要求见各载体
}

type DirDeclaration struct {
    Alias       string
    Target      string
    Declaration any // 建立环境时要带上的声明，由载体给出；不需要时为 nil
}

type EnvResult struct {
    Env     map[string]string
    Missing []MissingEnv // 此刻给不出的环境变量
}

type MissingEnv struct {
    Name   string
    Reason string // 归类的原因
}

type PlanStatus struct {
    Items []ItemStatus
    Dirs  []DirStatus
}

type ItemStatus struct {
    Item      Item
    Delivered bool             // 文件与助手程序：应当存在，且环境里的内容与应有的一致；环境变量：此刻给得出
    Versions  map[string]int64 // 别名 → 已送达的内容所依据的凭据版本
    ExpiresAt *time.Time       // 已送达的内容里最早到期的取值的到期时刻
    Reason    string           // 没有送达的归类原因
}

type DirStatus struct {
    Mount  DirMount
    Lost   bool   // 所指的凭据已被删除
    Placed bool   // 已经放进环境
    Reason string // 凭据不可交出或失效的原因，或没有放成的原因
}
```

助手程序的应答，由承载调用的载体转来：

```go
type Helpers interface {
    Answer(ctx context.Context, env Environment, r HelperRequest) (HelperReply, error)
}

type HelperRequest struct {
    Path  string   // 助手程序在环境里的路径
    Args  []string // 工具给它的参数
    Stdin []byte   // 工具写进它标准输入的内容
    HostKey []byte // ssh-agent 约定：这条连接上报告的服务器主机公钥，没有时为 nil
}

type HelperReply struct {
    Stdout   []byte
    ExitCode int
}
```

哨兵：

```go
var (
    ErrInvalidPlan error // 计划不合法
    ErrUnsupported error // 装配或环境里没有这次调用所需的功能
    ErrNotFound    error // 环境没有计划，或环境已不存在，或计划里没有这个助手项

    // 由载体交回
    ErrNotRunning error // 环境存在而此刻写不进去，要等它恢复
    ErrBusy       error // 环境正被另一次操作占用，或暂时不可用，稍后重试
    ErrGone       error // 环境已不存在
)
```

`credential` 的哨兵原样透出：`ErrNotPermitted`、`ErrInvalidUse`、`ErrUpstream` 等。

各方法的行为：

- 全部方法在 `ctx` 的租户之内操作。载体的种类没有登记答 `ErrUnsupported`。
- `Prepare` 只看计划，不要求环境存在，不落下任何记录：校验计划，经 `Uses.Preview` 校验使用许可并取得各目录的位置，由载体给出建立环境时要带上的声明，交回这些与计划里是否有助手项。计划里有 `Dirs` 或助手项时必须先调它，再照它的结果建立环境。`Prepare` 之后、`Apply` 之前凭据被删除的，`Apply` 答 `credential.ErrInvalidUse`，调用方把刚建的环境销毁。
- `Apply` 使环境里的投放与计划一致，步骤见“应用计划”。它可以重复调用；`Use` 与 `Items` 都为空的计划撤回文件、助手程序与环境变量，目录不变。
- `Env` 交回此刻应并进新命令环境的环境变量。取值不足比例时核心先续期；给不出的列在 `Missing` 里，其余照常交回。
- `Sync` 要求把这个环境里的文件全部重写一遍，用于环境恢复之后。环境没有计划时返回 nil。
- `Withdraw` 撤回一个环境里本模块写下的全部文件与助手程序，不动核心里的取用：在环境租约之内把计划行标为已撤回，把各投放行应有的摘要置空，再按签名套接字、助手程序、说明文件、文件的次序逐行撤掉并删行：签名套接字的行经 `RemoveSocket`，其余的经 `RemoveFile`。已撤回的环境，`Helpers.Answer` 对它的任何调用都按没有凭据作答，签名的请求答失败：仍在运行的 `serve` 进程此后签不了名。全部删净才返回 nil，还有没删掉的答包裹成因的错误，可以重试。已撤回的环境不再收敛，下一次 `Apply` 清掉这个标记。它不经 `Uses.Hold`，租户已停用或已删除时照样可用，经 `EnterRegistered` 进入。它在环境要被关闭、而文件留在环境之外也够得着的地方时调用。
- `Forget` 在环境不再存在之后调用：经核心释放这个使用者，再删除它的计划与投放记录。环境没有计划时照样经核心释放：核心里可能留着一个登记了而计划没有写下的使用者。
- `Status` 交回每一项与每一条目录的情况。没有送达的项与没有放好的目录带归类原因，取值见下面的归类原因表。
- `Answer` 回答一次助手程序的调用。

`Status` 交回的归类原因取下列封闭集：

| 原因 | 情形 |
|---|---|
| `credential.Reason` 的取值：`pending`、`upstream`、`bad-params`、`missing-field`、`invalid`、`deleted`、`disabled`、`account-disabled`、`membership-suspended`、`kind-missing`、`provider-missing`、`tenant-disabled` | 核心给不出取值，原因照核心交回的 |
| `write-failed` | 写不进环境 |
| `unsupported` | 环境没有这种架构的助手程序，助手项留待下一次 |
| `place-failed` | 目录放不进环境 |
| `withdrawn` | 环境已撤回，`Status` 的各项都取它；投放行上没有这个取值 |

### 投放项与模板

`Item.Value` 与 `Route.Slots` 的取值是模板，语法由下列成分组成：

| 成分 | 含义 |
|---|---|
| `${别名.字段}` | 该别名所指凭据当前取值里的一个字段 |
| `${base64(…)}`、`${json(…)}`、`${url(…)}` | 对括号里的文本做 Base64、JSON 字符串转义或 URL 编码；括号里可以有字段引用，不能再有编码；括号里的 `)` 写作 `$)` |
| `${root}` | 环境的根在工具眼里的路径：沙箱里是空串，本机载体上是环境的根目录 |
| `${socket(路径)}` | 计划里那个 `ssh-agent` 约定的助手项的签名入口，工具该连的地址；见“签名入口” |
| `$$` | 一个 `$` |

不引用任何字段的模板是纯文本，用于让工具找到凭据的那一条配置。渲染的结果可以是空串：环境变量项就是一个值为空的环境变量，文件项就是一个空文件。配置里要写环境里的一个路径时，在它前面写上 `${root}`：同一份计划在沙箱与主机上都得出工具找得到的路径。模板引用了计划里没有的别名、或引用了目录型凭据的字段，答 `ErrInvalidPlan`；种类声明了输出字段而模板引用了其中没有的字段，同样答 `ErrInvalidPlan`。字段任意的种类与不在启用的模块里的种类不校验字段：渲染时取值里没有所要的字段，这一项按没有取值处理，原因是 `missing-field`。

各投放形态的规则：

- **环境变量。** 本模块不把它写进环境，只经 `Env` 交给调用方，由调用方并进它启动的那条命令的环境。同一个计划里两项的变量名相同答 `ErrInvalidPlan`。
- **文件。** `Path` 是环境里的绝对路径，本模块以环境的运行身份、按 `Mode` 写入，缺少的上级目录一并建出。路径先做词法上的规整再比较；两项的路径相同、路径落在某条 `DirMount.Target` 之内，答 `ErrInvalidPlan`。
- **助手程序。** 本模块把助手程序写到 `Path`，权限为可执行，路径的规则与文件相同；另写一个说明文件 `<Path>.conf`，里面是这个助手项在计划里的 `Path`、载体给出的通道、连不上平台时重试的时限，`ssh-agent` 约定的另有 `Socket`。说明文件的路径与计划里别的项相同答 `ErrInvalidPlan`。让工具去运行它的那条配置由调用方以另一个文件项或环境变量项声明。
- **目录。** 目录型凭据不经模板：`DirMount` 指明别名与它在环境里的位置，怎样到达那个位置由载体决定。

计划里含助手项而没有配置 `helper`、配置里没有环境那种架构的一份、载体不承接助手程序的调用，或环境没有满足载体对助手程序的要求，答 `ErrUnsupported`。

### 助手程序的调用约定

助手程序不认识任何工具：它读自己这个可执行文件旁边的说明文件，把说明文件里记着的计划路径、收到的参数与标准输入经说明文件给出的通道交给 `Helpers.Answer`，把交回的字节写到标准输出，以交回的退出码退出。说明文件的 `no_stdin` 为真时不读标准输入，交给 `Helpers.Answer` 的标准输入为空。通道不通时它不写任何输出，在说明文件给出的时限之内每隔一小段时间重试，时限取设置 `helper-retry`；到了时限仍不通，在标准错误里写明连不上平台，以退出码 75 结束。算作通道不通的是：沙箱里发请求的入口答平台不可达（退出码 69），入口那个文件此刻执行不了，本机载体的套接字连不上，以及载体在应答里标明平台正在停止、请稍后再试。载体在自己停止期间对收到的调用一律这样标明；这个标记在载体与助手程序之间的内部报文里，不在 `HelperReply` 里。每一次重试都重读说明文件：本机载体上通道的地址在进程重启之后会变。其余的失败不重试：在标准错误里写明成因，以退出码 1 结束。时限须长于通道换手所需的时间：沙箱里保持通道的副本退出之后，别的副本要等承接的标记到期、再到自己的下一轮对账才接上，按沙箱设置的缺省值是 `lease-duration` 的 `2m` 加 `reconcile-interval` 的 `1m`。平台副本重启、升级或通道换手的那一段时间由此过得去；工具凭退出码与标准错误分得清连不上平台与没有凭据。各种约定的解析与作答都在本模块里。

`Answer` 按 `Path` 找到这个环境的计划里的助手项，按它的 `Protocol` 解析请求。`Path` 取自说明文件，不取自工具运行它时用的名字：docker 按 `PATH` 里的名字找它，本机载体上它的实际位置在环境的根之下，两者都与计划里的路径不同。计划里没有这个 `Path` 的助手项时，`Answer` 不按任何约定作答，交回 `ErrNotFound`；载体对值约定的助手程序按各自的失败形式处理（本机套接字关连接，沙箱通道交回错误），助手程序以退出码 1 结束并在标准错误里写明成因，与没有凭据分得开。已撤回的环境与没有路由匹配不在此列，仍按没有凭据作答。

| `Protocol` | 工具 | 主机取自 | 槽位 | 由本模块补上的 |
|---|---|---|---|---|
| `git-credential` | git 的 credential helper（[REF-git-credentials](../../../references.md)） | 标准输入里的 `host` | `username`、`password` | 取值带到期时刻时的 `password_expiry_utc` |
| `aws-credential-process` | AWS 命令行与 SDK 的 `credential_process` | 不带主机 | `AccessKeyId`、`SecretAccessKey`、`SessionToken` | `Version`，取值带到期时刻时的 `Expiration` |
| `docker-credential` | docker 的 credential helper | 标准输入里的服务地址 | `Username`、`Secret` | `ServerURL` |
| `ssh-agent` | 说 SSH agent 协议的工具：ssh、git、scp（[REF-rfc9987](../../../references.md)） | 不带主机 | `key`，写作 `${别名.key}`，所指须是签名型凭据 | 无 |
| `plain` | 把标准输出当作凭据的工具 | 不带主机 | `value` | 无 |

主机在比较之前规整为小写的 `主机名` 或 `主机名:端口`，去掉协议名、路径与用户名。`Answer` 取 `Routes` 里第一条 `Host` 规整之后相同或为空的路由，渲染各槽位后作答；没有路由匹配、路由所用的别名给不出取值时，按该约定表示没有凭据：`git-credential` 以零退出、不输出任何内容，git 接着去问它配置里的下一个助手；`docker-credential` 在标准输出里写 `credentials not found in native keychain` 并以退出码 1 结束，docker 凭这段文字认出没有凭据并改为匿名访问；`aws-credential-process` 与 `plain` 标准输出为空，以退出码 1 结束；`ssh-agent` 见“签名入口”。

**每一次应答都留痕。** 发起调用的是执行环境里的进程，没有别的一方为它留痕。装配里有 `audit.Audit` 时，`Answer` 为每一次取凭据的调用记一行 `credential.delivery.helper.answered`，明细是环境、助手项的路径、调用约定、用到的各别名与结果，结果是给出了取值、没有凭据或给不出三者之一；不含取值、请求里主机之外的内容与应答。行的租户与环境取自载体，主体为空。审计写不进只记 `Error`，不挡应答。走到了 `Uses.Sign` 的签名请求由核心记，不在这里重复；没有走到的在这里记一行：没有别名持有那把公钥的结果是没有凭据，有别名的 `Keys` 答了错误的结果是给不出。给不出的这一行另带明细 `reason`，值是答了错误的各别名的原因，去重后升序、以逗号连接：`unavailable` 是核心答 `ErrUnavailable`，凭据停用、已删除或正在删除、租户停用、提供方缺失都属此类；`upstream` 是核心答 `ErrUpstream`，连不上宿主的 SSH agent 或与它的交换没有完成；`canceled` 是调用的 `ctx` 已结束，不论核心答的是什么；其余为 `error`。明细只写原因词，不写错误的文本；核心的 `ErrUpstream` 文本带 agent 的名字，不带宿主的套接字路径。`reason` 不在审计模块的脱敏键集之内，管理台的审计明细已有它的译文。没有路由匹配的调用用不到任何别名，那一行里没有别名；明细带请求里的主机。列出密钥的请求不记：它不交出任何东西。

`git-credential` 与 `docker-credential` 只回答取凭据的调用，对保存与清除的调用不做任何事、以零退出；`docker-credential` 的列举答空表。槽位渲染出的内容含换行时，`git-credential` 按没有凭据作答：换行会在应答里造出别的字段。

**`Answer` 不等续期。** 它以 `Uses.Snapshot` 取现有的取值作答；别名没有未到期的取值时才调 `Uses.Value`，至多等核心的 `renew-timeout`。不足比例而尚未到期的取值照常交出，续期由核心的循环去做：工具等不了一次续期。

助手程序的调用只凭环境的标识识别，环境里的任何进程都能发起；它取得到的只有这个环境的计划里助手项所列的内容。

### 签名入口

`ssh-agent` 约定的助手项不交出任何秘密，它给环境一个签名的入口：一个说 SSH agent 协议的 unix 套接字，工具经环境变量 `SSH_AUTH_SOCK` 找到它。这个环境变量由调用方以一个环境变量项声明，内容是 `${socket(<助手项的 Path>)}`：它渲染成工具该连的地址，沙箱里是 `Socket`，本机载体上是载体实际监听的地址。凭据停用期间这个环境变量照常给出：它不含凭据，入口那一头此时列不出密钥、签不了名。

校验：

- `Socket` 是环境里的绝对路径，不与计划里别的路径相同，不在任何 `DirMount` 之内，长度不超过 100 字节：unix 套接字的地址有长度上限。不符答 `ErrInvalidPlan`。
- 槽位 `key` 只能是单独一个 `${别名.key}`，所指须是签名型凭据；指向取值型或目录型凭据答 `ErrInvalidPlan`。
- 模板在别处引用签名型凭据的字段答 `ErrInvalidPlan`：它没有字段可以写进文件与环境变量。
- `${socket(…)}` 所指的不是计划里一个 `ssh-agent` 约定的助手项，答 `ErrInvalidPlan`。

作答：

- `HelperRequest.Stdin` 是一条去掉了长度前缀的 agent 消息，`HelperReply.Stdout` 是一条同样去掉了长度前缀的应答，`ExitCode` 恒为零。
- 列出密钥的请求，`Answer` 对各条路由的别名调 `Uses.Keys` 并把结果合在一起，同一把公钥只列一次；`Keys` 答错误的别名略过，不影响其余别名。
- 签名的请求，`Answer` 按 `Routes` 的次序找出第一个持有那把公钥的别名调 `Uses.Sign`；没有别名持有它、或核心答错误，按协议答失败。
- OpenSSH 的 `session-bind@openssh.com` 扩展答成功。监听套接字的一方解析这一种消息，记下这条连接上它给出的服务器主机公钥，一条连接上先后给出几个时记最后一个，随这条连接此后的签名请求放进 `HelperRequest.HostKey`；`Answer` 把它放进 `SignRequest.HostKey`。它只进审计，不用来限制签名。
- 协议里其余的请求一律答失败：添加与删除密钥、锁定、别的扩展都不做。

**这一项始终应当存在。** 助手程序与说明文件不含秘密，凭据是否可用由核心在每一次签名时判断。收敛因此不看路由所用的别名有没有取值：架构已知就放。凭据停用期间入口还在，启用之后不必重新启动任何东西（REQ-credential-delivery-017）。

**套接字由谁监听取决于载体。** 每个这样的助手项在投放表里另有一行签名套接字：收敛经 `Carrier.PlaceSocket` 放好它，`Withdraw` 与计划里去掉这个助手项之后的收敛经 `Carrier.RemoveSocket` 撤掉它。

- 沙箱里，`SocketAddress` 交回 `Socket`，`PlaceSocket` 与 `RemoveSocket` 什么都不做。助手程序以 `serve` 参数启动时读一次说明文件，在其中给出的 `Socket` 上监听：缺少的上级目录由它建出；先以一个临时的名字监听，再改名到位，上一次留下的套接字文件由此被替换。环境里用 OpenSSH 的 ssh 时，沙箱里须有运行身份 uid 的 `/etc/passwd` 条目，否则 ssh 以 `No user exists for uid <uid>` 退出；本能力不代写这个条目，镜像没有时由创建沙箱的一方在沙箱的声明里要求补上（见 [sandbox](../design-sandbox.md) 的“准备步骤”）。它只解析 `session-bind@openssh.com` 这一种消息，其余的消息不解析，原样经通道转给 `Answer`；“助手程序不认识任何工具”在这里有这一处例外。它从不因一条请求的失败而退出：通道不通时在时限之内重试，到了时限、或遇到不能重试的失败，都只对那一条请求按协议答失败。计划里已没有这个助手项时 `Answer` 答 `ErrNotFound`（助手项已不在，约定不可知，没有办法按约定的形状作答），`serve` 对每一条请求按协议答失败。
- `serve` 是沙箱里一条常驻的命令，由调用方启动与停止：
  - `Apply` 答成功不表示助手程序已经写下，环境正被占用时它还没有。调用方在 `Status` 里看到这一项已送达之后再启动它。
  - 启动时不设超时，否则它到时被结束。
  - 沙箱里有运行中的命令时挂起被拒；调用方在挂起之前先取消这条命令。带强制的挂起会把别的运行中的命令一并记为丢失。
  - 沙箱恢复之后，调用方先 `Sync`，再重新启动它。
- 本机载体上，`SocketAddress` 交回 `socket-dir` 里的一个地址，名字取租户、环境与助手项路径的 SHA-256 前 12 字节的十六进制，进程重启之后不变；`PlaceSocket` 在那里监听，先以临时的名字监听再改名到位，上一个进程留下的文件由此被替换。本机载体启动时按临时名的长度核对 `socket-dir` 加上它不超过地址的长度上限，超过即启动失败。ssh 直接连上来，载体把每一条消息连同它记下的主机公钥交给 `Answer`。没有配置 `socket-dir` 时含这种助手项的计划答 `ErrUnsupported`。这里不需要 `serve` 进程，`Socket` 不使用。

### 载体

载体是模块交付的功能，不排他：`credential.delivery` 在 `Init` 里取用装配里全部的载体，按种类建表；种类重复即启动失败。它不把载体列进依赖声明：载体自己依赖 `Helpers`，列进去即成环（[ADR-lifecycle-stages](../../../adr/adr-lifecycle-stages.md)）。由此两者之间没有停止次序的保证：停止期间载体答的错误一律当作稍后重试，不当作环境已不存在。

```go
type Carrier interface {
    Kind() string
    Stat(ctx context.Context, id string) (CarrierInfo, error)
    WriteFile(ctx context.Context, id, path string, mode fs.FileMode, content []byte) error
    RemoveFile(ctx context.Context, id, path string) error
    // DeclareDir 不要求环境存在：交回建立环境时要带上的声明，不需要时为 nil。
    DeclareDir(ctx context.Context, ref credential.DirRef, target string) (any, error)
    // CheckDir 说明这个已有的环境接不接得住这个目录；接不住答 ErrUnsupported。
    CheckDir(ctx context.Context, id string, ref credential.DirRef, target string) error
    // PlaceDir 在已有的环境里使目录出现在 target；建立时的声明已经做到的什么都不做。可以重复调用。
    PlaceDir(ctx context.Context, id string, ref credential.DirRef, target string) error
    // UnplaceDir 撤掉 PlaceDir 做的事；没有做过的什么都不做。
    UnplaceDir(ctx context.Context, id string, target string) error
    // SocketAddress 算出一个 ssh-agent 约定的助手项的签名入口在工具眼里的地址。它没有副作用，不要求环境在运行。
    SocketAddress(ctx context.Context, id string, helper HelperTarget) (string, error)
    // PlaceSocket 使那个签名入口可以连上。可以重复调用。
    PlaceSocket(ctx context.Context, id string, helper HelperTarget) error
    // RemoveSocket 撤掉 PlaceSocket 做的事，地址上残留的套接字文件一并删掉；什么都没有时成功返回。它只用 helper.Path 与 helper.Socket。
    RemoveSocket(ctx context.Context, id string, helper HelperTarget) error
    HelperChannel(ctx context.Context, id string) ([]byte, error) // 写进说明文件的通道
}

type CarrierInfo struct {
    Running bool
    Arch    string // GOARCH 的写法；还不知道时为空
    Helper  bool   // 这个环境承接得了助手程序的调用
    Root    string // 环境的根在工具眼里的路径，即模板里的 ${root}
}
```

载体的各方法在环境存在而此刻写不进去时答 `ErrNotRunning`，在环境正被占用或暂时不可用时答 `ErrBusy`，只在确知环境已不存在时答 `ErrGone`；`Stat` 对不在运行的环境照常作答。`ErrNotRunning` 与 `ErrBusy` 都不算投放失败。

准入条件：

- `WriteFile` 以环境的运行身份写入，按给定的权限，缺少的上级目录一并建出，读取方不会读到写了一半的内容。
- `RemoveFile` 对不存在的路径成功返回。
- `DeclareDir`、`PlaceDir` 与 `UnplaceDir` 不改动目录的内容。
- 助手程序经载体给出的通道发来的调用，载体连同环境的租户与标识交给 `Helpers.Answer`；它们由载体确定，不取自调用的内容。
- 载体在环境恢复之后调 `Deliveries.Sync`，在环境不再存在之后调 `Deliveries.Forget`；做不到的在自己的文档里写明由谁来调。

#### 沙箱载体 `credential.sandbox`

种类名 `sandbox`，环境的标识是沙箱标识。它是唯一同时 import `pkg/credential` 与 `pkg/sandbox` 的包。

| 载体要做的 | 沙箱一侧 |
|---|---|
| `WriteFile` 按给定的权限写入并建出缺少的上级目录 | 写入文件时指定权限与代建上级目录（REQ-sandbox-081、REQ-sandbox-082） |
| `RemoveFile` | 删除沙箱内的单个文件（REQ-sandbox-083） |
| `Stat` | `Sandboxes.Get`；架构见 REQ-sandbox-086；`Helper` 即沙箱声明了承接向外的请求；`Root` 为空 |
| `DeclareDir` | 交回一条读写挂载：源是配置的 `mount-source`，子路径是 `<租户标识>/<凭据标识>`，目标是 `target` |
| `CheckDir` | 沙箱的挂载里有 `DeclareDir` 给出的那一条即通过，没有答 `ErrUnsupported`：目录只能在创建沙箱时挂上，建成之后才声明的补挂不上 |
| `PlaceDir`、`UnplaceDir` | 什么都不做 |
| `HelperChannel` | 通道指向 `sandbox.CallPath`，服务名 `credential` |
| 转交助手程序的调用 | 交付 `sandbox.CallHandler`，承接服务名 `credential`（REQ-sandbox-084） |
| 恢复之后调 `Sync`，销毁之后调 `Forget` | 订阅 `sandbox.state.resumed` 与 `sandbox.state.destroyed`（REQ-sandbox-085），经名册进入事件所属的租户；转 `Forget` 时经 `EnterRegistered` 进入 |

- 沙箱的 `ErrStateConflict` 答作 `ErrNotRunning`，`ErrSandboxBusy` 与 `ErrRuntimeUnavailable` 答作 `ErrBusy`，`ErrSandboxNotFound` 答作 `ErrGone`；别的错误都不答作 `ErrGone`。
- 配置 `mount-source` 是沙箱后端里指向 `credential.manager` 的 `directory-root` 那一处目录的挂载源名。不用目录型凭据的部署可以不配置它，此时 `DeclareDir` 答 `ErrUnsupported`。
- 助手程序要放在运行身份可写、其中的文件可以执行、又不在几个沙箱共用的挂载里的位置。镜像不保证有这样的目录时，调用方把 `HelperTarget.Path` 取在 `sandbox.ScratchDir` 之下（REQ-sandbox-087）。
- 计划里有助手项时，调用方创建沙箱须声明承接向外的请求；有 `Dirs` 时把各 `DirDeclaration.Declaration` 加进沙箱的挂载，沙箱的运行身份须等于 `Plan.User`。两者都只能在创建沙箱时定下。
- 事件是异步送达的，并且每个副本各收到一次：调用方在恢复一个沙箱之后、执行命令之前自己调一次 `Sync`；各副本重复的 `Sync` 只是多写几遍相同的内容。装配里没有事务发件箱与事件总线时沙箱不发布这些事件，恢复之后的重写全靠调用方的 `Sync`，销毁之后的清理靠本模块的存活核对。
- 升级之前已建成的沙箱，架构在下一次对它调 `Ensure` 时写下：一次恢复，对账为发布地址没有写下或恢复没有完成的行补做的 `Ensure`，或监督程序的调用在沙箱里找不到当前版本的监督程序而为放置它做的 `Ensure`，以最先发生的为准；其间它的助手项算作没有送达。
- 它另交付 `credential.Runner`，排他：以给定的运行身份建一个临时沙箱，挂上目录，运行一条命令，跟随它的输出直到结束，再销毁沙箱；命令以超时、丢失或内存不足结束时答错误。临时沙箱带两个标签：一个固定的标记，一个截止时刻，即建立的时刻加 `RunSpec.Timeout` 再加一段余量。它占用租户与部署的并发名额，到上限时 `Run` 失败。`Sweep` 经名册逐个租户按固定的标记列举，销毁其中已过截止时刻的，别的副本正在用的不动；已停用的租户经 `EnterRegistered` 进入。镜像须在沙箱的镜像允许清单之内。

#### 本机载体 `credential.local`

种类名 `local`，用于平台所在主机上直接运行的工具。环境是调用方为一次或一组运行准备的一个根目录：

```go
type Locals interface {
    Open(ctx context.Context, id string, s LocalSpec) error
    Close(ctx context.Context, id string) error
}

type LocalSpec struct {
    Root string // 本机上一个已存在的目录，归本进程的 uid；这个环境的文件都写在它之下
}
```

**路径。** 计划里的路径是环境里的绝对路径，本机载体把它写在 `Root` 之下：`/home/app/.netrc` 落在 `<Root>/home/app/.netrc`。主机上没有改变根目录，工具看到的是 `<Root>/home/app/.netrc`：调用方以 `<Root>/home/app` 为家目录启动工具，工具按家目录找到的文件就是计划声明的那些；配置内容里写到的路径以 `${root}` 开头，在这里渲染成 `Root`。`Root` 在 `Open` 时解析一次，此后本机载体经一个限定在它之内的句柄写入，不跟随其中的符号链接：工具把某一级目录换成符号链接之后，下一次重写不会落到 `Root` 之外。

**环境的记录。** 本机载体有一张自己的表，一个环境一行，键是租户加标识：解析之后的 `Root`、所在主机的标识、最近一次 `Open` 的时刻。主机的标识取配置 `host`，缺省是主机名。`Stat` 这样作答：

| 情形 | 交回 |
|---|---|
| 这台主机上的这个进程已 `Open` 它 | 在运行；架构是本进程的；`Helper` 取配置了 `socket-dir` 与否；`Root` 是解析之后的根 |
| 表里有它，而这个进程没有开着它：还没有 `Open`，或它属于另一台主机 | 不在运行；`Root` 取自表里的行；架构为空；`Helper` 取配置了 `socket-dir` 与否 |
| 表里没有它 | `ErrGone` |

进程重启之后、调用方重新 `Open` 之前，以及在另一台主机上的副本看来，环境都是不在运行，不是不存在：计划与取用留着，不被清理。只有 `Close` 把行删掉。

**`Open`。** 落下或更新环境的行，配置了 `socket-dir` 时建立套接字。这个环境已有计划时，`Open` 在返回之前做一次 `Deliveries.Sync` 并等它完成：进程停着的期间取值可能已经换过，`Root` 也可能被清空过，工具一启动读到的应当是此刻的内容。

**`Close`。** 表里没有这个环境时返回 nil：它已经关闭，或从没有打开过。环境属于另一台主机时答 `ErrElsewhere`：那里的文件本进程够不着。其余情形依次：`Deliveries.Withdraw`，使本模块写在 `Root` 之下的文件与助手程序都删掉；对 `Deliveries.Status` 交回的各目录调 `UnplaceDir`；删除助手程序连回来用的套接字；`Deliveries.Forget`；删除环境的行。任何一步失败 `Close` 答错误，再调一次接着做。`Close` 不要求环境开着：本进程没有开着它时，本机载体为这一次关闭按表里记的 `Root` 写入，不把它记作开着，`Stat` 照旧答不在运行。`Root` 已不存在时，`RemoveFile` 与 `UnplaceDir` 成功返回：文件已经不在。租户已停用或已删除时 `Close` 照常做完，经 `EnterRegistered` 进入。`Root` 本身归调用方。

同一个环境的 `Open` 与 `Close` 在进程之内互斥，后到的等先到的做完。

调用方不再 `Open` 也不 `Close` 的环境一直留着，占着它的取用。配置 `stale-after` 不为零时，本进程没有开着、最近一次 `Open` 距今超过它的环境，由所在主机上的副本代为 `Close`；正开着的环境不受它影响，一次运行多长都可以。代为关闭拿到这个环境的互斥之后重读表里的行，它此刻已被打开、或最近一次 `Open` 的时刻已经变了，即放弃。代为关闭失败的，下一轮再试。主机的标识指的是一个副本：同一台主机上的多个副本各配各的 `host`。

**目录。** `DeclareDir` 交回 nil，`CheckDir` 一律通过。`PlaceDir` 在 `<Root><target>` 建一个指向目录的符号链接，已有同样的链接即不动；`UnplaceDir` 删掉它。

**助手程序。** 它经一个 unix 套接字连回来。套接字不放在 `Root` 之下：unix 套接字的地址有长度上限，`Root` 可能很深，也可能在不支持套接字的文件系统上。本机载体在配置 `socket-dir` 给出的一个短路径的目录里为每个环境建一个名字随机的套接字，目录权限 `0700`；说明文件里的通道指向它。地址超长或建不出时 `Open` 答错误。`socket-dir` 没有缺省值：没有配置时本机载体不承接助手程序，`CarrierInfo.Helper` 为假。套接字上收到的调用属于哪个租户的哪个环境由它是哪一个套接字确定。

- 环境没有恢复这一步；`Sync` 由 `Open` 做。
- 工具以本进程的 uid 运行，与目录型凭据对运行身份的要求一致。
- 多副本部署里，一个本机环境只由它所在主机上的副本收敛与清理。
- 它不交付 `Runner`：macOS 上官方工具在主机上运行时把登录写进钥匙串而不是目录（[ADR-credential-refresh-by-official-tool](../../../adr/adr-credential-refresh-by-official-tool.md)）。同一个原因使这样的工具在 macOS 主机上用不了目录形态：它不读交给它的那个目录。

### 登记单元与名字

| 包 | 模块名 | 交付 | 排他 |
|---|---|---|---|
| `pkg/credential/delivery` | `credential.delivery` | `Deliveries`、`Helpers`，排他；`credential.Listener`，不排他。`Carrier` 接口、公共类型与审计动作的类型名常量在这个包里 | 见左 |
| `pkg/credential/helper` | 不登记 | 助手程序的源码，一个 `main` 包 | — |
| `pkg/credential/sandbox` | `credential.sandbox` | `delivery.Carrier` 与 `sandbox.CallHandler`，不排他；`credential.Runner`，排他 | 见左 |
| `pkg/credential/local` | `credential.local` | `delivery.Carrier`，不排他；`Locals`，排他 | 见左 |

模块名、配置与设置的命名空间取同一取值。

### 配置、设置与审计动作

`credential.delivery` 的配置：`helper`，架构名到助手程序文件路径的映射，架构名取 `GOARCH` 的写法；空即不接受助手项。助手程序由部署者从 `pkg/credential/helper` 构建：与业务程序取同一个模块版本，目标系统与载体里的环境一致，关闭 cgo，每种要用的架构各构建一份。

`credential.sandbox` 的配置：`mount-source`。`credential.local` 的配置：`host`、`socket-dir`、`stale-after`（缺省 0，即不代为关闭）；它的哨兵 `ErrElsewhere` 表示环境属于另一台主机。

`credential.delivery` 的设置：

| 键 | 含义 | 类型 | 默认值 | 取值域 | 何时取定 |
|---|---|---|---|---|---|
| `converge-interval` | 收敛循环的间隔 | 时长 | `1m` | `10s` 到 `1h` | 下一轮循环 |
| `lease-duration` | 环境租约的期限 | 时长 | `2m` | `10s` 到 `1h` | 每次取租约 |
| `helper-retry` | 助手程序连不上平台时重试的时限，写进说明文件 | 时长 | `5m` | 0 到 `30m`；0 即不重试 | 下一次写说明文件 |
| `liveness-interval` | 存活核对的间隔 | 时长 | `10m` | `1m` 到 `24h` | 下一轮核对 |
| `write-timeout` | 对载体的一次调用的时限 | 时长 | `30s` | `1s` 到 `10m` | 每次调用 |

事件 `credential.delivery.failed`：一个投放项写不进运行中的环境、或一条目录放不进去时发布，同一项在送达之前只发一次，载荷是环境与投放项的位置。装配里有事务发件箱时随记下失败的那个事务暂存。

载荷是本包里的导出类型，订阅方以 `event.DecodePayload` 解码；租户在 `event.Event.TenantID` 里。

```go
const EventDeliveryFailed = "credential.delivery.failed"

type DeliveryFailed struct {
    Kind          string `json:"kind"`           // 载体的种类
    EnvironmentID string `json:"environment_id"`
    Path          string `json:"path"`           // 投放项的路径，或目录的 Target
}
```

`pkg/credential/delivery` 声明一个由宿主发布的审计动作类型名，约定与 [sandbox](../design-sandbox.md) 的审计动作相同：

```go
const EventPlanApplied = "credential.plan.applied"
```

### 对外接口

- `Deliveries`、`Helpers`、`Carrier` 与 `Locals` 的方法集、公共类型的字段、模板的语法、助手程序各调用约定的槽位名、事件与审计动作的类型名、全部哨兵，是与调用方及载体实现之间的接口。
- 助手程序、它的说明文件与载体之间的报文是本能力的内部约定，随业务程序一同升级：助手程序的内容变了，各环境里的那一份随收敛换成新的。报文跨版本兼容：已经在运行的 `serve` 进程是旧的那一份，新版本的平台照样接受它发来的报文。
- 本包处于早期阶段，接口不做稳定性承诺（[ADR-no-stability-promise](../../../adr/adr-no-stability-promise.md)）。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/credential` | 必需的 `Uses`：预检、登记、取值、取目录的位置、读变更序号、释放；`Credentials`，读种类的输出字段；`Authorizer`，读配置里的提供方；交付 `credential.Listener` |
| `pkg/core` | 登记描述符、交付功能、在 `Init` 里动态取用各载体 |
| `pkg/config`、`pkg/settings` | 声明输入项与设置项 |
| `pkg/db` | 计划表与投放表及其迁移，计划全文的字段级加密 |
| `pkg/tenant` | 租户上下文、内嵌的 `tenant.Model`；`tenant.Catalog`，循环经它进入租户；`pkg/tenant/catalog` 的 `TxCatalog`，以 `GetTx` 排除已删除的租户 |
| `pkg/loop`、`pkg/clock` | 收敛循环与它的时钟 |
| `pkg/event` | 可选，发布 `credential.delivery.failed`；`credential.sandbox` 订阅沙箱状态变化的事件 |
| `pkg/audit`、`pkg/i18n` | 可选，为助手程序的每一次应答写审计；声明审计词汇与它的标题 |
| `pkg/observability`、`pkg/log` | 可选，指标与诊断 |
| `pkg/sandbox` | 只被 `credential.sandbox` import |

`credential.delivery` 不 import `pkg/sandbox`，`credential.manager` 不 import 本模块。

## UML 图

一次应用计划与随后的一次重写。图里看不出的约束：对环境的每一次写入在该环境的租约之内；租约之内不续期，取值在取租约之前由核心备齐。

```mermaid
sequenceDiagram
    participant C as 调用方
    participant D as credential.delivery
    participant U as credential.Uses
    participant K as 载体
    participant T as 环境里的工具
    C->>D: Apply(env, plan)
    D->>U: Hold(env, uses)
    D->>U: Refresh(env)
    D->>U: Snapshot(env)
    U-->>D: 序号与各别名的取值
    D->>K: WriteFile(文件项、助手程序与说明文件)
    D-->>C: 成功
    T->>K: 助手程序转来工具的调用
    K->>D: Answer(env, 路径, 参数, 标准输入)
    D->>U: Snapshot(env)
    D-->>K: 标准输出与退出码
    K-->>T: 原样交还
    Note over U: 核心续期，env 的变更序号加一
    D->>U: Sequences("sandbox")
    D->>U: Snapshot(env)
    D->>K: WriteFile(文件项)
```

## 核心数据结构

各表都内嵌 `tenant.Model`。

计划表 `credential_delivery_plans`，一个环境一行，键是 `(tenant_id, kind, id)`：

| 列 | 含义 |
|---|---|
| `plan` | 计划全文，加密落库 |
| `dirs` | 记下的目录：别名、凭据标识、目标位置、是否已放好、没有放成的原因、所指凭据是否已被删除、失败的事件是否已发 |
| `withdrawn` | 已经 `Withdraw`：不再收敛，下一次 `Apply` 清掉 |
| `run_uid`、`run_gid` | 环境的运行身份 |
| `lease_holder`、`lease_until` | 环境租约 |
| `plan_version` | 计划每写一次加一 |
| `converged` | 最近一次收敛把该做的都做完时读到的变更序号；为空表示还没有做完过，或要重做 |
| `converge_at` | 这个环境用到的各份取值里最早的到期时刻，没有带到期时刻的取值时为空 |
| `rewrite` | 要求把这个环境里的文件全部重写一遍 |
| `config_digest` | 最近一次收敛时的配置摘要：启用的种类、核心配置里的提供方、各架构助手程序的内容摘要、`helper-retry` 的取值 |

投放表 `credential_deliveries`，环境里本模块放下的一样东西一行，键是环境、类别与路径。类别是文件、助手程序、助手程序的说明文件或签名套接字。签名套接字的一行，路径记它所属助手项的 `Path`，另存 `Socket`，应有内容的摘要取这两项的摘要；其余各类的路径就是环境里的那个路径。各行另有：应有内容的摘要（内容与权限一并算在内，空表示这样东西应当不存在）、已写下内容的摘要（空表示没有写下）、是否正在写、已写下的内容是否确知、已写下的内容所依据的各凭据版本与其中最早的到期时刻、最近一次失败的归类原因（取值见“各方法的行为”之后的归类原因表）、失败的事件是否已发。

## 核心算法与流程

### 走查

一份按使用者签发的凭据，以助手程序与文件投放到沙箱 S：

| 步骤 | 调用或事件 | 之后的持久状态 |
|---|---|---|
| 1 | `Prepare("sandbox", plan)`：别名 `gh`，一个 `git-credential` 助手项，一个文件项 | 无变化；交回 `Helper` 为真 |
| 2 | 调用方创建沙箱 S 并声明承接向外的请求，再 `Apply(S, plan)` | 核心：使用者 S 与取用 `gh` 落下，取值签发，变更序号为 2。本模块：计划行落下，`plan_version=1`；投放表三行（文件、助手程序、说明文件），应有与已写下的摘要相同；`converged=2` |
| 3 | 沙箱里的 git 运行助手程序 | 无变化；`Answer` 读现有的取值作答 |
| 4 | 核心为 `gh` 续期，变更序号为 3 | 循环发现 `converged` 落后，收敛：文件的应有摘要变了，重写后已写下的摘要追上；`converged=3`，`converge_at` 是新取值的到期时刻 |
| 5 | 沙箱被挂起再恢复，载体调 `Sync(S)` | `rewrite` 置上；收敛把各投放行标为不确知、`converged` 置空、`rewrite` 清除，逐个重写；全部写完后 `converged=3` |
| 6 | 沙箱销毁，载体调 `Forget(S)` | 核心释放使用者 S，撤销只为它签发的取值；随后计划行与投放行删除 |

### 应用计划

`Apply` 依次做下面几件事，可以重复执行：

1. 校验计划：各项的形态与路径合法；模板只引用计划里的别名；新出现的 `DirMount.Alias` 所指的是目录型凭据，已记下的目录不再校验。任何一项不符答 `ErrInvalidPlan`。
2. 校验环境：经 `Carrier.Stat` 问环境，已不存在答 `ErrNotFound`；含助手项而 `CarrierInfo.Helper` 为假答 `ErrUnsupported`；环境在运行而没有它那种架构的助手程序答 `ErrUnsupported`，不在运行或架构为空时不判。计划带来还没有记下的目录时，经 `Uses.Preview` 取得它们的位置，再经 `Carrier.CheckDir` 问载体这个环境接不接得住，接不住即答 `ErrUnsupported`。
3. 没有计划行时插入一个空的，取环境租约。`plan_version` 为零的计划行是从没有写过计划的行，在 `Env`、`Sync` 与 `Status` 里按没有计划处理。下面几件事在租约之内进行，两次并发的 `Apply` 因此一先一后，核心里的取用与计划行总是出自同一次调用：
   1. 经 `Uses.Snapshot` 把所指的凭据已被删除的目录标为已失去；核心里还没有这个使用者时跳过。
   2. 算出要记下的目录：计划行上还没有记下目录时，`Dirs` 是什么就是什么；已记下时，`Dirs` 不为 nil 即须与记下的相同，比较时除去已失去的各条，不同答 `ErrInvalidPlan`。
   3. 经 `Uses.Hold` 登记，带上 `OnBehalfOf`、运行身份与 `NeverIdle`：环境存在期间它的取用不算闲置。`Plan.User` 为 nil 时取计划行上记下的运行身份。登记的集合是计划的 `Use` 加上记下的全部目录的别名，已失去的也在内：去掉一条已失去的目录的别名，核心随即删掉那个仍挂在环境里的空目录。两者的别名相同而所指的凭据不同答 `ErrInvalidPlan`；`Use` 为空的计划因此不撤掉目录的取用。使用许可、别名改指时旧取值的撤销都在这一步由核心完成；它答错误即 `Apply` 答同样的错误，计划行不动。
   4. 在一个事务里把计划、要记下的目录与运行身份写进计划行，`plan_version` 加一，`converged` 置空。
4. 放租约，经 `Uses.Refresh` 备齐取值。
5. 收敛（见“收敛”）。

第 3 步在 `Hold` 之后、写计划之前进程退出时，核心里的取用已是新的而计划还是旧的：旧计划里引用了已不在的别名的投放项按没有取值处理，再调一次 `Apply` 即一致；环境在此之前被销毁的，`Forget` 照样释放核心里的使用者。第 3 步之后的步骤失败时 `Apply` 答包裹成因的错误，计划已生效，后台循环继续。第 4 步里个别别名签发失败不妨碍其余别名：`Apply` 答包裹成因的错误，核心的循环接着为它签，签出之后文件由后台写下。环境正被占用（`ErrBusy`）或不在运行时 `Apply` 答成功：计划已生效，文件由后台循环或 `Sync` 写下。

### 收敛

收敛是使一个环境里的文件与助手程序同计划一致的唯一流程，`Apply`、`Sync` 与后台循环都经它，不各自去写环境。

**什么时候要收敛。** 已撤回的环境不收敛。其余的环境要收敛，当且仅当下列之一成立：核心里它的变更序号与计划行的 `converged` 不等，`converged` 为空也算不等；`converge_at` 已过；`rewrite` 为真；`config_digest` 与本副本算出的不同。`converged` 只在一次收敛把所有该做的都做完时才写下，没做完的下一轮再来。核心在凡是会改变这个环境拿得到什么的写入里使变更序号加一，进程在那之后退出也不丢：序号已经落库。`converge_at` 使续期一直失败、凭据失效、租户停用期间过期的文件被删除。配置摘要使种类、提供方或助手程序变了之后投放被补上。

**谁来发起。** 核心在本进程里写下一次变更之后经 `credential.Listener` 告知本模块。`HolderChanged` 只把那个环境放进一个队列就返回，同一个环境在队列里只留一份，种类没有对应载体的使用者直接忽略，取出时已没有计划行的也忽略；队列由后台取出并收敛，按后台的方式取租约，取不到即留给循环。续期之后的重写、停用之后的撤回因此紧跟着发生（REQ-credential-delivery-014），而核心那一侧的调用不必等对环境的写入，本模块自己的 `Apply` 被告知时也不会等自己持有的租约。别的副本上的变更、没有来得及告知的变更由收敛循环补上：它每隔 `converge-interval` 对每种载体分页取 `Uses.Sequences`，对要收敛的各环境收敛。循环先问 `Carrier.Stat`：不在运行的环境不取租约、不收敛，留到它恢复；答 `ErrGone` 的转入 `Forget`。各环境的收敛互不等待，同时进行的个数有上限，一个慢的环境不拖住其余的。循环经 `tenant.Catalog.EnterRegistered` 进入环境所属的租户，事先以 `TxCatalog.GetTx` 排除已删除的租户：它们的行留在原处，不收敛、不清理。

**存活核对。** 只用静态凭据的环境，序号不再变化，上面的循环不会去问它。本模块另每隔 `liveness-interval` 对计划表里的每个环境问一次 `Carrier.Stat`，对核心里属于各载体种类而没有计划行的每个使用者也问一次，答 `ErrGone` 的转入 `Forget`：销毁的事件丢了、登记了而计划没有写下就销毁的环境由此被清理。已删除的租户里的环境事先以 `TxCatalog.GetTx` 排除，不问也不清理。

**收敛之前先备齐取值与目录的位置。** 发起收敛的一方在取环境租约之前先调 `Uses.Refresh`，并对记下、未失去而还没有放好的各目录调 `Uses.Directory` 取得位置，计划行的 `rewrite` 为真时对未失去的全部目录都取；`Apply` 刚经 `Preview` 取得的直接用。`Directory` 答 `ErrUnavailable` 的目录这一次不放，也不算没有做完：凭据恢复可交出时变更序号加一，本模块再来。它答别的错误的，这条目录算没有做完。备齐失败或租户进不去时收敛照常进行，缺的别名按没有取值处理；核心记着这些别名被要求过取值，它的循环接着为它们签，签出之后变更序号加一，本模块再来。

**环境租约。** 收敛在该环境的租约之内进行：把计划行上的 `lease_holder` 换成本次操作的随机标记、`lease_until` 设为当前时刻加 `lease-duration`，条件是原来的期限已过。取不到时前台的调用等到取得或 `ctx` 结束，后台的调用跳过，下一轮再做。持有者每隔期限的四分之一续期；租约之内对计划行与投放表的每一次写入都以 `lease_holder` 仍是本次的标记为条件，条件不成立即放弃。租约之内不续期、不签发，只经 `Uses.Snapshot` 读现有的取值；`Apply` 另在租约之内调 `Uses.Hold`，它不取核心的续期租约。

取得租约之后：

1. 在一个事务里锁住计划行，记下 `plan_version`；`rewrite` 为真时把这个环境全部投放行标为不确知，把各目录的“已放好”清掉，清掉它，并把 `converged` 置空。
2. 记下这一刻的时刻，再调 `Uses.Snapshot`，记下它交回的变更序号。取值型的别名，结果是下列之一：**有取值**（`OutcomeValue`），**没有取值**（`OutcomeNone`，计划里有而快照里没有的别名同此），**保持现状**（`OutcomeKeep`）。目录的别名原因是 `deleted` 的，在计划行里把这条目录标为已失去。
3. 算出每一项应有的内容。文件项：它引用的别名里有一个没有取值，这个文件应当不存在；渲染时取值里没有所要的字段的，这一项按没有取值处理，原因是 `missing-field`；没有这样的别名而有一个保持现状，这一项保持现状，投放表里它的行确知时不动，不确知时以各别名现有的取值重新渲染并重写，还没有行时不写入、等情形解除；其余的渲染模板。助手项：`ssh-agent` 约定的始终是助手程序的字节与说明文件，另有一行签名套接字；其余约定的，它的各条路由所用的别名里有一个有取值，就是助手程序的字节与说明文件，取 `Carrier.Stat` 交回的架构对应的那一份；没有一个有取值而有一个保持现状，这一项保持现状；都没有取值时应当不存在。架构为空时这一项留待下一次。没有取值的路由在 `Answer` 时按没有凭据作答。
4. 在一个事务里把投放表改成应有的样子：应有而没有行的插入一行；有行而已不应有的把应有的摘要置空；保持现状的不动。
5. 对需要动的每一行调载体。需要动的行是：应有与已写下的摘要不同的，已写下的内容不确知的。应有的摘要为空的行排在其余的行之前，彼此之间按 `Withdraw` 的次序。调用之前先把这一行标为“正在写”并提交；文件、助手程序与说明文件的行，应有的摘要为空即 `RemoveFile`，否则 `WriteFile`；签名套接字的行，应有的摘要为空即 `RemoveSocket`，否则 `PlaceSocket`；成功即记下已写下的摘要、所依据的凭据版本与到期时刻，清除“正在写”与“不确知”。取到了位置的各目录调 `PlaceDir`，成功即标为已放好；失败的把原因记在计划行里这条目录上，由 `DirStatus.Reason` 交出，同一条目录在放好之前只发布一次 `credential.delivery.failed`。`ErrNotRunning` 即停下，留到 `Sync`；`ErrGone` 即停下，放租约之后转入 `Forget`；`ErrBusy` 即停下，不算失败；其余错误记在这一行上，同一项在送达之前只发布一次 `credential.delivery.failed`，其余各行照常进行。
6. 把 `converged` 写成第 2 步记下的序号，把 `converge_at` 设为第 2 步判为有取值或保持现状的各份取值里最早的到期时刻，没有带到期时刻的即置空，并记下本副本的配置摘要；随后放租约。这三项只在下列条件都成立时才写：各行都已一致；没有一项留待下一次；每条未失去的目录都已放好，或这一次 `Directory` 对它答了 `ErrUnavailable`；没有一个别名的原因是 `pending`；计划行的 `plan_version` 仍是第 1 步记下的那个。任何一条不成立即都不写，这个环境仍算要收敛。

**已写下的内容不确知的行。** 一行标着“正在写”而进程退出，或对载体的调用超时，实际写没写成无从得知；环境被重建之后，里面的文件已不在而投放表仍记着它们。这样的行不拿已写下的摘要与应有的比较，一律重做；应有的摘要为空时也先 `RemoveFile` 再删行。一行只在应有的摘要为空、已写下的摘要为空且内容确知时删除。

**撤下一个助手项。** `Withdraw` 与一个助手项应当不存在之后的收敛都先删助手程序，后删它的说明文件；`ssh-agent` 约定的签名套接字在两者之前撤掉。助手程序那一行这一轮没有删成时，它的说明文件这一轮不删，留给下一轮收敛或下一次 `Withdraw`：没有删成指删除失败，或收敛里的调用被打断而结果不明，`Withdraw` 把载体答环境已不存在算作删成。删除途中与删除失败之后，环境里都只会是助手程序与说明文件都在，或助手程序不在。撤下途中助手程序被调用时，遇到的只能是下列之一：两者都在，调用经通道交给 `Answer`，计划已撤回或路由所用的别名都给不出取值时按该约定的没有凭据作答；助手程序不在，工具找不到它，与撤完之后相同。

**`Sync`。** 它先不取租约，把计划行的 `rewrite` 置上，再去收敛。任何一次收敛在第 1 步看到它，就把各行标为不确知并把 `converged` 置空：环境恢复之后每一个文件都重写一遍（REQ-credential-delivery-008），中途失败的因 `converged` 为空而由循环接着做。`Sync` 没有等到租约的，循环凭 `rewrite` 接着做。

**`Forget`。** 先经 `Uses.Release` 释放核心里的使用者，再取环境租约，删除计划行与投放行。环境没有计划行时只做前一步。先释放后删行：两步之间进程退出，再来一次时计划行还在，会接着做完。

### 环境变量

`Env` 对计划里每个环境变量项渲染模板，取值经 `Uses.Value` 取得：不足比例时核心先续期。`${root}` 取 `Carrier.Stat` 交回的根，`${socket(…)}` 取 `Carrier.SocketAddress`；两者都不要求环境在运行。收敛第 3 步渲染文件项时同样取自它们。一个别名给不出取值时，引用它的环境变量列在 `Missing` 里，其余照常交回，不答错误。

### 凭据被删除之后

核心把凭据置为正在删除时使这个环境的变更序号加一。收敛时它的别名没有取值，引用它的文件随之删除；指向它的目录在计划行里标为已失去，`Status` 交回 `Lost`。环境不在运行时收敛不进行，`Apply` 在比较 `Dirs` 之前自己调一次 `Uses.Snapshot` 把已失去的标上。此后这个环境照常可以 `Apply`：比较 `Dirs` 时除去已失去的各条，`Dirs` 为 nil 即不变；登记时已失去的目录的别名仍然带上。环境里那个位置上是一个被清空的目录；核心把它留到这个环境被 `Forget` 之后才删，沙箱在此之前挂起再恢复不受影响。

### 诊断与指标

**日志。** 任何一条日志都不含取值、模板渲染出的内容、助手程序的请求与应答，环境与凭据以标识出现。它在这些时刻各写一行，字段名固定：

| 事件 | 级别 | 字段 |
|---|---|---|
| 启动诊断：没有配置 `helper`、没有登记任何载体 | `Info` | `missing` |
| 一个投放项写不进环境 | `Warn` | `kind`、`environment_id`、`path`、`cause` |
| 环境已不存在，清理它的记录 | `Info` | `kind`、`environment_id` |
| 存活核对发现没有计划的使用者并释放它 | `Info` | `kind`、`environment_id` |
| 收敛一个环境失败 | `Warn` | `kind`、`environment_id`、`cause` |
| 核对一个环境失败 | `Warn` | `kind`、`environment_id`、`cause` |
| `ssh-agent` 约定下一个别名列密钥或签名失败 | 原因为 `unavailable` 时 `Info`，其余 `Warn`，`canceled` 不写 | `kind`、`environment_id`、`alias`、`op`、`reason` |
| 收敛循环的一轮结束 | `Debug` | `duration_ms`、`converged`、`failed` |

模块正在停止时收敛与核对的失败只记 `Debug`。

签名入口失败的那一行里，`op` 是 `list`（列出密钥的请求）、`keys`（签名请求里列密钥）或 `sign`（签名），`reason` 的取值与审计明细相同，不写错误的文本。它按环境、别名、`op` 与原因限量：同一项上次写下不满一小时且原因没变就不写，原因变了或满了一小时再写一行，这一操作对这个别名成功一次即清掉这一项；一个进程记着的项至多 4096 个，写入新项时先清掉一小时之前的，仍满则整表清空。记录量因此与连接次数无关（REQ-credential-delivery-026）。

**指标。** 装配里有 `observability.MeterProvider` 时报：

| 指标 | 类型 | 标签 |
|---|---|---|
| `credential.deliveries` | 计数 | `carrier`、`form`（`file`、`helper`）、`outcome`（`written`、`removed`、`failed`，调用因 `ctx` 取消而被打断时的 `canceled`） |
| `credential.deliveries.pending` | 当前值 | `carrier` |
| `credential.helper.requests` | 计数 | `protocol`、`outcome` |

`credential.deliveries.pending` 是最近一轮收敛循环里该载体种类下判定为要收敛的环境数，跨租户，不含已撤回的环境与已删除租户的环境。

## 错误与失败语义

| 情形 | 结果 |
|---|---|
| 计划引用不存在的别名或输出字段，两项写同一个路径或同一个环境变量，文件落在目录之内，`Dirs` 与记下的不同 | `ErrInvalidPlan`，计划不落下 |
| 核心拒绝这次取用：使用许可、新出现或改指的别名指向正在删除的凭据、运行身份不符 | 核心的哨兵原样交回，计划不落下 |
| 计划需要助手程序而没有配置、没有环境那种架构的一份、载体不承接，或环境没有满足要求；载体的种类没有登记 | `ErrUnsupported`，计划不落下 |
| 文件项写不进运行中的环境 | 计划已落下；`Apply` 答包裹载体错误的错误，`Status` 里有该项的原因；后台循环重试 |
| 环境不在运行，或正被占用 | 计划已落下，`Apply` 成功；文件在 `Sync` 时或下一轮循环写入 |
| 一个别名给不出取值 | `Env` 把用到它的环境变量列在 `Missing` 里，`Answer` 按没有凭据作答，文件随收敛删除 |

`Apply`、`Sync` 与 `Forget` 是幂等的。

### 非保证

- **运行中的命令未必用上新值。** 环境变量在进程启动时就定了；文件要工具重读；助手程序要工具再运行一次；目录要工具再读一次。
- **一个文件引用多份凭据时，其中一份给不出取值，整个文件不存在。** 助手程序按路由处置，其余路由不受影响。
- **计划落下之后，为该环境取环境变量的调用不再判断使用许可。**
- **文件的上级目录经过符号链接时可能写不进去。** 沙箱代建上级目录时遇到符号链接即拒绝，镜像里这样的路径上的文件项一直是未送达。
- **撤回收不回环境里的进程已经读到的值；停用收不回已经交给环境的目录。**
- **审计的量由环境里的进程决定。** 每一次取凭据、每一次签名各记一行，环境里的任何进程都可以反复触发。签名入口失败的日志不在此列：每个副本对每个环境、别名、操作与原因每小时至多写一行，多个副本各写各的。
- **以 `ssh-add -h` 限定了目标主机的密钥经签名入口签不了。**
- **环境恢复之后到文件重写完成之间，先启动的命令读到的是恢复之前的内容或读不到。** 调用方在执行命令之前自己调 `Sync`。
- **迟到的写入可能盖回旧内容。** 一次对载体的写入发出之后租约过期、别的副本写了新的内容，先前那一次才落地时，环境里是旧内容而投放表记着新的；下一次变更时改正。
- **macOS 主机上，把登录写进钥匙串的工具用不了本机载体的目录形态。**
- **本机载体的环境在进程重启之后要调用方重新 `Open`。** 在那之前它的文件不更新，助手程序连不上。
- **滚动升级期间，配置不同的新旧副本会各按自己的配置收敛同一个环境。** 旧副本退出之后以新副本的为准。
- **沙箱的状态变化到不了本模块时，恢复之后的重写靠调用方的 `Sync`，销毁之后的清理靠循环发现。**

## 并发与事务边界

- **环境租约。** 计划行带随机的持有者标记与期限，持有者定期续期。对一个环境的文件与助手程序的每一次写入、对投放表的每一次回写都在它之内并以标记为条件，写之前重读计划与取值：续期之后的重写与 `Apply` 因此不会依据过时的计划去写，也不会写回已被删除的文件。
- **与核心的租约不嵌套。** 环境租约之内不调 `Uses.Refresh`、`Uses.Value` 与 `Uses.Directory`，只调不取核心续期租约的 `Uses.Snapshot` 与 `Uses.Hold`。
- **先读序号。** `Snapshot` 先读变更序号再读各行，收敛成功时写回的是那个序号：这期间凭据又变了的，序号已经更大，下一轮再做。
- **`Sync` 与进行中的收敛。** `rewrite` 的置上不需要租约；它的查看、清除、把各行标为不确知与把 `converged` 置空在同一个事务里并锁住计划行。置上发生在这个事务之后的，由下一次收敛看到：`rewrite` 为真本身就是要收敛的条件。
- **`Apply` 与进行中的收敛。** 计划每写一次 `plan_version` 加一并把 `converged` 置空；一次按旧计划做完的收敛写回 `converged` 时版本已变，不写，新计划因此不会被一个旧的 `converged` 盖住。
- **`Forget`。** 先经 `Uses.Release` 释放使用者，再取环境租约，删除计划行与投放行。环境已不存在，投放行不必逐个删除文件。所属的租户已删除时核心的 `Release` 不做任何事，本模块的行同样留在原处。

## 扩展点

**新增一种载体即新增一个交付 `delivery.Carrier` 的模块**，准入条件见“载体”。载体的种类名同时是核心里使用者的种类名。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 接口与公共类型、哨兵 | 已实现 | `pkg/credential/delivery/delivery.go` `Deliveries`、`Environment`、`Plan`、`Item`、`FileTarget`、`HelperTarget`、`Route`、`DirMount`、`Prepared`、`DirDeclaration`、`EnvResult`、`MissingEnv`、`PlanStatus`、`ItemStatus`、`DirStatus`；`pkg/credential/delivery/helpers.go` `Helpers`、`HelperRequest`、`HelperReply`；`pkg/credential/delivery/carrier.go` `Carrier`、`CarrierInfo`；`pkg/credential/delivery/events.go` `EventPlanApplied`、`EventDeliveryFailed`、`DeliveryFailed`；`pkg/credential/delivery/errors.go` `ErrInvalidPlan`、`ErrUnsupported`、`ErrNotFound`、`ErrNotRunning`、`ErrBusy`、`ErrGone`；`pkg/credential/delivery/template.go` 模板的语法 |
| 投放计划、收敛与助手程序的应答 `credential.delivery` | 已实现 | `pkg/credential/delivery/module.go` `Module`、`ModuleName`；`pkg/credential/delivery/prepare.go` `Prepare`；`pkg/credential/delivery/apply.go` `Apply`；`pkg/credential/delivery/env.go` `Env`；`pkg/credential/delivery/sync.go` `Sync`；`pkg/credential/delivery/withdraw.go` `Withdraw`；`pkg/credential/delivery/forget.go` `Forget`；`pkg/credential/delivery/status.go` `Status`；`pkg/credential/delivery/answer.go` `Answer`；`pkg/credential/delivery/converge.go` `converge`；`pkg/credential/delivery/converge_desired.go` `desiredFiles`；`pkg/credential/delivery/rounds.go` `convergeRound` |
| 助手程序 `pkg/credential/helper` | 已实现 | `pkg/credential/helper/main.go` `main`；`pkg/credential/helper/fetch.go` `fetchMain`；`pkg/credential/helper/channel.go` `exchange` |
| 沙箱载体 `credential.sandbox` | 已实现 | `pkg/credential/sandbox/module.go` `Module`；`pkg/credential/sandbox/product.go` `ModuleName`、`Kind`；`pkg/credential/sandbox/carrier.go` `Stat`、`WriteFile`、`RemoveFile`、`DeclareDir`、`CheckDir`、`HelperChannel`；`pkg/credential/sandbox/handler.go` `HandleCall`；`pkg/credential/sandbox/runner.go` `Run`；`pkg/credential/sandbox/events.go` `eventsOnResumed`、`eventsOnDestroyed` |
| 本机载体 `credential.local` | 已实现 | `pkg/credential/local/module.go` `Module`、`ModuleName`；`pkg/credential/local/local.go` `Kind`、`Locals`、`LocalSpec`；`pkg/credential/local/lifecycle.go` `Open`、`Close`；`pkg/credential/local/carrier.go` `Stat`；`pkg/credential/local/helper_socket.go` `HelperChannel` |
| 签名入口（`ssh-agent` 约定） | 已实现 | `pkg/credential/delivery/protocol_sshagent.go` `answerAgent`；`pkg/credential/delivery/failnotes.go` `reasonOf`、`failNotes`；`pkg/credential/helper/serve.go` `serveMain`；`pkg/credential/sandbox/carrier.go` `SocketAddress`；`pkg/credential/local/signing_socket.go` `SocketAddress`、`PlaceSocket`、`RemoveSocket` |
| 助手程序应答的审计与连不上平台时的重试 | 已实现 | `pkg/credential/delivery/audit.go` `vocabulary`、`answerAuditor`；`pkg/credential/helper/channel.go` `retryUnreachable`；`pkg/credential/helper/main.go` `exitUnreachable` |
| 存活核对与经 `credential.Listener` 的告知 | 已实现 | `pkg/credential/delivery/liveness.go` `livenessRound`；`pkg/credential/delivery/queue.go` `HolderChanged` |
