# jobs

本[功能目录](../../../glossary.md)把一件要在稍后做、或要离开请求路径做的活落成持久的作业行，由任一在跑的副本认领并执行。它拥有提交与登记接口、作业状态的生命周期、数据库队列实现与周期触发，不拥有作业的业务含义、进程内循环触发的任务与工作流编排。读职责清单前应持有的一句话心智模型是：作业是一行有状态、有租户、可被任意副本认领的记录，触发只在入队这一端。

第一遍的次序是职责与非职责、外部接口契约、依赖与 UML 图、核心数据结构与核心算法与流程：职责与非职责给出边界，外部接口契约按交付的功能、登记单元与名字、周期声明与取材域逐节展开，依赖与 UML 图给出接口关系与作业的生命周期；核心数据结构的状态一览说明每个状态在做什么，核心算法与流程的分布式语义总览把各条语义指向承载它的模块。错误与失败语义、并发与事务边界属查阅用，竞态与边界情形是最后的自检项；扩展点与实现状态在主体之后回看。

## 职责

本能力交付**面向分布式部署的作业执行**：一件要在稍后的某个时刻做、或要离开当前请求路径在别处做的活，落成一条持久的作业记录，由任一在运行的副本认领并执行。同一张作业表承载三类需求：**定时一次**（在一个远期的时刻做一件事）、**周期**（每隔一段做一次）、**异步执行**（把一件耗时的活推迟到请求路径之外）。提交侧只依赖提交接口 `Queue`，执行侧由业务模块登记 `Handler`。

根包 `pkg/jobs` 是接口包与公共类型，不登记模块。队列与登记接口由 `pkg/jobs/db` 排他交付，它持一张作业表并组织消费者。周期调度由 `pkg/jobs/scheduler` 承担，它按业务模块声明的 `Schedule` 在 tick 上入队（[ADR-jobs-packaging](../../../adr/adr-jobs-packaging.md)）。在调用方事务里入队的接口由接口包 `pkg/jobs/txqueue` 声明，同样由 `pkg/jobs/db` 排他交付：作业行写进调用方的事务，与调用方的改动同成同败（[ADR-jobs-transactional-enqueue](../../../adr/adr-jobs-transactional-enqueue.md)）。

### 非职责

- **单个进程内循环触发的任务不由本能力承载。** 判据是**这件事的触发是否必须跨副本收敛**：一件必须全平台只做一次的活归本能力，一件每个副本各做各的、不需要在副本之间收敛的活不由本能力承载。仓库现有各模块自起的 ticker 循环属于不需要跨副本收敛的那一类：刷新进程内快照（`pkg/authz/policy`、`pkg/settings`、`pkg/tenant/catalog`）、清扫过期行（`pkg/authn/session`、`pkg/authn/token`、`pkg/authn/account`、`pkg/authn/mfa`、`pkg/authn/sms`、`pkg/authn/sso`）、文件轮转（`pkg/log`）、轮询外部（`pkg/sms/registry` 的厂商审核），其中 `pkg/sms/registry` 的那一个循环既刷新快照也轮询外部。各持有自己的循环与间隔，统一形态是“间隔 ≤0 即关掉，失败只 Warn，各自持有停机制约”。这些活是每副本各刷自己的进程内状态，触发不需要跨副本收敛（[ADR-jobs-scope](../../../adr/adr-jobs-scope.md)）。
- **不做工作流编排。** 一个作业的执行结果不驱动下一个作业；作业之间没有依赖、没有扇入扇出、没有有向无环图。需要按序做几件事的调用方自己在 `Handle` 里做，或自己在成功之后再入队。只是要晚些时候再跑同一个作业的，`Handle` 返回 `RetryAt(t)`，不必再入队。
- **不在请求路径里同步执行。** `Enqueue` 只落一行并返回，执行发生在某个副本的消费者上；一件必须在调用返回前做完的活不在本能力的形态里。
- **不解释作业类型的含义。** 类型名由调用方定义（`Handler.Type()`），载荷是不透明字节，本能力不解释它，也不据它分派到业务数据。
- **不承诺结果的重放。** 结果存在作业行上供查询，本能力不把它投递给别的订阅方，也不在重复执行时重放（见“错误与失败语义”的至少一次）。
- **不选主、不引入中间件。** 多副本分摊靠作业表上有期限的认领，本能力没有 leader 选举、没有分布式锁、没有独立的队列中间件。

## 外部接口契约

### 交付的功能

