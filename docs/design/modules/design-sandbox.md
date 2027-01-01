# sandbox

本[模块](../../glossary.md)是业务后端的 agent 沙箱能力：业务后端创建一个沙箱，在里面逐条执行命令并取回输出，用完销毁。它拥有沙箱与命令的记录、沙箱的状态机、命令的监督方式、并发上限与对账，不拥有终端用户授权、镜像的构建、挂载目录里的内容、出站网络的限制与已发布端口的访问控制。读职责清单前应持有的一句话心智模型是：数据库的行说明沙箱与命令存在与否，计算实例可以随时重建，命令的输出与退出状态写在沙箱内的文件里，沙箱运行期间凭标识都能查到状态、接着读没有读走的输出。

第一遍的次序是职责、术语表、外部接口契约、依赖、UML 图、核心数据结构与核心算法与流程：职责与外部接口契约给出沙箱与命令各有哪些动作，UML 图给出接口、状态机与一条命令的时序，核心数据结构给出表与记录目录的布局，核心算法与流程开头的走查跟一个沙箱从创建到销毁的持久状态。错误与失败语义、并发与事务边界、扩展点属查阅用。竞态情形（挂起与执行命令并发、名额的占用与归还、对账与进行中的恢复）是最后的自检项，与并发与事务边界一并核对。

## 职责

本能力是给**业务后端**用的能力，不是给终端用户用的功能。业务后端在进程内经 `sandbox.Sandboxes` 创建、挂起、恢复与销毁沙箱，在沙箱里执行命令、读输出、读写文件；谁可以用沙箱、可以执行什么，是业务后端的判断。本能力不挂 HTTP 路由，不导出 MCP 工具，不声明权限点。

- **维持沙箱的记录与状态。** 创建落一行沙箱记录并使它进入运行状态；挂起释放它占用的 CPU 与内存；恢复使它回到运行状态；销毁删除计算实例与记录目录，并把行置为墓碑。调用方拿到的是沙箱标识，不是容器标识。
- **在沙箱里执行命令并保留其结果。** 一条命令落一行记录，由注入沙箱的监督程序启动；它的 stdout、stderr 与退出状态写在记录目录里。调用方凭命令标识查状态、按偏移读输出、向标准输入写入、调整终端尺寸、取消。命令不随发起它的调用结束，也不随本进程的重启结束。
- **按声明发布沙箱里的端口。** 调用方在创建时声明要发布的端口，沙箱运行期间每个端口有一个沙箱之外可达的地址，记在沙箱记录上。发布与否由调用方决定，不声明即不发布。
- **在计算实例每一次启动之前写下声明的准备项。** 调用方可以在创建时要求为运行身份补一条 `/etc/passwd` 条目、在 `LinkDir` 下为只读挂载里的文件建符号链接；后端在沙箱里还没有任何进程时写下它们，建出的文件、链接与目录属主与属组都是 0（见“准备步骤”，REQ-sandbox-088、REQ-sandbox-089）。
- **校验创建时的声明。** 镜像须在部署者配置的允许清单内，挂载须出自部署者声明的挂载源，运行身份的用户与组缺省都不得是 0。
- **兑现并发上限。** 每个租户运行中的沙箱数与整个部署运行中的沙箱数各有上限，到上限时创建与恢复以各自的哨兵拒绝。
- **对账。** 后台循环比较行与后端的计算实例：计算实例已不在运行的沙箱记为挂起，其下运行中的命令记为丢失；没有对应行的计算实例删除。
- **经后端中立的接口触达后端。** 计算实例的建立、释放、删除与命令的执行经 `sandbox.Runtime`，`sandbox.docker` 是它的一个实现。
- **把沙箱里的进程发出的请求交给业务模块。** 声明了 `Calls` 的沙箱里，进程经 `CallPath` 发出请求，本模块连同沙箱的标识交给装配里的 `CallHandler`，把应答送回（REQ-sandbox-084）。
- **在沙箱的状态变化之后发布事件。** 沙箱被挂起、恢复与销毁，各经事务发件箱发布一个事件（REQ-sandbox-085）。

**挂起与恢复之间承诺保留的只有这些：沙箱的标识、标签、挂载的内容、命令没有读走的输出。** 挂载之外的文件系统改动由后端尽力保留，不在承诺之内；进程与端口发布出来的地址不保留。承诺的范围固定，不随后端分级（[ADR-sandbox-lifecycle](../../adr/adr-sandbox-lifecycle.md)）。

### 非职责

- **不做终端用户授权判定。** 本模块只校验租户、沙箱状态与声明的合法性。
- **不限制出站网络。** 出站放开。沙箱之间缺省互通，不同租户的也在内；声明了 `Isolated` 的沙箱与其他沙箱互不可达。
- **不对已发布的端口做访问控制，也不为它提供反向代理。** 能到达发布地址的一方就能访问该端口；地址绑在哪里由部署者配置，谁可以拿到地址由调用方判断。
- **不做快照、暂停与迁移，不与对象存储互通，不分发镜像。**
- **不自动挂起，不设空闲超时与寿命（REQ-sandbox-028）。** 创建成功的沙箱只因调用方的 `Destroy` 或所属租户的删除而销毁（REQ-sandbox-076）；遗留的沙箱由调用方按标签列举后清理。
- **不提供附着在一条连接上的终端会话。** 命令的标准输入与伪终端由沙箱内的监督程序持有，调用方经 `WriteInput`、`Resize` 与 `Output` 分次读写；本能力不提供把调用方的终端直接接到命令上的双向流。
- **不管理挂载目录里的内容与用量。** 目录由部署者与调用方在主机上准备，沙箱里的进程对读写挂载的改动没有回滚。
- **不构建镜像，不规定镜像里装什么**，只要求镜像满足“对镜像的要求”一节。
- **不提供以 root 执行命令或写任意路径的途径。** 准备项只有补 `/etc/passwd` 条目与在 `LinkDir` 下建链接，不写 `/etc/group` 与 `/etc/shadow`；沙箱里的命令从不以声明之外的身份运行，`allow-root` 的含义不因准备项改变。
- **不写审计行。** 根包声明审计动作的类型名，由宿主发布事件（见“审计动作”）。
- **不排队、不重试。** 到上限的创建与恢复立即以哨兵拒绝，是否等待归调用方。
- **不调度多个守护进程。** `sandbox.docker` 面对配置给出的那一个守护进程。

## 术语表

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 沙箱 | sandbox | 本文档与 `pkg/sandbox` | 一行沙箱记录连同它在后端的计算实例：一个带固定镜像、运行身份、挂载与资源上限的隔离环境，命令在其中执行。 |
| 计算实例 | instance | 本文档与 `pkg/sandbox` | 后端里承载一个沙箱的运行实体，Docker 后端里是一个容器。它可以被释放后重建，重建不改变沙箱的标识。 |
| 挂载源 | mount source | 本文档与 `pkg/sandbox` | 部署者在后端配置里声明的一个名字，指向后端可以挂进沙箱的一处目录；Docker 后端里是守护进程所在主机上的一个根目录。 |
| 记录目录 | record directory | 本文档与 `pkg/sandbox` | 后端在每个沙箱里提供的一个目录，监督程序把各条命令的输出与退出状态写在其中，沙箱的运行身份可以写它；它在挂起与恢复之间保留，销毁时删除。 |
| 监督程序 | supervisor | 本文档与 `pkg/sandbox` | 由后端放进每个计算实例的一个可执行文件，`sandbox.manager`在沙箱内做的每一件事都经它完成：启动命令、持有命令的标准输入与伪终端、保存输出、计时、写下退出状态、读写文件。 |
| 占有 | lease | 本文档与 `pkg/sandbox` | 沙箱行上的一个带期限的标记，说明有一次后端操作正在这个沙箱上进行；持有它的一方才可以调用后端改动该沙箱的计算实例，期限过了它自动失效。 |
| 调用方 | caller | 本文档 | 经 `Sandboxes` 使用沙箱的业务代码，需求文档里称业务模块。 |
| 监督进程 | supervising process | 本文档与 `pkg/sandbox` | 监督程序为一条命令启动的一个进程，与该命令同寿，不依赖发起它的调用存活。 |
| 准备项 | preparation | 本文档与 `pkg/sandbox` | 声明里要求后端在计算实例每一次启动之前以 root 写进其文件系统的一项改动。闭集：为运行身份补一条 `/etc/passwd` 条目；在 `LinkDir` 下建一个符号链接。 |

## 外部接口契约

### 交付的功能

```go
// Sandboxes 是沙箱与命令的生命周期接口，由 sandbox.manager 排他交付。
// 租户一律取自 ctx。
type Sandboxes interface {
    Create(ctx context.Context, d Declaration) (Sandbox, error)
    Get(ctx context.Context, id string) (Sandbox, error)
    List(ctx context.Context, q ListQuery) ([]Sandbox, error)
    Suspend(ctx context.Context, id string, opts SuspendOptions) error
    Resume(ctx context.Context, id string) error
    Destroy(ctx context.Context, id string) error

    Run(ctx context.Context, id string, spec CommandSpec) (Command, error)
    Command(ctx context.Context, commandID string) (Command, error)
    Output(ctx context.Context, commandID string, q OutputQuery) (OutputReader, error)
    DiscardOutput(ctx context.Context, commandID string) error
    Cancel(ctx context.Context, commandID string) error
    Commands(ctx context.Context, id string, q CommandQuery) ([]Command, error)
    // WriteInput 把 r 的字节写进命令的标准输入，交回已写入的字节数；
    // closeAfter 为真时写完即关闭标准输入。r 可以为 nil。
    WriteInput(ctx context.Context, commandID string, r io.Reader, closeAfter bool) (int64, error)
    Resize(ctx context.Context, commandID string, size TerminalSize) error

    WriteFile(ctx context.Context, id, path string, r io.Reader, size int64, opts WriteOptions) error
    ReadFile(ctx context.Context, id, path string) (io.ReadCloser, error)
    RemoveFile(ctx context.Context, id, path string) error
}

// Pinger 说明后端此刻是否可达，由 sandbox.manager 与 Sandboxes 一同排他交付。
type Pinger interface {
    Ping(ctx context.Context) error // 只答 nil 或包裹 ErrRuntimeUnavailable 的错误
}

type WriteOptions struct {
    Mode    fs.FileMode // 权限位；零值取 0644 再经运行身份的掩码
    Parents bool        // 为真时建出路径上缺少的各级目录
}

type State string

const (
    StateRunning   State = "running"   // 占着名额，可以执行命令；建立与恢复途中计算实例可能尚未就绪
    StateSuspended State = "suspended" // 不占 CPU 与内存，不能执行命令
)

type SuspendOptions struct {
    // Force 为真时不因沙箱里有运行中的命令而拒绝：计算实例照样释放，
    // 这些命令记为 lost。
    Force bool
}

type SuspendReason string

const (
    SuspendRequested    SuspendReason = "requested"     // 调用方的 Suspend
    SuspendForced       SuspendReason = "forced"        // 调用方带 Force 的 Suspend
    SuspendInstanceLost SuspendReason = "instance-lost" // 对账发现计算实例已不在运行
)

type Declaration struct {
    IdempotencyKey string            // 可省；同一租户未销毁的沙箱里唯一
    Image          string
    User           User
    Mounts         []Mount
    Env            map[string]string // 加密落库，并留在计算实例的配置里
    Ports          []Port            // 要发布的端口，空即不发布
    Limits         Limits
    // Isolated 为真时这个沙箱与其他沙箱之间互不可达，出站不受影响。为假时
    // 它与同样未隔离的沙箱互通。
    Isolated bool
    // Calls 为真时沙箱里的进程可以经 CallPath 向业务模块发请求。
    Calls bool
    // Preparation 是计算实例每一次启动之前由后端以 root 写下的准备项，零值即没有。
    Preparation Preparation
    Labels      map[string]string // 不透明，本模块不解释
}

type Protocol string

const (
    TCP Protocol = "tcp"
    UDP Protocol = "udp"
)

// Port 是沙箱内要发布的一个端口。
type Port struct {
    Port     uint16
    Protocol Protocol // 空即 tcp
}

// PublishedPort 是一个已发布端口在沙箱之外可达的地址。
type PublishedPort struct {
    Port     uint16
    Protocol Protocol
    Host     string // 后端给出的地址
    HostPort uint16 // 后端分配，调用方不能指定
}

type User struct {
    UID uint32
    GID uint32
}

type Mount struct {
    Source   string // 挂载源的名字
    SubPath  string // 源之下的相对路径，指向一个目录或单个文件，空即源的根
    Target   string // 沙箱内的绝对路径
    ReadOnly bool
}

// Preparation 是声明里的准备项，见“准备步骤”。
type Preparation struct {
    Passwd *PasswdEntry // 非空时为运行身份补 /etc/passwd 条目
    Links  []Link       // 在 LinkDir 下建的符号链接
}

// PasswdEntry 是要补的 /etc/passwd 条目里由调用方给出的各栏。uid 与 gid
// 取 Declaration.User，口令一栏固定为 x，注释一栏为空。
type PasswdEntry struct {
    Name  string
    Home  string
    Shell string
}

// Link 是 LinkDir 之下的一个符号链接。
type Link struct {
    Name   string // LinkDir 之下的文件名，一个路径段
    Target string // 链接的内容：沙箱内的绝对路径，落在一条只读挂载之内
}

// Limits 里 CPUMillis、MemoryBytes 与 PIDs 为零时取设置里的缺省值，缺省值
// 也为零即不设上限；DiskBytes 没有缺省值。缺省值在创建时取定，
// Sandbox.Limits 是取定之后、实际生效的值：后端不兑现磁盘上限时，其中的
// DiskBytes 为零。
type Limits struct {
    CPUMillis   int64 // 千分之一个 CPU
    MemoryBytes int64
    PIDs        int64
    DiskBytes   int64 // 只在后端兑现时生效，见 Capabilities
}

type Sandbox struct {
    ID             string
    State          State
    SuspendReason  SuspendReason // State 为 suspended 时有值
    SuspendedAt    *time.Time    // State 为 suspended 时有值
    IdempotencyKey string
    Image          string
    User           User
    Mounts         []Mount
    Ports          []Port          // 声明要发布的端口
    Published      []PublishedPort // 各端口当前的地址，只在 running 时有值
    Limits         Limits
    Isolated       bool
    Calls          bool
    Preparation    Preparation
    Arch           string // 计算实例的处理器架构，GOARCH 的写法；计算实例从未建立时为空
    Labels         map[string]string
    CreatedAt      time.Time
    UpdatedAt      time.Time
}

type ListQuery struct {
    Labels map[string]string // 每一对都须相等
    Limit  int
    After  string // 上一页最后一个沙箱的 ID，空即从头
}

type CommandSpec struct {
    IdempotencyKey string            // 可省；同一个沙箱的命令里唯一
    Argv           []string
    Dir            string            // 工作目录，空即镜像的工作目录
    Env            map[string]string // 只交给这条命令的进程，不落库
    Timeout        time.Duration     // 零取设置 command-timeout，声明了 NoTimeout 时除外
    // NoTimeout 为真时命令不限时，不读 command-timeout；此时 Timeout 须为零。
    NoTimeout bool
    // Stdin 为真时命令的标准输入是一条开着的管道，经 WriteInput 写入、显式
    // 关闭。为假时标准输入接空设备。
    Stdin bool
    // NoOutput 为真时不保存这条命令的输出：输出照常读走，随即丢弃。
    NoOutput bool
    // TTY 非空时命令在这个尺寸的伪终端里运行：标准输入、stdout 与 stderr 都
    // 接在终端上，输出合成一条流，记在 Stdout 之下。为空时不分配终端。
    TTY *TerminalSize
}

type TerminalSize struct {
    Rows uint16
    Cols uint16
}

type CommandState string

const (
    CommandRunning  CommandState = "running"
    CommandFinished CommandState = "finished"
)

type Reason string

const (
    ReasonExited    Reason = "exited"    // 进程自己结束，退出码见 ExitCode
    ReasonTimeout   Reason = "timeout"   // 超时被结束
    ReasonCancelled Reason = "cancelled" // 被 Cancel 结束
    ReasonOOM       Reason = "oom"       // 首进程被内存不足的终止机制结束
    ReasonDestroyed Reason = "destroyed" // 随沙箱销毁；只记在库里，所属沙箱已销毁的命令对调用方不存在
    ReasonLost      Reason = "lost"      // 命令没有启动，或它的会话里已没有进程而退出状态无从得知
)

type Command struct {
    ID              string
    SandboxID       string
    IdempotencyKey  string
    Argv            []string
    Dir             string
    Timeout         time.Duration // 取定之后的值，零即不限
    Stdin           bool
    TTY             *TerminalSize // 声明时的尺寸
    State           CommandState
    Reason          Reason // State 为 finished 时有值
    ExitCode        int    // Reason 为 exited 时有意义
    NoOutput        bool
    // OOMKilled 为真表示命令运行期间沙箱里发生过内存不足的终止，被终止的
    // 可能是这条命令的某个子进程，也可能是同一沙箱里另一条命令的进程。
    OOMKilled bool
    StartedAt       time.Time
    FinishedAt      *time.Time
}

type CommandQuery struct {
    State  CommandState // 空即不按状态过滤
    Limit  int
    After  string // 上一页最后一条命令的 ID，空即从头
    // IdempotencyKey 非空时只含这个沙箱里持有该键的那一条命令，至多一条；
    // 查询从不启动命令。
    IdempotencyKey string
}

type Stream string

const (
    Stdout Stream = "stdout"
    Stderr Stream = "stderr"
)

// OutputReader 交回一条流的字节，一次 Read 交回的字节在流里连续，不跨越缺口。
// Offset 是读取推进到的位置：起初是要求的偏移，之后是最后交回的字节之后，Read
// 越过已被删除的输出时随之越过；它只在 Read 里变化，不减小。Read 交回 n 个字节
// 之后，这 n 个字节从 Offset() 减 n 起，起点比此前的 Offset 靠后即其间的输出已
// 被删除；Read 交回 io.EOF 之后，Offset 比最后交回的字节之后靠后即流末尾的输出
// 已被删除。
type OutputReader interface {
    io.ReadCloser
    Offset() int64
}

type OutputQuery struct {
    Stream Stream
    Offset int64 // 从这个字节偏移读起
    Follow bool  // 读到命令结束且输出读完为止
}

// Runtime 是后端接口：计算实例的建立、释放、删除与命令的执行经它进出。
type Runtime interface {
    Name() string
    // Capabilities 说明这个后端按当前的配置兑现哪些可选项。
    Capabilities() Capabilities
    // Ensure 使这个沙箱的计算实例存在并在运行，带上 Instance 里的镜像、身份、
    // 挂载、环境变量、端口与上限，交回各端口当前发布的地址。计算实例每一次
    // 启动之前，Instance.Generation 写进 GenerationPath，Instance.Preparation
    // 按“准备步骤”写下；
    // 返回时 Instance.Supervisor 里相符的一份在 SupervisorPath 给出的路径上，
    // 已有的各份不动。
    Ensure(ctx context.Context, inst Instance) (EnsureResult, error)
    // Release 使计算实例不再占用 CPU 与内存。记录目录与挂载的内容不受影响。
    // 计算实例不存在即成功。
    Release(ctx context.Context, sandboxID string) error
    // Remove 删除计算实例与记录目录。幂等。
    Remove(ctx context.Context, sandboxID string) error
    // Exec 在运行中的计算实例里以沙箱的运行身份执行一条命令，等它结束，
    // 交回退出码。它留下的后台进程在 Exec 返回之后继续运行。ctx 结束或
    // 调用方进程退出时，Exec 关闭那个进程的标准输入，不负责结束它。进程
    // 没有启动起来时交回错误，不交回退出码；成因是要执行的文件不在计算
    // 实例里时，错误包裹 ErrSupervisorUnavailable，别的成因不用这个哨兵。
    Exec(ctx context.Context, sandboxID string, req ExecRequest) (int, error)
    // Observe 列出本部署名下的全部计算实例及其是否在运行，已停止的与只剩
    // 记录目录的也在内。
    Observe(ctx context.Context) ([]Observed, error)
    // Ping 问一次后端此刻是否接受调用，答 nil 或包裹 ErrRuntimeUnavailable
    // 的错误。它不触及任何计算实例。
    Ping(ctx context.Context) error
}

type Capabilities struct {
    DiskLimit   bool // 兑现 Limits.DiskBytes
    Isolation   bool // 兑现 Isolated
    Preparation bool // 兑现 Declaration.Preparation
}

type Instance struct {
    SandboxID   string
    Image       string
    User        User
    Mounts      []Mount
    Env         map[string]string
    Ports       []Port
    Limits      Limits
    Isolated    bool
    Preparation Preparation
    // Generation 是沙箱行这一次取得占有之后的序号。
    Generation int64
    // Supervisor 是各架构的监督程序，键取 GOARCH 的写法。后端取与计算实例
    // 架构相符的一份。
    Supervisor map[string][]byte
}

type ExecRequest struct {
    Argv   []string
    Stdin  io.Reader
    Stdout io.Writer
    Stderr io.Writer
}

type Observed struct {
    SandboxID string
    Running   bool
}

// RecordDir 是每个计算实例里记录目录的路径。后端保证沙箱的运行身份可以写它。
const RecordDir = "/.speed-sandbox-record"

// SupervisorDir 是每个计算实例里放监督程序的目录，在 RecordDir 之外。后端
// 使沙箱的运行身份可以执行其中的文件而不能直接改写它们，也不能改名与替换
// 这个目录。
const SupervisorDir = "/.speed-sandbox"

// GenerationPath 是计算实例里记着它这一次启动的序号的文件，内容是
// Instance.Generation 的十进制文本。后端在计算实例每一次启动之前写它。
const GenerationPath = SupervisorDir + "/generation"

// SupervisorPath 交回一份监督程序在计算实例里的路径，digest 是它内容的摘要。
// digest 取这一份文件内容 SHA-256 的小写十六进制，每种架构的一份各按自己的内容取；结果是 SupervisorDir + "/" + digest + "/supervisor"。
func SupervisorPath(digest string) string

// CallPath 是沙箱里发请求的入口：CallPath <服务名>，请求取自标准输入，应答写到标准输出。
const CallPath = SupervisorDir + "/call"

// ScratchDir 是每个计算实例里归沙箱运行身份的一处目录：可写，其中的文件可以执行，
// 不与其他沙箱共用。它在计算实例的可写层里，计算实例被重建之后是空的。
const ScratchDir = "/.speed-scratch"

// LinkDir 是准备项里符号链接所在的目录。
const LinkDir = "/usr/local/bin"

// CallHandler 承接一个服务名之下的请求。业务一侧的模块各交付自己的，可以并立；
// sandbox.manager 在 Init 里取用全部，不把它列进依赖声明。
type CallHandler interface {
    Service() string
    HandleCall(ctx context.Context, sandboxID string, request []byte) ([]byte, error)
}

// EnsureResult 是 Runtime.Ensure 的结果。
type EnsureResult struct {
    Ports []PublishedPort
    Arch  string // 计算实例的处理器架构，GOARCH 的写法
}

// NormalizeImage 把镜像引用补全为完整形式，即带上仓库主机、命名空间与标签，
// 有摘要的保留摘要。格式不合答包裹 ErrInvalidRequest 的错误。
func NormalizeImage(ref string) (string, error)

// ImagePolicy 是解析之后的镜像允许清单，sandbox.manager 按它判定声明的镜像。
// 零值不放行任何镜像。
type ImagePolicy struct{ /* 字段不导出 */ }

// ParseImagePolicy 按“声明的校验”里的规则解析允许清单。清单为空或含不合格式的
// 项时答包裹 ErrInvalidConfig 的错误，不合格式的项逐条按序号与取值点名。
func ParseImagePolicy(entries []string) (ImagePolicy, error)

// Allows 先按 NormalizeImage 补全 ref，再判定清单是否放行它；ref 格式不合答
// false 与包裹 ErrInvalidRequest 的错误。
func (p ImagePolicy) Allows(ref string) (bool, error)

// 状态变化的事件类型名。载荷含 sandbox_id，挂起的另含 reason。
const (
    EventStateSuspended = "sandbox.state.suspended"
    EventStateResumed   = "sandbox.state.resumed"
    EventStateDestroyed = "sandbox.state.destroyed"
)

// StateChanged 是三个状态事件的载荷，以 event.DecodePayload 解码；租户在 event.Event.TenantID。
type StateChanged struct {
    SandboxID string        `json:"sandbox_id"`
    Reason    SuspendReason `json:"reason,omitempty"` // 只在 EventStateSuspended 里有值
}

var (
    ErrSandboxNotFound     error // 本租户看不见的沙箱：未知 id、他人租户、已销毁，一律相同
    ErrCommandNotFound     error // 本租户看不见的命令，含所属沙箱已销毁的
    ErrStateConflict       error // 沙箱或命令的状态不允许这个动作
    ErrCommandsRunning     error // 沙箱里有命令在运行，Suspend 被拒绝
    ErrSandboxBusy         error // 另一次改动计算实例的操作正占有这个沙箱，稍后重试
    ErrIdempotencyConflict error // 幂等键已被一个声明不同的沙箱或内容不同的命令占用
    ErrQuotaExceeded       error // 本租户运行中的沙箱数已到上限
    ErrCapacityExceeded    error // 整个部署运行中的沙箱数已到上限
    ErrImageNotAllowed     error // 镜像不在允许清单内
    ErrImageUnusable       error // 镜像取不到，不是 Linux 镜像，或计算实例里根目录、SupervisorDir、RecordDir、ScratchDir、已有的监督程序、准备项要写的路径不满足要求，或计算实例里已有的内容与准备项冲突
    ErrMountNotAllowed     error // 挂载源未声明，路径经符号链接越出源的根，沙箱内的挂载位置已被换成符号链接，或要挂的路径不存在
    ErrInvalidRequest      error // 声明或请求的格式不合法
    ErrFileNotFound        error // ReadFile 的路径或 WriteFile 的上级目录不存在
    ErrSupervisorUnavailable error // 没有与计算实例架构相符的监督程序，或放进计算实例之后仍调不通
    ErrRuntimeUnavailable  error // 后端缺席、不可达，或一次后端调用失败
    ErrInvalidConfig       error // 配置跑不起来
)

// MountNotAllowedError 是挂载被拒时交回的错误，以 errors.As 取得；错误文本与 errors.Is 的结果都是 Err 的。
// 各字段是调用方为被拒那条挂载声明的值，认不出的项为空，何时有值见“错误与失败语义”。
// 返回的错误保留守护进程的原文，可能带守护进程一侧的宿主路径，是给运维定位用的；调用方按 errors.Is 的类别换成自己的文案，不得把原文转给最终用户或沙箱里的会话。
type MountNotAllowedError struct {
    Source  string // 那条挂载的 Mount.Source
    SubPath string // 那条挂载的 Mount.SubPath
    Target  string // 那条挂载的 Mount.Target
    Err     error  // 不带本类型时该处会返回的错误，包裹 ErrMountNotAllowed
}
```

