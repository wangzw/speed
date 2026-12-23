# clock

本模块是模块读时间与等时间的来源：读当前时刻、布置一次性定时器与周期触发、给 context 设按这个时钟到期的期限。它交付真实时钟；宿主在测试里预置一份手动时钟替换它，改用了它的模块就随宿主推进的时间触发。它不拥有第三方库内部的定时，也不拥有后端服务的时钟。读职责清单前应持有的一句话心智模型是：时钟是一项可以预置的功能，模块从注册表取它，取不到就用真实时钟。

## 职责

- **交付时钟功能。** 模块 `clock` 排他地交付 `(*clock.Clock)(nil)`，产物是真实时钟；宿主经 `Supply(实例, clock.ModuleName)` 预置另一实现替换它（[ADR-clock-source](../../adr/adr-clock-source.md)）。
- **给依赖方一个取用入口。** `Of(reg)` 返回注册表里交付的时钟，没有提供者时返回真实时钟。
- **按时钟设 context 期限。** `WithDeadline` 与 `WithTimeout` 返回的 context 在时钟读数到达期限时结束，`Err` 是 `context.DeadlineExceeded`；`WithDeadlineCause` 与 `WithTimeoutCause` 还让 `context.Cause` 报调用方给的原因。
- **给出不带单调读数的 UTC 时刻。** `NowUTC` 供写进存储、绑定为查询参数的时刻使用。
- **提供手动时钟。** 测试支持子包 `pkg/clock/clocktest` 的 `Manual` 只在调用方推进时前进，能报告挂起的定时器个数、各自的到期时刻与其中最早的那个。

### 非职责

- **不驱动第三方库内部的定时。** `net/http` 服务端的读写与空闲超时、遥测 SDK 的周期读取与导出、GORM 与数据库驱动的超时、键值与消息后端客户端的重连与读超时，都按真实时间走，推进手动时钟不影响它们。
- **不驱动后端服务的时钟。** 数据库语句里的 `now()`、键值后端与消息后端的过期判定用的是服务端或副本的时钟（[kv](design-kv.md) 的带过期时间的键的读一节），推进手动时钟不会让一个键提前过期。
- **不推进时间，也不等后台工作。** 手动时钟只在调用方调用 `Advance` 或 `Set` 时前进；等后台工作跑完归 [quiesce](design-quiesce.md)，两者由测试自己组合。
- **不替其他模块改用时钟。** 一个模块的定时是否随时钟走，取决于它自己是否经 `Of` 取用，写在它自己的设计文档里；没有改用的模块按真实时间走。
- **不提供包级的可替换时钟。** 本包没有可替换的包级变量，也没有设值函数；时钟随注册表，同一进程里的两个注册表各用各的（架构不变量 5、9）。

## 外部接口契约

```go
const ModuleName = "clock"

type Clock interface {
    Now() time.Time
    NewTimer(d time.Duration) Timer
    NewTicker(d time.Duration) Ticker
    AfterFunc(d time.Duration, f func()) Timer
}

type Timer interface {
    C() <-chan time.Time
    Stop() bool
    Reset(d time.Duration) bool
}

type Ticker interface {
    C() <-chan time.Time
    Stop()
    Reset(d time.Duration)
}

func Real() Clock
func Of(reg *core.Registry) Clock
func NowUTC(c Clock) time.Time
func WithDeadline(ctx context.Context, c Clock, t time.Time) (context.Context, context.CancelFunc)
func WithTimeout(ctx context.Context, c Clock, d time.Duration) (context.Context, context.CancelFunc)
func WithDeadlineCause(ctx context.Context, c Clock, t time.Time, cause error) (context.Context, context.CancelFunc)
func WithTimeoutCause(ctx context.Context, c Clock, d time.Duration, cause error) (context.Context, context.CancelFunc)
func Module() core.Module
```

**方法的语义与标准库 `time` 的同名函数相同。** `NewTimer`、`NewTicker`、`AfterFunc` 对应 `time.NewTimer`、`time.NewTicker`、`time.AfterFunc`，`Timer` 与 `Ticker` 的方法对应 `time.Timer` 与 `time.Ticker` 的同名方法：`Stop` 与 `Reset` 返回之后，调用之前到期的值不会再从通道收到；`NewTicker` 与 `Ticker.Reset` 收到不大于零的间隔即 panic；`AfterFunc` 返回的 `Timer` 的 `C` 为 `nil`，`f` 在自己的协程里运行。`Real` 的 `Now` 就是 `time.Now`，带单调读数。

**`Of` 是依赖方取用时钟的唯一入口。** 依赖方在 `Requires` 中以 `Optional` 声明 `(*clock.Clock)(nil)`，在 `New` 或之后的阶段调用 `Of`：提供者在参与集里时，可选依赖把本模块排在依赖方之前构造（见 [core](design-core.md)）。没有提供者（`core.ErrMissingProvider`）时 `Of` 返回 `Real()`；`Prepare` 阶段不调用 `Of`：那时还没有模块构造，注册表里只有宿主预置的实例，得到的时钟取决于装配，预置了时钟时是预置的那一个，否则是真实时钟。`Of` 从不返回 `nil`。