```go
type JobID string
type Status string

const (
    StatusPending    Status = "pending"
    StatusRunning    Status = "running"
    StatusRetrying   Status = "retrying"
    StatusSucceeded  Status = "succeeded"
    StatusDeadLetter Status = "dead_letter"
    StatusCancelled  Status = "cancelled"
)
func (s Status) Terminal() bool

type Priority int

const (
    PriorityLow    Priority = 0
    PriorityNormal Priority = 5
    PriorityHigh   Priority = 10
)

type Task struct {
    Type           string // 作业类型，由调用方定义；对应 handler 的 Type()
    Payload        []byte
    IdempotencyKey string // 非空时使 Enqueue 幂等
}

type Result struct{ Data []byte }

type Job struct {
    ID          JobID
    Type        string
    Status      Status
    Priority    Priority
    Payload     []byte
    Result      *Result
    Error       string
    Attempts    int
    MaxRetries  int
    Timeout     time.Duration
    ProgressPct int
    ProgressMsg string
    ScheduledAt time.Time
    StartedAt   *time.Time
    CompletedAt *time.Time
    CreatedAt   time.Time
    UpdatedAt   time.Time
    // 视图不带租户字段：落租户列的行模型由 jobs.db 持有，它内嵌 tenant.Model。
}

type ProgressFn func(pct int, msg string)

type Handler interface {
    Type() string
    Handle(ctx context.Context, job *Job, progress ProgressFn) (Result, error)
}

// RetryAtError 要求不早于 At 再跑这个作业，本次执行不计次数；Handle 经 RetryAt 返回它，可包在别的错误里。
type RetryAtError struct{ At time.Time }
func (e RetryAtError) Error() string // 带 RFC 3339 时刻
func RetryAt(t time.Time) error

// Queue 是可移植的提交接口：任何要交活的模块只依赖它。
type Queue interface {
    Enqueue(ctx context.Context, t Task, opts ...EnqueueOption) (JobID, error)
    Get(ctx context.Context, id JobID) (*Job, error)
    Cancel(ctx context.Context, id JobID) error
}

// Handlers 是登记接口：要被执行作业的模块在 Init 里登记自己的 handler。
type Handlers interface {
    Register(h Handler) error
    Registered() []string // 已登记的类型名
}

type EnqueueOption func(*enqueueOptions)
func NewEnqueueOptions() *enqueueOptions // 应用选项的起点；enqueueOptions 不导出
func WithPriority(Priority) EnqueueOption
func WithDelay(time.Duration) EnqueueOption
func WithScheduledAt(time.Time) EnqueueOption
func WithMaxRetries(int) EnqueueOption
func WithTimeout(time.Duration) EnqueueOption
// WithDelay 与 WithScheduledAt 互斥，后传入者胜。

// Schedule 是业务模块对外声明的周期任务（资源类型，见「周期声明与取材域」）。
type Schedule struct {
    Key      string        // 全局唯一，形如 "<模块>.<用途>"，也用作窗口幂等键的输入
    Type     string        // 作业类型，必须与某个已登记 Handler 的 Type() 相同
    Interval time.Duration // 周期；>0
    Payload  []byte
}

const (
    DefaultMaxRetries = 3
    DefaultTimeout    = 5 * time.Minute
)

var (
    ErrJobNotFound error // Get/Cancel 点名了本租户看不见的作业（未知 id、他人租户的 id 一律不作区分，不泄露存在性）
    ErrInvalidTask error // Task 的格式不合法
    ErrNoHandler   error // Enqueue 遇一个没有已登记 handler 的 Type
    ErrNotRunning  error // 队列不在受理期（Start 之前 / Close 之后）
)
```

`Queue` 与 `Handlers` 都由 `jobs.db` 排他交付。`Task` **不带租户字段**：租户取自 `ctx`（`tenant.FromContext`），无租户即以租户的错误拒绝：与数据库的租户过滤同一条判据，写行时租户列由模型内嵌的 `tenant.Model` 落下。

`Queue` 的各方法约束的主体是每个实现 `Queue` 的队列模块。`Enqueue` 校验 `Task` 的格式、从 `ctx` 解析租户、写下一行作业并返回它的 `JobID`；`IdempotencyKey` 非空且 `(tenant_id, idempotency_key)` 已占时返回既有作业的 `JobID`。`Get` 返回本租户可见的一条作业；未见过的 id、他人租户的 id 与已不可见的 id 一律以 `ErrJobNotFound` 拒绝，不区分存在性。`Cancel` 请求取消一条作业，按行的当前状态分档：未认领的行（`claimed_by` 为空）在一条语句里直接进入终态 `cancelled`，已认领的行只置下取消请求、由认领者在认领与执行之间观察后以 `cancelled` 结清，已进入终态的行是幂等空操作（见 [jobs.db](design-jobs-db.md) 的“取消”）。

`Handlers` 约束的主体是每个调用它的业务模块：`Register` 以 `Type()` 标识一个 `Handler`，同一类型只登记一次后由消费者按类型分派；`Registered` 列出已登记的类型名。`Queue.Enqueue` 遇一个没有已登记 handler 的 `Type` 时即以 `ErrNoHandler` 拒绝，不写行。