`Sandboxes` 各方法的语义，约束的主体是交付 `Sandboxes` 的模块：

- `Create` 校验声明（见“声明的校验”），把 `Limits` 里为零的项换成设置里当时的缺省值，把后端不兑现的 `DiskBytes` 置零，在一个事务里落一行 `running` 的记录并占用名额，再经 `Runtime.Ensure` 建立计算实例，成功后返回 `running` 的沙箱。校验不过与到上限都不落行。`Ensure` 失败时把这次调用新建的沙箱按 `Destroy` 的步骤销毁，再返回错误：失败的 `Create` 不留下沙箱，也不占住幂等键（REQ-sandbox-006）；撤销不了的情形见“恢复”，那时沙箱与错误一并返回。带幂等键而该键已被本租户一个未销毁的沙箱占用时，声明相同即对那个沙箱执行 `Resume` 并返回它，那一步失败时沙箱与错误一并返回；声明不同答 `ErrIdempotencyConflict`。`Env` 不参与比较：同键再调时已有沙箱的环境变量不变，这次给的 `Env` 不生效。
- `Get` 返回该沙箱；已销毁与不存在相同，答 `ErrSandboxNotFound`（REQ-sandbox-002、REQ-sandbox-027）。
- `List` 返回本租户未销毁、标签与 `Labels` 的每一对都相等的沙箱（REQ-sandbox-018），按标识升序，即创建的次序，`Limit` 为零取 50，超过 200 按 200。取下一页时把上一页最后一个沙箱的 ID 填进 `After`；返回的条数少于生效的条数即已到末尾，生效的条数是 `Limit` 经缺省与封顶之后的值。`After` 只用来定位，不要求那个沙箱仍然存在，翻页途中销毁上一页的沙箱不影响取全其余的。`Limit` 为负或 `After` 不合标识的格式答 `ErrInvalidRequest`。
- `Suspend` 在沙箱里有运行中的命令时答 `ErrCommandsRunning`，不结束它们（REQ-sandbox-023）；否则把行置为 `suspended`、挂起原因记 `requested`、清空已发布的地址、归还名额，再经 `Runtime.Release` 释放计算实例。`opts.Force` 为真时先在 `exec-timeout` 之内尽力问一次命令的状态、把已结束的落库，问不通照样继续，也不因命令在运行而拒绝：行同样置为 `suspended`，挂起原因记 `forced`，`Release` 成功之后其下运行中的命令记为 `lost`（REQ-sandbox-024）。沙箱里的进程数已到上限、监督程序因此调用不了时，这是不销毁沙箱而结束其中进程的途径，没有读走的输出在恢复之后仍可读。对 `suspended` 的沙箱不改行，但仍调一次 `Runtime.Release`，使上一次没有释放成功的计算实例得到释放。
- `Resume` 对 `suspended` 的沙箱先按当前的配置重新校验存下的声明：镜像仍在允许清单内，`allow-root` 仍容得下它的运行身份，声明了 `Isolated` 时后端仍兑现隔离，声明了准备项时后端仍兑现准备项；不过即以创建时相应的哨兵拒绝，行不变（REQ-sandbox-077）。挂载源是否仍然声明由后端在 `Ensure` 时判定。对 `running` 的沙箱不做这一步，配置的改动不打断运行中的沙箱。随后占用名额、把行置为 `running`，再经 `Runtime.Ensure` 使计算实例运行，并把它交回的发布地址写到行上。对 `running` 的沙箱只执行 `Runtime.Ensure` 并刷新发布地址，`Ensure` 失败时返回错误而不改变沙箱的状态。每次恢复之后发布地址都可能与上一次不同，调用方须重新读取。到上限时答 `ErrQuotaExceeded` 或 `ErrCapacityExceeded`，行不变（REQ-sandbox-016、REQ-sandbox-017）。
- `Destroy` 把行置为墓碑、归还它占着的名额、把其下运行中的命令记为 `destroyed`，再经 `Runtime.Remove` 删除计算实例与记录目录。对本租户看不见的沙箱，即未知、他人租户与已销毁的，一律成功返回，不答 `ErrSandboxNotFound`；已销毁而上一次没有删除成功的，再调一次 `Runtime.Remove`。
- `Suspend`、`Resume` 与对已有沙箱执行恢复的 `Create` 在另一次操作正占有这个沙箱时答 `ErrSandboxBusy`（见“占有”）；`Destroy` 不等，直接接管。计算实例里还没有本进程带的那一份监督程序时，要调用监督程序的方法先取得占有把它放进去，此时也可能答 `ErrSandboxBusy`；`Command` 与 `Commands` 例外，取不到占有即按问不通处理，交回存下的行。
- `Run` 要求沙箱为 `running`，否则答 `ErrStateConflict`；落一行 `running` 的命令记录，经 `Runtime.Exec` 让监督程序启动命令，随即返回，不等命令结束（REQ-sandbox-030、REQ-sandbox-031）。`Argv` 为空，`TTY` 的行数或列数为零，`Timeout` 为负，`NoTimeout` 为真而 `Timeout` 非零，`Dir` 非空而不是绝对路径，或 `Env` 的键为空或含 `=`，答 `ErrInvalidRequest`。声明了 `NoTimeout` 的命令不限时：不读 `command-timeout`，取定的超时是 0，`Command.Timeout` 与发给监督程序的超时都是 0。命令的环境由镜像的环境、`Declaration.Env`、`CommandSpec.Env` 依次覆盖而成；`Argv` 的首项不含斜杠时按这份环境里的 `PATH` 查找。`Stdin` 与 `TTY` 都不声明时，命令的标准输入接空设备，不分配终端。带幂等键而该键已被这个沙箱的一条命令占用时，命令相同即交回那条命令，命令在这个键之下至多启动一次（见“启动的幂等”）（REQ-sandbox-032），命令不同答 `ErrIdempotencyConflict`；是否相同按 `Argv`、`Dir`、`Timeout`、`NoTimeout`、`Stdin`、`TTY` 与 `NoOutput` 逐项与存下的内容比较，`Timeout` 取声明的原值，没有给出超时与声明 `NoTimeout` 是不同的命令，`Env` 不参与。命令行已落库而此后的步骤失败时，带着标识的 `Command` 与错误一并返回，调用方凭标识查询或取消它（REQ-sandbox-033）。
- `Command` 返回命令的记录；行仍是 `running` 而所属沙箱也是 `running` 时，先向监督程序问一次状态，命令已结束即更新行再返回。问不通时照样交回存下的行，不因此失败。
- `Commands` 返回该沙箱的命令（REQ-sandbox-042），按标识升序，即落行的次序，`State` 非空时只含该状态的，`Limit` 与 `After` 的规则同 `List`。沙箱为 `running` 时先向监督程序问一次其中 `running` 的命令的状态，已结束的先落库，再按 `State` 取页交回；问不通时照样交回存下的行。`IdempotencyKey` 非空时只含这个沙箱里持有该键的那一条命令（REQ-sandbox-093）：没有命令持有它时交回空列表，不答 `ErrCommandNotFound`；它与 `State`、`Limit`、`After` 同时生效；沙箱为 `running` 时只问持有该键的那一条，它不在运行即不问监督程序。这个查询从不启动命令，也不落行。
- `WriteInput` 把字节写进一条运行中的命令的标准输入，写完才返回；命令不读取时它阻塞到 `ctx` 结束。`r` 为 nil 而 `closeAfter` 为假时不做任何事。`r` 中途出错或 `ctx` 结束时标准输入不关闭，命令不会把半份输入当作完整的。命令既没有声明 `Stdin` 也没有声明 `TTY`、标准输入已关闭或命令已结束时答 `ErrStateConflict`。声明了 `TTY` 的命令上 `closeAfter` 为真答 `ErrInvalidRequest`：终端上的输入由调用方写入终端的文件结束字符来结束。
- `Resize` 调整一条运行中的命令的伪终端尺寸；命令没有声明 `TTY` 或已结束时答 `ErrStateConflict`。
- `Output` 交回一条流的字节，从 `Offset` 起。**输出只交付一次**（[ADR-sandbox-output-delivery](../../adr/adr-sandbox-output-delivery.md)，REQ-sandbox-045）：已经交给读取方的输出与 `Offset` 之前的输出以段为单位从沙箱里删除，此后不保证能再读。`Offset` 早于现存最早的字节时从现存最早的字节交起，读取途中前方的输出已被删除时接着交其后的，两种情形都由 `OutputReader.Offset` 的跳变表明（REQ-sandbox-048）。`Follow` 为假时读到当前末尾即结束；为真时读到命令结束且输出读完，或 `ctx` 结束；命令行已是 `finished` 时 `Follow` 按假处理。正常读完时 `Read` 交回 `io.EOF`；中途断开时交回包裹 `ErrRuntimeUnavailable` 的错误，调用方从 `OutputReader.Offset` 重新读起。同一条流同时只由一个读取方读。`Stream` 不是 `stdout` 或 `stderr`、`Offset` 为负答 `ErrInvalidRequest`；声明了 `TTY` 的命令的 `stderr` 是空流。所属沙箱须为 `running`，否则答 `ErrStateConflict`：挂起的沙箱里没有读走的输出仍然保留，但要到恢复之后才读得到。
- `DiscardOutput` 删除一条命令没有读走的输出（REQ-sandbox-049）；命令仍在运行时，它此后的输出也不再保存。所属沙箱须为 `running`。幂等。
- `Cancel` 请求结束一条运行中的命令：先向它的会话里的全部进程发 `SIGTERM`，宽限期后向仍在的进程发 `SIGKILL`。它不等命令结束；对已结束的命令是空操作，所属沙箱处于什么状态都一样（REQ-sandbox-038）。命令还没有在沙箱里启动时，`Cancel` 使它不再启动，命令随即以 `cancelled` 结束。
- 凭命令标识的 `WriteInput`、`Resize`、`Output` 与 `DiscardOutput`，以及对还没有结束的命令的 `Cancel`，都要求所属沙箱为 `running`，否则答 `ErrStateConflict`；`Command` 不要求。
- `WriteFile` 把 `r` 的 `size` 字节写到沙箱内的 `path`，以沙箱的运行身份创建：先写同一目录下的临时文件再改名，读取方不会读到写了一半的内容；`opts.Parents` 为假时它不代建上级目录，为真时建出缺少的各级，归沙箱的运行身份、权限 `0700`（REQ-sandbox-082）；`opts.Mode` 非零时新文件的权限取它的权限位，不经掩码，含权限位之外的位答 `ErrInvalidRequest`（REQ-sandbox-081）；`path` 本身是一条挂载的 `Target`，或运行身份不能在它所在的目录里新建文件时，答 `ErrInvalidRequest`；`r` 给出的字节数与 `size` 不符或 `r` 中途出错时，目标不变。`ReadFile` 交回 `path` 的字节。两者要求沙箱为 `running`，`path` 是绝对路径；`WriteFile` 的 `path` 还须是规整的写法，即与词法规整的结果相同，不带结尾的斜杠、`.` 或 `..` 段和重复的斜杠，否则不看文件系统即答 `ErrInvalidRequest`，因为临时文件建在 `path` 词法上的上级目录里，改名时却按原样解析 `path`，经符号链接的 `..` 会使两者不在同一目录；`ReadFile` 仍只要求绝对路径。`ReadFile` 的 `path` 或 `WriteFile` 的上级目录不存在答 `ErrFileNotFound`；`ReadFile` 的 `path` 不是普通文件、`WriteFile` 的 `path` 是目录、沙箱的运行身份无权读写、`size` 为负，或文件大小超过设置 `file-limit`，答 `ErrInvalidRequest`。这些错误由 `WriteFile` 与 `ReadFile` 直接返回。`ReadFile` 不跟随符号链接，`path` 是符号链接即按不是普通文件处理；`WriteFile` 的 `path` 是符号链接时替换链接本身。
- `RemoveFile` 以沙箱的运行身份删除沙箱内的 `path`（REQ-sandbox-083）：`path` 或它的上级不存在时成功返回；`path` 是符号链接时删除链接本身；`path` 是目录、是一条挂载的 `Target`，或运行身份无权删除时答 `ErrInvalidRequest`。它要求沙箱为 `running`，`path` 是规整的绝对路径，不规整答 `ErrInvalidRequest`。
- 声明了 `Calls` 的沙箱在 `running` 期间承接沙箱里发出的请求，见“沙箱向外的请求”。`Calls` 参与同键的声明是否相同的比较。
- `Sandbox.Arch` 是后端在建立计算实例时得知的架构（REQ-sandbox-086），此后不变。
- `ScratchDir` 在每个计算实例里都存在（REQ-sandbox-087）：后端在计算实例每次启动之前把它建出，归沙箱的运行身份，权限 `0700`；已存在的目录把属主与权限改正，那个路径上是别的类型即答 `ErrImageUnusable`。Docker 后端在“启动之前的查看”里经 archive 端点查看并放入这个目录项，与它把记录卷的根交给运行身份的做法相同。升级之前已在运行的计算实例要到下一次启动才有它。镜像里没有运行身份可写的目录时，业务模块要放进沙箱并执行的程序放在这里。它不是持久的：计算实例被重建之后其中的内容不在。
- `Declaration.Preparation` 里的准备项在计算实例每一次启动之前写下，对运行中的计算实例不写，见“准备步骤”。准备项只随 `Create` 的声明给出，此后不能增改；已有的沙箱要用准备项，须销毁后重建。
- 沙箱被挂起、恢复与销毁之后各发布一个事件，见“状态变化的事件”。
- 本模块与各后端写的日志不含 `Declaration.Env` 与 `CommandSpec.Env` 的取值、命令行、工作目录、写进标准输入的字节与命令的输出（REQ-sandbox-078）；诊断凭沙箱与命令的标识。

`Pinger.Ping` 的语义，约束的主体同样是交付它的模块：在 `ctx` 与 `exec-timeout` 两者先到的期限内调一次 `Runtime.Ping`，不重试。它不读租户，`ctx` 里没有租户也照常执行；它也不读存储，答复只来自后端此刻的应答，不来自记下的状态（REQ-sandbox-091）。它只答 nil 或包裹 `ErrRuntimeUnavailable` 的错误：`ctx` 结束时错误另包裹 `ctx` 的错误，`exec-timeout` 到期时不包裹期限的错误。失败在本模块与后端都只记 `Debug`，错误原样交给调用方，由调用方决定怎样记录：调用方可能周期性地探测，每次失败都记高级别会刷屏。`Pinger` 不并入 `Sandboxes`，`Sandboxes` 已有的实现与测试替身因此不必补一个用不到的方法，`Ping` 也不必落在“租户一律取自 `ctx`”之下；要用它的调用方在依赖里另声明这一项。

### 登记单元与名字

| 包 | 模块名 | 交付 | 排他 |
|---|---|---|---|
| `pkg/sandbox` | 不登记 | `Sandboxes`、`Pinger`、`Runtime` 接口，公共类型，`RecordDir`、`SupervisorDir`、`SupervisorPath`、`GenerationPath`、`ScratchDir`、`LinkDir`，`CallPath`、`CallHandler` 接口，审计动作与状态变化事件的类型名常量，状态变化事件的载荷类型 `StateChanged`，镜像允许清单的判定 `NormalizeImage`、`ImagePolicy`、`ParseImagePolicy`，后端工厂与哨兵 | — |
| `pkg/sandbox/supervisor` | 不登记 | 监督程序的源码，一个 `main` 包 | — |
| `pkg/sandbox/manager` | `sandbox.manager` | `Sandboxes` 与 `Pinger`，另声明 `quiesce.Quiescer` 以报告对账循环是否静止 | `Sandboxes` 与 `Pinger` 排他 |
| `pkg/sandbox/docker` | `sandbox.docker` | `Runtime`（Docker 后端，REQ-sandbox-073） | 排他 |

Kubernetes 后端（REQ-sandbox-074）尚未设计，不在本设计范围内，没有登记单元，见“扩展点”。

模块名、配置与设置的命名空间取同一取值。`Runtime` 的每个实现都排他交付：一个进程里恰好一个生效，多于一个表态启用即在消解阶段以排他冲突失败，宿主在命令树上点名其一。`sandbox.manager` 对 `Runtime` 的依赖是必需的。

后端经根包的工厂登记，形态与 [objectstore](design-objectstore.md) 的 `Spec` 与 `NewModule` 相同：后端给出模块名、配置命名空间、配置原型、输入项、表态、凭据与打开函数，工厂先登记凭据的日志脱敏匹配器，再绑定 logger，最后打开后端。

### 声明的校验

