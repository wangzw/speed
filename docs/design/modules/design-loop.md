# loop

本包是模块在进程内跑每副本后台工作的共享原语：按间隔或唤醒反复调用一个运行函数，同一时刻至多一次运行，出错退避，接住运行中的 panic，在模块的 `Stop` 里有界地停下，并报告此刻是否[静止](design-quiesce.md)。它不登记[模块](../../glossary.md)，不交付功能，也不让效果跨副本收敛（[ADR-background-loop](../../adr/adr-background-loop.md)）。读职责清单前应持有的一句话心智模型是：循环是模块持有的一个对象，模块在自己的 `Start` 里启动它、在自己的 `Stop` 里停下它，原语只管两次运行之间的事。同包的变化序号 `Sequence` 是另一个进程内原语：有变化就递增，等待者阻塞到它超过自己上次看到的值。

## 职责

- **按时机调用运行函数。** 循环在启动时（可选）、每个间隔、每次唤醒与出错后的重试时刻调用模块给的运行函数，同一时刻至多一次运行。
- **合并唤醒。** `Wake` 不阻塞；一次运行进行中或尚未开始时到达的多次唤醒合并成一次运行。
- **出错退避。** 一次运行返回错误或 panic 时，按指数增长、有上限的延迟重试；成功一次即回到正常间隔。
- **隔离 panic。** 运行中的 panic 被接住，带堆栈记一条错误，按一次失败处理，循环继续。
- **有界停止。** `Stop` 不再排新的运行，取消正在进行的那次运行的上下文并等它返回，等待以调用方的 `ctx` 为界。
- **报告静止。** `*loop.Loop` 实现 `quiesce.Quiescer`。
- **广播变化序号。** `Sequence` 每次 `Bump` 加一，释放此刻等在它上面的全部等待者；等待者凭上次看到的值等下一次变化，不漏掉其间的递增。

### 非职责

- **不跨副本收敛。** 每个副本各跑各的；必须全平台只做一次的活归作业能力（[ADR-jobs-scope](../../adr/adr-jobs-scope.md)）。
- **不登记模块，不进生命周期。** 本包不认识注册表；何时 `Start`、何时 `Stop` 由持有循环的模块在自己的生命周期回调里决定。用循环的模块要报告静止时，自己在 `Provides` 中声明 `(*quiesce.Quiescer)(nil)`，实例的 `Quiescent` 转问它的循环。
- **不读配置。** 间隔与退避由模块从自己的配置算出后放进 `Options`；间隔不大于零时还起不起循环，也由模块决定。
- **不限制一次运行的时长。** 运行函数自己设期限。
- **不改动既有循环。** speed 自己的各个清扫与刷新是否改用本包，写在各模块的设计文档里。
- **变化序号不跨进程。** 别的进程和副本看不到它；要让它们看到的变化经[事件总线](event/design-event.md)或[变化日志](changelog/design-changelog.md)送达。

## 外部接口契约

```go
type Options struct {
    Name       string
    Interval   time.Duration
    RunAtStart bool
    MinBackoff time.Duration
    MaxBackoff time.Duration
    Clock      clock.Clock
}

func New(run func(ctx context.Context) error, opts Options) *Loop

func (l *Loop) Start(ctx context.Context)
func (l *Loop) Wake()
func (l *Loop) Stop(ctx context.Context) error
func (l *Loop) Quiescent() bool
```