`Handle` 返回的错误里以 `errors.As` 取得 `RetryAtError` 时，这次执行是**到点重试**（RetryAt）：handler 要求作业不早于 t 再跑，本次执行不是失败。约束的主体是每个实现 `Queue` 的队列模块，它照下面的规则结清这一行：状态回到可认领，未曾失败的回 `pending`，曾经失败的（`Attempts` 大于 0）回 `retrying`，到 t 才到期；`Attempts`、`Error` 与进度都不动，`MaxRetries` 既不消耗也不比较，不退避，不发终态事件，与它一同返回的 `Result` 丢弃。t 已过或为零值时立即可认领，与 `WithScheduledAt` 对过去时刻的处置相同，总是返回过去时刻的 handler 因此会让作业空转；t 不设上限，`jobs.db` 把到期时刻算作数据库时钟加上到 t 的延迟，延迟在约 292 年处封顶。执行上下文已在 `Timeout` 处到期的，handler 返回 `RetryAt` 也按一次失败处置，到点重试只在执行上下文仍有效时生效；执行期间到达的取消请求留到下一次认领时观察。`jobs.db` 的结清语句与时钟见 [jobs.db](design-jobs-db.md) 的“到点重试”。

`Job` 是作业的只读视图，**不带租户字段**：持久化用的行模型由 `jobs.db` 持有，它内嵌 `tenant.Model` 并据此落租户列。`Status` 的取值是闭集；`Status.Terminal()` 对 `StatusSucceeded`、`StatusDeadLetter`、`StatusCancelled` 为真，对其余值为假。`Priority` 的取值是闭集 `{PriorityLow, PriorityNormal, PriorityHigh}`，认领按它降序。`Result` 与 `Error` 都是执行结果的表述，`Result` 只在成功时有值。

`EnqueueOption` 的各构造函数各自设定一个入队参数：`WithPriority` 设定 `Job.Priority`（缺省 `PriorityNormal`，不是 `Priority` 的类型零值 `PriorityLow`；只有调用方显式传 `Priority(0)` 时才是它）、`WithDelay` 设定从现在起延迟多久可被认领、`WithScheduledAt` 设定一个绝对时刻之后才可被认领、`WithMaxRetries` 设定 `Job.MaxRetries`（缺省 `DefaultMaxRetries`）、`WithTimeout` 设定单次执行的时限（缺省 `DefaultTimeout`）。`WithDelay` 与 `WithScheduledAt` 互斥，后传入者胜。

`enqueueOptions` 不导出；`NewEnqueueOptions` 是**跨包取得一份初始参数集的唯一入口**。队列模块（`jobs.db` 与提交方不在同一个包）先向它要一份起点：`PriorityNormal`、`DefaultMaxRetries`、`DefaultTimeout`、没有定时时刻；再按调用方传入的次序逐个应用选项。它本身不是调用方使用的符号，调用方只构造 `EnqueueOption`。

`Schedule` 是业务模块在 `Resources` 里声明的周期任务，由 `jobs.scheduler` 消费；字段语义见下一节的取材域裁定与 [jobs.scheduler](design-jobs-scheduler.md)。

接口包 `pkg/jobs/txqueue` 声明在调用方事务里入队的接口：

```go
// 功能标识为 (*txqueue.Queue)(nil)。
type Queue interface {
    EnqueueTx(tx *gorm.DB, t jobs.Task, opts ...jobs.EnqueueOption) (jobs.JobID, error)
}

var ErrNoTransaction error // 会话不在事务中
var ErrOtherDatabase error // 事务不在交付的连接池上
```

`txqueue.Queue` 约束的主体是每个交付它的队列模块。`EnqueueTx` 把作业行写在 `tx` 自己的会话上、在 `tx` 的上下文下，随调用方的语句一同提交或回滚：调用方回滚，作业不存在；调用方提交之后，作业才可被认领。`tx` 不在事务中以 `ErrNoTransaction` 拒绝，不出自交付句柄的连接池以 `ErrOtherDatabase` 拒绝，都什么也不写；判据与事件发件箱的 `Outbox.Stage` 相同（见 [outbox](../event/design-event-outbox.md)）。格式校验、`ErrNoHandler`、`ErrNotRunning`、幂等键与入队选项的语义与 `jobs.Queue.Enqueue` 相同，租户取自 `tx` 的上下文。

### 登记单元与名字

| 包 | 模块名 | 交付 | 排他 |
|---|---|---|---|
| `pkg/jobs` | 不登记 | `Queue`、`Handlers`、`Handler`、`Task`、`Job`、`JobID`、`Status`、`Priority`、`Result`、`ProgressFn`、`Schedule`、`EnqueueOption`、`NewEnqueueOptions` 与 `With*` 构造函数、常量与哨兵 | — |
| `pkg/jobs/txqueue` | 不登记 | `Queue`、`ErrNoTransaction`、`ErrOtherDatabase` | — |
| `pkg/jobs/db` | `jobs.db` | `(*jobs.Queue)(nil)`、`(*jobs.Handlers)(nil)`、`(*txqueue.Queue)(nil)` | 三者都排他 |
| `pkg/jobs/scheduler` | `jobs.scheduler` | 不交付功能接口，只 tick 并入队 | — |

模块名照顶层能力：裸名 `jobs`，叶子 `jobs.<名>`，配置与设置的命名空间取同一个取值（对照 `kv`/`kv.redis`、`event`/`event.nats`）。`jobs.db` 同时排他交付提交接口、事务内的提交接口与登记接口，使一个进程里恰好一个队列后端生效；`jobs.scheduler` 不交付任何功能接口，取用 `Queue`（入队）、`Handlers`（`Start` 经 `Registered` 校验声明类型）与 `tenant.Catalog`（按名册逐租户展开）。