- `Image` 非空，先按容器镜像引用的惯例补全为完整形式，即带上仓库主机、命名空间与标签，再与配置 `images` 里的各条匹配，都不匹配答 `ErrImageNotAllowed`。清单项按完整形式书写：不含 `*` 的按整串相等匹配；以 `*` 结尾的按前缀匹配，`*` 须紧跟在 `/` 或 `:` 之后，前缀因此止于仓库主机、命名空间或镜像名的边界；单独一个 `*` 匹配任何镜像。清单必填：为空或含不合这些形式的项时，启动以 `ErrInvalidConfig` 失败，错误逐条点名不合格式的项；放行任何镜像须显式写一条 `*`。补全与匹配的规则由根包的 `NormalizeImage`、`ParseImagePolicy` 与 `ImagePolicy.Allows` 给出，本模块按它们判定，业务模块可以在创建之前以同一份清单自己判定（REQ-sandbox-092）。
- `User.UID` 或 `User.GID` 为 0 时，配置 `allow-root` 为假即答 `ErrInvalidRequest`（REQ-sandbox-010）。
- 每条挂载的 `Target` 是绝对路径且互不相同，一个 `Target` 可以落在另一条挂载之内，不得是 `/`，也不得与 `RecordDir`、`SupervisorDir` 或 `ScratchDir` 相同、在它们之内或是它们的上级；`SubPath` 指向目录或单个文件都可以；它是绝对路径答 `ErrInvalidRequest`，规整后经 `..` 越出源的根答 `ErrMountNotAllowed`，`MountNotAllowedError` 带这一条挂载的 `Source`、`SubPath` 与 `Target`。源名是否已声明、要挂的路径是否存在由后端在 `Ensure` 时判定，不满足答 `ErrMountNotAllowed`；本模块不代为建立要挂的路径。
- `Ports` 里的端口号不为 0，协议为空、`tcp` 或 `udp`，端口与协议的组合不重复。
- `Limits` 的各项不为负。
- `Isolated` 为真而后端的 `Capabilities` 不兑现隔离时答 `ErrInvalidRequest`，不落行（REQ-sandbox-021）：声明了隔离的沙箱不会在没有隔离的情况下建立。
- `Labels` 与 `Env` 的键非空。
- `Preparation.Passwd` 非空时，`Name` 以小写字母或下划线开头，其余是小写字母、数字、下划线或连字符，长度不超过 32；`Home` 与 `Shell` 是规整的绝对路径，不含冒号与控制字符。不满足答 `ErrInvalidRequest`。条目的 uid 与 gid 只取 `User`，声明里没有别的途径给出。
- `Preparation.Links` 的每一项：`Name` 是一个路径段，即非空、不是 `.` 或 `..`、不含斜杠与控制字符、不超过 255 字节，各项的 `Name` 互不相同；`Target` 是规整的绝对路径，落在至少一条挂载之内，即某条挂载的 `Target` 与它相同或是它的上级，这样的挂载里 `Target` 最长的一条是只读的。不满足答 `ErrInvalidRequest`。
- 准备项要写的路径，即声明了 `Passwd` 时的 `/etc/passwd` 与声明了 `Links` 时的 `LinkDir`，不得与任何一条挂载的 `Target` 相同，也不得是它的上级或在它之内；不满足答 `ErrInvalidRequest`。
- 声明了准备项，即 `Preparation.Passwd` 非空或 `Preparation.Links` 非空，而后端的 `Capabilities` 不兑现准备项时答 `ErrInvalidRequest`，不落行：声明了准备项的沙箱不会在准备项写不下的情况下建立。
- 声明是否与已有沙箱相同，按 `Image`、`User`、`Mounts`、`Ports`、`Limits`、`Isolated`、`Calls`、`Preparation` 与 `Labels` 逐项与存下的内容比较：`Image` 取补全之后的形式，`Limits` 取声明的原值，不取换成缺省值之后的值，`Env` 不参与。

### 对镜像的要求

镜像不需要带 shell 或任何工具：`sandbox.manager`在沙箱内做的每一件事都经监督程序完成，监督程序静态链接，不依赖镜像里的 C 库。镜像须是 Linux 镜像，它的架构须在配置 `supervisor` 给出的各架构之列；它的根目录不得归沙箱的运行身份所有，也不得可被该身份写，否则该身份可以把 `SupervisorDir` 整个换掉；运行身份是 uid 0 的沙箱不查这一条，`allow-root` 已放弃了这层保护。各挂载的 `Target` 可以经过镜像里的符号链接，后端在建立计算实例时按镜像的内容解析一次。根目录这一条由后端在计算实例每次启动之前查看，不满足答 `ErrImageUnusable`。声明了准备项的沙箱对镜像另有要求，见“准备步骤”。

### 审计动作

根包声明审计动作的事件类型名常量，本模块不发布这些事件，也不写审计行；由宿主在对应的时刻把事件发上总线，由审计模块的 `events` 配置项点名，约定与 [objectstore](design-objectstore.md) 的审计动作相同。

```go
const (
    EventSandboxCreated   = "sandbox.sandbox.created"
    EventSandboxDestroyed = "sandbox.sandbox.destroyed"
)
```

### 宿主可见的接口

- **模块名**：`sandbox.manager`、`sandbox.docker`。
- **`sandbox.manager` 的配置**：`images`（字符串列表，镜像允许清单，必填且不为空）、`allow-root`（布尔，缺省假；为真即放弃“沙箱的运行身份不能改写监督程序”这一层保护，除非后端以只读的方式提供它）、`reconcile-interval`（时长，缺省 `1m`，`≤0` 即关闭对账，后果见“对账”）、`supervisor`（架构名到监督程序文件路径的映射，架构名取 `GOARCH` 的写法，至少一项；文件在启动时读入）。
- **`sandbox.manager` 的设置**：见下表。
- **`sandbox.manager` 的配置的取值域**：`reconcile-interval` 为正时不得小于 `1s`；`supervisor` 的键是 `GOARCH` 的取值，文件须存在且可读。不满足时启动以 `ErrInvalidConfig` 失败。
- **`sandbox.docker` 的配置**：`host`（守护进程地址，缺省本机的 unix 套接字）、`tls-ca`、`tls-cert`、`tls-key`（文件路径，`host` 为 TCP 地址时用于双向 TLS）、`deployment`（部署名，必填）、`mount-sources`（源名到根目录的映射；根目录互不相同，也互不包含，否则启动以 `ErrInvalidConfig` 失败；macOS 上根目录须在 Docker 虚拟机的共享目录之内，见“装配契约”）、`network`（未隔离的沙箱所接网络的名字，缺省 `speed-sandbox`，不存在时建立）、`isolation`（布尔，缺省假；为真表示部署者已核实守护进程管理着主机的防火墙规则，`Capabilities` 的 `Isolation` 取它的值）、`isolated-network`（声明了 `Isolated` 的沙箱所接网络的名字，缺省 `speed-sandbox-isolated`，不存在时建立）、`publish-address`（已发布端口在守护进程所在主机上绑定的地址，缺省 `127.0.0.1`）、`registries`（镜像仓库地址到用户名与口令的映射，整项是敏感项）、`pull`（`missing` 或 `always`，缺省 `missing`）、`disk-limit`（布尔，缺省假，见“后端适配”；`Capabilities` 的 `DiskLimit` 取它的值）。
- **审计动作的类型名**：`sandbox.sandbox.created`、`sandbox.sandbox.destroyed`。
- **状态变化事件的类型名**：`sandbox.state.suspended`、`sandbox.state.resumed`、`sandbox.state.destroyed`。

`sandbox.manager` 以 `settings.Schema` 声明自己的运行期参数，挂在 `sandbox.manager` 命名空间下：

| 键 | 含义 | 类型 | 默认值 | 取值域 | 何时取定 |
|---|---|---|---|---|---|
| `max-sandboxes` | 整个部署运行中的沙箱数上限 | 整数 | 0 | 不为负；0 即不限 | 每次创建与恢复 |
| `tenant-max-sandboxes` | 一个租户运行中的沙箱数上限 | 整数 | 0 | 不为负；0 即不限 | 每次创建与恢复 |
| `default-cpu-millis` | 声明里没有给出 CPU 上限时取的值 | 整数 | 0 | 不为负；0 即不设上限 | 创建时，落在沙箱行上 |
| `default-memory-bytes` | 声明里没有给出内存上限时取的值 | 整数 | 0 | 不为负；0 即不设上限 | 创建时，落在沙箱行上 |
| `default-pids` | 声明里没有给出进程数上限时取的值 | 整数 | 1024 | 0 或不小于 16；0 即不设上限 | 创建时，落在沙箱行上 |
| `command-timeout` | 命令没有给出超时、也没有声明 `NoTimeout` 时取的值 | 时长 | 0 | 不为负；0 即不限 | 命令启动时 |
| `cancel-grace` | 请求结束与强制结束之间、首进程退出后等待会话里其余进程的宽限 | 时长 | `10s` | `1s` 到 `5m` | 命令启动时 |
| `record-limit` | 一个沙箱里各条命令没有读走的输出合计的上限 | 整数 | 1 GiB | 不小于 16 MiB | 命令启动时 |
| `file-limit` | `WriteFile` 与 `ReadFile` 的文件大小上限 | 整数 | 16 MiB | 必须为正 | 每次读写文件 |
| `call-limit` | 沙箱里发出的一次请求及其应答各自的大小上限 | 整数 | 1 MiB | 必须为正 | 每次请求 |
| `call-timeout` | `CallHandler` 处理一次请求的时限 | 时长 | `30s` | `1s` 到 `10m` | 每次请求 |
| `exec-timeout` | 对监督程序的一次短调用与一次 `Ping` 的时限 | 时长 | `30s` | `1s` 到 `10m` | 每次调用监督程序与每次 `Ping` |
| `start-grace` | 一条命令从最近一次尝试启动到在沙箱里出现的宽限 | 时长 | `1m` | `10s` 到 `1h` | 每次状态查询 |
| `lease-duration` | 一次占有的期限 | 时长 | `2m` | `10s` 到 `1h` | 每次取得占有 |

只有 `tenant-max-sandboxes` 可以按租户取值，其余各项只取全局层的值。设置缺席时各项取声明默认值；缺席指装配里没有设置模块，与读取失败不同。取值域随各项一起声明：数量、时长与字节数的界由结构化构造函数声明，界与谓词共用同一个常量；`default-pids` 的“零或不小于下限”用 `settings.DomainOf` 声明文本规则并配 `RuleKey`（见 [settings](settings/design-settings.md) 的声明接口）。设置模块在落库之前拒绝越域的写入，本模块读取时再判一次。“何时取定”一列说明一次改动对谁生效：创建时取定的资源上限不影响已有的沙箱，命令启动时取定的各项不影响运行中的命令，调低并发上限不停止运行中的沙箱（REQ-sandbox-071）。判定命令没有启动所用的宽限取 `start-grace` 与 `exec-timeout` 中较大的一个，由 `sandbox.manager` 在每次状态查询时算出：宽限小于一次调用的时限时，一次尚未超时的 `run` 调用会被判为没有启动。

`sandbox.docker` 的配置里，`deployment` 只含小写字母、数字与连字符，长度不超过 32；`publish-address` 是一个 IP 地址的字面量；`pull` 取 `missing` 或 `always`；`mount-sources` 的源名只含小写字母、数字、连字符与下划线，根目录是绝对路径。不满足时启动以 `ErrInvalidConfig` 失败。

### 装配契约

没有编译期护栏，正确性由启动诊断与这份清单承载。

1. 命令树上点名 `sandbox.manager` 与一个后端模块，并为数据库模块配置字段级加密的密钥。
2. `mount-sources` 里的根目录按**守护进程所在主机**的文件系统解释。调用方与守护进程不在同一台主机时，这些目录须在守护进程那台主机上存在。macOS 上 Docker 引擎运行在虚拟机里，根目录还须落在运行时共享给虚拟机的目录之内，例如 Docker Desktop 的文件共享列表或 Colima 的挂载配置，缺省一般是用户主目录；落在共享目录之外的根目录，挂进沙箱后看到的是空目录。
3. 挂载源的根目录之下不得含调用方不愿让沙箱读写的内容：沙箱里的进程对读写挂载有完整的写权限。
4. 沙箱里的进程可以在自己的读写挂载之内放符号链接、把目录换成符号链接。经它越出挂载源根目录的挂载由守护进程拒绝；相对写法、解析之后仍在根目录之内的照常跟随，绝对写法的即使指向根目录之内也被拒：一个挂载源的根目录之下，任何一处都可能经相对写法的符号链接被挂进以该源挂载的沙箱。互不信任的各方各用各的挂载源；要求某条路径上没有符号链接的调用方，在创建与恢复之前自己查看。
5. 同一个守护进程服务多套部署时，各套部署的 `deployment` 互不相同：对账只删带本部署名的计算实例。
6. 多副本部署里，全部副本的 `sandbox.docker.host` 指向同一个守护进程。
7. `publish-address` 决定已发布的端口对谁可达：缺省的回环地址只让守护进程所在主机上的进程访问；改成对外的地址之后，能到达该地址的一方都能访问沙箱发布的端口，本能力不加任何认证。
8. 需要阻断沙箱访问主机所在内网、云元数据地址或数据库时，由部署者在守护进程所在主机的防火墙上配置。
9. 监督程序由部署者从 `pkg/sandbox/supervisor` 构建：与业务程序取同一个模块版本，目标系统为 Linux，关闭 cgo，每种要用的架构各构建一份，路径写进 `sandbox.manager` 的 `supervisor`。业务程序每次升级随带一份新构建的监督程序，升级之前建立的沙箱在下一次调用时添上它，原有的各份留在原处。
10. 磁盘用量由部署者在本能力之外约束：挂载源所在的文件系统与守护进程的数据目录各自设配额。`Limits.DiskBytes` 即使开启也只覆盖容器的可写层，绑定挂载的内容与记录卷不在其内。
11. `default-cpu-millis` 与 `default-memory-bytes` 由部署者按主机的大小设置：两者缺省不设上限，此时一个沙箱可以占满主机的 CPU 与内存。
12. `publish-address` 取回环地址时“只有本机可达”要求 Docker Engine 不低于 28.0.0（[REF-docker-engine-api](../../references.md)）：更早的版本里，同一网段的其他主机可以访问发布在回环地址上的端口。
13. `Isolated` 的兑现依赖守护进程管理主机的防火墙规则。`isolation` 只在部署者核实这项管理开着之后才设为真；设为真而它关着时，声明了隔离的沙箱照常建立却没有被隔开。
14. `sandbox.docker` 启动时须连得上守护进程：建立网络与挂载源的卷都在启动时完成，连不上即以包裹 `ErrRuntimeUnavailable` 的错误终止启动。
15. 守护进程不启用用户命名空间重映射：启用时沙箱里的 uid 与主机上的 uid 不同，挂载内容的属主对不上声明的运行身份。
16. 要让已删除租户的沙箱随之销毁（REQ-sandbox-076），不得关闭对账；关闭对账时这些沙箱留到调用方销毁，启动诊断写明。`sandbox.manager` 必需 `tenant.Catalog`，命令树上须有交付它的模块。

### 对外接口

- `Sandboxes`、`Pinger`、`Runtime` 的方法集，公共类型的字段，`State`、`CommandState`、`Reason` 的取值，`RecordDir`、`SupervisorDir`、`SupervisorPath`、`GenerationPath`、`LinkDir`，镜像允许清单的补全与匹配规则（`NormalizeImage`、`ParseImagePolicy`、`ImagePolicy.Allows`），全部哨兵与 `MountNotAllowedError` 各字段何时有值，是与调用方及后端实现之间的接口。
- `CallPath` 的调用方式与退出码，状态变化事件的类型名与载荷的字段，同样是接口。
- 记录目录之内的文件布局，以及`sandbox.manager`与监督程序之间的调用约定，是本能力的内部约定，后端与调用方都不得依赖；`idle` 子命令例外，它不带版本号、不读请求，供后端用作计算实例的主进程。
- 本包处于早期阶段，接口不做稳定性承诺（[ADR-no-stability-promise](../../adr/adr-no-stability-promise.md)）。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/core` | 登记描述符、交付功能、声明资源 |
| `pkg/config` | 声明各模块的输入项 |
| `pkg/settings` | `sandbox.manager`：可选，声明并读取设置项 |
| `pkg/db` | `sandbox.manager`：沙箱表、标签表、命令表、名额表及其迁移，环境变量、命令行与工作目录各列的字段级加密 |
| `pkg/tenant` | `sandbox.manager`：租户上下文、内嵌的 `tenant.Model`；必需的 `tenant.Catalog`，语句过滤插件随它一起声明，对账凭它认出已删除的租户 |
| `pkg/loop` | `sandbox.manager`：对账循环 |
| `pkg/event` | `sandbox.manager`：可选的事务发件箱，状态变化的事件经它暂存；缺席时不发布 |
| `pkg/clock` | `sandbox.manager`：可选，对账循环的时钟 |
| `pkg/quiesce` | `sandbox.manager`：报告对账循环是否静止 |
| `pkg/observability` | `sandbox.manager`：可选的 `observability.MeterProvider`，缺席时不报指标 |
| `pkg/log` | 工厂取可选的 logger 交给后端；`sandbox.manager` 记诊断 |
| `pkg/internal/literal` | 工厂登记后端凭据的日志脱敏匹配器 |
| Docker 的 Go 客户端 | 非测试代码里只被 `pkg/sandbox/docker` 与只供测试 import 的测试装置 `pkg/internal/dockertest` import |

根包依赖 `pkg/core`、`pkg/config`、`pkg/internal/literal` 与可选的 `pkg/log`，不 import 任何容器客户端，也不 import `pkg/db`、`pkg/tenant`、`pkg/http` 或 `pkg/authz`。`sandbox.manager` 不 import 任何后端实现子包，只经根包的 `Runtime` 触达后端。`sandbox.docker` 绑 Docker 的 Go 客户端 `github.com/moby/moby/client`（[REF-moby](../../references.md)），经它调用 Docker Engine API（[REF-docker-engine-api](../../references.md)）；这个库在非测试代码里只进这一个实现子包，只供测试 import 的测试装置 `pkg/internal/dockertest` 也用它连守护进程（[architecture](../architecture.md) 不变量 11）。`Runtime` 的类型里不出现任何 Docker 类型。监督程序与 `sandbox.manager` 共用的调用约定放在 `pkg/sandbox` 之下的一个 internal 包里，监督程序除该包外不 import 本仓库的其他包，它的源文件带只在 Linux 上构建的约束。

## UML 图

本能力的结构是生命周期接口 `Sandboxes`、可达探测接口 `Pinger`、后端接口 `Runtime` 与它们的实现。图里的约束不在图中：`Runtime` 的各实现之间互斥，排他性由描述符声明、由消解阶段裁定；`managerImpl` 只经 `Runtime` 触达后端。

```mermaid
classDiagram
    class Sandboxes {
        <<interface>>
        +Create(ctx, d) Sandbox
        +Get(ctx, id) Sandbox
        +List(ctx, q) []Sandbox
        +Suspend(ctx, id, opts) error
        +Resume(ctx, id) error
        +Destroy(ctx, id) error
        +Run(ctx, id, spec) Command
        +Command(ctx, commandID) Command
        +Output(ctx, commandID, q) OutputReader
        +DiscardOutput(ctx, commandID) error
        +Cancel(ctx, commandID) error
        +Commands(ctx, id, q) []Command
        +WriteInput(ctx, commandID, r, closeAfter) int64
        +Resize(ctx, commandID, size) error
        +WriteFile(ctx, id, path, r, size, opts) error
        +ReadFile(ctx, id, path) io.ReadCloser
        +RemoveFile(ctx, id, path) error
    }
    class Pinger {
        <<interface>>
        +Ping(ctx) error
    }
    class Runtime {
        <<interface>>
        +Name() string
        +Capabilities() Capabilities
        +Ensure(ctx, inst) EnsureResult
        +Release(ctx, sandboxID) error
        +Remove(ctx, sandboxID) error
        +Exec(ctx, sandboxID, req) int
        +Observe(ctx) []Observed
        +Ping(ctx) error
    }
    class Sandbox {
        +ID string
        +State State
        +Image string
        +User User
        +Mounts []Mount
        +Limits Limits
        +Labels map
    }
    class Command {
        +ID string
        +SandboxID string
        +Argv []string
        +State CommandState
        +Reason Reason
        +ExitCode int
    }
    class managerImpl
    class dockerRuntime
    managerImpl ..|> Sandboxes
    managerImpl ..|> Pinger
    dockerRuntime ..|> Runtime
    managerImpl ..> Runtime : 计算实例与命令经接口进出
    Sandboxes ..> Sandbox
    Sandboxes ..> Command
    Command --> Sandbox : SandboxID
```

沙箱的状态机如下。`已销毁` 是墓碑，对调用方等同不存在；从任一状态都可以销毁。进入 `挂起` 的边各记一个挂起原因，`Resume` 失败而置回的那条边沿用上一次的原因；带 `Force` 的 `Suspend` 与对账的那条边，都把其下运行中的命令记为丢失。

```mermaid
stateDiagram-v2
    [*] --> 运行: Create
    挂起 --> 运行: Resume
    运行 --> 挂起: Suspend（没有运行中的命令）
    运行 --> 挂起: Suspend（Force）
    运行 --> 挂起: Resume 没有使计算实例运行起来
    运行 --> 已销毁: Create 没有使计算实例运行起来
    运行 --> 挂起: 对账发现计算实例不在运行
    运行 --> 已销毁: Destroy
    挂起 --> 已销毁: Destroy
    已销毁 --> [*]
```

命令的状态机只有一条边，结束原因是这条边上的属性，取值见“状态一览”。

```mermaid
stateDiagram-v2
    [*] --> 运行中: Run
    运行中 --> 已结束: 进程退出、超时、取消、内存不足、沙箱销毁、强制挂起、计算实例丢失或没有启动
    已结束 --> [*]
```

一条命令从启动到读出结果的时序如下。图中没有表达的约束：`Run` 的那次 `Exec` 只让监督程序起一个监督进程，监督进程启动命令之后那次 `Exec` 即返回；此后命令与本进程之间没有任何连接，每一次读写都是一次新的 `Exec`。

```mermaid
sequenceDiagram
    participant C as 调用方
    participant M as sandbox.manager
    participant D as 数据库
    participant R as Runtime
    participant S as 沙箱内的监督程序
    C->>M: Run(id, spec)
    M->>D: 触碰沙箱行，插入命令行（running）
    M->>R: Exec(监督程序 run)
    R->>S: 启动监督进程
    S-->>R: 命令已启动
    R-->>M: 退出码 0
    M-->>C: Command（running）
    Note over S: 监督进程把输出写入记录目录
    C->>M: WriteInput(commandID, r, closeAfter)
    M->>R: Exec(监督程序 input)
    R->>S: 字节转给监督进程，写进命令的标准输入
    M-->>C: 已写入的字节数
    C->>M: Output(commandID, Follow)
    M->>R: Exec(监督程序 output)
    R-->>M: 字节
    M-->>C: 字节流
    Note over S: 命令退出，监督进程写下状态文件
    C->>M: Command(commandID)
    M->>R: Exec(监督程序 status)
    M->>D: 条件 UPDATE 为 finished
    M-->>C: Command（finished）