- `New` 只构造，不起协程。`run` 为 nil 或 `Name` 为空时 panic。`Clock` 为 nil 时用 `clock.Real()`；模块传入 `clock.Of(reg)`，宿主预置的手动时钟就驱动这个循环。
- `Start` 起循环的协程后立即返回，不等任何一次运行。运行函数收到的上下文带着 `Start` 收到的上下文里的值，logger 在内，但不随它的取消而结束，只有 `Stop` 取消它：宿主一开始停机，驱动的上下文就被取消，早于任何模块的 `Stop`。同一个循环第二次调用 `Start` 会 panic，中间调用过 `Stop` 也一样；只有在任何一次 `Start` 之前调用的 `Stop`，才让之后的 `Start` 不起作用。
- `Wake` 不阻塞，任何协程都可以调用，运行函数自己也可以。`Start` 之前与 `Stop` 之后调用不起作用。
- `Stop` 可以重复调用，也可以在 `Start` 之前调用。循环的协程已经退出时返回 `nil`；`ctx` 先结束时返回包裹 `ctx.Err()` 的错误，文本点名循环，这时协程仍在跑，再调用 `Stop` 会接着等它。
- `Quiescent` 在任何时刻都可以从任意协程调用，只读状态，不等运行。
- 失败与 panic 的记录写进 `Start` 收到的上下文里的 logger（`log.FromContext`）。模块以 `log.ContextFor` 取得带自己 logger 的上下文再交给 `Start`，否则记录落到缺省 logger。

本包处于早期阶段，接口不做稳定性承诺（[ADR-no-stability-promise](../../adr/adr-no-stability-promise.md)）。

### 变化序号

```go
type Sequence struct{ /* 未导出字段 */ }
func (s *Sequence) Bump()
func (s *Sequence) Current() uint64
func (s *Sequence) Wait(ctx context.Context, seen uint64) (uint64, error)
```

`Sequence` 用于进程内等待变化，例如把变化推送到 SSE 与 MCP 连接上的等待者。写方每有一次变化就调用 `Bump`；等待者先以 `Current` 取值，读出此刻的数据，再以这个值调用 `Wait`，返回后用新值重复这一步。写方要在变化对读方可见之后才调用 `Bump`，例如在写入的事务提交之后，否则醒来的等待者可能读不到这次变化。

保证如下：

- 零值可用，从 0 开始，各方法可以并发调用；序号只增不减，每次 `Bump` 加一，`Bump` 不等被释放的等待者。
- 一次 `Bump` 释放此刻阻塞在 `Wait` 里、`seen` 小于新值的全部等待者。
- `Wait` 先看当前值：序号已经大于 `seen` 时立即返回它，`ctx` 已结束也一样。`Current` 或上一次 `Wait` 返回之后、下一次 `Wait` 开始之前的 `Bump` 因此不会丢。
- 只有 `ctx` 结束时序号仍未超过 `seen`，`Wait` 才返回 0 与 `ctx.Err()`。

不保证的事：

- 不持久，不跨进程。进程重启后从 0 重新计数，重启前的值不能拿来比较；别的进程看不到它，见非职责。
- 不逐次通知。序号只说明变了几次，不带变化的内容；两次 `Wait` 之间的多次 `Bump` 合成一次返回，等待者自己去读数据。
- 不处理溢出。`uint64` 在一个进程的寿命内加不到上限。

## 依赖

`pkg/loop` 的非测试代码只 import 标准库、`pkg/clock`、`pkg/log` 与 `pkg/quiesce`，由本包的依赖检查守住。方向是用循环或变化序号的模块指向它；`pkg/core` 不 import 它（架构不变量 2）。

## 核心算法与流程

### 走查

一个清扫循环的 `Interval` 为 1 分钟，`RunAtStart` 为假，`MinBackoff` 为 5 秒，`MaxBackoff` 为 40 秒，时钟是 [clock](design-clock.md) 的手动时钟，`Start` 时的读数记作 T：

1. `Start` 之后没有运行，下一次到期是 T+1m，`Quiescent` 为真。
2. 时钟推进到 T+1m，运行开始，`Quiescent` 为假。这次运行成功，下一次到期是 T+2m，从这次运行开始的时刻算。
3. T+1m30s 到达两次 `Wake`，合并成一次运行，立即开始；下一次到期改为 T+2m30s。
4. 这次运行返回错误：记一条失败日志，连续失败数为 1，下一次运行在返回时刻加 5 秒。之后每再失败一次，等待依次是 10 秒、20 秒、40 秒，再往后一直是 40 秒。
5. 某次重试成功：连续失败数归零，下一次到期是这次运行开始的时刻加 1 分钟。
6. 模块的 `Stop` 调用 `Stop(ctx)`：不再排新的运行；有运行在进行就取消它的上下文并等它返回；协程退出后返回 `nil`，`Quiescent` 为真。