### 周期声明与取材域

`Schedule` 是业务模块对外声明周期任务的资源类型；`pkg/jobs/scheduler` 是它的消费点。取材域取**参与集**。判据是：周期声明描述的是**这次运行要做的活**，它的效果依赖声明它的模块真的被驱动：那个模块的 handler 才登记得进去；只被静态级纳入的模块不构造、handler 不存在，它的声明因此不该被 tick。取材域之内，消解落选的模块其声明退出。

对照是 notification 的[类型分类法](../notification/design-notification-preferences.md)，它取**可用集**：类型是**词汇**：偏好写入与投递拿它当校验参照，同一个声明不能在这条命令下合法、在另一条下非法；周期声明是**活**：它必须与这次装配的东西一致，只被静态级纳入、handler 不存在的声明不该被 tick。两者判据的差别即本条裁定与类型分类法裁定之间的实质（[ADR-jobs-schedule](../../../adr/adr-jobs-schedule.md)）。

### 对外接口

- `Queue`、`Handlers`、`Handler`、`Task`、`Job`、`JobID`、`Status` 及其闭集与 `Terminal`、`Priority`、`Result`、`ProgressFn`、`RetryAtError` 与 `RetryAt`、`Schedule`、`EnqueueOption` 与 `NewEnqueueOptions` 及 `With*` 构造函数的字段与方法集，以及本能力的全部哨兵，是对调用方的接口。加方法、改签名或改字段名对实现了接口的队列模块与取用它们的调用方都是不兼容变更。
- `txqueue.Queue` 的方法集、`ErrNoTransaction` 与 `ErrOtherDatabase`，以及“作业行随调用方的事务提交或回滚”这条语义，是接口包 `pkg/jobs/txqueue` 对调用方的接口。
- `Task` 的字段语义：`Type` 对应某个已登记 `Handler` 的 `Type()`，`Payload` 对 `pkg/jobs` 不透明，`IdempotencyKey` 非空时使 `Enqueue` 幂等。`Job` 的字段语义、`Status` 的闭集与 `Terminal` 的判定同属接口。
- **`Schedule` 的结构**：`Key` 全局唯一、`Type` 必须与某个已登记 handler 的 `Type()` 相同、`Interval > 0`；改这些字段使既有声明成为坏声明。
- **宿主可见的接口**：模块名 `jobs.db`、`jobs.scheduler`，配置与设置的命名空间 `jobs.db`、`jobs.scheduler` 及其输入项，表名 `jobs`。改动它们是宿主可见的破坏性变更。
- **`jobs.db` 可被替换**：另一个队列后端实现同一对 `Queue` 与 `Handlers` 接口、各排他交付，调用方的代码不必改变。

### 哨兵错误

| 哨兵 | 定义处 | 含义 |
|---|---|---|
| `ErrJobNotFound` | `pkg/jobs` | `Get` 或 `Cancel` 点名了本租户看不见的作业：未知 id、他人租户的 id 一律不作区分，不泄露存在性 |
| `ErrInvalidTask` | `pkg/jobs` | `Task` 的格式不合法（例如 `Type` 为空） |
| `ErrNoHandler` | `pkg/jobs` | `Enqueue` 遇一个没有已登记 handler 的 `Type`，拒绝且不写行 |
| `ErrNotRunning` | `pkg/jobs` | 队列不在受理期（`Start` 之前 / `Close` 之后） |
| `ErrNoTransaction` | `pkg/jobs/txqueue` | 交给 `txqueue.Queue.EnqueueTx` 的会话不在事务中，什么都不写 |
| `ErrOtherDatabase` | `pkg/jobs/txqueue` | 交给 `txqueue.Queue.EnqueueTx` 的事务不出自交付句柄的连接池，什么都不写 |