```

## 核心数据结构

**`sandboxes` 表**，一行一个沙箱，租户作用域，内嵌 `tenant.Model`。

| 列 | 含义 |
|---|---|
| `id` | 沙箱标识，应用生成，按生成时刻有序；主键是 `(tenant_id, id)` |
| `tenant_id` | 租户列 |
| `state` | `running`／`suspended`／`destroyed` 的闭集；`destroyed` 是墓碑，从不交给调用方，计算实例与记录目录删净之后这一行连同它的标签行与命令行一并删除 |
| `idempotency_key` | 调用方给的幂等键，可空 |
| `image`、`uid`、`gid`、`mounts`、`env`、`ports`、`limits`、`isolated`、`preparation` | 重建计算实例所需的声明内容；`preparation` 是准备项编码成的文本，不加密；`limits` 是创建时取定缺省值之后的值，此后改动设置不影响已有的沙箱 |
| `declared_limits` | 声明里 `Limits` 的原值，只用于判定同键的声明是否相同 |
| `suspend_reason`、`suspended_at` | 最近一次挂起的原因与时刻，恢复时不清除，只在 `suspended` 时交给调用方 |
| `published` | 各端口当前发布的地址，`running` 时由最近一次 `Ensure` 的结果写入，每一次离开 `running` 时清空；`running` 而还没有写下时为空值，与“没有发布任何端口”的空列表不同 |
| `generation` | 序号，每一次取得占有、每一次改变状态加一；续期、交还与对账的更新都带上读到的序号作条件，序号变了即放弃 |
| `lease_holder`、`lease_until` | 占有的持有者标记与期限；期限早于数据库的当前时刻即无人占有 |
| `calls`、`calls_holder`、`calls_lease_until` | 是否承接向外的请求；承接者的标记与期限，见“沙箱向外的请求” |
| `resume_pending` | 一次恢复已取得占有而还没有交还；据它在恢复途中进程退出之后补发恢复的事件。恢复在已是 `running` 的行上 `Ensure` 失败时它留着，由对账第 10 步补做；挂起、对账第 4 步与销毁成墓碑使行离开 `running` 时清除它，不发恢复的事件 |
| `arch` | 计算实例的处理器架构，首次 `Ensure` 成功时写下 |
| `created_at`、`updated_at` | 行的时间戳 |

`(tenant_id, idempotency_key)` 上有一条只覆盖未销毁行的唯一索引；`List` 走主键。**`env` 以 [db](design-db.md) 的字段级加密落库**（REQ-sandbox-052），落库前编码为文本：恢复时要凭它重建计算实例，库里存的是密文。同键的声明是否相同由存下的各列逐项比较得出，不另存摘要：带密钥的摘要在更换密钥之后对不上，加密的列不受影响。

**`sandbox_labels` 表**，租户作用域，内嵌 `tenant.Model`，一行一对标签：`tenant_id`、`sandbox_id`、`key`、`value`，`(tenant_id, key, value)` 上的索引服务按标签列举。

**`sandbox_commands` 表**，一行一条命令，租户作用域。

| 列 | 含义 |
|---|---|
| `id` | 命令标识，应用生成，按生成时刻有序；主键是 `(tenant_id, id)` |
| `tenant_id`、`sandbox_id` | 所属租户与沙箱 |
| `idempotency_key` | 调用方给的幂等键，可空 |
| `argv`、`dir` | 命令行与工作目录，以 [db](design-db.md) 的字段级加密落库，`argv` 落库前编码为文本 |
| `timeout`、`declared_timeout` | 取定之后的超时与声明的原值，`declared_timeout` 只用于判定同键的命令是否相同；声明了 `NoTimeout` 的命令 `declared_timeout` 记 -1，与没有给出超时的 0 区分 |
| `stdin`、`tty` | 是否声明了标准输入，以及伪终端声明时的尺寸，未声明伪终端时为空 |
| `state` | `running`／`finished` 的闭集 |
| `reason` | 结束原因，`finished` 时有值 |
| `exit_code` | 退出码 |
| `no_output` | 是否声明了不保存输出 |
| `oom_killed` | 命令运行期间沙箱里是否发生过内存不足的终止 |
| `started_at`、`finished_at` | 落行的时刻与结束的时刻 |
| `attempted_at` | 最近一次调 `run` 的时刻，判定命令没有启动的宽限从它算起；每一次调 `run` 之前都刷新，补放监督程序之后的重试也在内 |

`(tenant_id, sandbox_id, idempotency_key)` 上有一条只覆盖带键行的唯一索引，`Commands` 按键的查询也走它；`(tenant_id, sandbox_id, id)` 上的索引服务 `Commands` 的列举与翻页。命令行与工作目录落库的是密文，随命令的记录交回调用方；同键的命令是否相同由解密之后逐项比较得出；环境变量与写进标准输入的字节都不落库。

**`sandbox_slots` 表**，一行一个计数：`scope` 是租户标识或代表整个部署的固定值，该固定值取在租户标识的取值域之外，`running` 是该范围内运行中的沙箱数。它不是租户作用域的表，只由名额的占用与归还读写（见“名额”）。

**`RecordDir` 的顶层另有套接字 `calls`。** 它由 `serve-calls` 监听，只在声明了 `Calls` 的沙箱里出现，见“沙箱向外的请求”。

**记录目录的布局。** 每条命令在 `RecordDir` 的 `commands` 下有一个以命令标识命名的目录，下表除 `workdir` 之外的各项都在这个目录里：

| 文件 | 内容 | 写入者 |
|---|---|---|
| `stdout`、`stderr` | 各是一个目录，其下是这条流没有读走的各段；一段至多 1 MiB，文件名是它在整条流里的起始偏移 | 监督进程写；`output` 与 `discard` 子命令、腾出空间或收到丢弃请求的监督进程删 |
| `boot` | 建立这个目录时计算实例的启动序号，取自 `GenerationPath` | `run` 子命令，建立目录之后 |
| `ctl` | 一个 unix 套接字，监督进程在其上接受写入、调整尺寸、取消与丢弃输出 | 监督进程，命令启动之前 |
| `proc` | 命令的会话号与它的进程在环境里带的标记 | 监督进程，命令执行之前 |
| `claim` | 空文件，以排他创建的方式建立，建成的一方决定这条命令是启动还是丢失 | 监督进程，或判定丢失与取消的各子命令、`idle` |
| `status` | 结束原因、退出码、结束时刻、两条流各自的总长度、运行期间是否发生过内存不足的终止 | 监督进程，会话清空后先写临时文件再改名；丢失与启动之前被取消的命令由判定它的子命令或 `idle` 写 |
| `workdir` | 镜像的工作目录，写成绝对路径，在 `RecordDir` 的根下，不在命令的目录里；命令没有给出工作目录时 `run` 取它，`idle` 还没有写下时稍候片刻，仍然没有或内容不是绝对路径即取 `/` | `idle` 子命令，计算实例每次启动时 |

命令的目录存在即命令已到达沙箱；`status` 存在即命令已结束、它的会话里已没有进程，它以改名的方式出现，读取方不会读到写了一半的内容。

### 状态一览

沙箱的 `State` 与墓碑：

| 状态 | 一句话含义 | 当前动作（沙箱） | 直觉画面 |
|---|---|---|---|
| 运行（running） | 占着一个名额，计算实例在运行或正在建立 | 接受命令与文件读写，声明的端口在发布的地址上可达，等待下一条命令 | 开着灯的工位 |
| 挂起（suspended） | 不占 CPU、内存与名额 | 保有标识、标签、挂载的内容与命令没有读走的输出，后端尽力留着其余的文件系统改动，等待 `Resume` | 关了灯、东西还在抽屉里的工位 |
| 已销毁（destroyed） | 墓碑，计算实例与记录目录正在删除，删净之后这一行也删除 | 不再参与任何动作 | 清空后贴了封条的工位 |

命令的 `CommandState`，结束原因并入“已结束”一行：

| 状态 | 一句话含义 | 当前动作（命令的进程） | 直觉画面 |
|---|---|---|---|
| 运行中（running） | 进程在沙箱里执行 | 输出由监督进程写入文件，监督进程在计时并等待写入、调整尺寸与取消 | 正在转的机器，纸带不断吐出 |
| 已结束（finished） | 进程已不在，结果已定 | 不再有动作；原因是下列之一：`exited` 进程自己结束，`timeout` 超时被结束，`cancelled` 被 `Cancel` 结束，`oom` 因内存不足被结束，`destroyed` 随沙箱销毁，`lost` 命令没有启动，或它的会话里已没有进程而退出状态无从得知 | 停下的机器，纸带末尾盖着停机原因 |

## 核心算法与流程

### 走查

走查对应旅程[在沙箱里完成一项跨越重启的长时间工作](../../prd/journeys/journey-sandbox-long-running-work.md)。租户 T 的设置 `tenant-max-sandboxes` 为 2，后端是 `sandbox.docker`。初始的持久状态：各表没有与这个沙箱相关的行，`sandbox_slots` 里 T 的 `running` 为 0。

1. 调用方调 `Create`，幂等键 `unit-42`，挂载源 `work` 下的 `p1` 到 `/srv/work/p1`。同一个事务里 `sandboxes` 新增一行 `running`、`sandbox_labels` 写入标签、T 的 `running` 变为 1；`Runtime.Ensure` 建立并启动容器。返回 `running` 的沙箱。
2. 调用方调 `Run`，命令是一次数小时的构建。`sandbox_commands` 新增一行 `running`；记录目录里出现该命令的目录与 `boot`、`stdout`、`stderr`、`ctl`、`proc`、`claim`。
3. 调用方进程重启。数据库与沙箱内的状态都不变，命令继续运行。
4. 重启后调用方调 `Output`，`Offset` 取重启前读到的位置，`Follow` 为真。字节从那个偏移接着交回；各表不变。
5. 命令以退出码 0 结束。监督进程写下 `status` 后退出。调用方调 `Command`：`sandbox.manager`经监督程序读到 `status`，把命令行置为 `finished`、`reason` 为 `exited`、`exit_code` 为 0。
6. 调用方调 `Suspend`。没有运行中的命令，行转 `suspended`、挂起原因为 `requested`，T 的 `running` 变为 0；`Runtime.Release` 停下容器。
7. 主机重启，容器仍是停止的。对账看到行是 `suspended`、计算实例不在运行，两者一致，不做任何改动。
8. 调用方调 `Resume`。T 的 `running` 变为 1，行转 `running`；`Runtime.Ensure` 启动容器。此前那条命令的 `stdout` 里没有读走的部分仍可用 `Output` 读出。
9. 调用方调 `Destroy`。行转 `destroyed`，T 的 `running` 变为 0；`Runtime.Remove` 删除容器与记录目录。此后 `Get` 与 `Command` 分别答 `ErrSandboxNotFound` 与 `ErrCommandNotFound`。

若第 2 步的命令运行期间主机重启：对账看到行是 `running` 而计算实例不在运行，把行转 `suspended`、挂起原因记 `instance-lost`、归还名额，把那条命令置为 `finished`、`reason` 为 `lost`。调用方 `Resume` 之后重新执行命令。

### 占有

改动一个沙箱的计算实例的后端调用，即 `Ensure`、`Release` 与 `Remove`，都在持有该沙箱的占有时发出；对账删除没有对应行的计算实例是唯一的例外（见“对账”）。`Runtime.Exec` 不需要占有，命令之间互不排斥。

1. **取得。** 一个事务里锁住沙箱行：`lease_until` 晚于数据库的当前时刻即有人占有，答 `ErrSandboxBusy`；否则写入本次操作的持有者标记与期限（当前时刻加 `lease-duration`），`generation` 加一。状态转换与名额的增减在同一个事务里完成。
2. **续期。** 后端调用进行期间，每隔期限的四分之一以条件 UPDATE（`WHERE lease_holder = ? AND generation = ?`，序号取第 1 步加一之后的值）把期限推后。匹配不到行即占有已失：取消正在进行的后端调用，不再改行，答 `ErrSandboxBusy`。续期因数据库出错而失败时照常重试，到期限仍未续上即按占有已失处理。后端调用的 `ctx` 在占有失去时取消，不另设期限：镜像拉取可以远长于一次占有的期限。
3. **交还。** 后端调用结束后，以同样的条件写下结果并清空占有。

占有的期限让持有者崩溃后的沙箱在期限过后自动可用，不需要人工清理；代价是这段时间里凡要取得占有的调用都答 `ErrSandboxBusy`。`Destroy` 取得占有时不看是否有人占有，直接换上自己的标记：被接管的一方在下一次续期或交还时发现占有已失而放弃。被接管的 `Create`、`Resume` 与 `Suspend` 答 `ErrSandboxBusy`；被另一次 `Destroy` 接管的 `Destroy` 成功返回，清理由接管的一方完成。

凡是改变沙箱行的状态的更新都使 `generation` 加一，对账的更新也在内：一个持有者停顿到占有过期、行又被别的一方改过之后，它的续期与交还匹配不到行。

**撤销与清理不随调用方的 `ctx` 取消。** 调用方的 `ctx` 结束时后端调用随之取消，其后的置回、归还与交还在一个脱离该 `ctx`、以 `exec-timeout` 为时限的上下文里完成；返回的错误包裹 `ctx` 的错误。

### 恢复

`Resume` 的步骤如下。`Create` 的差别：第 1 步里行由这次调用以 `running` 插入并带着占有，到上限即整个事务回滚；第 4 步改为以仍持有占有为条件把行置为墓碑并归还名额，再调 `Runtime.Remove`。占有已失时这个沙箱已归别的一方处置，这次调用不再动它，把沙箱连同错误一并返回。

1. 取得占有。同一个事务里，行是 `suspended` 时占用名额（见“名额”）并把行置为 `running`，记下这次调用做了转换；行已是 `running` 时不占名额、不改状态。`Resume` 与命中了已有沙箱的 `Create` 在这个事务里置上 `resume_pending`。
2. 事务提交后调 `Runtime.Ensure`，`Instance.Generation` 取第 1 步之后的序号。
3. `Ensure` 成功：交还占有，同时把它交回的发布地址与架构写到行上；`resume_pending` 为真时在这个事务里暂存恢复的事件并清除它（见“状态变化的事件”）。随后为声明了 `Calls` 的沙箱取承接者的标记并发起 `serve-calls`（见“沙箱向外的请求”）。
4. `Ensure` 失败：这次调用做了转换的，把行置回 `suspended` 并归还名额，挂起原因与时刻不变；没有做转换的，状态不动。两种情况都交还占有，返回包裹 `ErrRuntimeUnavailable` 或后端给出的哨兵的错误。行置回了 `suspended` 的清除 `resume_pending`，不发事件；行留在 `running` 的保留它，由对账补做。

**只撤销自己做的转换。** 行本来就是 `running` 时，`Ensure` 的失败说明不了计算实例不在运行，把行置回 `suspended` 会让对账停掉一个仍在执行命令的沙箱。

**先占名额再建立计算实例。** 次序反过来，两个并发的恢复都会建出计算实例，其中一个随后才发现没有名额。`running` 的行因此只说明沙箱占着名额：从第 1 步提交到第 3 步之间，计算实例可能还没有就绪，其间的 `Run` 答 `ErrRuntimeUnavailable`。这段时间里进程退出的，占有到期之后由对账处置：计算实例不在运行的置为 `suspended`；在运行而发布地址还没有写下的，由对账补一次 `Ensure`。

### 名额

每个范围在 `sandbox_slots` 里有一行，占用是一条条件更新：

```text
UPDATE sandbox_slots SET running = running + 1
 WHERE scope = ? AND running < ?      -- 上限为 0 时省去第二个条件
RowsAffected == 0 → 该范围到上限
```

占用与归还都和沙箱行的状态转换在同一个事务里，加锁的次序固定：先沙箱行，再整个部署的那一行，最后租户的那一行。占用时任一条影响行数为零即回滚，分别答 `ErrCapacityExceeded` 与 `ErrQuotaExceeded`。归还是对应的减一，只在行原来的状态是 `running` 时做：销毁一个 `suspended` 的沙箱不归还。范围的行在首次占用时建立。对账每一轮核对各范围的计数：一个事务里先锁住该范围的行，再数 `sandboxes` 里 `running` 的行数，不一致时以行数为准改正并记一条 `Warn`。

整个部署与租户的上限都在每次占用时读自设置，调低上限不影响已在运行的沙箱。

### 准备步骤

准备项让只读挂载进来的程序在沙箱里像装在镜像里一样可用。有的程序要查运行身份 uid 的 `/etc/passwd` 条目，OpenSSH 的 ssh 查不到即退出（REQ-sandbox-088）；命令按 `PATH` 找程序，要靠 `LinkDir` 下的链接（REQ-sandbox-089）。这两处归 root，沙箱的运行身份写不了，`WriteFile` 也只以运行身份写，因此由后端在沙箱之外写下。

**写下的时机。** 准备项在计算实例每一次启动之前写下：`Create` 建立计算实例之后的首次启动、`Resume` 使挂起的沙箱运行、计算实例丢失之后的重建，都经 `Runtime.Ensure` 启动计算实例，写下在启动之前完成。这时沙箱里还没有任何进程；计算实例不在运行时后端拒绝建立 exec，`Run` 因此不会先于准备项执行。创建与恢复共用这一段：`sandbox.manager` 在两者里都只调 `Runtime.Ensure`，把存下的准备项放进 `Instance.Preparation`；Docker 后端在“启动之前的查看”里查看准备项，在放入文件的那一步里写下它们，新建的容器与原样启动的容器走同一段。对运行中的计算实例，`Resume`、对账第 10 步与补放监督程序的 `Ensure` 都不写：它启动时已经写过，其后一直在运行。

**由后端写入，沙箱里不起 root 进程。** `sandbox.docker` 的 `Capabilities` 里 `Preparation` 恒为真。它在容器启动之前经 archive 端点逐级取首个头部判断各级的类型，与查看 `RecordDir` 的做法相同；`/etc/passwd` 经 archive-get 读出，改好之后连同原头部里的属主、属组与权限位放回；链接与缺少的各级目录同样经 archive 端点放入，只打包缺少的各级，与放入监督程序的做法相同。建出的文件、链接与目录属主与属组都是 0，已存在的各级目录不改属主与权限。这个过程不在计算实例里执行任何进程，镜像也不需要带 shell 或工具。沙箱里的命令、监督进程与主进程照旧以声明的运行身份运行。`allow-root` 的含义不变，运行身份是 uid 0 的声明仍要它放开。准备项只写 `/etc/passwd`、`LinkDir` 之下声明的名字与它们缺少的上级目录，不写 `SupervisorDir`、`RecordDir` 与 `ScratchDir`，“沙箱的运行身份不能改写监督程序”这层保护不受影响。

**passwd 条目。** `Passwd` 非空时，后端读出 `/etc/passwd`，超过 1 MiB 即答 `ErrImageUnusable` 并点名这个路径，不读其余部分。它按 uid 查找已有的条目：一行的第三栏是十进制数且等于 `User.UID` 即算已有。注释行只看一行的第一个字符是否为 `#`：这样的行与第三栏不是十进制数的行原样保留，既不参与按 uid 的查找，也不参与下面按名字的比较。这与 glibc 有一处差别：glibc 先跳过行首的空白再看 `#`，这里不跳。行首先是空白、其后才是 `#` 的行，例如在 `#x:x:1000:1000::/:/bin/sh` 前加一个空格，在 glibc 里是注释，在这里却算作条目；`User.UID` 为 1000 时，后端认为条目已经存在，不再补写。

- 已有条目时整个文件不动，声明的名字、家目录与 shell 不生效；条目是镜像自带的还是上一次启动补上的，处置相同。
- 没有条目，而第三栏是十进制数的另一行第一栏与 `Name` 相同时，答 `ErrImageUnusable`，错误点名这个名字：补上之后同一个名字对应两个 uid，按名字查用户会查到另一个。
- 两者都不是时，在文件末尾补一行 `Name:x:UID:GID::Home:Shell`，UID 与 GID 取 `User`；原文件非空且不以换行结尾时先补一个换行。文件的属主、属组与权限位保持原样。`/etc/passwd` 不存在时只以这一行建出，权限 `0644`；`/etc` 不存在时一并建出，权限 `0755`。

后端不建出 `Home` 指向的目录。`ScratchDir` 每次启动都存在并归运行身份，可以用作 `Home`。

**链接。** `Links` 的每一项在 `LinkDir` 之下建一个名为 `Name` 的符号链接，内容是 `Target` 的原样写法。`LinkDir` 及其上级 `/usr`、`/usr/local` 里不存在的各级以权限 `0755` 建出。链接的路径上已有内容时：

- 是符号链接且内容与 `Target` 逐字节相同：视为已做，不动。Docker 后端挂起时保留容器的可写层，恢复时上一次建的链接还在，准备项因此可以重复写下。
- 其余情形，即普通文件、目录、内容不同的符号链接或别的类型：答 `ErrImageUnusable`，错误点名这个路径。这个名字上已有镜像或沙箱放下的东西，替换它会改变镜像原有的行为，保留它又会使命令执行的不是声明的程序，后端两者都不做。

后端不打开 `Target`，也不查它是否存在；不存在时链接悬空，执行它的命令得到找不到文件的错误。

**防越界。** 声明的结构在 `Create` 时校验，不看文件系统（见“声明的校验”）：uid 与 gid 只取 `User`，补上的条目只能属于这个沙箱的运行身份；链接的名字是一个路径段，写不进斜杠与 `..`，链接因此只能在 `LinkDir` 之下；`Target` 须落在一条只读挂载之内；准备项要写的路径与各条挂载互不重叠。后端不依赖这一步：Docker 后端在放入任何内容之前自己再查一遍，链接名须是单个路径段，passwd 的名字、家目录与 shell 不含冒号与换行，不合即答 `ErrInvalidRequest`，什么也不放入；`LinkDir` 整条不存在时链接放在 `/` 之下，带 `..` 的名字会越出。计算实例每一次启动之前，后端另查文件系统，查看全在写入之前，不过即答 `ErrImageUnusable` 并点名路径：

- 声明了 `Passwd` 时，`/etc` 是目录，`/etc/passwd` 是普通文件，两者都可以不存在。
- 声明了 `Links` 时，`/usr`、`/usr/local` 与 `LinkDir` 各是目录，都可以不存在。

符号链接既不算目录，也不算普通文件。挂载解析出的路径同样不得与准备项要写的路径重叠，见“后端适配”的目标路径的解析。途经的各级都不是符号链接，后端的写入就不会被引到 `SupervisorDir` 或计算实例里的别处；各级都不在挂载之内，写入就不会落到主机的目录里。查看与写入都在容器启动之前，其间沙箱里没有进程，途经各级都不在挂载之内时，查看的结果到写入时仍然成立。写入中途失败时，已写下的部分留着，下一次启动按已有的条目与视为已做的链接处理。

链接的内容到沙箱里的命令用它时才由内核解析，解析与执行都以运行身份的权限进行，它最终指向哪里都不给运行身份增加权限。`Target` 落在只读挂载之内是对声明的约束，不是解析之后的保证，见“非保证”。