### 调度规则

- 运行都在循环自己的协程上依次进行，同一时刻至多一次。
- 每次运行开始时，不论它由什么触发，下一次按间隔的到期都改为这次开始的时刻加 `Interval`。运行结束时这个时刻已经过去，下一次运行立即开始，只补这一次，不补跨过的其余间隔。`Interval` 不大于零时没有按间隔的到期，循环只在启动（`RunAtStart`）、唤醒与重试时运行。
- 唤醒在一次运行进行中到达时，这次运行结束后立即再运行一次，多次唤醒只算一次。唤醒不受退避约束。
- 一次运行失败（返回错误或 panic）后，连续失败数加一。`MinBackoff` 与 `MaxBackoff` 都大于零时，下一次运行改在返回时刻之后 `min(MinBackoff·2^(n−1), MaxBackoff)`，n 为连续失败数，在这次重试之前不看按间隔的到期；`MinBackoff` 大于 `MaxBackoff` 时取 `MaxBackoff`。两者有一个不大于零时不退避，失败之后照常等下一个间隔或唤醒。成功的一次运行把连续失败数归零，回到按间隔的到期。
- `Stop` 取消运行的上下文之后，运行返回的错误不算失败：不记日志，不退避。

### 静止

`Quiescent` 为真，当且仅当没有正在进行的运行，没有尚未消化的唤醒，并且下一次到期（按间隔或重试）不存在或晚于时钟当前的读数。`Start` 之前与协程退出之后为真；`RunAtStart` 的那一次运行开始之前为假；时钟已经到了到期时刻而运行还没开始时为假。只等一个未到期的时刻算静止，与 [quiesce](design-quiesce.md) 的定义一致。

## 错误与失败语义

- 失败的运行记一条 Warn，消息 `loop: a run failed`，属性 `loop`（取 `Name`）、`error`、`failures`（连续失败数），安排了重试时另有 `retry_in`。
- panic 的运行记一条 Error，消息 `loop: a run panicked`，属性 `loop`、`panic`、`stack`、`failures`，安排了重试时另有 `retry_in`。`Stop` 之后发生的 panic 照样记录，不再安排重试。
- 要用自己的措辞记录失败的运行函数，自己写日志，然后返回 `nil`。
- `Stop` 等待超时返回的错误包裹 `ctx.Err()`，`errors.Is(err, context.DeadlineExceeded)` 一类的判断成立。本包不定义哨兵错误。
- `Sequence.Wait` 原样返回 `ctx.Err()`，不包裹。
- 运行函数调用 `runtime.Goexit` 不受支持：循环的协程随之结束，循环按已停止处理。
- `New` 的参数错误与第二次 `Start` 以 panic 报出，它们是编程错误。

## 并发与事务边界

`Wake`、`Stop` 与 `Quiescent` 可以与运行并发调用。循环的状态由一把互斥锁保护，锁不跨运行函数的调用持有，也不跨日志的写出；`Wake` 与 `Quiescent` 从不等待运行。运行函数里调用本循环的 `Stop` 只会等到传给 `Stop` 的 `ctx` 结束，因为它等的正是这次运行。

`Sequence` 的 `Wait` 在它自己的锁下读值并取出当前的等待通道，在锁外等通道关闭；`Bump` 在同一把锁下加一并关闭这个通道。读值与开始等待之间发生的 `Bump` 关闭的正是等待者手里的通道，唤醒因此不会丢。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 后台循环原语 | 已实现 | `pkg/loop/loop.go` `Loop`、`New`、`Options` |
| 静止报告 | 已实现 | `pkg/loop/loop.go` `Loop.Quiescent` |
| 变化序号 | 已实现 | `pkg/loop/sequence.go` `Sequence` |