**`NowUTC`、`WithDeadline`、`WithTimeout`、`WithDeadlineCause`、`WithTimeoutCause` 把 `nil` 时钟当作 `Real()`。** 一个持有时钟字段的结构体零值因而按真实时间工作。

**`NowUTC(c)` 是 `c.Now()` 换算到 UTC 的结果，不带单调读数。** 它用于写进存储、与已存储时刻比较的时刻；度量经过的时长、判断内存里一段寿命是否到头，用 `c.Now()` 本身。

**`WithDeadline(ctx, c, t)` 返回的 context 在以下三者中最先发生的那一刻结束**：时钟 `c` 的读数到达 `t`，`Err` 与 `context.Cause` 都是 `context.DeadlineExceeded`；父 context 结束，`Err` 与父 context 的相同；返回的取消函数被调用，`Err` 是 `context.Canceled`。`c` 是 `Real()` 时，`Deadline` 返回 `t` 与父 context 期限中较早的那个；`c` 不是 `Real()` 时，`Deadline` 只报父 context 的期限，时钟上的期限只经 `Done` 生效：读 `Deadline` 的代码（网络拨号、数据库驱动、`context.WithTimeout` 派生的子期限）按真实时间理解它，手动时钟上的时刻交给它们就会被当成真实时刻。调用时 `t` 不晚于 `c.Now()`，返回的 context 已经以 `context.DeadlineExceeded` 结束。取消函数停掉为期限布置的定时器，调用方必须调用它，与 `context.WithDeadline` 相同。`c` 是 `Real()` 时，结果与 `context.WithDeadline(ctx, t)` 的行为一致。`WithTimeout(ctx, c, d)` 等于 `WithDeadline(ctx, c, c.Now().Add(d))`。

**调用期间推进时钟不会让期限推迟。** `c` 不是 `Real()` 时，`WithDeadline` 布置定时器之后再读一次 `c.Now()`，读数已不早于 `t` 就当场以 `context.DeadlineExceeded` 结束，读数变了就按新读数重新布置，直到相邻两次读数相同；重新布置最多 8 次，次数用完后不再重新布置，定时器保留最后一次布置的到期时刻，结束时刻可能比 `t` 晚，晚出的量不超过最后两次读数之间的变化；调用期间读数到达过 `t` 的，返回时 context 已经结束。这一保证要求调用期间读数只往前走，与调用并发地把读数往回调不在保证之内。每读一次都会变的时钟，例如按单调机器时间走却不是 `Real()` 的实现，可能让派生的 context 这样晚结束，但 `WithDeadline` 不会一直重新布置下去。等时钟到达某个绝对时刻 `t`，就等 `WithDeadline(ctx, c, t)` 返回的 context 的 `Done` 关闭，用完调用它的取消函数：`Clock` 只按时长布置定时器，调用方先读 `Now` 再按差值布置，会碰上同样的推迟。

**`WithDeadlineCause` 与 `WithTimeoutCause` 只在原因上与 `WithDeadline`、`WithTimeout` 不同。** 时钟读数到达 `t` 时，包括调用时 `t` 已不晚于 `c.Now()` 与调用期间读数到达 `t` 的情形，`Err` 是 `context.DeadlineExceeded`，`context.Cause` 是调用方给的 `cause`；`cause` 为 `nil` 时原因是 `context.DeadlineExceeded`，`WithDeadline(ctx, c, t)` 因而就是 `WithDeadlineCause(ctx, c, t, nil)`。父 context 先结束或取消函数先调用时，`Err` 与原因都与 `WithDeadline` 的相同。`c` 是 `Real()` 时，结果与 `context.WithDeadlineCause(ctx, t, cause)` 的行为一致。`WithTimeoutCause(ctx, c, d, cause)` 等于 `WithDeadlineCause(ctx, c, c.Now().Add(d), cause)`。

**模块描述符。** 本包在 `init` 中向进程级注册表登记 `Module()`：名字 `ModuleName`，`Provides` 为排他的 `(*clock.Clock)(nil)`，没有配置项，没有 `Requires`，`New` 返回 `Real()`。

测试支持子包 `pkg/clock/clocktest`：

```go
func New(start time.Time) *Manual

func (m *Manual) Now() time.Time
func (m *Manual) NewTimer(d time.Duration) clock.Timer
func (m *Manual) NewTicker(d time.Duration) clock.Ticker
func (m *Manual) AfterFunc(d time.Duration, f func()) clock.Timer
func (m *Manual) Advance(d time.Duration)
func (m *Manual) Set(t time.Time)
func (m *Manual) Waiters() int
func (m *Manual) NextDeadline() (time.Time, bool)
func (m *Manual) Deadlines() []time.Time
```

`*Manual` 实现 `clock.Clock`。`Waiters` 是已布置且尚未触发、尚未停止的定时器、`AfterFunc` 与周期触发的个数；`NextDeadline` 是它们之中最早的到期时刻，没有时返回 `false`。`Deadlines` 列出它们各自的到期时刻，一个占一项，按触发的先后排列：到期时刻从早到晚，相同的按布置的先后；周期触发列的是它的下一个周期点。它的长度等于 `Waiters()`，不为空时第一项就是 `NextDeadline()`；返回的是副本，调用方改它不影响时钟。触发的规则见核心算法与流程。