**失败。** 准备项的查看与写入是 `Ensure` 的一部分，失败时计算实例不启动，沙箱不会在缺少准备项的情况下执行命令。它按 `Ensure` 的失败处理（见“恢复”）：`Create` 撤销新建的沙箱，不留下它；`Resume` 把这次调用置为 `running` 的行置回 `suspended`，挂起原因与时刻不变，不发恢复的事件；行本来就是 `running` 而计算实例不在运行的，行不动，计算实例仍不运行，其间的 `Run` 答 `ErrRuntimeUnavailable`，对账随后把沙箱置为挂起。返回的错误包裹下列哨兵：

| 成因 | 哨兵 |
|---|---|
| 准备项的声明不合法，或后端的 `Capabilities` 不兑现准备项：`Create` 时即拒，不落行；`Resume` 重新校验时不兑现，行留在 `suspended` | `ErrInvalidRequest` |
| 准备项要写的路径上已有冲突的内容，途经的一级不是目录，`/etc/passwd` 超过 1 MiB，或 passwd 条目的名字已属于另一个 uid | `ErrImageUnusable` |
| 挂载解析出的路径与准备项要写的路径重叠 | `ErrMountNotAllowed` |
| 读写计算实例的文件系统时守护进程的调用失败 | `ErrRuntimeUnavailable` |

冲突的内容在镜像里，或在保留下来的可写层里，再次恢复时仍在；调用方销毁沙箱，换一个声明或镜像重建。

**例。** 运行身份的 uid 与 gid 都是 1000，主机上的工具目录只读挂在 `/opt/tools`；声明的 `Passwd` 是 `agent`、`/.speed-scratch`、`/bin/sh`，`Links` 里有一项 `git`，指向 `/opt/tools/bin/git`。镜像的 `/etc/passwd` 里没有 uid 1000，`/usr/local/bin` 下没有 `git`。

1. `Create` 建立容器；启动之前，`/etc/passwd` 末尾补上 `agent:x:1000:1000::/.speed-scratch:/bin/sh`，`/usr/local/bin/git` 建成内容为 `/opt/tools/bin/git` 的符号链接，随后容器启动。
2. `Suspend` 停下容器，可写层保留。
3. `Resume` 在启动之前再查一遍：uid 1000 已有条目，`git` 已是内容相同的链接，两项都不动。
4. 容器被删掉之后，对账把沙箱置为挂起；`Resume` 重建容器，可写层回到镜像的内容，两项重新写下。

### 命令的监督

`sandbox.manager`在沙箱内做的每一件事，都是经 `Runtime.Exec` 对监督程序的一次调用。子命令的闭集：

| 子命令 | 用途 | 何时返回 |
|---|---|---|
| `run` | 为一条命令起监督进程并启动命令 | 命令启动之后 |
| `input` | 把这次调用送来的字节写进命令的标准输入，可选写完后关闭 | 写完之后 |
| `resize` | 调整命令的伪终端尺寸 | 立即 |
| `cancel` | 请求结束命令；命令还没有启动时使它不再启动 | 立即 |
| `status` | 交回若干条命令的状态 | 立即 |
| `output` | 按偏移交回一条流的字节，可选跟随到命令结束 | 读到末尾，或跟随到命令结束 |
| `discard` | 删除一条命令没有读走的输出，并使它此后的输出不再保存 | 立即 |
| `read-file`、`write-file` | 读写沙箱内的一个文件 | 读写完成之后 |
| `remove-file` | 删除沙箱内的一个文件 | 删除之后 |
| `serve-calls` | 承接沙箱里发出的请求：在记录目录里监听，把收到的请求经标准输出交给 `sandbox.manager`，把标准输入送来的应答交还发请求的进程 | 标准输入断开时 |
| `call` | 供沙箱里的进程经 `CallPath` 运行：把标准输入的请求交给 `serve-calls`，把应答写到标准输出 | 收到应答之后 |
| `idle` | 供后端用作计算实例的主进程：启动时为上一次运行留下的命令收尾，然后等待 | 不返回 |

**每个版本的监督程序各在各的路径上。** 监督程序放在 `SupervisorDir` 之下以它内容的摘要命名的目录里，`sandbox.manager` 只调用自己带的那一份。配置 `supervisor` 列了多种架构时，`sandbox.manager` 不知道计算实例是哪种架构，依次试各架构的那一份：先试本进程对这个沙箱上次调通的那一份，各份都答 `ErrSupervisorUnavailable` 才按没有这一份处理。计算实例里没有这一份时那次 `Exec` 交回包裹 `ErrSupervisorUnavailable` 的错误，后端只在要执行的文件不存在时这样答：`sandbox.manager` 取得占有、调一次 `Runtime.Ensure` 把它放进去，再试一次，仍调不通答 `ErrSupervisorUnavailable`。已有的各份不删除、不改写，升级途中新旧副本各用各的一份。

**记录目录里有一部分格式固定不变，其余兼容仍在用的各个版本。** 计算实例的主进程是建立它时那一份监督程序，挂起与恢复不重建计算实例，这一份可以比当前的旧任意多个版本，而它在每次启动时要读写当前版本建立的命令目录；沙箱里也可能有旧的一份起的监督进程在看着运行中的命令。因此命令目录的位置与名字，`boot`、`claim` 与 `status` 的名字及其存在与否的含义，`boot` 的内容（启动序号的十进制文本），原因为 `lost` 的 `status` 的内容，两条输出流的目录名 `stdout` 与 `stderr`，以及流目录里段文件的名字（偏移的十九位零填充十进制文本），是不随版本改变的格式：旧的一份写原因为 `lost` 的 `status` 时，要读出当前版本写下的段文件名来取各流的长度。`boot` 先写临时文件再改名，内容不是十进制数的按没有 `boot` 处理。其余的格式与 `ctl` 的约定，新的监督程序须兼容仍有计算实例在用的各个版本，使那些命令仍可查询、读取、写入与取消。套接字 `calls` 的名字与经它往返的报文同样不随版本改变：`call` 与 `serve-calls` 可以出自不同版本的监督程序。

**请求经标准输入分帧送入。** 参数里只有调用约定的版本号、子命令与命令标识；命令行、工作目录、环境变量与其余请求内容都经 `ExecRequest.Stdin` 送入，不出现在后端的调用记录与进程列表里。请求以一个结束帧收尾，应答同样分帧并以结束帧收尾。`idle` 与 `call` 例外：它们不带调用约定的版本号。`call` 凭程序被调用时的名字认出，它唯一的参数是服务名，标准输入里是不分帧的请求体。`serve-calls` 是另一种例外：它是一次不结束的调用，标准输入先是一个带 `call-limit` 的初始化帧，此后只有应答帧，标准输出只有请求帧与保活帧，两个方向都不写结束帧，调用的结束就是连接的断开。

**标准输入断开即调用方已不在。** `Runtime.Exec` 在 `ctx` 结束或调用方进程退出时关闭那个进程的标准输入，不负责结束它；`sandbox.manager` 在收完应答之前不让 `ExecRequest.Stdin` 读到末尾，进程退出之后 `Exec` 即返回，不等 `Stdin` 的读取。监督程序的各子命令在标准输入断开时立即退出：`output` 不再读取也不再删除，`input` 与 `write-file` 没有收到结束帧即丢弃尚未写下的字节，不关闭命令的标准输入，不把临时文件改名为正式文件。`run` 起的监督进程与 `idle` 不在此列；`call` 也不在此列，它的标准输入读到末尾即请求已收完。应答没有以结束帧收尾时，`sandbox.manager` 按那次调用失败处理，不把它当作正常结束；`serve-calls` 除外，它的应答本来不带结束帧。

**沙箱里交回的一切都是不可信的输入。** 记录目录归沙箱的运行身份所有，沙箱里的进程可以改写其中的任何文件、把文件换成管道或符号链接。`sandbox.manager` 与监督程序因此各守几条：

- 对监督程序的调用除 `output`、`input`、`read-file`、`write-file` 与 `serve-calls` 之外，都以 `exec-timeout` 为时限；超时答 `ErrRuntimeUnavailable`，不影响别的沙箱。这几种调用传的是调用方的数据，只受调用方的 `ctx` 约束。
- 监督程序交回的应答有固定的大小上限并按格式严格校验，超限或不合格式按那次调用失败处理。
- `file-limit` 在 `sandbox.manager` 一侧按实际流回的字节再计一遍，到上限即答 `ErrInvalidRequest`，不取信监督程序自己的计数。
- `status` 里的结束时刻早于命令行的 `started_at` 或晚于数据库的当前时刻时，`FinishedAt` 取落库的时刻。
- 监督程序打开记录目录里的文件时不跟随符号链接、不阻塞，只接受普通文件。

`Run` 的步骤：

1. 一个事务里：以条件 UPDATE 触碰沙箱行（`WHERE id = ? AND state = 'running'`，匹配不到答 `ErrStateConflict`），读出它的 `generation`，插入一行 `running` 的命令记录。
2. 经 `Runtime.Exec` 调 `run`，送入第 1 步读到的 `generation`、命令行、工作目录、`CommandSpec.Env`、超时、`cancel-grace`、`record-limit`、是否保存输出、是否开标准输入与伪终端的尺寸。
3. `Exec` 失败时命令行留在 `running`，返回带着标识的 `Command` 与包裹 `ErrRuntimeUnavailable`、`ErrSupervisorUnavailable`，或补放监督程序时取不到占有的 `ErrSandboxBusy` 的错误：失败可能发生在命令已经启动之后，命令是否启动由此后的状态查询判定。

`run` 先比较送来的 `generation` 与计算实例这一次启动时后端写下的序号：送来的更小，即这次调用出自计算实例上一次运行期间，拒绝启动。随后以原子的方式建立该命令的目录：目录已存在即不做任何事、成功返回；否则把这一次启动的序号写进目录里的 `boot`，起一个脱离这次调用的监督进程，等它报告命令已启动后返回。

**一条命令的进程是它的会话里的全部进程。**（REQ-sandbox-035、REQ-sandbox-036） 命令作为一个新会话的首进程启动，它派生的进程无论怎样分进程组都留在这个会话里，只有自己另立会话的进程才离开。监督进程的结束信号、命令是否结束的判定都以会话为准，不以首进程为准。

监督进程做的事，次序有意义：

1. 读一次 cgroup 的 `memory.events` 里的 `oom_kill` 计数（[REF-linux-cgroup-v2](../../references.md)）。
2. 准备命令的标准流。`Stdin` 与 `TTY` 都未声明：标准输入接空设备，stdout 与 stderr 各接一条管道。声明了 `Stdin`：标准输入另接一条管道，写的一端由监督进程持有。声明了 `TTY`：分配一个声明尺寸的伪终端，命令的标准输入、stdout 与 stderr 都接在它上面，它是命令的控制终端。
3. 在命令的目录里建立 `ctl` 套接字。起一个新会话，其首进程先阻塞在一条由监督进程持有写端的管道上，环境里带着这条命令的标记；把会话号与标记写进 `proc`。管道关闭而没有收到放行时首进程自行退出，监督进程在这一步之后消失不会留下停着的进程。
4. 以排他创建的方式建立 `claim` 文件。建不成即这条命令已被判为丢失或已被取消（见“丢失的判定”）：关闭管道并退出。建成之后才放行首进程，让它执行命令。命令的可执行文件找不到或不可执行、工作目录不存在时，把成因当作命令的标准错误输出收下，以退出码 127 或 126、原因 `exited` 进入第 8 步。
5. 把管道或伪终端上读到的字节写进 `stdout` 与 `stderr` 之下的段文件，一段写满即另开一段；伪终端上的输出全部记作 stdout。一段写满之后不再往里写，即为封口；写入失败或有字节被丢弃之后当前段也封口，后续字节从新的偏移另开一段，同一条流里有了更靠后的段，前面的段都视为封口；命令的 `status` 写下之后，没有写满的最后一段同样封口。开新段之前统计这个沙箱全部命令的段合计的大小，到了 `record-limit` 即删除沙箱里最早的封口的段，直到腾出一段的空间，被删的段可以属于别的命令（REQ-sandbox-047）；没有封口的段可删时，新读到的字节丢弃。丢弃的字节照样计入偏移。声明了 `NoOutput` 的命令不写段文件。监督进程在任何情形下都不停止读取，命令不会因输出无人读取而阻塞或收到 `SIGPIPE`（REQ-sandbox-046）。
6. 在 `ctl` 上接受请求：`input` 的字节写进标准输入的管道或伪终端，要求关闭时关掉管道的写端；`resize` 设置伪终端的尺寸，命令随之收到 `SIGWINCH`；`cancel` 向会话里的全部进程发 `SIGTERM`，`cancel-grace` 之后向仍在的进程发 `SIGKILL`，重复的 `cancel` 不重新计宽限；`discard` 删除已有的段，并使此后读到的字节不再保存。
7. 超时不为零时计时：到时发出与 `cancel` 相同的两段信号。
8. 首进程退出之后清空会话：会话里还有进程时等至多 `cancel-grace`，其间它们的输出照常收下；到时向仍在的进程发 `SIGKILL`，反复查看到连续两遍都没有进程为止。超时与 `cancel` 发出的 `SIGKILL` 同样在这一步之前完成，不因首进程先退出而省去。
9. 会话清空之后把管道与终端里已有的字节读完写进段，再写下 `status`，此后不再写段：结束原因、退出码、结束时刻、两条流各自的总长度，以及 `oom_kill` 计数是否比第 1 步读到的大。原因按首进程退出那一刻判定：此前到了超时即 `timeout`；此前收到过 `cancel` 即 `cancelled`；首进程死于 `SIGKILL` 且计数增大即 `oom`；其余为 `exited`，退出码取首进程的退出码，死于信号时取 128 加信号编号。首进程退出之后才到的超时与 `cancel` 不改变原因。`status` 写不下去时反复重试。随后关闭 `ctl` 并退出。

监督进程与命令同在沙箱里，不依赖本进程存活。**`status` 出现即这条命令的会话里已没有进程**，无论结束原因是什么（REQ-sandbox-035）；监督进程消失之后补写的 `status` 只保证带这条命令标记的进程已不在（见“非保证”）。

**丢失的判定。** `status` 子命令对每条命令交回下列之一，判为丢失的情形都由它在沙箱内落下痕迹之后才交回：

- `status` 文件存在：交回它的内容。
- `ctl` 有人接受连接：仍在运行。连接不上时再读一次 `status` 文件，存在即交回它的内容；监督进程写下 `status` 与关闭 `ctl` 之间的那一刻因此不会被误判。
- `claim` 不存在，含命令的目录不存在的情形：命令没有启动，可能正在启动。只有 `sandbox.manager` 在这次调用里说明该命令最近一次 `run` 的尝试距今已超过宽限（`start-grace` 与 `exec-timeout` 中较大的一个）时，`status` 子命令才去建立目录并排他创建 `claim`；建成即写下原因为 `lost` 的 `status` 并交回，建不成即有一次启动抢在了前面，按其余各项重新判断。迟到的 `run` 见到目录已存在不再启动，已经起来的监督进程在第 4 步建不成 `claim` 而放弃：判定与启动只有一方成功。
- `claim` 存在、`status` 不存在、`ctl` 连接不上：监督进程已不在。`status` 子命令按 `proc` 里的会话号找出会话里带这条命令标记的全部进程，发 `SIGKILL`，反复查看到连续两遍都没有这样的进程之后写下原因为 `lost` 的 `status` 并交回。确认不了时不写 `status`，交回仍在运行，下一次查询再试。

`cancel` 在 `claim` 不存在时不问宽限，直接抢建 `claim` 并写下原因为 `cancelled` 的 `status`，这条命令此后不会启动；它在建成 `claim` 之后、写下 `status` 之前退出时，下一次状态查询把这条命令记为 `lost`。`output` 在 `claim` 不存在时只等待，不抢建。监督进程已不在时，`cancel` 与 `output` 都像 `status` 子命令那样结束会话里带标记的进程并写下 `lost` 的 `status`。

**计算实例每次启动时，`idle` 为上一次运行留下的命令收尾。** 它查看记录目录：`boot` 里的序号小于这一次启动的序号而没有 `status` 的命令，补建 `claim` 并写下原因为 `lost` 的 `status`。这样的目录出自计算实例上一次运行，那时的进程都已不在，这一步不需要结束谁。`boot` 里的序号等于这一次启动的序号的目录，以及还没有 `boot` 的目录，它不动：序号相等的目录是这一次启动之后建立的，还没有 `boot` 的目录由状态查询在宽限之后判定。收尾因此不必抢在别的调用之前完成。连同 `run` 对 `generation` 的比较，计算实例停过一次之后，此前发出的 `run` 调用不会再启动命令。

**`lost` 因此有确定的含义：命令没有启动并且此后不会启动，或它的会话里已没有进程。** 计算实例丢失的沙箱与强制挂起的沙箱之下运行中的命令在数据库里直接置为 `lost`，不经 `status` 子命令：计算实例不在运行，进程也不在；沙箱内的痕迹由下一次启动时的 `idle` 补上。

**启动的幂等。** 带幂等键的 `Run` 在第 1 步的插入撞上唯一索引时读出已有的行：内容不同答 `ErrIdempotencyConflict`；行已是 `finished` 即原样交回；行仍是 `running` 即刷新它最近一次尝试的时刻，再调一次 `run` 后交回。`run` 见到命令的目录已存在就不再启动，`claim` 又只能建成一次，所以同一个幂等键之下命令至多启动一次：前一次调用停在落行之后的，重发使它启动；停在建立目录之后、启动之前的，重发交回的行仍是 `running`，此后由状态查询判为 `lost`；已被判为丢失的，重发交回 `lost` 的命令。得到 `lost` 的调用方换一个幂等键重做。

**输入的写入。** `WriteInput` 是一次 `input` 调用，`r` 的字节分帧经 `ExecRequest.Stdin` 送入，`r` 读完之后才送结束帧。`input` 每写下一帧经应答确认一次，`sandbox.manager` 收到确认才送下一帧，在途的不超过一帧：`input` 因此总读得到标准输入的断开，调用方离开之后它手里至多有一帧尚未写完，剩下的字节随即丢弃。监督进程写标准输入用非阻塞的方式，并同时看着这条 `ctl` 连接，连接断开即放弃这一帧尚未写下的部分。命令不读取、管道或终端的缓冲写满时，写入阻塞，直到命令读走或 `ctx` 结束。`r` 中途出错或 `ctx` 结束时不送结束帧：已经写进命令标准输入的字节留在那里，其余的丢弃，标准输入不关闭，`closeAfter` 不生效。正常返回时交回的字节数是监督进程写进命令标准输入的数量；返回错误时交回的字节数是已经确认写入的数量，在途的那一帧写进了多少无从得知，命令实际收到的至多比它多一帧。同一条命令上并发的写入，字节可能交错。

**命令行的结束有这些来源**，都以条件 UPDATE（`WHERE id = ? AND state = 'running'`）落库，先到者生效：`Command`、`Commands`、`Cancel` 与 `Suspend` 从监督程序得知命令已结束时；对账每一轮问运行中沙箱里 `running` 命令的状态时，没有调用方来问的命令由此落库；`Destroy` 把其下运行中的命令置为 `destroyed` 时；强制挂起在 `Release` 成功之后、对账在计算实例不在运行时，把沙箱之下运行中的命令置为 `lost` 时。`Output` 不落库。`FinishedAt` 取 `status` 里的结束时刻，不经监督程序而置为 `lost` 或 `destroyed` 的取落库的时刻。所属沙箱不是 `running` 时，`Command` 与 `Commands` 不问监督程序，交回存下的行。

### 输出与文件的读取

`Output` 是一次 `output` 调用：监督程序从 `Offset` 所在的段读起，字节连同它们的偏移分帧经 `ExecRequest.Stdout` 流回，不在本进程里整份缓存。同一条流上同时只有一次 `output` 在读，后到的等前一次退出；前一次的调用方断开时它随标准输入的断开而退出。

**删除跟着交付走，只删封口的段。** 整段都在 `Offset` 之前的封口的段在调用开始时删除；一个封口的段的字节全部写出时，这一段随即删除；命令结束时，`output` 在见到 `status` 之后删除已经交完的最后一段。交付以写出为准，不等读取方确认。没有封口的段不由 `output` 删除，读过之后在它封口之前仍可再读到；输出因此是“至多保留到读走为止”，不是“读过即不可再读”。

**流的结束以 `status` 里的总长度为准。** `Follow` 为真时 `output` 持续交回新增的字节，直到 `status` 出现且交回的位置到了其中记下的总长度；监督进程消失的命令由 `output` 自己按“丢失的判定”补写 `status`，跟随的读取随之结束，不依赖别的调用来问。命令行已是 `finished` 的不跟随，读到末尾即结束。命令的目录不存在时，`Follow` 为假即交回空流，为真即等它出现；`sandbox.manager` 在宽限过后问一次状态，使没有启动的命令落为 `lost`、读取结束。偏移超过流现有的末尾时，`Follow` 为假即交回空流，为真即等待。流的末尾有字节因没有空间而被丢弃时，交回的位置直接到总长度，由 `OutputReader.Offset` 表明。补写的 `status` 里总长度取现存最后一段的末尾，没有段即零；`status` 出现之后，要求的位置不小于总长度即结束。

**中途断掉与正常结束可区分。** 应答以结束帧收尾时 `Read` 交回 `io.EOF`；连接断开、沙箱被挂起或销毁而没有结束帧时，`Read` 交回包裹 `ErrRuntimeUnavailable` 的错误，调用方可以从 `OutputReader.Offset` 重新读起。`OutputReader.Close` 之后在途而没有读到的字节算已交付。

`DiscardOutput` 是一次 `discard` 调用：命令的监督进程还在时经 `ctl` 告诉它，由它删除已有的段并不再保存；监督进程不在时由 `discard` 子命令直接删除。命令还没有在沙箱里出现时它不做任何事，要让一条命令从头不保存输出，在执行时声明 `NoOutput`。