调用方以 `errors.Is` 判别，包裹一律用 `%w`。哨兵定义在接口包，消费者用同一个身份判别队列模块答出的错误。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/core` | 登记描述符、交付功能、按功能标识取用 |
| `pkg/config` | `jobs.db` 与 `jobs.scheduler` 声明各自的输入项 |
| `pkg/db` | `jobs.db`：作业表 `jobs` 与它自带的迁移集 |
| `pkg/tenant` | `jobs.db`：作业行的租户作用域与执行前进入；`jobs.scheduler`：每条周期声明经名册逐租户展开 |
| `pkg/event` | `jobs.db`（可选）：终态事件 `jobs.job.succeeded`、`jobs.job.dead_letter`、`jobs.job.cancelled` |
| `pkg/settings` | `jobs.db`（可选）：运行期可调的轮询间隔、认领批量、认领期限与两个退避边界 |
| `pkg/log` | `jobs.db` 与 `jobs.scheduler`（可选）：诊断 |
| GORM | `pkg/jobs/txqueue`：事务会话的类型；`jobs.db`：写行与认领的语句 |

**根包不 import 任何上层功能目录。** 它只依赖标准库，位置与 `pkg/kv`、`pkg/event` 同级，任何要交活的模块都能只依赖 `pkg/jobs` 的提交接口而不背上存储与租户。方向是调用方 import `pkg/jobs` 根包，根包不 import 调用方。**本能力不引入新的第三方依赖**：根包只用标准库，`jobs.db` 经 `pkg/db` 触达存储、经 `pkg/tenant` 取租户作用域，两者都是仓库既有的依赖。`jobs.scheduler` 只经 `Queue` 接口入队，不 import `jobs.db` 的实现。接口包 `pkg/jobs/txqueue` 只依赖根包与 GORM（[REF-gorm](../../../references.md)），在事务里入队的模块才 import 它。

## UML 图

本能力的结构是提交、事务内提交与登记三个接口、一个资源类型与它们的实现之间的关系。图里看不出的约束：`Queue`、`TxQueue`（即 `txqueue.Queue`）与 `Handlers` 由同一个模块 `jobs.db` **排他**交付，`jobs.scheduler` 不交付任何功能接口；`Schedule` 不由任何实现模块定义，它是业务模块放进自己 `Resources` 的声明，消费者是 `jobs.scheduler`；排他性由描述符声明、由消解阶段裁定，不是类型之间的关系。

```mermaid
classDiagram
    class Queue {
        <<interface>>
        +Enqueue(ctx, t, opts) JobID
        +Get(ctx, id) *Job
        +Cancel(ctx, id)
    }
    class TxQueue {
        <<interface>>
        +EnqueueTx(tx, t, opts) JobID
    }
    class Handlers {
        <<interface>>
        +Register(h)
    }
    class Handler {
        <<interface>>
        +Type() string
        +Handle(ctx, job, progress) Result
    }
    class ProgressFn {
        <<function>>
    }
    class EnqueueOption {
        <<function>>
    }
    class JobID
    class Status
    class Priority
    class Task
    class Job
    class Result
    class Schedule
    class dbQueue
    class scheduler
    Queue ..> Task
    Queue ..> Job
    Queue ..> JobID
    Queue ..> EnqueueOption
    TxQueue ..> Task
    TxQueue ..> JobID
    TxQueue ..> EnqueueOption
    Handlers ..> Handler
    Handler ..> Job
    Handler ..> Result
    Handler ..> ProgressFn
    Job ..> JobID
    Job ..> Status
    Job ..> Priority
    Job ..> Result
    dbQueue ..|> Queue
    dbQueue ..|> Handlers
    dbQueue ..|> TxQueue
    scheduler ..> Queue
    scheduler ..> Handlers
    scheduler ..> Schedule
```

一行作业在一个副本上的生命周期。图里看不出的约束：`pending` 在到期之前一直等着被认领（延迟与定时一次都落在这个状态里）；`retrying` 是失败之后、退避到期之前的状态，曾经失败的作业到点重试时也在这里等到 t；未认领的行（`pending` 或 `retrying`）被 `Cancel` 时在一条语句里直接进入 `cancelled`，已认领的行由认领者在执行前观察到取消请求后进入 `cancelled`；认领者进入作业所属租户时该租户已删除，行不交 handler、不退避、不进 `dead_letter`，直接进入 `cancelled`（[ADR-tenant-deletion](../../../adr/adr-tenant-deletion.md)）；`succeeded`、`dead_letter`、`cancelled` 是终态，进入其一向总线发事件、不再被认领；认领之后持有而尚未结清的行在停机时交还，回到可认领的状态：未曾失败的回 `pending`，曾经失败的回 `retrying`；`Handle` 返回 `RetryAt(t)` 的行按到点重试回到可认领的状态，状态的取法与交还相同，到 t 才到期，`Attempts` 不变；认领到期的行不交还，由别的副本在认领时接手，接手不改变它的状态取值。

```mermaid
stateDiagram-v2
    [*] --> pending: Enqueue
    pending --> running: 认领
    pending --> cancelled: Cancel（尚未认领）
    running --> succeeded: Handle 返回 nil
    running --> retrying: Handle 返回错误，Attempts 未超过 MaxRetries
    running --> dead_letter: Handle 返回错误，Attempts 超过 MaxRetries
    running --> cancelled: 观察到 cancel_requested
    running --> cancelled: 该租户已删除
    running --> pending: 停机交还，未曾失败
    running --> retrying: 停机交还，曾经失败
    running --> pending: Handle 返回 RetryAt，未曾失败
    running --> retrying: Handle 返回 RetryAt，曾经失败
    retrying --> running: 退避到期，重新认领
    retrying --> cancelled: Cancel（尚未认领）
    succeeded --> [*]
    dead_letter --> [*]
    cancelled --> [*]
