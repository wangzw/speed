# 变更日志

changelog 是[变更日志](../../../glossary.md)：一个模块在自己的数据库事务里向一个具名的日志流追加事实，其他模块按日志位置、按提交顺序读出它们，并能把读到哪里与自己的写入放在同一个事务里提交。它位于[数据库功能](../design-db.md)之上，与[事件总线](../event/design-event.md)、[事务发件箱](../event/design-event-outbox.md)并列，不经过二者。接口包 `pkg/changelog` 不登记模块；实现子包 `pkg/changelog/db` 登记模块 `changelog.db`，排他交付本功能。它拥有日志流声明的收集与检查、条目的追加与读取、读者位置的认领与提交、按保留期的清理与提交之后的唤醒；它不开事务，不跨流排序，不跨库追加，不解释条目的内容，也不认识租户模块。读职责清单前应持有的一句话心智模型是：每个日志流是一张只追加的表，日志位置的先后就是提交的先后，读者把自己的读者位置当作自己数据的一部分提交。

## 职责

本模块交付**变更日志**：写入方在写入事实的那个事务里追加一条记录，事务提交，条目随之可见；事务回滚，条目随之消失。读者按日志位置读取提交了的条目，读到日志位置 n 之后，不会再出现日志位置不大于 n 的条目（[ADR-changelog-scope](../../../adr/adr-changelog-scope.md)）。