`WriteFile` 与 `ReadFile` 各是一次 `write-file` 与 `read-file` 调用，以沙箱的运行身份读写；监督程序在应答的首帧里说明路径不存在、路径不是普通文件、无权读写或大小超限，这些错误由 `WriteFile` 与 `ReadFile` 直接返回，不留到后续的 `Read`；流回的字节超过监督程序首帧所报而到了 `file-limit` 时例外，由那次 `Read` 交回 `ErrInvalidRequest`。`write-file` 收到的字节数与 `size` 不符，或没有收到结束帧时，删除临时文件，目标不变。新建的文件权限为 `0644` 再经运行身份的掩码；覆盖已有的文件时换成新文件，不保留原来的权限；目标是符号链接时替换链接本身。`Parents` 为真时 `write-file` 自上而下建出缺少的各级目录，每一级权限 `0700`；途中某一级已存在而不是目录（符号链接也算），或运行身份不能在其中新建，答 `ErrInvalidRequest`，已建出的各级留在原处。`RemoveFile` 是一次 `remove-file` 调用，不跟随符号链接。

### 沙箱向外的请求

沙箱里的进程不能主动连到本进程：能发起连接的只有本进程一侧的 `Runtime.Exec`。声明了 `Calls` 的沙箱因此由一个副本保持一次不结束的 `serve-calls` 调用，沙箱里的请求沿这次调用的标准流往返。

**入口。** `CallPath` 是一个归 root 的普通文件，内容是 `Instance.Supervisor` 里与计算实例架构相符的那一份监督程序；后端在每一次 `Ensure` 时按“扩展点”一节准入条件里 `CallPath` 的那一条保证它：已有的一份保留还是换成这一份，路径上不是普通文件时怎样，都由那一条规定，这里不另给规则。放入的做法与监督程序相同，经 archive 端点放入。替换不是原子的，替换的一瞬间这个路径不存在，此时发出的请求失败。升级途中新旧副本各放各的一份，谁后放谁生效：`call` 与 `serve-calls` 之间的报文不随版本改变，哪一份都可用。它是普通文件而不是符号链接：启动之前的查看只接受 `SupervisorDir` 之下的普通文件与目录。沙箱里的进程运行 `CallPath <服务名>`，监督程序凭被调用时的名字 `call` 认出这是一次请求。

**沙箱一侧。** `serve-calls` 在记录目录里建立套接字 `calls`：先以临时名字监听，再改名替换，上一次调用留下的套接字随之失效。`call` 连上它，送出服务名与请求体，等应答。`serve-calls` 给每个请求编号，连同服务名与请求体分帧写到标准输出，从标准输入读回带同一编号的应答交还 `call`；多个请求在一次调用上并行往返。`serve-calls` 每隔一段固定的时间在标准输出上写一个空帧，使后端的连接不因空闲而被切断。`call` 以退出码表明结果：

| 退出码 | 含义 |
|---|---|
| 0 | 应答已写到标准输出 |
| 1 | 处理方答了错误、处理超时，或请求、应答超过 `call-limit`；成因在标准错误里 |
| 68 | 装配里没有承接这个服务名的处理方 |
| 69 | 没有承接请求的一方：沙箱没有声明 `Calls`，或此刻没有副本保持着 `serve-calls` |

`call` 在套接字连不上时至多等 10 秒，这个时限是监督程序里的常量，不取自设置：连不上套接字时沙箱里没有途径得知设置的取值。`call-limit` 由 `sandbox.manager` 在发起 `serve-calls` 时送入，`serve-calls` 按它拒绝过大的请求，`sandbox.manager` 对交来的请求再计一遍。

**本进程一侧。** `sandbox.manager` 在 `Init` 里取用装配里全部的 `CallHandler`，按 `Service` 建表；两个处理方报同一个服务名即启动失败。它不把 `CallHandler` 列进依赖声明：交付处理方的模块自己依赖 `Sandboxes`，列进去即成环（[ADR-lifecycle-stages](../../adr/adr-lifecycle-stages.md)），由此两者之间没有停止次序的保证，处理方在停止期间答的错误原样交还 `call`。对 `serve-calls` 交来的每个请求，`sandbox.manager` 按服务名找到处理方，在该沙箱所属租户的上下文里调 `HandleCall`，时限 `call-timeout`，把应答或错误写回；没有处理方的服务名答 68。请求来自哪个沙箱由这次 `Exec` 所在的沙箱确定，不取自请求的内容。沙箱里的任何进程都能发请求，处理方把请求体当作不可信的输入。

**一个沙箱同一时刻只有一次 `serve-calls`。** 沙箱行上的 `calls_holder` 与 `calls_lease_until` 是承接者的标记与期限，与占有互不相干：

- 取标记的条件是行为 `running`、`calls` 为真、期限早于数据库的当前时刻；取得即写入本副本的随机标记与新的期限，期限取 `lease-duration`。
- 持有标记的副本每隔期限的四分之一续期，条件是标记仍是自己的。取标记与续期都不改 `generation`，不影响进行中的占有。
- 调用断开、续期失败或沙箱离开 `running` 时放弃：结束这次调用，并以标记仍是自己的为条件清空标记与期限。清空之后别的副本可以立即接上。
- `Create` 与 `Resume` 在 `Ensure` 成功之后取标记并发起调用；对账每一轮为可以取标记的沙箱补上。
- 这次调用是 `sandbox.manager` 自己的后台任务：它不挂在 `Create`、`Resume` 调用方的 `ctx` 上，也不算在对账的一轮之内。`Stop` 结束它、取消进行中的 `HandleCall` 并清空标记。
- `Release` 与 `Remove` 使计算实例里的 `serve-calls` 随之结束，持有标记的副本从调用的断开得知。

副本退出或连接断开之后、另一个副本接上之前，沙箱里的请求以退出码 69 失败。

**请求可能被处理而收不到应答。** 连接在 `HandleCall` 返回之后、应答送达之前断开时，`call` 以 69 失败而处理已经发生；`CallHandler` 的实现须使重复的请求无害。

### 状态变化的事件

装配里有事务发件箱（[event-outbox](event/design-event-outbox.md)）时，`sandbox.manager` 为沙箱状态的变化暂存事件，事件带沙箱所属的租户。事件随它所在的事务一同提交或回滚，提交之后由发件箱发布：

| 事件 | 暂存所在的事务 | 订阅者收到时 |
|---|---|---|
| `sandbox.state.suspended` | 把行从 `running` 置为 `suspended` 的事务：`Suspend` 取得占有的那个事务，对账把计算实例已不在运行的沙箱置为挂起的那个事务 | 沙箱的状态是挂起 |
| `sandbox.state.resumed` | 一次恢复的 `Ensure` 成功之后交还占有的事务 | 沙箱里可以执行命令、读写文件 |
| `sandbox.state.destroyed` | 把行置为墓碑的事务 | 沙箱已查询不到 |

- 挂起与销毁的事件只在状态真的变了时暂存：对已挂起的沙箱再 `Suspend`、对已销毁的沙箱再 `Destroy` 不发。挂起的事件发出时计算实例可能还没有释放。
- 新建沙箱的 `Create` 途中失败而撤销时置下的墓碑不发销毁的事件：这个沙箱从未交给调用方。
- 恢复的事件在每一次成功的恢复之后都发，行此前已是 `running` 的也发：对 `running` 而计算实例已不在的沙箱 `Resume` 会重建计算实例，订阅者把每一次恢复都当作计算实例里挂载之外的内容可能已经不在。同键的 `Create` 命中已有的沙箱而恢复了它时同样发；新建沙箱的 `Create` 不发，调用方从它的返回值得知。
- 恢复取得占有时在同一个事务里置上 `resume_pending`，交还占有、暂存事件的事务清除它。进程在两者之间退出时标记留着：对账第 10 步为这样的行补 `Ensure` 之后，在交还的事务里暂存恢复的事件并清除标记。

这些事件与“审计动作”一节的 `sandbox.sandbox.created`、`sandbox.sandbox.destroyed` 是两回事：审计动作由宿主在自己的调用点发布，供审计模块点名；状态变化的事件由本模块发布，供别的模块跟上沙箱的状态。订阅者的失败不影响沙箱的状态。装配里没有事务发件箱时不发布，启动诊断写明。

### 对账

`sandbox.manager` 在 `Start` 起一个 [loop](design-loop.md) 的循环，`Stop` 停，间隔取 `reconcile-interval`。每一轮先读行、后看后端，次序有意义：

1. 在 `tenant.CrossTenant(ctx)` 下读全部未销毁的沙箱行、墓碑行与 `running` 的命令行，只取判断所需的列，不读加密的各列。记下每一行的 `generation`。
2. `Runtime.Observe` 取本部署名下的全部计算实例，只剩记录目录的也在内。
3. 有人占有的行跳过，留给下一轮。
4. 行是 `running` 而计算实例不在运行：以读到的 `generation` 为条件，在一个事务里把行置为 `suspended`、挂起原因记 `instance-lost`、清空发布地址、`generation` 加一（REQ-sandbox-026），归还名额，其下运行中的命令置为 `lost`。
5. 行是 `suspended` 而计算实例在运行：以读到的 `generation` 为条件取得占有，`Runtime.Release`，交还。
6. 行是 `suspended`、计算实例不在运行而其下还有 `running` 的命令：以读到的 `generation` 且行仍是 `suspended` 为条件，把第 1 步读到的这些命令置为 `lost`。它们出自一次在释放之后没有来得及收尾的强制挂起。
7. 未销毁的行所属的租户在 `tenant.Catalog` 里查得到且状态为已删除：按 `Destroy` 的步骤销毁这个沙箱。名册里查不到的租户与查询出错的都不动。装配里没有 `tenant.Catalog` 时没有这一步。
8. 墓碑行：取得占有，`Runtime.Remove`，成功即删除这一行及其标签行与命令行。
9. 计算实例在第 1 步读到的行里没有对应：按沙箱标识重新读一次行，仍然没有才 `Runtime.Remove`。行总是先于计算实例落库，重读时没有行即确实没有主。
10. 行是 `running` 且计算实例在运行：问其下 `running` 命令的状态，已结束与已丢失的落库（见“命令的监督”）；行上的发布地址还没有写下，或 `resume_pending` 为真时，取得占有，调一次 `Runtime.Ensure` 并写回；`resume_pending` 为真的在交还的事务里暂存恢复的事件并清除它，`Ensure` 失败时标记留着，下一轮再试。
11. 核对名额计数（见“名额”）。这一步在第 12 步之后进行，是一轮的最后一步：它出错时，第 12 步对无人承接的 `serve-calls` 的重新发起已经做完。
12. 行是 `running`、声明了 `Calls` 而 `calls_lease_until` 已过：取承接者的标记，发起 `serve-calls`（见“沙箱向外的请求”）。

**先读行、后看后端，落库带上读到的序号。** 第 1 步之后才开始的操作会取得占有而使 `generation` 加一，第 4、5 步的条件因此匹配不到行；第 1 步之前已经结束的操作，它的结果已在第 2 步看到的后端状态里；第 1 步时正在进行的操作持有占有，行被第 3 步跳过；第 1 步之后才创建的沙箱由第 9 步的重读认出。对账因此不会依据一份过时的观察去挂起、释放或删除一个刚被创建或恢复的沙箱，多个副本各跑各的循环时同样如此。行与后端不一致时，改哪一边看哪一边是意图：`running` 而计算实例不在的，行让位于事实；其余情形后端让位于行。

各沙箱的处置互不等待：对监督程序的状态查询以 `exec-timeout` 为时限，持有占有的后端调用按“占有”处理、不另设期限；一个沙箱上的调用失败只记 `Warn`，下一轮重试，不耽误其余沙箱；第 10 步问命令状态的调用失败之后重读这一行，行已不在或已不是 `running` 的按行过时跳过，不记 `Warn`；模块正在停止时只记 `Debug`。时间判定一律取数据库的时钟。命令被判为 `lost`、计算实例丢失、占有被接管与墓碑连续删不掉各记一条 `Warn`，带沙箱与命令的标识。

**关闭对账即放弃这些保障**：计算实例丢失的沙箱一直是 `running` 并占着名额，其下的命令一直是 `running`；墓碑与没有对应行的计算实例无人清理；已删除租户的沙箱无人销毁；名额计数的偏差无人改正；没有调用方来问的命令不落库；没有写下的发布地址无人补上；副本退出之后声明了 `Calls` 的沙箱无人重新承接；恢复途中进程退出的沙箱不发布恢复的事件。`start-grace` 不取自 `reconcile-interval`，关闭对账不影响命令是否丢失的判定。

### 后端适配

`sandbox.docker` 把一个沙箱映射为一个容器、一个记录卷与一组标签，把一个挂载源映射为一个卷。

- **识别。** 容器名与卷名由沙箱标识导出；容器与记录卷都带标签 `speed.sandbox.deployment`（取配置 `deployment`）与 `speed.sandbox.id`。`Observe` 按第一个标签过滤列举容器与卷，已停止的容器与没有容器的记录卷都列出。
- **`Ping`。** 一次探测经 Docker 的 Go 客户端访问守护进程的 `/_ping` 端点：客户端先发 HEAD，没拿到 200 时再发 GET，最多两个请求；不协商接口版本，客户端的状态不因它改变；不触及容器与卷。`/_ping` 的应答状态不在 200～399 时探测失败，答 `ErrRuntimeUnavailable`；探测成功只说明守护进程对 `/_ping` 给出了成功应答，不说明别的能力（如能建容器）可用。后端启动时不调它，启动的连通性仍由第一个调用检查。
- **`Ensure`。** 按名字查看容器：在运行即只补放监督程序与 `CallPath`，不再判定挂载；存在而未运行即启动；不存在即建立再启动。之后读出容器当前的端口映射并交回，主机一侧的端口在容器每次启动时由守护进程重新分配。建立之前按 `pull` 拉取镜像，带 `registries` 里匹配的凭据。挂载的源名在 `mount-sources` 里找不到，或挂载被“挂载”、“子路径的探测”与“启动之前的查看”拒绝，答 `ErrMountNotAllowed`。已有的容器不随配置的改动而重建：`publish-address`、`network` 一类的配置只对此后建立的容器生效。例外是从未启动过、主进程又不是当前那一份监督程序的容器：后端删掉它（记录卷保留），按建立的路径重建再启动。
- **挂载。** 每个挂载源在守护进程里是一个绑定到其根目录的卷，卷名由部署名与源名导出，后端在启动时使它存在并指向配置的根目录。一条挂载是这个卷加 `SubPath` 作卷内子路径，子路径与根的拼接由守护进程在容器每次启动时完成（[REF-docker-engine-api](../../references.md)）：拼接结果经符号链接越出根目录，或子路径不存在，守护进程在启动之前的查看或启动时拒绝，后端都答 `ErrMountNotAllowed`；它不代建子路径。这类拒绝的类别与状态码和别的失败分不开，后端凭应答的文本认出它，再凭文本认出是哪一条挂载：子路径不存在时守护进程答 “cannot access path <p>”，`<p>` 是源卷在守护进程里的挂载点拼上 `SubPath`；后端检查挂载源时已经查看过各源的卷，拿其中的挂载点与各条挂载的 `SubPath` 拼出路径，与 `<p>` 相同的恰好一条时 `MountNotAllowedError` 的 `Source`、`SubPath` 与 `Target` 都填，几条同源同子路径时只填 `Source` 与 `SubPath`，一条都对不上时不填。经符号链接越出根目录的 “path concatenation escapes the base directory” 与建立容器时的 “subpath must be a relative path within the volume” 不点名路径，认不出是哪一条。每条挂载都以不预填充的方式声明：缺省时守护进程会在建立容器时把镜像里 `Target` 处的内容拷进空的挂载源，只读的挂载也不例外。子路径上的符号链接由守护进程在它自己的卷挂载点上逐级解析，是否越出根目录也按这个挂载点判断：相对写法的照常跟随，解析结果仍在挂载点之内即接受；绝对写法的按守护进程所在主机的路径解析，即使按主机路径指向根目录之内，也落在挂载点之外，守护进程一样拒绝。本模块不查看子路径上的符号链接。挂载源的根目录按规整之后的字面写法比较，有包含关系或相同，启动以 `ErrInvalidConfig` 失败；根目录按守护进程所在的主机解释，后端不解析其中的符号链接，只经符号链接才相同或相互包含的两个根目录查不出来。
- **子路径的探测。** 声明了至少两条挂载、其中有带 `SubPath` 的，后端在第一次经 archive 端点读沙箱的容器之前，把每条带 `SubPath` 的挂载单独试一次：建立只含这一条挂载的临时容器（只读、不预填充、不接网络，从不启动），经 archive 端点读一次它的根目录，再强制删除它。守护进程为一次 archive 调用逐条放好容器的各挂载，先后不固定；中途拒绝一条时，已经放好的各条不释放，删掉容器也不释放，挂载源的卷从此删不掉（守护进程答 “volume has active mounts”），重启守护进程才清得掉。只含一条挂载的容器被拒时没有先放好的挂载；启动时被拒，守护进程自己释放已放好的挂载。探测被拒即答 `ErrMountNotAllowed`，`MountNotAllowedError` 的 `Source`、`SubPath` 与 `Target` 都填这条挂载，不再读沙箱的容器；探测容器删除失败时，`Ensure` 的错误带上这个失败，包裹 `ErrRuntimeUnavailable`。被拒而探测容器又删除失败的，错误同时包裹 `ErrMountNotAllowed` 与 `ErrRuntimeUnavailable`，`errors.As` 取得出这条挂载的 `MountNotAllowedError`；`sandbox.manager` 原样交回这个错误，`Create` 照常撤销新沙箱，指标的 `outcome` 取 `ErrMountNotAllowed`，因为同时包裹几个哨兵的错误按根包里哨兵声明的先后取第一个。探测容器只带标签 `speed.sandbox.deployment`，不带 `speed.sandbox.id`，`Observe` 不把它列为沙箱。代价是每条带 `SubPath` 的挂载多三次守护进程调用（建立、读取、删除），守护进程与本进程同机时每条约 130 ms；新建的容器与启动已有的容器（`Resume` 在内）都付这笔代价，运行中的容器不探测。只有一条挂载或没有 `SubPath` 时不探测。
- **目标路径的解析。** 容器以声明的 `Target` 作挂载的目标建立，守护进程在启动时自己顺着容器文件系统里的符号链接把挂载落到实处；`Target` 经过 `/var/run`、`/bin` 一类镜像自带的符号链接时因此照常可用，沙箱里按声明的写法访问得到。从未启动过的容器，即状态里没有启动时刻的，后端在启动之前依次做下面几件事，它们可以重复执行，中途失败的下一次整个重做。其一，经 archive 端点逐级查看各 `Target`，按其中的符号链接解析出不含符号链接的路径；解析出的路径是 `/`，与 `RecordDir`、`SupervisorDir`、`ScratchDir` 或准备项要写的路径相同、在它们之内或是它们的上级，或有挂载解析出同一个路径，答 `ErrMountNotAllowed`。其二，取容器的文件系统差异，把其中标为新增、且是某条 `Target` 解析出的路径的上级的目录改为归沙箱的运行身份：archive 端点每次调用都会先放好各挂载，并以 root 建出缺少的挂载位置，凭查看分不出哪一级是镜像自带的，而文件系统差异只比较容器的可写层与镜像，不经过挂载。准备项要写的路径的各级上级不在此列，即声明了 `Passwd` 时的 `/etc`、声明了 `Links` 时的 `/usr` 与 `/usr/local`：它们保持守护进程建出时的 root，“准备步骤”所说建出的目录属主与属组都是 0 因此仍然成立。`Target` 自身不改属主，它在 archive 的视图里就是挂载源；不在差异里的各级是镜像自带的，或在另一条挂载之内，都不动。其三，把解析结果记在 `SupervisorDir` 下后端自己的一个文件里。容器丢失之后重建时重新解析、重新记下。交给调用方的 `Mount.Target` 仍是声明的写法。
- **启动之前的查看。** 容器每次启动之前，新建与原样启动都在内，后端先查看、后放入文件。它经 archive 端点读出目录项的类型、属主与权限位：根目录不可被沙箱的运行身份写；`SupervisorDir` 已存在时须是归 root、不可被沙箱的运行身份写的目录，其下各摘要目录同样如此，不存在时由后端在查看之后建出；`RecordDir` 不是符号链接；声明了准备项时，另按“准备步骤”查看它要用到的各级与路径；否则答 `ErrImageUnusable`。“可被运行身份写”指属主是该身份的用户，或属组是该身份的组而组可写，或其他人可写；运行身份是 uid 0 时不查根目录这一条。`SupervisorDir` 与 `RecordDir` 都直接在根目录之下，根目录不可写，它们就改不了名、换不成符号链接。已经启动过的容器，各挂载的 `Target` 从根目录起逐级重新解析一次，每一级都查看而不只看末级：结果与记下的不同，或有一级不再是目录，答 `ErrMountNotAllowed`：前者错误点名是哪一级；后者守护进程放好各挂载时就拒绝了读取，后端只认得出是哪个挂载位置，错误点名这个 `Target`。有一级已不存在的，守护进程放挂载时把缺的各级按 root、`0755` 建出，挂载仍落在记下的位置，不算不同。启动过而记下的文件不存在同样答 `ErrMountNotAllowed`。**这项比对是尽力而为的。** 沙箱里的进程可以在自己可写的目录下把挂载位置的上级换成符号链接，下一次启动时守护进程会照着链接把挂载落到别处，包括 `SupervisorDir`；比对拦得住不经意的改动与简单的调包，拦不住精心的布置：archive 端点在查看之前先顺着容器里现有的符号链接放好各挂载，后放的挂载可以遮住先前的符号链接，见“非保证”。
- **监督程序。** 按镜像的架构从 `Instance.Supervisor` 里取对应的一份，经 archive 端点放到容器文件系统里 `SupervisorPath` 给出的路径：文件与各级目录归 root 所有，别的身份只能读与执行。路径里有内容的摘要，放入的总是一个新文件，已有的各份不动；路径上已有文件时核对它归 root 且内容与要放的一份相同，不同即答 `ErrImageUnusable`，正在执行它们的进程不受影响。没有对应架构的一份答 `ErrSupervisorUnavailable`。容器每次启动之前，新建与原样启动都在内，另把 `Instance.Generation` 写进 `GenerationPath`。记录卷的根目录经一次拷入归沙箱的运行身份所有。
- **容器的固定配置。** 主进程是建立容器时那一份监督程序的 `idle` 子命令，由守护进程提供的 init 进程带起，命令退出后留下的进程由它回收；以 `uid:gid` 的数字形式指定用户；去掉全部 capability；设置 `no-new-privileges`；不设特权模式；挂载只有声明的挂载与记录卷；容器的日志关闭，沙箱里的进程写到主进程标准流的内容不落盘；未声明 `Isolated` 的接入 `network`，声明了的接入 `isolated-network`；声明的端口发布到 `publish-address` 上由守护进程分配的端口，未声明的端口不发布；`Limits` 的 CPU、内存与进程数映射到容器的对应上限。
- **隔离。** `isolated-network` 是一个关闭了容器间通信的桥接网络（[REF-docker-engine-api](../../references.md)）：接在其上的容器彼此不可达，与 `network` 上的容器也互不可达，出站照常。`Capabilities` 的 `Isolation` 取配置 `isolation` 的值：关闭容器间通信靠守护进程写主机的防火墙规则，这项管理是否开着后端无从察觉：守护进程信息里的 `FirewallBackend` 只说明用的是哪种防火墙后端，关闭了这项管理照样给出，不能据此判断。由部署者核实后再开启（REQ-sandbox-020、REQ-sandbox-021）。名字已存在而没有关闭容器间通信的网络，启动以 `ErrInvalidConfig` 失败。
- **`Release`** 停止容器，保留容器与记录卷。**`Remove`** 强制删除容器，再删除记录卷；两者都把“不存在”当作成功。
- **`Exec`** 建立并启动一次 exec，把 stdin、stdout 与 stderr 接到请求给的读写端，结束后取退出码。启动之后查看这次 exec：进程号为零即没有启动起来，交回错误，流里的文字不当作应答；此时退出码为 127 即要执行的文件不存在，包裹 `ErrSupervisorUnavailable`，其余不用这个哨兵。exec 的工作目录固定为 `/`，镜像的工作目录另行交给 `run`，否则它被沙箱里的进程删除之后每次 exec 都得到同样的退出码。容器没有在运行时建立 exec 即被拒，答 `ErrRuntimeUnavailable`；标准输入总是接上，`ctx` 结束时关闭它。命令的结果不依赖这次 exec 的连接（[ADR-sandbox-command-supervision](../../adr/adr-sandbox-command-supervision.md)）。
- **磁盘上限。** `Capabilities` 的 `DiskLimit` 取 `disk-limit` 的值。`disk-limit` 为真时，`Limits.DiskBytes` 作为容器可写层的大小上限交给守护进程；为假时该项被忽略，启动诊断写明。守护进程只在一部分存储驱动与底层文件系统的组合下兑现它，是否兑现由部署者核实后再开启。这个上限不覆盖绑定挂载的内容与记录卷。
- **出站调用的记录。** 见“诊断与指标”。