```

## 核心数据结构

下表是能力层面出现的概念与它们的类型。

| 概念 | 类型 | 说明 |
|---|---|---|
| 作业标识 | `JobID` | 应用生成的标识；`Get` 与 `Cancel` 按它寻址 |
| 作业状态 | `Status` | `pending`／`running`／`retrying`／`succeeded`／`dead_letter`／`cancelled` 的闭集，`Terminal` 判定终态 |
| 优先级 | `Priority` | `{0, 5, 10}` 的闭集，认领按它降序 |
| 作业请求 | `Task` | 提交方一次交活：类型、载荷、幂等键；不带租户字段，租户取自 `ctx` |
| 作业视图 | `Job` | 作业的只读视图：标识、状态、优先级、载荷、结果、错误、次数与重试上限、时限、进度、各时刻；不带租户字段 |
| 结果 | `Result` | 执行方交回的字节；本能力只存、只报 |
| 进度回调 | `ProgressFn` | 执行方在 `Handle` 里报告整数百分比与文本 |
| 周期声明 | `Schedule` | 业务模块对外声明的周期任务：键、类型、周期、载荷 |

**作业的持久形态是一张表 `jobs`，属于 `jobs.db`**，一行一个作业；表结构、列与索引见 [jobs.db](design-jobs-db.md)。本能力只把 `Job` 当作视图，它不带租户字段；持行模型、内嵌 `tenant.Model` 并据此落租户列的是 `jobs.db`。`Status` 的持久取值与 `Job.Status` 逐字一致。

**`Status` 的闭集有生命周期含义，不是自由字符串。** `pending`、`running`、`retrying` 是非终态，`succeeded`、`dead_letter`、`cancelled` 是终态；`Terminal` 只对终态为真。**`Priority` 的取值是闭集**：`PriorityLow`、`PriorityNormal`、`PriorityHigh`，认领的排序按它降序。

### 状态一览

作业的状态是封闭集，转换见 UML 图的生命周期。下表说明每个值在能力层面意味着什么；具体由 `jobs.db` 在哪一步写入，见 [jobs.db](design-jobs-db.md)。

| 状态 | 一句话含义 | 当前动作 | 直觉画面 |
|---|---|---|---|
| `pending` | 已入队，或未曾失败的作业要求到点重试，等待到期或被认领 | 队列等着把它交给下一个认领者 | 排在队伍里的号 |
| `running` | 某个副本认领了它并正在执行 | 认领它的副本跑 handler，别的副本在认领到期前不接手 | 正在办理的窗口 |
| `retrying` | 作业曾经失败，等待退避到期，或等到点重试要求的时刻 | 队列到期后重新认领，重试次数用尽则进死信 | 被叫回队尾的号 |
| `succeeded` | 终态，handler 返回成功 | 队列不再认领，结果留在作业行上供查询 | 已归档的凭据 |
| `dead_letter` | 终态，重试次数用尽 | 队列不再认领，行留在表里等运维处置 | 退到死信架上的卷宗 |
| `cancelled` | 终态，取消请求已生效，或作业所属的租户已删除 | 队列不再认领，不再交 handler | 被撕掉的号 |

## 核心算法与流程

**提交一次作业。** 调用方构造 `Task` 并经 `Enqueue` 交来；实现校验格式、从 `ctx` 解析租户、把入队参数落成作业行的各列，写下一行并返回 `JobID`。`IdempotencyKey` 非空时以 `(tenant_id, idempotency_key)` 唯一索引收敛重复提交：重复的 `Enqueue` 返回既有作业的 `JobID`。无租户的上下文以租户的错误拒绝。经 `txqueue.Queue.EnqueueTx` 提交时，同样的一行写在调用方的事务里，读回既有作业也在这个事务里进行；调用方提交之前，这一行对认领不可见。

**认领与执行。** 消费者在自己的协程上按 `poll-interval` 读作业表，用一条语句认领至多 `claim-batch` 行到期的作业，写下认领者与到期时刻，然后逐个执行：先经 `tenant.Catalog.Enter(ctx, id)` 进入作业所属租户，再把作业交给按 `Type` 找出的 `Handler`，在 `Timeout` 之内跑 `Handle`。执行成功进终态 `succeeded` 并记下 `Result`；失败则按退避重排或进 `dead_letter`；`Handle` 返回 `RetryAt(t)` 则按到点重试回到可认领的状态，到 t 再跑；所属租户已删除则不交 handler，直接进终态 `cancelled`（细则见 [jobs.db](design-jobs-db.md)）。

**周期入队。** `jobs.scheduler` 按 `tick` 读全部 `jobs.Schedule` 声明，对每个到期的周期以窗口幂等键入队一条：键是 `sha256(声明键 + 窗口起点的十进制 UnixNano)` 的十六进制（不含租户），作为 `IdempotencyKey`，同一窗口的多次 tick 因此在唯一索引上收敛成一个作业。在册租户在每次 tick 里读一次（`tenant.Catalog.List`），本轮的每条声明与每个窗口共用这一份，逐个 `Enter` 后各入队一条（细则见 [jobs.scheduler](design-jobs-scheduler.md)）。

**终态与发布义务。** 一条作业进入任一终态时向总线发一条事件；发布义务记在作业行自己身上（`terminal_published_at` 为空即补发），因此对 `pkg/event` 是可选依赖：总线缺席时作业照跑、只是不发事件。

### 分布式语义总览

下表是分布式语义的总览，归属列指向承载其细节的模块文档。

| 语义 | 归属 | 概要 |
|---|---|---|
| 提交侧幂等 | [jobs.db](design-jobs-db.md) | `IdempotencyKey` 非空时 `(tenant_id, idempotency_key)` 唯一；重复 `Enqueue` 返回既有 `JobID` |
| 事务内入队 | [jobs.db](design-jobs-db.md) | 作业行写在调用方事务的会话上，随它提交或回滚；提交之前不可被认领 |
| 认领与租约 | [jobs.db](design-jobs-db.md) | 一条语句取至多 `claim-batch` 行到期作业，按优先级降序、`available_at` 升序、跨租户轮转取，写下认领者与到期时刻；行锁裁定并发认领 |
| 至少一次与使用方幂等 | [jobs.db](design-jobs-db.md) | 作业至少执行一次；重复执行不重放结果，由使用方按 `IdempotencyKey` 自行幂等 |
| 崩溃恢复 | [jobs.db](design-jobs-db.md) | 认领到期后由别的副本接手，遗留的 `running` 行照此处置 |
| 多副本周期调度 | [jobs.scheduler](design-jobs-scheduler.md) | 窗口幂等键 `sha256(声明键 + 窗口起点的十进制 UnixNano)` 的十六进制作为 `IdempotencyKey`，同一窗口的多次 tick 收敛成一个作业，不需要选主 |
| 公平性 | [jobs.db](design-jobs-db.md) | 跨租户轮转，一个租户不得饿死其他租户（认领语句的排序里含租户维度） |
| 停机宽限 | [jobs.db](design-jobs-db.md) | `Stop` 不再认领；进行中的作业跑完 `shutdown-grace`；持有的行全部交还；提交照常受理到 `Close` |
| 延迟作业 | [jobs.db](design-jobs-db.md) | `available_at = ScheduledAt`，到期即可被认领 |
| 单次超时与退避 | [jobs.db](design-jobs-db.md) | 每作业 `Timeout`（默认 `DefaultTimeout`）；失败后退避自 `retry-base` 起翻倍至多 `retry-max`；`Attempts` 超过 `MaxRetries` 时进 `dead_letter` |
| 终态发事件 | [jobs.db](design-jobs-db.md) | 进入终态时向总线发事件；发布义务记在作业行自己身上（`terminal_published_at` 为空即补发），对 `pkg/event` 是可选依赖 |
| 租户作用域 | [jobs.db](design-jobs-db.md) | 作业行内嵌 `tenant.Model`；执行时先 `tenant.Catalog.Enter(ctx, id)` 再交 handler |
| 周期声明按租户展开 | [jobs.scheduler](design-jobs-scheduler.md) | 每次 tick 读一次在册租户（`tenant.Catalog.List`），本轮的每条声明与每个窗口共用这一份，逐个 `Enter` 后各入队一条 |
| 周期声明的取材域 | [jobs.scheduler](design-jobs-scheduler.md) | 取参与集；判据见本文“周期声明与取材域” |

## 错误与失败语义

| 情形 | 表现 |
|---|---|
| `Task` 的格式不合法（如 `Type` 为空） | `Enqueue` 以 `ErrInvalidTask` 拒绝，什么都不写 |
| 上下文无租户 | 以租户模块的错误拒绝，与数据库的租户过滤同一条判据 |
| 幂等键已被占用 | 返回既有作业的 `JobID`，不新建、不报错 |
| `Get` 或 `Cancel` 点名本租户看不见的作业 | `ErrJobNotFound`，未知 id、他人租户的 id、已不可见的 id 不作区分，不泄露存在性 |
| `Start` 之前或 `Close` 之后调用队列 | `ErrNotRunning`；`Stop` 之后、`Close` 之前照常受理（[ADR-jobs-accepts-until-close](../../../adr/adr-jobs-accepts-until-close.md)） |
| `Enqueue` 的 `Type` 没有已登记的 handler | 以 `ErrNoHandler` 拒绝，不写行 |
| 交给 `txqueue.Queue.EnqueueTx` 的会话不在事务中 | `ErrNoTransaction`，什么都不写 |
| 交给 `txqueue.Queue.EnqueueTx` 的事务不出自交付句柄的连接池 | `ErrOtherDatabase`，什么都不写 |
| 调用方的事务回滚 | 事务里入队的作业随之不存在，不会被认领 |
| `Handle` 返回错误，`Attempts` 未超过 `MaxRetries` | 作业进 `retrying`，退避到期后重新可被认领 |
| `Handle` 返回错误，`Attempts` 超过 `MaxRetries` | 作业进终态 `dead_letter` |
| 单次执行超过 `Timeout` | 按一次失败处置，进入退避或 `dead_letter` |
| `Handle` 返回 `RetryAt(t)`，执行上下文仍有效 | 到点重试：不计 `Attempts`，到 t 才可认领，状态回 `pending` 或 `retrying`，`Error` 不动，不发事件；执行已超过 `Timeout` 的仍按一次失败处置；认领已被别的副本接手时不写，由接手者结清 |
| 认领它的副本崩溃 | 认领到期后由别的副本接手，至少再执行一次 |

**本能力对执行是至少一次的。** 一次成功执行之后、把结果写回之前副本崩溃，或认领到期被另一个副本接手，都会让一个作业再执行一次；使用方据 `IdempotencyKey` 自行幂等，本能力不重放结果。终态事件的发布同样可能重复，订阅方按事件的标识去重。

## 并发与事务边界

- **提交接口可被多个协程并发调用。** 每次 `Enqueue` 是一行插入，幂等由唯一索引裁定，一个调用不阻塞另一个。
- **事务内入队在调用方的事务里、调用方的连接上写行**，不取别的连接；这一行的锁与可见性随调用方的事务（细则见 [jobs.db](design-jobs-db.md)）。
- **认领由一条语句裁定。** PostgreSQL 上认领对取到的行加锁并跳过另一个认领正锁着的行，SQLite 上一次只有一个写者、认领语句本身即原子；两种方言共用同一条代码路径（细则见 [jobs.db](design-jobs-db.md)）。
- **执行不持有认领语句的事务与连接。** 消费者认领之后在事务之外执行 `Handle`，执行期间占的是自己的协程。
- **执行一个作业前先进入它的租户。** 作业在 `tenant.Catalog.Enter(ctx, id)` 之后的上下文里跑，模型内嵌的 `tenant.Model` 使语句落在该租户作用域内。
- **终态的写与事件的发布分离。** 先写作业行的终态，再由作业行自己的 `terminal_published_at` 记录发布义务；一次发布失败不撤销终态的写。

细则（认领语句、交还与停机、方言差异）落在 [jobs.db](design-jobs-db.md)。

## 扩展点

**新增一种队列后端。** 一个模块实现 `Queue`、`Handlers` 与 `txqueue.Queue` 三个接口并各排他交付，持自己的存储与认领机制，`pkg/jobs/db` 是默认实现。其中 `txqueue.Queue` 只由作业表与业务数据同在交付的库里的后端交付；不交付它的后端被纳入时，取用它的模块在消解阶段因依赖不满足而失败。拒绝的条件是：根包必须保持接口包的身份、不登记模块；同一个功能标识 `(*jobs.Queue)(nil)`、`(*jobs.Handlers)(nil)` 或 `(*txqueue.Queue)(nil)` 上同时纳入多于一个实现时，在消解阶段以排他冲突失败。新后端必须按“交付的功能”里的同一规则结清 `RetryAt`：不计次数，到 t 才可认领，超时优先于它。

**新增一种触发方式。** 触发是入队的另一种来路：一个模块取用 `Queue`，按它自己的规则（cron 表达式、外部事件、命令行动作）入队，`jobs.scheduler` 是周期触发的默认实现。新的触发方式不修改根包，也不修改 `jobs.db`：它只依赖提交接口。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 接口与根包类型（`Queue`、`Handlers`、`Handler`、`Task`、`Job`、`JobID`、`Status`、`Priority`、`Result`、`ProgressFn`、`RetryAtError` 与 `RetryAt`、`Schedule`、`EnqueueOption`、`NewEnqueueOptions` 与 `With*` 构造函数、常量与哨兵） | 已实现 | `pkg/jobs/jobs.go` `Queue`、`Handlers`、`Handler`、`Task`、`Job`、`JobID`、`Status`、`Priority`、`Result`、`ProgressFn`、`EnqueueOption`、`NewEnqueueOptions`、`WithPriority`、`WithDelay`、`WithScheduledAt`、`WithMaxRetries`、`WithTimeout` 及哨兵；`pkg/jobs/retryat.go` `RetryAtError`、`RetryAt`；`pkg/jobs/schedule.go` `Schedule` |
| 事务内入队的接口包 `pkg/jobs/txqueue` 与 `jobs.db` 对它的交付 | 已实现 | `pkg/jobs/txqueue/txqueue.go` `Queue`、`ErrNoTransaction`、`ErrOtherDatabase`；`pkg/jobs/db/txqueue.go` `EnqueueTx`、`judge` |
| 作业队列与登记接口 `jobs.db` | 已实现 | `pkg/jobs/db/jobs.go` `Module`、`ModuleName`、`Register`、`Registered`；`pkg/jobs/db/store.go` `Enqueue`、`Get`、`Cancel`；`pkg/jobs/db/loop.go` `pass`、`claim`、`execute`、`settle`；`pkg/jobs/db/config.go` `schema`、`readSettings`；`pkg/jobs/db/tunables.go` `settingsSchema`、`retryAfter`；`pkg/jobs/db/migrations` |
| 周期调度 `jobs.scheduler` | 已实现 | `pkg/jobs/scheduler/scheduler.go` `Module`、`ModuleName`、`collectSchedules`、`validate`、`tickOnce`、`windowStart`、`windowKey`；`pkg/jobs/scheduler/config.go` `schema`、`readSettings` |