**日志流由写入方以资源声明。** 写入方在描述符的 `Resources` 里声明 `changelog.Stream`，给出流名与保留期；`changelog.db` 在 `New` 里收集声明，声明不成形或流名重复时启动失败（见[日志流的收集与检查](#日志流的收集与检查)）。没有声明的流既不能追加，也不能读取。

**日志位置按提交顺序可见。** PostgreSQL 上，同一个流的追加在调用方的事务里持有该流计数行的锁直到事务结束，追加者因此依次排队；SQLite 只有一个写者（[ADR-changelog-commit-order](../../../adr/adr-changelog-commit-order.md)）。

**读者位置与读者的写入同成同败。** 读者在自己的事务里认领读者位置、读出条目、写下自己的结果、提交新的读者位置；事务提交，结果与位置一起落下，回滚则都不落下。认领锁住那个读者的行，多个副本不会同时处理同一个读者，读者因此按提交顺序、实际上只处理每个条目一次。

**保留期与保留下限。** 对保留期大于零的流，`changelog.db` 定期删除早于保留期的条目，只删流最前面的一段；保留下限是流里仍保留的最低日志位置。读者的位置小于保留下限减一、它要读的条目已被删去时，读取返回 `ErrBeforeFloor` 并给出保留下限，由读者决定如何补齐。

**提交之后的唤醒。** `Changed` 交出一个在某次追加所在的事务提交之后关闭的通道。它只是提示：信号丢失只会推迟读者，不会丢失条目。

**流的起点可以设在已有的编号之后。** 宿主把一份自己编号的日志迁到一个流上时，趁这个流从未追加过、也没有设过起点，把它的起点设为已有的最大编号 M：此后 `Latest` 是 M，保留下限是 M 加一，下一次追加得到 M 加一，与追加过 M 条、随后由保留清理全部删去的流相同。新条目接着已有的编号，不与读者手里的编号重合（[ADR-changelog-stream-start](../../../adr/adr-changelog-stream-start.md)）。

### 非职责

- **不跨流排序。** 日志位置只在一个流内比较，两个流的条目之间没有先后。需要一个总的先后的事实放进同一个流。
- **不跨库追加。** 条目只写在数据库功能交付的那个库里，别的连接池上的会话一律拒绝。
- **不开事务。** 事务由调用方用 GORM（[REF-gorm](../../../references.md)）的 API 开启，本模块在调用方交来的会话上执行语句。
- **不解释条目。** `Kind`、`Key` 与 `Data` 的含义是写入方与读者之间的约定，本模块只要求 `Data` 是一个 JSON 对象。按 `Key` 的读取只逐字节比较是否相等，同样不解释它。
- **不按租户过滤，不认识租户模块。** `Tenant` 是一列字符串，没有租户模型的写入方留空；按它分流归读者。按 `Key` 过滤不是按租户过滤：要按租户分流的读者，或者与写入方约定把租户写进 `Key`，或者在返回的条目上看 `Tenant`。
- **不经总线，不发布事件。** 追加不在总线上产生事件；要让总线的订阅方也得知的写入方，另行发布，或经事务发件箱暂存。
- **不替不用读者位置的读者去重。** 只用 `Read`、自己保存位置的读者，位置与结果不在同一个事务里提交时，重读到的条目由它自己处理。

## 术语表

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 日志流 | stream | changelog | 一个具名的、只追加的条目序列，由写入方以资源 `changelog.Stream` 声明；日志位置、保留期、保留下限与唤醒都按日志流计。 |
| 日志位置 | position | changelog | 条目在它的日志流里的序号：正整数，在流内严格递增，按提交顺序可见。它与[事件位置](../../../glossary.md)不是一回事：事件位置是提供 MCP 事件的模块给出的字符串。 |
| 保留下限 | floor | changelog | 一个日志流里仍保留的最低日志位置；条目全被删去时是 `Latest` 加一，从未追加过、也没有设过起点时是 1。日志位置从它到 `Latest` 的条目都还在。 |
| 起点 | start | changelog | 宿主为一个从未追加过、也没有设过起点的日志流设定的位置，条目从它之后编号：起点设为 M 之后，`Latest` 是 M，保留下限是 M 加一，下一次追加得到 M 加一。 |
| 读者位置 | consumer position | changelog | 一个具名读者在一个日志流上已经处理到的日志位置，存在本模块的表里，由读者在自己的事务里认领与提交。 |

## 外部接口契约

### 登记单元与名字

| 登记单元 | 模块名 | 交付 | 构造期依赖 |
|---|---|---|---|
| 接口包 `pkg/changelog` | 不登记 | 功能接口、日志流的声明类型、数据类型与哨兵错误 | — |
| 实现子包 `pkg/changelog/db` | `changelog.db` | 排他地交付 `Log`、`Positions`、`Starter`、`KeyReader` 与 `PositionReader`，都是同一个实例 | `(*db.Database)(nil)`，`(*log.Logger)(nil)` 可选 |

`changelog.db` 的配置命名空间取模块名，有两个输入项：`changelog.db.poll-interval` 是唤醒的轮询间隔，默认 1 秒；`changelog.db.retire-every` 是保留清理的间隔，默认 1 小时。两项都必须为正，否则启动失败并点名该项。

### 交付的功能

```go
// 功能标识为 (*changelog.Log)(nil)。
type Log interface {
    Append(tx *gorm.DB, stream string, r Record) (int64, error)
    Read(tx *gorm.DB, stream string, after int64, limit int) (Page, error)
    Latest(tx *gorm.DB, stream string) (int64, error)
    Changed(stream string) <-chan struct{}
}

// 功能标识为 (*changelog.Positions)(nil)。
type Positions interface {
    Claim(tx *gorm.DB, consumer, stream string) (int64, error)
    Commit(tx *gorm.DB, consumer, stream string, pos int64) error
}

// 功能标识为 (*changelog.Starter)(nil)。
type Starter interface {
    StartAfter(tx *gorm.DB, stream string, after int64) error
}

// 功能标识为 (*changelog.KeyReader)(nil)。
type KeyReader interface {
    ReadByKey(tx *gorm.DB, stream, key string, after int64, limit int) (Page, error)
    NewestByKey(tx *gorm.DB, stream, key string, limit int) ([]Entry, error)
}

// 功能标识为 (*changelog.PositionReader)(nil)。
type PositionReader interface {
    Position(tx *gorm.DB, consumer, stream string) (int64, error)
}

var ErrNoTransaction error // 会话为 nil，或要求事务的方法拿到的会话不在事务中
var ErrOtherDatabase error // 会话不在交付的连接池上
var ErrUnknownStream error // 日志流不在本次运行收集到的声明里
var ErrBeforeFloor   error // after 小于保留下限减一，其后有条目已被删去
var ErrStarted       error // 设起点时流已追加过或设过起点，且 Latest 不等于 after
```

取用写作 `core.Resolve[changelog.Log](reg)`、`core.Resolve[changelog.Positions](reg)`、`core.Resolve[changelog.Starter](reg)`、`core.Resolve[changelog.KeyReader](reg)` 与 `core.Resolve[changelog.PositionReader](reg)`，依赖声明写作 `core.Requirement{Token: (*changelog.Log)(nil)}`、`core.Requirement{Token: (*changelog.Positions)(nil)}`、`core.Requirement{Token: (*changelog.Starter)(nil)}`、`core.Requirement{Token: (*changelog.KeyReader)(nil)}` 与 `core.Requirement{Token: (*changelog.PositionReader)(nil)}`。只按键读取的模块只声明 `KeyReader`，只查看读者位置的模块只声明 `PositionReader`，都不必同时声明 `Log` 或 `Positions`。

**会话的判断与事务发件箱相同。** 是否在事务中，按 GORM 自己的判断；是不是交付的库，按会话出自的连接池判断，而不是按它连到哪个库（见 [outbox](../event/design-event-outbox.md) 的交付的功能）。

| 交给的会话 | `Append`、`StartAfter`、`Claim`、`Commit` | `Read`、`Latest`、`ReadByKey`、`NewestByKey`、`Position` |
|---|---|---|
| 交付句柄上的一个事务，只读的事务也算 | 在这个事务里执行 | 在这个事务里执行 |
| 交付句柄本身，或由它派生、不在事务中的会话 | `ErrNoTransaction`，什么都不写 | 在这个会话上执行 |
| `nil` | `ErrNoTransaction` | `ErrNoTransaction` |
| `Open` 自建的连接、宿主自建的句柄、别的装配的句柄上的会话 | `ErrOtherDatabase`，什么都不写 | `ErrOtherDatabase` |

**`Append` 在 `tx` 所在的事务里向 `stream` 追加 `r`，返回它的日志位置。** 条目在事务提交时对别的会话可见，回滚时消失；回滚的追加占过的日志位置可以由下一次追加取用。`r.Data` 为 nil 时记作空对象 `{}`，不是 JSON 对象时返回错误、什么都不写。`r.Key` 至多 1024 字节，更长时返回不包装哨兵的错误、什么都不写，两种引擎一致；上限的依据见 [changelog.db](design-changelog-db.md) 的核心数据结构。条目的 `At` 取数据库的时钟，以 UTC 表示。PostgreSQL 上追加持有该流计数行的锁直到事务结束，同一个流的其他追加者等到这个事务结束才取到下一个日志位置。

**`Read` 返回 `stream` 里日志位置大于 `after` 的条目，从旧到新，至多 `limit` 条。** `limit` 小于 1 时返回错误，大于 1000 时按 1000 取；`after` 小于 0 时按 0 处理，空页的 `Next` 也就是 0。返回的 `Page`：

| 字段 | 含义 |
|---|---|
| `Entries` | 读出的条目，按日志位置升序 |
| `Next` | 下一次读取的 `after`：最后一条的日志位置，没有条目时等于 `after` |
| `More` | 读取所在的事务看得见 `Next` 之后还有条目，读者应当立即再读，不等 `Changed` |
| `Floor` | 这个流当前的保留下限，每一次应答都给出，出错的那一种也不例外 |

`after` 小于 `Floor - 1` 时，至少有一个日志位置大于 `after` 的条目已被删去：`Read` 返回包装 `ErrBeforeFloor` 的错误，同时返回只填了 `Floor` 的 `Page`，不返回条目；读者从 `Floor - 1` 起读剩下的部分，或按自己的规矩重建。`after` 等于 `Floor - 1` 时照常读取。`Read` 读到的是 `tx` 看得见的条目：在读者自己的事务里，它也看得见这个事务自己追加的条目。

**`ReadByKey` 返回 `stream` 里 `Key` 等于 `key`、日志位置大于 `after` 的条目，从旧到新，至多 `limit` 条。** `key` 与 `Key` 逐字节比较；空串 `key` 匹配 `Key` 为空的条目，不表示不过滤，不过滤的读取用 `Read`。`key` 含 NUL、不是合法 UTF-8 或超过 1024 字节时返回不包装哨兵的错误，`Append` 也不接受这样的 `Key`。`limit` 与 `after` 的规则同 `Read`。日志位置仍是整个流的日志位置：过滤只挑条目，不重新编号，读者位置与按提交顺序可见的保证都不受影响，返回的日志位置可以不连续。返回的 `Page` 里，`Next` 是最后一条的日志位置，没有条目时等于 `after`，不推到 `Latest`，读者下次仍从原处读，推不推进由读者决定；`More` 只数 `Key` 匹配的条目，`Next` 之后只剩别的 `Key` 的条目时为假；`Floor` 是整个流的保留下限，每一次应答都给出。`ErrBeforeFloor` 也按整个流的保留下限判定：`after` 小于 `Floor - 1` 就报，删去的条目里没有这个 `Key` 的也照报，返回只填了 `Floor` 的 `Page`。删去的条目已不在库里，无从判断其中有没有这个 `Key` 的条目，所以这个错误可能早于实际的丢失。`ReadByKey` 读到的是 `tx` 看得见的条目，本事务追加的也在内。

**`NewestByKey` 返回 `stream` 里 `Key` 等于 `key` 的最新的条目，从新到旧，至多 `limit` 条。** `key` 的规则同 `ReadByKey`；`limit` 小于 1 时返回错误，大于 1000 时按 1000 取。它没有 `after`，不报 `ErrBeforeFloor`：返回的是仍保留的条目里最新的几条，保留清理删去的不在其中；没有匹配的条目时返回长度为 0 的切片。它同样读 `tx` 看得见的条目。

**`Latest` 返回所在事务看得见的 `stream` 最高日志位置**，本事务追加的条目也算在内，没有追加过的事务里就是提交过的最高日志位置；从未追加过、也没有设过起点时为 0，设过起点而没有追加过时是起点。保留清理删去条目不让它变小。

**`Changed` 返回一个通道，在某次向 `stream` 追加的事务提交之后关闭。** 读者在 `Read` 之前取它，在 `Read` 与等待之间提交的条目因此不会错过；通道关闭之后再取，得到一个新的通道。PostgreSQL 上追加在事务里经 `pg_notify` 发出通知，提交时送达每一个副本；SQLite 上由本进程在提交之后关闭；每个副本还每隔 `poll-interval` 检查一次各流的 `Latest`，看到变大也关闭。信号丢失只推迟读者，不丢条目；读者也应当不凭信号定期再读。未声明的流得到一个已经关闭的通道，读者随后的 `Read` 得到 `ErrUnknownStream`。

**`Claim` 在 `tx` 里锁住 `consumer` 在 `stream` 上的读者位置并返回它**，第一次认领时建立这一行、返回 0。PostgreSQL 上锁到事务结束，另一个副本对同一个读者的认领等到那时；SQLite 上认领是一次写入，与其他写事务一样排队。等待受调用方的上下文与数据库的锁等待设置约束（[ADR-db-waits](../../../adr/adr-db-waits.md)）。`consumer` 为空时返回错误，约定写作 `<模块名>.<用途>`。

**`Commit` 在 `tx` 里把 `consumer` 在 `stream` 上的读者位置写为 `pos`。** `consumer` 为空或 `pos` 小于 0 时返回错误；它不要求 `pos` 大于原值，也不检查 `pos` 不大于 `Latest`。只有在同一个事务里先 `Claim` 再 `Commit`，处理与读者位置才同成同败，且不被另一个副本同时处理。

**`Position` 返回 `consumer` 在 `stream` 上已写下的读者位置**，没有这一行时返回 0。它是一次普通的查询：不建行，不加锁，什么都不写，只读的事务里也能调用。它读到的是 `tx` 看得见的值：另一个事务已经 `Claim` 并 `Commit` 而尚未提交时，它不等那个事务，返回此前提交的值；在自己的事务里 `Commit` 之后调用，读到刚写下的值。`consumer` 为空、含 NUL 或不是合法 UTF-8 时返回不包装哨兵的错误，与 `Claim` 相同。它不替调用方占住读者位置：要处理条目、推进读者位置的读者仍然先 `Claim`。

**`StartAfter` 在 `tx` 里把 `stream` 的起点设为 `after`。** 它只在流从未追加过、也没有设过起点（`Latest` 为 0）时改动：事务提交之后，`Latest` 是 `after`，保留下限是 `after` 加一，下一次 `Append` 得到 `after` 加一，与追加过 `after` 条、随后由保留清理全部删去的流相同；`after` 小于保留下限减一的读取因此得到 `ErrBeforeFloor`。`Latest` 等于 `after` 时它什么都不改，返回 nil，宿主在追加之前重跑同一次迁移不会出错。其余情形，包括流里有条目、已被保留清理清空或已设过起点，且 `after` 不等于 `Latest`，都以包装 `ErrStarted` 的错误拒绝，什么都不改；读者已经读到的位置因此不会因为设起点而遇到 `ErrBeforeFloor`。`after` 为负时返回不包装哨兵的错误。起点在调用方的事务里设定，事务提交时生效，回滚时撤销；它与追加取同一行计数，PostgreSQL 上持有这一行的锁直到事务结束，同一个流上的设起点与追加因此依次排队，与两次追加一样。它不发出唤醒的通知。依赖 `changelog.db` 的模块可以在自己的 `Migrate` 里调用 `StartAfter` 与 `Latest`，不必等它启动，见 [changelog.db](design-changelog-db.md) 的交付的功能。

`Append`、`StartAfter`、`Read`、`Latest`、`ReadByKey`、`NewestByKey`、`Claim`、`Commit` 与 `Position` 对未声明的流一律返回 `ErrUnknownStream`。数据库自己的错误包着返回，错误链完好；PostgreSQL 上这之后事务提交不了，由调用方回滚。

### 日志流的声明

```go
type Stream struct {
    Name      string
    Retention time.Duration // 0 表示条目不被清理
}
```

写入方为它写入的每个流在自己的描述符里声明一个 `changelog.Stream`。`Name` 是 1 到 200 字节、不含 NUL 的合法 UTF-8，约定写作 `<模块名>.<用途>`；`Retention` 不能为负。读者不声明它读的流。

### 对宿主的要求

- **命令树上点名 `changelog.db`。** 本功能排他交付，依赖闭包不替宿主挑：运行写入方或读者的每条命令都要把它写进运行级纳入，或为它预置实例。
- **施加迁移的命令要收到本模块的迁移集**，照 [db](../design-db.md) 的迁移的应用；本模块是带表的模块。
- **服务角色要有本模块各表的读写权限。**

### 对外接口

- `Log`、`Positions`、`Starter`、`KeyReader`、`PositionReader`、`Stream`、`Record`、`Entry`、`Page` 与五个哨兵错误是本模块与其他模块之间的接口，上文的语义同属接口。启动失败时的两个哨兵 `ErrInvalidStream` 与 `ErrDuplicateStream` 由 `pkg/changelog/db` 导出。
- `*gorm.DB` 出现在接口上，GORM 的不兼容升级直达写入方与读者，与数据库功能相同（[ADR-module-packaging](../../../adr/adr-module-packaging.md)）。
- 本模块的表属于本模块，宿主不读写它们。

### 适配器 `pkg/changelog/eventsource`

适配器把日志的一个流做成 [MCP 事件](../../../glossary.md)的来源 `events.Source`（[mcp](../design-mcp.md) 的接口包一节，[ADR-changelog-event-source](../../../adr/adr-changelog-event-source.md)）。它不登记模块，也不交付能力。

```go
type Options struct {
    Log      changelog.Log
    DB       *gorm.DB // 日志所在的数据库
    Stream   string
    Open     func(ctx context.Context, caller events.Caller, arguments json.RawMessage) (Subscription, error)
    PageSize int // 一次读取向日志要的条目数，零取 100
}

type Subscription struct {
    Match   Match // 必需
    Recheck func() <-chan struct{}
    Written func(ctx context.Context, written []events.Event)
    Close   func()
}

type Match func(ctx context.Context, e changelog.Entry) (Item, bool, error)

type Item struct {
    ID      string // 为空时取条目位置的十进制串
    Payload any
}

func New(o Options) (events.Source, error)
```

`New` 拒绝空的 `Log`、`DB`、`Stream` 与 `Open`，以及小于零或大于 1000 的 `PageSize`。来源每打开一次订阅调用一次 `Open`，它的错误原样包装返回，包装 `events.ErrInvalidArguments` 或 `events.ErrEnded` 的仍能认出；`Open` 没有返回错误而 `Subscription` 的 `Match` 为空时，来源以不包装哨兵的错误拒绝这次订阅。`Open` 收到的上下文就是 `Source.Open` 收到的，在订阅结束时结束（[mcp](../design-mcp.md) 的接口包一节），可以用于随这次订阅进行的工作；`Open` 为这次订阅建立的状态由 `Subscription.Close` 释放。`Match` 对一条条目给出它是否属于这次订阅、成为怎样的事件，它是唯一的筛选：适配器自己不按账户或租户筛选，也不拿 `Entry.Tenant` 与订阅者比较，`Tenant` 的写法由写入方决定，来源必须在 `Match` 里自己按租户与接收者筛选。

打开的 `Stream` 遵守接口包的约定，具体是：

- 事件位置是日志位置的十进制串：`0`，或者不以 `0` 开头、在 `int64` 之内的正整数。从未追加过、也没有设过起点的流，位置是 `0`。
- `Latest` 给出 `Log.Latest` 的十进制串。
- `Read` 从给定位置之后向日志读一页。位置不合上面的写法、日志答复包装 `ErrBeforeFloor`，或者读不到条目而位置大于读取之前取得的 `Log.Latest` 时，这一页置 `Truncated`、不带事件，`Cursor` 是保留下限之前的位置，即 `Page.Floor` 减一。
- 读出的条目逐条交给 `Match`。不属于这次订阅的条目不给出，只推进 `Cursor`。
- `notBefore` 非零时，追加时刻早于它的条目不给出。读取越过了属于这次订阅的条目时，这一页置 `Truncated`、不带事件，`Cursor` 是越过的最后一条的位置；一页里先有事件、后遇到这样的条目时，这一页只带它之前的事件，并置 `More`。
- 事件的 `ID` 取 `Item.ID`，为空时取位置的十进制串；`Cursor` 是位置的十进制串，`Time` 是追加时刻，`Payload` 是 `Item.Payload`。
- 日志答复还有条目、或者这一页提前停下时置 `More`。读到的条目全被筛掉或越过时，同一次 `Read` 接着向日志读，至多读 10 页。
- `Changed` 给出 `Log.Changed` 对这个流的通道；`Close` 在 `Subscription.Close` 非空时调用它，此外不释放任何东西。
- 每一次对日志的调用各在 `DB` 上的一个只读事务里，上下文是这次调用的上下文；调用 `Match` 时这个事务已经结束，`Match` 可以在自己的会话上读模块自己的表，连接池只有一条连接时也不会互等。
- `Latest` 与 `Read` 的错误都是暂时的失败：日志与 `Match` 的错误都不以包装 `events.ErrEnded` 或 `events.ErrInvalidArguments` 的形式返回。适配器从不报告来源结束，也不按字节控制一页的大小。

`Subscription` 的 `Match` 必须给出，`Recheck`、`Written` 与 `Close` 可以为空；`Recheck` 与 `Written` 各对应接口包的一个可选接口（[mcp](../design-mcp.md) 的接口包一节）。这几项只属于这一次订阅，通常是 `Open` 为它建立的状态上的闭包，同一个来源打开的几个订阅因此可以各不相同：

- `Recheck` 非空时，这次订阅的 `Stream` 实现 `events.Rechecker`。它的 `Recheck` 每调用一次，适配器就调用一次 `Subscription.Recheck`，返回的通道原样交出，通道的规矩照 `events.Rechecker`。
- `Written` 非空时，这次订阅的 `Stream` 实现 `events.WriteReporter`。它的 `Written` 每调用一次，适配器就以收到的上下文与事件调用一次 `Subscription.Written`。订阅结束时正在写出的那一页，它的 `Written` 可能在 `Open` 的上下文结束之后才调用。
- `Close` 非空时，`Stream` 的 `Close` 调用它。接口包的调用方只调用一次 `Close`，并且等此前的 `Written` 都返回之后才调用，所以 `Open` 为这次订阅建立的状态在这里释放：它运行时，这次订阅不会再有 `Written`。来源拒绝的订阅没有 `Stream`，它的 `Close` 不会调用。`Close` 为空时，`Stream` 的 `Close` 什么都不做。
- 同一个订阅的这几个函数与这个 `Stream` 的其他方法一样，一次只调用一个；不同订阅的可能同时调用。它们发生的 panic 不由适配器接住，与 `Stream` 自己的方法发生的一样交给调用方。
- `Recheck` 或 `Written` 为空，`Stream` 就不实现对应的接口，与只给 `Match` 时完全一样；`Close` 给不给都不改变 `Stream` 实现哪些接口。接口包的调用方看接口在不在决定怎样订阅：`Stream` 实现 `WriteReporter`，订阅就多一个协程，下一次 `Read` 也要等 `Written` 返回，所以一个什么都不做的实现并不等于不实现。
- 宿主要加立即核对或写出回执，就在 `Subscription` 里给出，不包装适配器打开的 `Stream`：包装出来的 `Stream` 只有包装者写的方法，遮住了适配器的 `Stream` 现在或以后实现的全部可选接口。

## 依赖

| 依赖 | 用途 |
|---|---|
| `pkg/db` | 交付的库（表所在之处）、迁移集资源、方言 |
| `pkg/log` | 可选依赖。监听连接断开、清理失败写进装配的日志；装配里没有日志功能时，写进日志模块的进程默认记录器 |
| `pkg/core` | 注册描述符、交付功能、按类型收集 `changelog.Stream` |
| GORM | 接口上的 `*gorm.DB` |
| `pkg/mcp/events` | 只有适配器 `pkg/changelog/eventsource` import：把日志的一个流做成 MCP 事件的来源；`pkg/changelog` 本身不 import 它 |

**接口包只 import 标准库与 GORM**，`pkg/changelog` 的依赖关系检查守着这一条：写入方与读者本来就经数据库功能读写库，驱动属于宿主登记的实现，不经接口包进入它们。本模块不 import 事件、租户与 MCP 的任何包。

方向满足架构不变量：实现子包 import 数据库功能目录的根包与本目录的接口包，不 import 任何别的实现子包；数据库功能在它之前构造、在它之后停止。

## UML 图

一个写入方与一个读者经同一个流交换事实的路径。图看不出的约束：追加与写入方的业务写入在同一个事务里；认领、读取、读者的业务写入与提交读者位置在读者的同一个事务里；唤醒只是提示，读者不等它也定期读。

```mermaid
sequenceDiagram
    participant W as 写入方
    participant L as changelog.db
    participant D as 交付的库
    participant R as 读者
    W->>D: 开启事务，写入业务数据
    W->>L: Append(tx, 流, 记录)
    L->>D: 在同一事务里递增计数行，写入条目
    W->>D: 提交
    L-->>R: 提交之后关闭 Changed 交出的通道
    R->>D: 开启事务
    R->>L: Claim(tx, 读者, 流)
    L->>D: 锁住读者位置行，读出位置
    R->>L: Read(tx, 流, 位置, 上限)
    L->>D: 读出位置之后的条目
    R->>D: 写入自己的结果
    R->>L: Commit(tx, 读者, 流, 新位置)
    L->>D: 写下新位置
    R->>D: 提交
```

## 核心数据结构

```go
type Record struct {
    Kind   string
    Key    string
    Tenant string          // 没有租户模型的写入方留空
    Data   json.RawMessage // JSON 对象
}

type Entry struct {
    Stream   string
    Position int64
    Kind     string
    Key      string
    Tenant   string
    Data     json.RawMessage
    At       time.Time // UTC，追加时取数据库的时钟
}

type Page struct {
    Entries []Entry
    Next    int64
    More    bool
    Floor   int64
}
```

`Kind` 是条目的种类，`Key` 是条目所关于的对象，二者的取值由写入方定，读者据它们决定如何处理。`Entry` 原样带回追加时的 `Kind`、`Key`、`Tenant` 与 `Data`，`Data` 以写入时的 JSON 文本返回。

每个日志流在库里有一行计数，记着已分配的最高日志位置；条目一行一条，以流名与日志位置为键；读者位置一行对应一个读者与一个流。表与列的布局属于 `changelog.db`，见它的设计。

## 核心算法与流程

### 走查

模块 `orders` 声明日志流 `orders.changes`，保留期 24 小时；模块 `billing` 以读者 `billing.invoicer` 读它。库是 PostgreSQL。

| 步骤 | 调用 | 之后持久的状态 |
|---|---|---|
| 初始 | 无 | 计数行：`Latest` 0，保留下限 1；没有条目，没有读者位置 |
| 1 | `orders` 的事务 A 写订单，`Append` 得到 1，提交 | 计数行 `Latest` 1；条目 1 |
| 2 | 事务 B 与 C 同时写订单。B 先 `Append`，得到 2，持有计数行的锁；C 的 `Append` 等待。B 提交，C 取到锁，得到 3，提交 | `Latest` 3；条目 1、2、3，日志位置的先后就是提交的先后 |
| 3 | `billing` 的事务：`Claim` 返回 0 并锁住读者行；`Read(0, 100)` 得到条目 1 到 3，`Next` 3，`More` 为假，`Floor` 1；写三张账单；`Commit(3)`；提交 | 读者位置 3；三张账单 |
| 3′ | 同上，但写账单失败，事务回滚 | 读者位置仍是 0，没有账单；下一轮重读条目 1 到 3 |
| 4 | 一天之后的保留清理删去条目 1、2 | 保留下限 3；条目 3 |
| 5 | 读者位置停在 0 的另一个读者 `Read(0, 100)` | 返回包装 `ErrBeforeFloor` 的错误，`Floor` 3；它从 2 起读，得到条目 3 |

### 按提交顺序可见

PostgreSQL 上，追加在调用方的事务里把该流的计数行加一并取回新值，再写入条目；计数行的行锁持有到事务结束。下一个追加同一个流的事务在计数行上等待，前一个提交或回滚之后才取到日志位置，日志位置较小的条目因此总是先提交。SQLite 只有一个写者，追加按写事务的先后取日志位置（见 [db](../design-db.md) 的并发与事务边界）。取舍见 [ADR-changelog-commit-order](../../../adr/adr-changelog-commit-order.md)。

由此对写入方有两条要求：

- **追加放在事务的末尾。** 计数行的锁从追加起持有到事务结束，追加之后的语句越长，同一个流的其他追加者等得越久。
- **一个事务向几个流追加时，按流名的字典序追加。** 两个事务以相反的次序锁两个流的计数行会相互等待，PostgreSQL 检测到死锁之后让其中一个失败。

### 日志流的收集与检查

`changelog.db` 在 `New` 里以 `core.Resources[changelog.Stream]` 收集声明。取材域是声明集，参与集里在 `Prepare` 中自行关闭或被消解淘汰的模块，其声明退出，与 [db](../design-db.md) 的迁移集相同（架构不变量 15）：日志流的条目与带表模块的表一样，由这次运行产生或改写。取材域里：

- `Name` 不合上面的写法或 `Retention` 为负：启动失败，错误包装 `ErrInvalidStream`，指出声明它的模块与流名。
- 同一个流名声明了不止一次，同一个模块里重复也算：启动失败，错误包装 `ErrDuplicateStream`，指出声明它的两个模块。

收集到的流名在本次运行里固定，此后的 `ErrUnknownStream` 以它为准。库里留有本次运行没有声明的流的条目时，它们不被读取，也不被清理。

### 保留清理

每个副本在启动阶段清理一次，此后每隔 `retire-every` 清理一次：对每个保留期大于零的流，按数据库的时钟求出截止时刻，即当前时刻减去保留期，删去这个流最前面的一段条目，也就是日志位置小于第一条 `At` 不早于截止时刻的条目的那些；没有这样的条目时删去全部。只删前缀，保留的条目因此始终连续，保留下限就是仍保留的最低日志位置。`At` 在追加时取，先后却按提交排定，`At` 较早的条目可能排在较晚的后面，它因此比保留期多留一阵。清理不锁计数行，追加不必等它；判断按数据库的时钟，副本自己的时钟快慢不影响删去哪些条目。

### 唤醒

PostgreSQL 上，`Append` 在调用方的事务里经 `pg_notify` 发出带流名的通知，事务提交时送达每一个监听的副本，回滚时不送达；每个副本持有一条监听连接，收到通知即关闭那个流当前交出的通道。SQLite 上，追加所在的事务提交之后，本进程关闭那个流当前交出的通道。两种引擎上，每个副本每隔 `poll-interval` 检查一次各流的 `Latest`，看到变大即关闭通道：监听连接断开或通知丢失时，读者至多迟一个轮询间隔。

## 错误与失败语义

| 情形 | 调用方看到的 |
|---|---|
| 会话为 nil，或写入的方法拿到的会话不在事务中 | `ErrNoTransaction`，什么都不写 |
| 会话不在交付的连接池上 | `ErrOtherDatabase`，什么都不写 |
| 日志流未声明 | `ErrUnknownStream` |
| `after` 小于保留下限减一 | 包装 `ErrBeforeFloor` 的错误，`Page.Floor` 给出保留下限 |
| `ReadByKey` 的 `after` 小于保留下限减一，删去的条目里没有这个 `Key` 的 | 也是包装 `ErrBeforeFloor` 的错误，`Page.Floor` 给出保留下限 |
| 设起点时流已追加过或设过起点，且 `Latest` 不等于要设的起点（条目全被保留清理删去的流也在内） | 包装 `ErrStarted` 的错误，什么都不改 |
| `Data` 不是 JSON 对象，`limit` 小于 1，`Key` 或 `key` 超过 1024 字节，`key` 含 NUL 或不是合法 UTF-8，`consumer` 为空，`pos` 为负，起点为负或等于 int64 的最大值 | 错误，什么都不写；不包装哨兵，属于调用方的缺陷 |
| 数据库的错误（表不在、权限不够、事务已经失败） | 包着数据库错误的错误；PostgreSQL 上此后事务提交不了，由调用方回滚 |
| 等计数行或读者行的锁 | 等到锁释放；调用方的上下文结束或数据库的锁等待设置到期时，以相应的错误失败 |
| 声明不成形、流名重复 | 启动失败，错误包装 `ErrInvalidStream` 或 `ErrDuplicateStream` |
| `poll-interval` 或 `retire-every` 不为正 | 启动失败，点名该项 |
| 监听连接断开、保留清理失败 | 写一条警告日志；唤醒退回按 `poll-interval` 的检查，清理在下一轮重试 |

### 非保证

- **流之间没有先后。**
- **读者位置超过 `Latest` 时不报错。** 库从备份恢复之后，读者位置可能大于流里提交过的最高日志位置；`Read` 返回空页，直到新条目的日志位置越过它，本模块不判定这种情形。
- **恢复之后日志位置会重复使用，经适配器订阅的客户端可能漏掉新条目。** 库从较早的备份恢复或者重建成空库之后，新条目从恢复时的 `Latest` 加一起编号。客户端的事件位置 c 大于恢复时的 `Latest` 时：在新条目的日志位置达到 c 之前读取，适配器读不到条目而 c 大于 `Latest`，这一页置 `Truncated`，客户端从保留下限之前重新读起；新条目达到 c 之后才读取，c 不再大于 `Latest`，适配器从 c 之后照常读，恢复时的 `Latest` 加一到 c 的新条目当作已经读过，不再给出。适配器分不出这两种情形。宿主不能丢这些事件时，在恢复之后让客户端从头或者从某个时刻起重新订阅。
- **`At` 不是排序的依据。** 它取数据库的时钟，日志位置较大的条目可以带着较早的 `At`。
- **`ReadByKey` 的 `ErrBeforeFloor` 可能早于实际的丢失。** 它按整个流的保留下限判定，删去的条目里没有这个 `Key` 的也报；读者据此重建时，可能重建了其实没有缺失的部分。

## 并发与事务边界

- **追加、设起点、认领与提交读者位置在调用方的事务里、调用方的连接上进行**，不另取连接。
- **PostgreSQL 上同一个流的追加者与设起点者依次排队，同一个读者的认领者依次排队**；不同的流、不同的读者之间互不等待。
- PostgreSQL 上 `Append` 要求调用方事务为 READ COMMITTED：在 REPEATABLE READ 或 SERIALIZABLE 下，同一流的并发追加以序列化失败报错。
- **`Log`、`Positions`、`Starter`、`KeyReader` 与 `PositionReader` 的方法可被多个协程并发调用**，`Changed` 交出的通道可被多个协程同时等待。
- **本模块自己发出的写入只有保留清理**，每条删除语句自成一个事务；监听连接不在任何事务里。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 功能接口、日志流的声明类型、数据类型与哨兵错误 | 已实现 | `pkg/changelog/changelog.go` `Log`、`Positions`、`Starter`、`Stream`、`Record`、`Entry`、`Page`、`ErrNoTransaction`、`ErrOtherDatabase`、`ErrUnknownStream`、`ErrBeforeFloor`、`ErrStarted` |
| 按 `Key` 过滤的读取 | 已实现 | `pkg/changelog/changelog.go` `KeyReader` |
| 读者位置的只读查询 | 已实现 | `pkg/changelog/changelog.go` `PositionReader` |
| 适配器：把日志的一个流做成 MCP 事件的来源 | 已实现 | `pkg/changelog/eventsource` `New` |
| 适配器按订阅给出的立即核对、写出回执与释放 | 已实现 | `pkg/changelog/eventsource` `Subscription` |