### 诊断与指标

**日志。** `sandbox.manager` 与各后端各取可选的 `log.Logger`，以自己的模块名绑定。任何一条日志都不含环境变量的取值、命令行、工作目录、写进标准输入的字节与命令的输出（REQ-sandbox-078），沙箱与命令以标识出现。

`sandbox.manager` 在这些时刻各写一行，字段名固定：

| 事件 | 级别 | 字段 |
|---|---|---|
| 启动诊断：对账已关闭、`allow-root` 已放开、后端不兑现磁盘上限或隔离、装配里没有事务发件箱；按设置项各一条消息，写明该项的后果 | `Info` | `setting`、`value` |
| 命令被判为 `lost` | `Warn` | `sandbox_id`、`command_id`、`cause`（`not-started`、`supervisor-gone`、`instance-lost`、`forced-suspend`，沙箱内先行写下而分不出成因的记 `unknown`） |
| 计算实例丢失，沙箱转为挂起 | `Warn` | `sandbox_id`、`tenant_id` |
| 占有被接管，或续期时发现占有已失 | `Warn` | `sandbox_id`、`operation` |
| 墓碑的计算实例连续删不掉 | `Warn` | `sandbox_id`、`attempts`、`cause` |
| 对账的一次处置失败 | `Warn` | `sandbox_id`、`operation`、`cause` |
| 删除没有对应行的计算实例 | `Warn` | `sandbox_id` |
| 销毁已删除租户的沙箱 | `Info` | `sandbox_id`、`tenant_id` |
| 名额计数与行数不符而改正 | `Warn` | `scope`、`recorded`、`actual` |
| 监督程序的应答超限、不合格式或没有结束帧 | `Warn` | `sandbox_id`、`subcommand`、`cause`（`oversize`、`malformed`、`truncated`） |
| 监督程序调用超过 `exec-timeout` | `Warn` | `sandbox_id`、`subcommand`、`duration_ms` |
| 读取设置失败或取值越域；读不出与越域各一条消息 | `Error` | `key`、`cause` |
| 沙箱向外的请求进不去沙箱所属的租户，请求答 1 | `Error` | `sandbox_id`、`cause` |
| 对账的一轮结束 | `Debug` | `duration_ms`、`sandboxes`、`actions` |
| `Ping` 失败 | `Debug` | `duration_ms`、`cause` |

接口各方法返回给调用方的错误不另写日志，调用方持有它，`Ping` 的失败例外，只记上表那一条 `Debug`；对账这一轮的上下文因取消而结束（模块正在停止）时，对账的失败只记 `Debug`，墓碑删不掉也不计入连续次数；上下文因超过期限而结束的照常记 `Warn` 并计次。监督程序的应答没有结束帧时，沙箱已挂起或销毁的，只记 `Debug`。沙箱向外的请求进不去租户时，这次 `serve-calls` 连接的上下文已因取消而结束的（模块停止、承接标记丢失或续不上、这次调用已经返回），只记 `Debug`；判断只看这个上下文，上下文因超过期限而结束、或上下文仍有效而错误里包着取消，照常记 `Error`。

**后端的出站调用记录。** `sandbox.docker` 每一次向守护进程发出的调用写一条记录，成功与失败各一条：

| 字段 | 取值 |
|---|---|
| `operation` | `image-pull`、`container-inspect`、`container-create`、`container-start`、`container-stop`、`container-remove`、`container-list`、`archive-put`、`archive-get`、`archive-stat`、`container-changes`、`image-inspect`、`network-inspect`、`volume-inspect`、`volume-create`、`volume-remove`、`volume-list`、`network-create`、`exec`、`ping` |
| `sandbox_id` | 这次调用所属的沙箱；启动时建网络与挂载源的卷、列举容器与卷、`ping` 时没有这一项 |
| `subcommand` | `operation` 为 `exec` 时监督程序的子命令 |
| `exit_code` | `operation` 为 `exec` 且进程已结束时它的退出码 |
| `duration_ms` | 从发出调用到它返回的毫秒数；跟随读取的 `exec` 算到读取结束 |
| `outcome` | 成功 `ok`，失败 `failed` |
| `cause` | 失败时的分类：守护进程应答的错误类别，或无应答时传输错误的类别；错误文本不进记录，其中可能带着镜像名 |
| `http_status` | 失败且守护进程有应答时的状态码 |

镜像名、挂载源的根目录与仓库凭据不进记录；`registries` 的口令经工厂的 `Secrets` 钩子登记为日志的字面量脱敏匹配器。上下文在调用发出之前已结束时不写记录。

记录的级别：`ping` 成功与失败都记 `Debug`，调用方可能周期性地探测；其余调用成功记 `Info`；失败返回时调用所用的上下文已因取消而结束的记 `Debug`，不论 `cause` 是哪一类；其余失败中，探测得到 `not-found` 的记 `Info`，别的记 `Error`，上下文因超过期限而结束的也归入其余失败。探测指调用方接受对象不存在的调用，分两类：询问对象是否存在的 `image-inspect`、`container-inspect`、`network-inspect`、`volume-inspect`、`archive-get`、`archive-stat`；以对象不存在为目标状态的 `container-stop`、`container-remove`、`volume-remove`。

**指标。** `sandbox.manager` 取到 `observability.MeterProvider` 时在名为 `sandbox` 的 Meter 上报下列仪器，取不到时不报，行为不变：

| 仪器 | 类型 | 单位 | 属性 | 含义 |
|---|---|---|---|---|
| `sandbox.sandboxes` | 可观察的量表 | `{sandbox}` | `state`（`running`、`suspended`、`destroying`） | 对账最近一轮读到的整个部署各状态的沙箱数，每个副本各报一份，汇总时取最大值而不求和；`destroying` 是还没有删净的墓碑 |
| `sandbox.operations` | 计数器 | `{operation}` | `operation`（`Sandboxes` 与 `Pinger` 的方法名）、`outcome`（`ok`、哨兵的名字、`ctx` 结束时的 `canceled`，其余为 `internal`） | 接口各方法的调用次数 |
| `sandbox.commands.finished` | 计数器 | `{command}` | `reason` | 落库为已结束的命令数 |
| `sandbox.runtime.duration` | 直方图 | `s` | `operation`（`ensure`、`release`、`remove`、`exec`、`observe`、`ping`）、`outcome` | 一次后端调用的耗时；跟随读取、写入输入与 `serve-calls` 的 `exec` 不计 |
| `sandbox.reconcile.duration` | 直方图 | `s` | 无 | 对账一轮的耗时 |
| `sandbox.reconcile.actions` | 计数器 | `{action}` | `action`（`suspend-lost`、`release`、`commands-lost`、`destroy-tenant-deleted`、`remove-tombstone`、`remove-orphan`、`ensure-published`、`slots-corrected`、`serve-calls`） | 对账做出的各类处置的次数 |

属性里没有租户、沙箱与命令的标识：它们的取值不封顶，按它们排查靠日志。`sandbox.sandboxes` 的 `destroying` 持续不为零、`sandbox.reconcile.actions` 的 `remove-orphan` 与 `slots-corrected` 持续增长，各说明后端删除一直失败、有别的部署在用同一个部署名或进程在转换途中频繁退出。关闭对账时 `sandbox.sandboxes` 不更新。

**静止。** `sandbox.manager` 经 [quiesce](design-quiesce.md) 报告的是对账循环：没有一轮正在进行即为静止。进行中的接口调用与它们的续期不在其内，它们随调用方的 `ctx` 结束，其后的撤销至多再用一个 `exec-timeout`。

## 错误与失败语义

| 情形 | 表现 |
|---|---|
| 声明或请求的格式不合法，uid 或 gid 0 未放开，文件超过 `file-limit`，读写的路径是目录或沙箱的运行身份无权读写，路径超过沙箱里文件系统的长度上限（总长或其中一段） | `ErrInvalidRequest`，不落行 |
| `ReadFile` 的路径或 `WriteFile` 的上级目录不存在 | `ErrFileNotFound` |
| `RemoveFile` 的路径是目录、是一条挂载的 `Target`，或运行身份无权删除；`WriteFile` 的 `Mode` 含权限位之外的位，`Parents` 途中某一级不是目录；`WriteFile` 或 `RemoveFile` 的 `path` 不规整 | `ErrInvalidRequest` |
| 沙箱里发请求时沙箱没有声明 `Calls`，或没有副本在承接 | `call` 以退出码 69 结束 |
| 沙箱里发请求的服务名没有处理方 | `call` 以退出码 68 结束 |
| `HandleCall` 答错误或超过 `call-timeout`，请求或应答超过 `call-limit` | `call` 以退出码 1 结束，成因在标准错误里 |
| 镜像不在允许清单内 | `ErrImageNotAllowed`，不落行 |
| 挂载源未声明，子路径经符号链接越出根目录，要挂的路径不存在，或沙箱内挂载位置上的某一级在计算实例建立之后被换成了符号链接或普通文件 | `ErrMountNotAllowed`；`Resume` 时行留在 `suspended`，`Create` 不留下沙箱。`Sandboxes` 的方法答 `ErrMountNotAllowed` 时，`errors.As` 一定取得出 `*MountNotAllowedError`，错误文本不因它改变（REQ-sandbox-090）：认得出是哪一条挂载时 `Source`、`SubPath` 与 `Target` 都有值，如声明的校验、源名未声明、子路径的探测、目标路径的解析与比对所拒绝的；拒绝的是源本身时只有 `Source`，如源的卷不存在或绑定到别处；几条同源同子路径的挂载都对得上时只有 `Source` 与 `SubPath`；认不出时全空，由调用方处理，如记下的目标解析结果缺失或不可用、守护进程不点名路径的应答，以及点名的路径对不上任何一条声明的挂载。后端交回的挂载拒绝不带这个类型时，本模块给它包一层字段全空的 `MountNotAllowedError` |
| 沙箱的幂等键已被声明不同的沙箱占用 | `ErrIdempotencyConflict` |
| 本租户或整个部署运行中的沙箱数到上限 | `ErrQuotaExceeded` 或 `ErrCapacityExceeded`，行的状态不变；`Create` 不落行 |
| 点名了本租户看不见的沙箱或命令 | `ErrSandboxNotFound`、`ErrCommandNotFound`，未知、他人租户与已销毁一律相同；`Destroy` 例外，一律成功 |
| 在 `suspended` 的沙箱上执行命令、读写与删除文件，或对其下没有结束的命令取消，对其下的命令写入、调整尺寸、读取或丢弃输出 | `ErrStateConflict` |
| `Limit` 为负，`After` 不合标识的格式 | `ErrInvalidRequest` |
| 读取输出途中连接断开，或沙箱被挂起、销毁 | `Read` 交回包裹 `ErrRuntimeUnavailable` 的错误，不交回 `io.EOF` |
| `Suspend` 时有运行中的命令 | `ErrCommandsRunning`，命令不受影响；`Force` 为真时不拒绝，这些命令记为 `lost` |
| 要取得占有的调用遇到另一次操作正占有这个沙箱，或进行中的操作被 `Destroy` 接管 | `ErrSandboxBusy`，稍后重试；持有者已崩溃的，至多等一个 `lease-duration` |
| `Resume` 时沙箱的镜像已不在允许清单内，运行身份已不被允许，隔离已不被兑现，或准备项已不被兑现 | `ErrImageNotAllowed` 或 `ErrInvalidRequest`，行留在 `suspended`；配置改回之后可以恢复 |
| 对 `running` 的沙箱 `Resume` 而 `Ensure` 失败 | 返回 `ErrRuntimeUnavailable` 或后端给出的哨兵，沙箱的状态不变 |
| `Suspend` 的 `Release` 或 `Destroy` 的 `Remove` 失败 | 返回 `ErrRuntimeUnavailable`，行已是 `suspended` 或墓碑；再调一次即再试，对账也会重试 |
| 后端缺席、不可达，或一次后端调用失败 | `ErrRuntimeUnavailable`，后端自己的错误包裹其中 |
| `Ping` 时后端不应答、应答失败或超过 `exec-timeout` | `ErrRuntimeUnavailable`，`ctx` 结束时另包裹 `ctx` 的错误；不重试，不影响别的方法，按标识查询沙箱照常成功 |
| 镜像拉取失败 | `ErrImageUnusable`；`Resume` 时行留在 `suspended`，`Create` 不留下沙箱 |
| `Run` 调监督程序失败 | 返回 `ErrRuntimeUnavailable` 或 `ErrSupervisorUnavailable`，连同带着标识的 `Command`，命令行留在 `running`；命令已启动的照常运行，没有启动的在宽限（`start-grace` 与 `exec-timeout` 中较大的一个）过后由状态查询判为 `lost`，此后不会再启动 |
| 没有与计算实例架构相符的监督程序 | `ErrSupervisorUnavailable`；`Resume` 时行留在 `suspended`，`Create` 不留下沙箱 |
| 计算实例里没有本进程带的那一份监督程序，放进去之后仍调不通 | `ErrSupervisorUnavailable` |
| 镜像不是 Linux 镜像，根目录可被沙箱的运行身份写，`SupervisorDir` 不是归 root 且不可被运行身份写的目录，`RecordDir` 是符号链接，`ScratchDir` 的路径上不是目录，监督程序的路径上已有一份属主或内容不符的文件，或准备项与计算实例里已有的内容冲突（见“准备步骤”） | `ErrImageUnusable`；`Resume` 时行留在 `suspended`，`Create` 不留下沙箱 |
| 调用方的 `ctx` 在调用途中结束 | 返回的错误包裹 `ctx` 的错误；已做的转换照常撤销 |
| 命令的可执行文件找不到或不可执行，工作目录不存在 | `Run` 成功返回，命令以 `exited` 结束，退出码 127 或 126，成因在标准错误的输出里；声明了 `TTY` 时在 stdout 里，声明了 `NoOutput` 时不保存 |
| 幂等键已被这个沙箱里一条内容不同的命令占用 | `ErrIdempotencyConflict` |
| 向没有标准输入、标准输入已关闭或已结束的命令 `WriteInput`；对没有伪终端或已结束的命令 `Resize` | `ErrStateConflict` |
| 监督进程先于命令消失 | 下一次状态查询结束该命令会话里的进程，确认之后命令行置为 `finished`、`lost`；确认不了的留在 `running` |
| 数据库模块没有配置字段级加密的密钥 | `sandbox.manager` 在 `Start` 做一次加解密的往返自检，不过即以包裹 `ErrInvalidConfig` 的错误终止启动 |
| 对监督程序的一次短调用超过 `exec-timeout`，或它的应答超限、不合格式 | `ErrRuntimeUnavailable`；对账里只影响那一个沙箱 |
| 缺配置项或配置跑不起来 | `ErrInvalidConfig`，启动失败，错误点名缺的是哪一项 |
| 读取并发上限、资源上限的缺省值或 `command-timeout` 失败，或取值越出取值域 | 那次创建、恢复或执行答 `ErrRuntimeUnavailable`：这些设置的缺省是不设上限，读不出时不当作不限；声明了 `NoTimeout` 的执行不读 `command-timeout`，不受它影响 |
| 读取其余设置失败或取值越出取值域 | 取声明默认值，记一行 `Error`，该次调用照常进行 |

失败的 `Create` 不留下沙箱，再调即一次新的创建。进程在落行之后、`Ensure` 返回之前退出时沙箱留下：带幂等键再调 `Create` 即取回它，不带键的经 `List` 找到。`Destroy`、`Suspend`、`Resume` 与 `Cancel` 都幂等，带幂等键的 `Run` 同样幂等。

**本模块不重试、不降级。**（REQ-sandbox-053） 后端不可达即那次调用失败；挂起与销毁没有完成的释放与删除由对账继续。`ErrRuntimeUnavailable` 之内不区分暂时的与持久的成因，后端自己的错误包裹其中，是否重试由调用方依它判断。

### 非保证