本模块处于早期阶段，接口不做稳定性承诺（[ADR-no-stability-promise](../../adr/adr-no-stability-promise.md)）：`Clock`、`Timer`、`Ticker` 是接口，给它们加一个方法会让宿主自己的实现不再满足它们。

## 依赖

`pkg/clock` 只 import 标准库与 `pkg/core`：登记模块与 `Of` 的取用要用 `core`。`pkg/core` 不 import 本模块（架构不变量 2）。

`pkg/clock/clocktest` 只 import 标准库与 `pkg/clock`。`pkg` 的非测试代码不 import 它，由本模块的依赖检查守住。

## 核心算法与流程

### 走查

手动时钟从 `T0` 开始，一个模块在 `Start` 里布置了 30 秒的周期触发，测试又用 `WithTimeout(ctx, m, 5*time.Second)` 设了一个期限：

1. 两者布置之后，`Waiters()` 为 2，`NextDeadline()` 为 `T0+5s`，`Deadlines()` 为 `[T0+5s, T0+30s]`。
2. `Advance(5*time.Second)`：读数变为 `T0+5s`，为期限布置的定时器触发；context 随后在另一个协程里结束，可能晚于 `Advance` 返回，测试因此等 `Done()` 关闭，之后 `Err()` 是 `context.DeadlineExceeded`；`Waiters()` 为 1，`NextDeadline()` 为 `T0+30s`，`Deadlines()` 为 `[T0+30s]`。
3. `Advance(70*time.Second)`：读数变为 `T0+75s`，周期触发越过了 `T0+30s` 与 `T0+60s` 两个周期点，通道里放入一个值 `T0+60s`；下一个周期点是 `T0+90s`，`NextDeadline()` 为 `T0+90s`，`Deadlines()` 为 `[T0+90s]`。

### 手动时钟的触发

- **只有 `Advance` 与 `Set` 让读数变化。** `Advance(d)` 等于 `Set(m.Now().Add(d))`。读数先变到新值，再按到期时刻从早到晚触发此前已布置、到期时刻不晚于新读数的定时器，到期时刻相同的按布置的先后。读数往回调时什么也不触发，各定时器的到期时刻保持为绝对时刻。
- **一次性定时器**到期时往自己的通道放入它的到期时刻，随即不再挂起。通道容量为一，放入不阻塞。`Stop` 与 `Reset` 丢弃已放入而尚未取走的值，丢弃了这样的值时返回 `true`，与 `time.Timer` 相同。
- **`AfterFunc`** 到期时在一个新协程里运行 `f`，`Advance` 与 `Set` 不等 `f` 返回。
- **周期触发**在一次 `Advance` 或 `Set` 里至多放入一个值，值是不晚于新读数的最后一个周期点；通道里还有未取走的值时这次的值丢弃，与 `time.Ticker` 一样。下一个到期时刻是新读数之后的第一个周期点。
- **间隔不大于零的一次性定时器与 `AfterFunc` 在布置时立即触发**，到期时刻就是布置时的读数。

`Advance` 与 `Set` 从不阻塞在读取方或 `f` 上，因而可以在任何协程里调用，也可以在 `f` 里调用。

## 错误与失败语义

- `Of` 遇到 `core.ErrMissingProvider` 之外的错误即 panic，文本带上那个错误。宿主另登记了交付 `clock.Clock` 的模块时，排他消解先处置（见 [core](design-core.md)）：那个模块显式启用而本模块没有预置实例时，本模块让位，`Of` 返回那个模块的实例，不报错；两者在消解之后都仍启用时，启动以 `core.ErrExclusiveViolated` 失败。`Of` 因而只在本模块不在参与集或已经让位、又有不止一个不排他的提供者启用时遇到 `core.ErrAmbiguousProvider`，这是装配缺陷；返回真实时钟会让预置的手动时钟悄悄失效。
- `NewTicker` 与 `Ticker.Reset` 收到不大于零的间隔即 panic，真实时钟与手动时钟一样。

## 并发与事务边界

`Real()` 返回的时钟没有状态。`*Manual` 与它交出的定时器的全部方法可以从任意协程同时调用；触发时往通道放值不阻塞，`f` 在自己的协程里运行，因此 `Manual` 内部不会因为读取方或 `f` 卡住。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 时钟功能与真实时钟 | 已实现 | `pkg/clock/clock.go` `Clock`、`Timer`、`Ticker`、`Real` |
| 模块登记与取用入口 | 已实现 | `pkg/clock/module.go` `Module`、`Of` |
| 按时钟设 context 期限 | 已实现 | `pkg/clock/context.go` `WithDeadline`、`WithTimeout`、`WithDeadlineCause`、`WithTimeoutCause` |
| 不带单调读数的 UTC 时刻 | 已实现 | `pkg/clock/clock.go` `NowUTC` |
| 手动时钟 | 已实现 | `pkg/clock/clocktest/manual.go` `Manual`、`New` |