- **一个挂载源的根目录之下没有进一步的隔离。** 子路径上相对写法、解析之后仍在根目录之内的符号链接照常跟随，本模块分不清一个符号链接出自调用方还是出自沙箱：沙箱放下的相对写法的符号链接可以让另一条挂载落到同一个根目录之下的别处。经符号链接越出根目录的挂载由守护进程一律拒绝，经过绝对写法的符号链接的挂载即使按主机路径指向根目录之内也同样被拒。
- **挂载位置上级的改动拦不全，监督程序因此可能被换掉。** 沙箱里的进程可以在自己可写的目录下把挂载位置的上级换成符号链接，使下一次启动时一条挂载落到 `SupervisorDir` 之下某一份监督程序的目录上。启动之前的比对经 archive 端点查看，而它先顺着这些符号链接放好各挂载，后放的挂载可以遮住先前的符号链接，这样的布置查不出来。得手之后，沙箱里的代码拿得到这个沙箱此后每一条命令的命令行、环境变量与写入的字节，也可以伪造它们的结果；它出不了这个沙箱。
- **沙箱里的进程改动了挂载位置的上级之后，沙箱可能恢复不了。** 挂载位置上本能力建出的各级目录归沙箱的运行身份，它们被换成符号链接或普通文件之后，下一次启动之前的查看答 `ErrMountNotAllowed`；调用方销毁后重建。被改名或删掉的，守护进程下一次启动时按 root、`0755` 重新建出，沙箱照常恢复，这几级从此归 root。
- **主机上的进程读写挂载的内容时，面对的是沙箱写过的内容。** 其中的符号链接可以指向主机上的任何位置，本模块不替主机上的进程防备。
- **挂载单个文件时，主机上以改名替换的方式更新它，沙箱里看到的仍是原来那个文件。** 原地修改立即可见；要让替换可见，挂它所在的目录。
- **探测之后才出问题的子路径，仍可能让挂载源的卷删不掉。** 子路径的探测与读取沙箱的容器之间隔着几次守护进程调用；其间子路径被删掉或换成越出根目录的符号链接的，读取时守护进程照旧可能先放好别的挂载再拒绝这一条，挂载源的卷留下删不掉的活动挂载，重启守护进程才清得掉，`Ensure` 仍答 `ErrMountNotAllowed`。
- **探测容器可能留下。** 删除失败，或调用的上下文在探测当中结束、删除请求没有发出时，探测容器留在守护进程里，`Ensure` 的错误点名它的容器标识；建立请求已到达守护进程、上下文却在应答之前结束的，容器同样留下，错误点不出它。留下的探测容器 `Observe` 不列出，对账也不删除。
- **隔离强度止于容器。** 沙箱与主机共享内核，本能力不防御内核级的逃逸。
- **已发布的端口没有访问控制。** 能到达发布地址的一方就能访问；地址在每次恢复之后可能变化。
- **出站不受限，沙箱之间缺省可达。** 沙箱能访问主机所在的内网与云元数据地址，除非部署者在主机防火墙上阻断。未声明 `Isolated` 的沙箱彼此可达，不同租户的也在内。
- **`Isolated` 只隔开沙箱之间的直接通信。** 已发布的端口绑定在 `publish-address` 上，能到达该地址的沙箱仍然访问得到别的沙箱发布的端口；同一个沙箱里的进程之间不受它影响。
- **磁盘上限缺省不生效**，开启后也不覆盖挂载的内容与记录卷。记录卷里没有读走的输出合计以 `record-limit` 为限。是否生效看 `Sandbox.Limits.DiskBytes`：不生效时它为零。
- **一个沙箱可以写满它所在的磁盘。** 容器的可写层与记录卷都在守护进程的数据目录里，由全部租户的沙箱共用；写满之后，各沙箱的命令输出写不下去，新的计算实例建不起来，受影响的不止写满它的那个沙箱。
- **进程数到上限的沙箱调用不了监督程序。** 取消与文件读写在其中都失败，查询只交回存下的状态，`Run` 留下的命令判不了结果；带 `Force` 的 `Suspend` 与 `Destroy` 仍然可用。
- **同键再调 `Create` 不更新环境变量。** 要换 `Declaration.Env` 的取值，销毁后重建，或把会变的取值随 `CommandSpec.Env` 给出。
- **`oom` 的判定要求 cgroup v2。** 计算实例所在的主机用 cgroup v1 时没有这个计数，内存不足而结束的命令记为 `exited`。
- **`oom` 的判定是尽力而为。** 计数属于整个沙箱，同一时段里有多条命令时，一条首进程死于 `SIGKILL` 的命令可能因另一条命令触发的内存不足而被记为 `oom`。被终止的是子进程而首进程自己退出的命令记为 `exited`，`OOMKilled` 为真。
- **`WriteInput` 不去重。** 一次写入中途失败而没有拿到返回值时，已送达多少无从得知，重发可能使命令读到重复的字节。写进标准输入的字节不保存，命令结束后无从查看。
- **伪终端里的输出不分 stdout 与 stderr**，并带终端的换行转换与控制字符。
- **监督进程消失时命令的结果丢失。** 监督进程与命令共用沙箱的内存上限，它被内存不足的终止机制结束时，命令会话里的进程由下一次状态查询结束，命令记为 `lost`；从监督进程消失到那次查询之间，命令仍在运行而无人计时。
- **命令结束时，它留在会话里的后台进程一并被结束。** 要让一个进程活过启动它的命令，须让它另立会话，例如经 `setsid` 启动；这样的进程不属于任何命令，取消、超时与命令的结束都不影响它，它一直运行到沙箱挂起或销毁。它须自己把标准流重定向到别处：命令结束之后它继承来的输出管道或终端已经关闭，再往里写即失败或被终止。
- **清掉了环境里的标记、而监督进程又已消失的进程可能留下。** 监督进程在时按会话结束进程，不看标记；监督进程消失之后的补救要靠标记确认进程属于这条命令。
- **`OOMKilled` 不指明被终止的是谁。** 计数属于整个沙箱。
- **输出只交付一次。** 字节写出给读取方之后，它所在的段封口即删除，此后不可取回：读取方在收到之后、处理之前退出，不能指望再读到这一段输出。读取方与守护进程之间的连接断了而守护进程迟迟没有察觉时，这段时间里的输出同样被读走删除。同一条流上先后两次读取，后一次不保证拿得到前一次已经读走的部分。
- **积压的输出超过 `record-limit` 时，最早的那部分被删除。** 被删的可以是别的命令没有读走的输出。积压的全是各条运行中的命令正在写的那一段、没有封口的段可删时，丢弃的是新读到的字节。一条命令的输出有没有缺口，只能从 `OutputReader` 得知：`Read` 交回的字节的起点即其后的 `Offset` 减去交回的字节数，它比此前的 `Offset` 靠后即中间有缺口；读到结束时 `Offset` 比最后交回的字节之后靠后，即流末尾有缺口。命令的记录上不留标记。
- **`record-limit` 只管经监督进程落下的输出，统计以段为单位。** 多条命令同时写时合计可以超出上限若干段；沙箱里的进程绕过监督进程直接写进记录目录的内容不在其内。
- **挂载之外的文件系统改动只是尽力保留。** Docker 后端挂起时停止容器而不删除它，恢复之后这些改动通常都在；计算实例丢失后的恢复会重建容器，这些改动随之丢失。调用方必须留下的内容放在挂载的内容里。
- **`Declaration.Env` 留在容器的配置里。** 库里存的是密文，但能访问守护进程的一方读得到容器的配置；不愿如此的机密随 `CommandSpec.Env` 给出。`CommandSpec.Env` 只避开容器的配置，同一个沙箱里的其他进程读得到它，与同一个用户的进程互读环境相同。
- **同一个沙箱里的各条命令彼此之间等同于同一台主机上同一个用户的进程。** 本能力没有在这之上加隔离，也没有比它更弱。由此而来：一条命令读得到另一条命令启动时的环境变量，改得了它的输出与状态文件，连得上它的 `ctl`，换得掉记录目录里的套接字 `calls` 而截走别的进程发出的请求并伪造应答，结束得了看着它的监督进程；一条命令的状态、退出码、输出与超时因此可以被同一个沙箱里的另一条命令改动。互不信任的工作放在不同的沙箱里。
- **准备项不是保护。** 镜像让运行身份写得了 `/etc/passwd` 或 `LinkDir`，或运行身份是 uid 0 时，沙箱里的进程可以改掉补上的条目与链接：删掉的在下一次启动时重新写下，换了内容的链接在下一次启动时按冲突处理，沙箱因此恢复不了。
- **链接指向只读挂载，只在声明里成立。** 挂载位置的上级被换成符号链接而启动之前的比对没有查出时，链接的 `Target` 解析到别处，执行的是沙箱自己放下的程序，权限仍只有运行身份的；同样的布置也可以使一条读写挂载落在准备项要写的路径上，这时后端写进的是这个沙箱本来就写得了的主机目录。
- **沙箱以 uid 0 运行时，监督程序也可以被改写。** `allow-root` 为真的部署里，可以被沙箱里的代码拿到的范围扩大到 `sandbox.manager` 交给监督程序的全部内容：之后每一条命令的命令行、环境变量与写入的字节。
- **`lost` 的命令没有输出的完整性保证。** 计算实例丢失时命令被强行结束，已写入而没有读走的输出仍可读，退出状态无从得知。
- **已结束命令的目录留到沙箱销毁。** 其中的输出随读取删除，`boot`、`claim`、`status` 与 `proc` 等小文件留着，它们是命令至多启动一次的凭据。
- **沙箱里发出的请求可能被处理而收不到应答。** 见“沙箱向外的请求”。
- **状态变化的事件只在装配了事务发件箱时发布，投递的次数与先后随事件总线的后端而定。** 订阅者以沙箱标识查询当前的状态，不凭事件的先后推断。
- **各沙箱以同一个 uid 运行时共用内核按用户计的限额。** 没有启用用户命名空间重映射的主机上，一个沙箱耗尽这类限额会影响同 uid 的其他沙箱，不同租户的也在内。互不信任的租户用不同的 uid。
- **已经结束而结果还没有落库的命令，在计算实例丢失时记为 `lost`。** 强制挂起先尽力问一次状态，问不通时同样如此。它的进程已不在，调用方按 `lost` 重做。
- **进程数上限含本能力自己的进程。** 主进程、守护进程带起的 init 与每条运行中命令的监督进程都计在 `Limits.PIDs` 之内，对监督程序的每一次调用另占一个。声明了 `Calls` 的沙箱另有一个常驻的 `serve-calls`。
- **翻页不是快照。** 标识由各副本各自生成，一个较小的标识可以晚于较大的标识提交；与翻页同时创建的沙箱与命令可能不在这一轮的结果里。
- **对运行中的沙箱不重新校验声明。** 部署者撤下镜像或 root 许可之后，行仍是 `running` 而计算实例需要重新启动的沙箱，`Resume` 照旧使它运行；挂起之后的恢复才被拒绝。
- **一个 `Target` 落在另一条挂载之内时，能写外层挂载内容的一方可以改动内层挂载的落点。** 内层 `Target` 的上级在外层挂载的那处目录里，启动之前的查看与容器启动之间有一段间隔：其间对那处目录有写权限的一方，别的沙箱与主机上的进程都在内，可以把内层的目标换成符号链接，使内层挂载落到沙箱里的别处，包括 `SupervisorDir`，从而拿到这个沙箱此后每一条命令的命令行、环境变量与写入的字节。互不信任的各方各用各的挂载源时，能这样做的只有沙箱自己的一方。内层挂载的位置在外层挂载的内容里不存在时，守护进程以 root 在外层的挂载源里建出它，销毁沙箱不删除；外层只读时建不出，答 `ErrMountNotAllowed`。
- **容量是一台主机。** `sandbox.docker` 只面对一个守护进程。
- **对账有延迟。** 计算实例丢失到行被置为 `suspended` 之间至多隔一个对账间隔，丢失发生在一次操作进行当中时再加一个 `lease-duration`；其间 `Run` 答 `ErrRuntimeUnavailable`。
- **占有挡不住已经发出的后端调用。** 持有者失去占有之后会取消进行中的调用，但取消到达之前守护进程可能已经执行；这样留下的不一致由下一轮对账处置。

## 并发与事务边界

- `Sandboxes` 与 `Runtime` 都必须可被多个协程并发使用。
- **数据库事务不跨后端调用。** 状态转换先提交，后端调用在事务之外；两者之间的不一致由对账收口。
- **同一个沙箱上改动计算实例的后端调用经占有串行。** `Create`、`Suspend`、`Resume`、`Destroy`、补放监督程序的 `Ensure` 与对账的释放、墓碑的删除都先取得占有，对账删除没有对应行的计算实例除外，后到的一方答 `ErrSandboxBusy` 或跳过；`Destroy` 接管。尚未发出的 `Release` 因此停不掉一个刚被恢复的沙箱：它在发出之前已失去占有。
- **`Run` 与 `Suspend` 经沙箱行串行。** 两者的事务都先以条件 UPDATE 触碰沙箱行，行锁使后到的一方看到先到一方的结果：`Suspend` 先提交时 `Run` 匹配不到 `running` 的行，答 `ErrStateConflict`；`Run` 先提交时 `Suspend` 查到运行中的命令，答 `ErrCommandsRunning`。`Suspend` 在进入事务之前先问一次其下 `running` 命令的状态，已结束的先落库；问不通时按存下的行判断。
- **名额的占用与状态转换同在一个事务里**，占用是条件更新，并发的恢复不会越过上限；各事务加锁的次序相同，不会互相等待成环。
- **同一个幂等键的并发 `Run`** 由命令表的唯一索引裁定，后到的一方读出已有的行；两方都调 `run` 时，建立命令目录的那一步只让一方成功，命令至多启动一次。
- **同一条输出流上的读取互斥。** 后到的 `output` 等前一次退出，两次读取不会交错着删除。
- **命令行的结束以条件 UPDATE 落库**，多个来源并发时先到者生效，其余匹配不到行、不改动。
- **同一个沙箱上并发的 `Resume` 与 `Destroy`**：`Destroy` 接管占有，`Resume` 在续期或交还时发现占有已失，不再改行，答 `ErrSandboxBusy`；它的 `Ensure` 可能留下一个计算实例或一个记录目录，由对账删除。
- 同一个幂等键的并发 `Create` 由唯一索引裁定：后到的插入失败，转而读出已有的行，按声明是否相同作答。

## 扩展点

**新增一种后端即新增一个实现子包。** 准入条件：

- 排他交付 `(*Runtime)(nil)`，配置挂在 `sandbox.<后端>` 自己的命名空间下。
- `Ensure` 幂等，并在计算实例里提供 `RecordDir`：沙箱的运行身份可写，内容在 `Release` 与 `Ensure` 之间保留，包括计算实例被重建的情形，`Remove` 时删除。
- `Ensure` 按挂载源的名字解析挂载；未声明的源答 `ErrMountNotAllowed`。源名在各后端里指向什么由后端自己的配置决定。后端在每一次使计算实例运行时都保证挂进去的位置没有经符号链接越出挂载源，只在建立计算实例时保证一次不够。
- `Ensure` 每一次返回时，`SupervisorPath` 给出的路径上都是 `Instance.Supervisor` 里与计算实例架构相符的一份，对运行中的计算实例也是如此，已有的各份不动；沙箱的运行身份可以执行它们而不能改写它们。怎样把它放进计算实例由后端决定。没有相符的一份答 `ErrSupervisorUnavailable`。
- 计算实例每一次启动之前，`Instance.Generation` 写进 `GenerationPath`，各挂载落在建立计算实例时按镜像解析出的位置上，后端尽力查出这个位置此后被换成符号链接的情形；落在另一条挂载之内的 `Target` 只保证到查看的那一刻。建立计算实例时目标路径上不存在的各级目录归沙箱的运行身份，落在另一条挂载之内的各级与准备项要写的路径的各级上级除外；它们此后被改名或删掉、由守护进程在下一次启动时重新建出的，归 root。解析出的路径同样不得是 `/`，不得与 `RecordDir`、`SupervisorDir`、`ScratchDir` 或准备项要写的路径相同、在它们之内或是它们的上级，各条挂载解析出的路径互不相同。
- `Exec` 以沙箱的运行身份执行，命令留下的后台进程在 `Exec` 返回之后继续运行，直到计算实例被释放或删除。`ctx` 结束或调用方进程退出时那个进程的标准输入被关闭。进程没有启动起来时交回错误，与进程自己的非零退出码可区分；要执行的文件不存在时错误包裹 `ErrSupervisorUnavailable`，别的成因不用它。`ExecRequest.Stdin` 没有读到末尾而进程已退出时 `Exec` 照常返回。
- 同一个计算实例里各次 `Exec` 的进程彼此可见，读得到同一份 `/proc` 与 cgroup 的 `memory.events`；计算实例的主进程回收孤儿进程。
- `RecordDir` 所在的文件系统支持 unix 套接字、排他创建与原子改名。
- 计算实例不带特权，去掉全部 capability，禁止提权，主进程的标准流不落盘。
- 各方法及时响应 `ctx` 的取消。
- `Release` 在做得到时留下计算实例里挂载之外的文件系统改动，供下一次 `Ensure` 接着用；做不到的后端不留，这不算违约。
- `Observe` 只列出带本部署名的计算实例，已停止的与只剩记录目录的都列出。
- `Ping` 每次都向后端实际发出一次询问，不答缓存的结果，不触及计算实例；答 nil 或包裹 `ErrRuntimeUnavailable` 的错误。
- 承载凭据的实现经 `Secrets` 钩子交出凭据；承载出站请求的实现为每一次调用写一条记录。
- `Ensure` 按 `Instance.Ports` 发布端口，交回每个端口在计算实例之外可达的地址；地址由后端分配。
- `Limits` 里后端兑现不了的项，在启动诊断里写明；`Capabilities` 如实说明可选项是否兑现。
- `Capabilities` 的 `Isolation` 为真的后端，使 `Instance.Isolated` 为真的计算实例与其他沙箱的计算实例互不可达，并保持它的出站。
- 要挂的路径不存在时答 `ErrMountNotAllowed`，不代为建立。
- 认得出拒绝的是哪一条挂载时，交回带这一条的 `Source`、`SubPath` 与 `Target` 的 `MountNotAllowedError`；只认得出是哪个源时只带 `Source`。
- `Exec` 只带参数与标准流，不带环境变量；`sandbox.manager` 要交给命令的环境变量经标准输入送达监督程序。
- `Ensure` 每一次返回时，`CallPath` 上是一个归 root 的普通文件，内容是 `Instance.Supervisor` 里与计算实例架构相符的一份，对运行中的计算实例也是如此；沙箱的运行身份可以执行它，不是 uid 0 时不能改写它。已有的一份在归 root、其他人可读可执行、运行身份写不了、内容逐字节相同这四条都成立时保留，否则换成这一份；运行身份是 uid 0 时本来就能改写，“运行身份写不了”这一条不查。它不是普通文件时答 `ErrImageUnusable`，既不跟随也不替换。
- `Ensure` 交回计算实例的处理器架构。
- 计算实例每一次启动之前，`ScratchDir` 存在，归沙箱的运行身份，权限 `0700`，不是符号链接。
- `Capabilities` 的 `Preparation` 为真的后端，在计算实例每一次启动之前按“准备步骤”写下 `Instance.Preparation`：查看全在写入之前，查看不过时不写入，计算实例不启动；建出的文件、链接与目录属主与属组都是 0，已存在的各级目录不改属主与权限；写完之前计算实例里不运行沙箱的任何进程。对运行中的计算实例不写。
- `Exec` 的一次调用可以保持到计算实例被释放为止，其间标准输入与标准输出双向传送；后端的连接有空闲时限时由后端自己保活。

Kubernetes 后端尚未设计，不在本设计范围内：REQ-sandbox-074、REQ-sandbox-075 对应的后端另行设计，同样须满足上面的准入条件。Kubernetes（[REF-kubernetes](../../references.md)）与 Docker 有这些差异，设计该后端时须处理：

- 卷的子路径不存在时由节点代为建立，后端须在建立 Pod 之前自己查看并拒绝。
- 没有向尚未启动的容器拷入文件的接口，监督程序经后端自己的途径到达 `SupervisorDir`，例如由一个先行的容器写进只读挂给命令容器的卷；这只覆盖 Pod 启动之时，给运行中的 Pod 补放新的一份须另有途径，在设计该后端时给出。
- 准备项与监督程序一样要在容器启动之前写进它的文件系统，途径在设计该后端时给出；给出之前它的 `Capabilities` 不兑现准备项。
- 容器内存不足时，节点缺省结束容器里的全部进程，监督进程与主进程也在其中：各条命令记为 `lost`，不是 `oom`，`OOMKilled` 无从写下，沙箱随之按计算实例丢失记为挂起。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 接口与根包类型、后端工厂、哨兵 | 已实现 | `pkg/sandbox/sandbox.go` `Sandboxes`、`Pinger`、`State`、`SuspendOptions`、`SuspendReason`、`Declaration`、`Protocol`、`Port`、`PublishedPort`、`User`、`Mount`、`Limits`、`Sandbox`、`ListQuery`、`CommandSpec`、`TerminalSize`、`CommandState`、`Reason`、`Command`、`CommandQuery`、`Stream`、`OutputReader`、`OutputQuery`、`Runtime`、`Capabilities`、`Instance`、`ExecRequest`、`Observed`、`WriteOptions`、`EnsureResult`、`CallHandler`；`pkg/sandbox/paths.go` `RecordDir`、`SupervisorDir`、`GenerationPath`、`SupervisorPath`、`CallPath`、`ScratchDir`；`pkg/sandbox/errors.go` `ErrSandboxNotFound`、`ErrCommandNotFound`、`ErrStateConflict`、`ErrCommandsRunning`、`ErrSandboxBusy`、`ErrIdempotencyConflict`、`ErrQuotaExceeded`、`ErrCapacityExceeded`、`ErrImageNotAllowed`、`ErrImageUnusable`、`ErrMountNotAllowed`、`ErrInvalidRequest`、`ErrFileNotFound`、`ErrSupervisorUnavailable`、`ErrRuntimeUnavailable`、`ErrInvalidConfig`、`MountNotAllowedError`；`pkg/sandbox/events.go` `EventSandboxCreated`、`EventSandboxDestroyed`、`EventStateSuspended`、`EventStateResumed`、`EventStateDestroyed`、`StateChanged`；`pkg/sandbox/images.go` `NormalizeImage`、`ImagePolicy`、`ParseImagePolicy`；`pkg/sandbox/module.go` `Spec`、`NewModule` |
| 生命周期与命令 `sandbox.manager` | 已实现 | `pkg/sandbox/manager/module.go` `Module`；`pkg/sandbox/manager/config.go` `ModuleName` |
| Docker 后端 `sandbox.docker` | 已实现 | `pkg/sandbox/docker/module.go` `ModuleName` |
| 监督程序 `pkg/sandbox/supervisor` | 已实现 | `pkg/sandbox/supervisor/main.go` `main` |
| 写入文件时的权限与上级目录，删除文件 | 已实现 | `pkg/sandbox/supervisor/writefile.go` `writeFileHandler`；`pkg/sandbox/supervisor/removefile.go` `removeFileHandler`；`pkg/sandbox/manager/io_file.go` `WriteFile`、`RemoveFile` |
| 沙箱向外的请求 | 已实现 | `pkg/sandbox/supervisor/servecalls.go` `serveCallsHandler`；`pkg/sandbox/supervisor/servecalls_pump.go` `serveCallsPump`；`pkg/sandbox/supervisor/call.go` `callMain`；`pkg/sandbox/manager/calls_lease.go` `acquireCallsMark`；`pkg/sandbox/manager/calls_task.go` `callsTasks`；`pkg/sandbox/manager/calls_dispatch.go` `dispatchCall`；`pkg/sandbox/manager/reconcile_calls.go` `serveCalls`；`pkg/sandbox/docker/prestart.go` `placeCallCopy` |
| 状态变化的事件 | 已实现 | `pkg/sandbox/manager/events.go` `stageStateEvent`；`pkg/sandbox/manager/suspend.go` `suspendLockedRow`；`pkg/sandbox/manager/resume.go` `writeEnsured`；`pkg/sandbox/manager/destroy.go` `dbDestroyer`；`pkg/sandbox/manager/reconcile_lost.go` `suspendLostInstance`；`pkg/sandbox/manager/reconcile_running.go` `ensurePublished` |
| 沙箱的处理器架构 | 已实现 | `pkg/sandbox/docker/ensure.go` `imageArchitecture`、`ensureResult`；`pkg/sandbox/docker/prestart.go` `placeSupervisorCopy`；`pkg/sandbox/manager/resume.go` `writeEnsured` |
| 归运行身份的私有目录 `ScratchDir` | 已实现 | `pkg/sandbox/docker/prestart.go` `giveScratchDirToIdentity` |
| 镜像允许清单的判定 | 已实现 | `pkg/sandbox/images.go` `NormalizeImage`、`ParseImagePolicy`、`ImagePolicy.Allows`；`pkg/sandbox/manager/config.go` `readConfig`；`pkg/sandbox/manager/declaration.go` `completeDeclaration`、`revalidateStoredDeclaration` |
| 启动之前的准备项 | 已实现 | `pkg/sandbox/sandbox.go` `Preparation`、`PasswdEntry`、`Link`、`Capabilities`；`pkg/sandbox/paths.go` `LinkDir`；`pkg/sandbox/manager/declaration.go` `checkDeclaredPreparation`、`revalidateStoredDeclaration`；`pkg/sandbox/manager/models.go` `encodePreparation`、`decodePreparation`；`pkg/sandbox/docker/prestart.go` `inspectPreparation`、`writePreparation`；`pkg/sandbox/docker/mounts.go` `refusePreparedMountTargets`、`handNewMountParentsToTheUser`；`pkg/sandbox/docker/runtime.go` `Capabilities` |
| 挂载被拒的错误类型 | 已实现 | `pkg/sandbox/errors.go` `MountNotAllowedError`；`pkg/sandbox/manager/shared.go` `runtimeErr`；`pkg/sandbox/manager/declaration.go` `checkDeclaredSubPath`；`pkg/sandbox/docker/ensure.go` `attributeMountRefusal`、`checkMountSources`；`pkg/sandbox/docker/mounts.go` `refuseMountTarget`、`mountLocationRefusal` |
| 后端可达探测 | 已实现 | `pkg/sandbox/manager/ping.go` `Ping`；`pkg/sandbox/docker/lifecycle.go` `Ping`；`pkg/sandbox/docker/calls.go` `Ping` |
| 多条挂载时子路径的逐条探测 | 已实现 | `pkg/sandbox/docker/ensure.go` `probeSubPaths`、`probeSubPath` |
