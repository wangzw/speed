# changelog.db

本[模块](../../../glossary.md)是变更日志能力的实现：它把各模块声明的流存进交付的库里的三张表，在调用方的事务里追加条目、按位置读出条目、保存读者的位置，并在每个副本上按保留期删除旧条目、在追加提交之后唤醒读者。能力的接口与语义见 [changelog](design-changelog.md)，本文只写这个实现怎样兑现它们。读下文之前可以持有的心智模型是：每个流有一行计数，追加就是在调用方的事务里把这一行加一、再写一条以新值为位置的条目，计数行上的锁让同一个流的追加按提交顺序排队。

## 职责

- 交付 `changelog.Log`、`changelog.Positions`、`changelog.Starter`、`changelog.KeyReader` 与 `changelog.PositionReader`，都排他交付（[ADR-changelog-scope](../../../adr/adr-changelog-scope.md)、[ADR-changelog-stream-start](../../../adr/adr-changelog-stream-start.md)）。
- 启动时收齐装配里声明的 `changelog.Stream`，拒绝不合规的流名、重名的流与负的保留期。
- 在调用方的事务里为一个流分配下一个位置并写下条目，位置的先后即提交的先后（[ADR-changelog-commit-order](../../../adr/adr-changelog-commit-order.md)）；PostgreSQL 上同时发出在提交时送达的通知。
- 在调用方的事务里把一个从未追加过、也没有设过起点的流的计数设为宿主给的起点。
- 按位置交回条目与保留下限；读者要的条目已经删除时报 `ErrBeforeFloor`。
- 按 `Key` 交回条目：某个位置之后的从旧到新，或最新的几条从新到旧，都在一条索引上做范围扫描。
- 在读者的事务里锁住并读出它的位置，在同一个事务里写下新位置。
- 不加锁、不建行地读出一个读者的位置。
- 每个副本在启动阶段与此后每隔 `retire-every` 删除保留期已过的条目，每次只删一个流最前面的一段。
- 在追加提交之后关闭 `Changed` 交出的通道：PostgreSQL 上经监听连接收到通知时关闭，SQLite 上由本进程看到提交时关闭，两种都以每隔 `poll-interval` 的轮询补上漏掉的。

### 非职责

- **不跨流排序。** 两个流的位置互不相关（[ADR-changelog-scope](../../../adr/adr-changelog-scope.md)）。
- **不跨库追加。** 条目只写进交付的库，别的连接池上的事务以 `ErrOtherDatabase` 拒绝。
- **不认识租户。** `Tenant` 是一列普通文本，本模块不依赖租户目录，也不按租户过滤。
- **不替读者处理条目。** 本模块不运行读者的代码，不重试，读者的位置之外不记录任何读取状态。
- **不清理读者的位置与停用的流。** 声明里去掉的流、不再读取的读者，它们的行都留着。
- **不保证唤醒的时机。** `Changed` 只是提示：通道可能晚一个轮询间隔才关闭，也可能在没有新条目时关闭。

## 外部接口契约

### 登记单元与名字

包 `pkg/changelog/db` 登记模块 `changelog.db`，配置命名空间取同一个取值。它对 `db.Database` 声明必需依赖，对 `log.Logger` 声明可选依赖；交付 `changelog.Log`、`changelog.Positions`、`changelog.Starter`、`changelog.KeyReader` 与 `changelog.PositionReader`，都声明排他，由同一个实例实现。宿主 import 本包使它登记，并在运行级纳入里写下 `changelog.db`。

### 交付的功能

接口、类型与哨兵错误见 [changelog](design-changelog.md) 的外部接口契约，这里只写本实现给出的取值与边界。

**会话。** `Append`、`StartAfter`、`Claim` 与 `Commit` 只接受处在事务里的会话，即事务交给闭包的那个，或 `Begin` 交回的那个；nil、交付句柄本身、在事务之外从句柄派生的会话都以 `ErrNoTransaction` 拒绝。`Read`、`Latest`、`ReadByKey`、`NewestByKey` 与 `Position` 也接受事务之外的会话，nil 同样以 `ErrNoTransaction` 拒绝。每个方法都核对会话所在的连接池是不是交付句柄的那一个，不是就以 `ErrOtherDatabase` 拒绝；比的是连接池，不是连到的库。经 `db.Connection` 交出的会话也在交付的连接池上，`Read`、`Latest`、`ReadByKey`、`NewestByKey` 与 `Position` 接受它。语句在会话自己的上下文下执行。

**流。** 流名不在声明里时，每个方法都以 `ErrUnknownStream` 拒绝，不发出语句。`Changed` 没有错误返回值，对没有声明的流交回一个已关闭的通道，读者随后调用 `Read`，在那里得到 `ErrUnknownStream`。

**追加。** `Record.Data` 必须是一个 JSON 对象；为空时存为 `{}`，不是合法 JSON 或不是对象时拒绝，错误点名流与 `Kind`。`Kind`、`Key` 与 `Tenant` 含 NUL 或不是合法的 UTF-8 时也拒绝，两种引擎一致。`Key` 超过 1024 字节时同样在发出语句之前拒绝，错误点名流、字段、实际字节数与上限。条目的时刻取数据库的时钟，读出时是 UTC。追加之后到事务结束，这个事务一直持有该流的计数行：PostgreSQL 上同一个流的其他追加者等它提交或回滚，SQLite 上本来只有一个写者。一个流的位置从 1 起连续递增，设过起点的流从起点加一起：追加回滚时计数一起回滚，位置不留空洞。SQLite 上计数行的更新与条目的写入在同一个保存点里，任何一步失败都回滚到这个保存点再交回错误，调用方即使忽略错误继续提交，位置也不留空洞；PostgreSQL 上失败的语句会中止整个事务，调用方只能回滚，追加不设保存点。PostgreSQL 上以 `REPEATABLE READ` 或 `SERIALIZABLE` 开启的事务追加时，若另一个事务在它的快照之后提交过同一个流的追加，这次追加以 PostgreSQL 的串行化失败报错，由调用方重跑整个事务。

**读取。** `Read` 交回位置大于 `after` 的条目，按位置从小到大，至多 `limit` 条；`More` 表示所在事务看得见其后还有条目，本事务的追加也算在内；`Next` 是交回的最后一条的位置，没有交回条目时等于 `after`。`Floor` 是这个流仍保留的最小位置，一条也没有保留时是 `Latest` 加一，从没追加过、也没设过起点的流是 1。`after` 小于 `Floor` 减一时，`after` 之后有条目已经删除，`Read` 交回包着 `ErrBeforeFloor` 的错误，以及只填了 `Floor` 的 `Page`。`limit` 小于 1 时拒绝，大于 1000 时按 1000 取；`after` 为负时按 0 处理。`Latest` 交回所在事务看得见的最大位置，本事务的追加也算在内；没有追加过的流交回它的起点，没有设过起点时为 0。

**按键读取。** `ReadByKey` 与 `NewestByKey` 读条目各用一条语句，条件都是 `stream = ? AND entry_key = ?`：`ReadByKey` 再加 `pos > ?`，按位置升序；`NewestByKey` 按位置降序；两条都带 `LIMIT`，在迁移 0002 的索引上做范围扫描。`ReadByKey` 与 `Read` 一样多取一条来判断 `More`，多取的这一条同样要 `Key` 匹配，所以 `More` 只数匹配的条目。`ReadByKey` 对保留下限的核对分三步：先求出下限，`after` 小于下限减一就报 `ErrBeforeFloor`；再读条目；读完再求一次下限，`after` 小于新下限减一时按新下限报 `ErrBeforeFloor`，不交回条目，否则交回的 `Floor` 取新下限。`NewestByKey` 不求下限。`limit` 小于 1、`key` 含 NUL、不是合法 UTF-8 或超过 1024 字节时，两者都在发出语句之前拒绝。

**位置。** `Claim` 在读者的事务里读出 `(consumer, stream)` 这一行的位置，行不存在时先写下 0；PostgreSQL 上它锁住这一行直到事务结束，另一个副本对同一个读者的 `Claim` 等它结束；SQLite 上读者的事务开启时已经持有写锁。`Commit` 写下给出的位置，行不存在时插入；它不要求位置只增，读者自己决定回到哪里。位置为负、`consumer` 为空、含 NUL 或不是合法 UTF-8 时拒绝。`Position` 是一条不加锁的普通查询，按 `(consumer, stream)` 读出 `pos`：不写入，不建行，行不存在时交回 0；PostgreSQL 上它不等 `Claim` 持有的行锁，读到的是所在事务看得见的值；`consumer` 的校验与 `Claim` 相同，在发出语句之前做。

**设起点。** `StartAfter` 在调用方的事务里先把这个流的计数行占住，再作决定：它发出的第一条语句是计数行上的一次写入，行不存在时以 0 插入，存在时写回原值并取回它；PostgreSQL 上这条语句取得与追加相同的行锁，SQLite 上它让事务取得写锁。决定只看这条语句取回的计数：PostgreSQL 上它等并发的追加提交或回滚之后才执行，取回的是那之后的值，SQLite 上写锁让事务依次执行，等锁期间提交的追加因而总会被看到。流里有条目时计数不小于最后一个条目的位置，所以不另查条目。它只在计数为 0（从未追加过，也没有设过起点）时把计数写为 `after`；计数等于 `after` 时不改，返回 nil；其余情形以包装 `ErrStarted` 的错误拒绝，流里有条目而 `after` 不等于 `Latest`、保留清理清空条目的流以及已设过起点而 `after` 不等于 `Latest` 的流都在其中。拒绝不是语句失败，事务照常可用；拒绝与不改都不改变计数行的值，新插入的行值为 0，`Latest` 与保留下限与没有这一行时相同。设起点不发 `pg_notify`，也不交给 SQLite 的唤醒循环；轮询看到计数变化时会关闭通道，这是唤醒允许的、没有新条目时的关闭。与追加一样，PostgreSQL 上它要求调用方事务为 READ COMMITTED。

**在 `Migrate` 阶段调用。** 依赖本模块的模块可以在自己的 `Migrate` 里调用 `Latest` 与 `StartAfter`，不必等本模块的 `Start`。三张表随本模块的 `db.Migrations` 声明，由数据库模块在它的 `Migrate` 里施加；`Migrate` 按依赖序逐个模块执行，数据库模块在本模块之前，本模块在依赖它的模块之前，轮到依赖方时数据库模块的 `Migrate` 已经成功返回，表都已施加。声明的流在 `New` 里收齐。这两个方法只用到表与收齐的流，不用 `Start` 开始的后台循环。因此，模块把一份自己编号的日志迁到流上时，可以在自己的 `Migrate` 里先读 `Latest`，再设起点。

**唤醒。** `Changed(stream)` 交回一个通道，交回之后该流有一次追加提交，它就关闭；读者等到它关闭，再调用 `Changed` 取下一个。PostgreSQL 上追加在事务里发出 `pg_notify`，通知在提交时送到每个副本的监听连接，回滚时不送；SQLite 上追加把流与位置交给本进程，由它看到计数到达这个位置时关闭通道。两种之外还有轮询：每隔 `poll-interval` 读一次每个流的计数，有变化就关闭那个流的通道。别的进程写同一个 SQLite 文件时，唤醒只有轮询这一条路。

### 配置

| 键 | 作用 | 默认值 |
|---|---|---|
| `changelog.db.poll-interval` | 不靠通知时，多久读一次各流的计数 | 1 秒 |
| `changelog.db.retire-every` | 每个副本多久删一次保留期已过的条目，第一次在启动阶段 | 1 小时 |

两项都必须为正，否则启动失败并点名该键。保留期不是配置项，随流的声明给出。

### 声明的校验

本模块在 `New` 里按数据库模块收齐迁移集的同一个取材域收齐 `changelog.Stream`：声明集，减去参与集里在 `Prepare` 中自行关闭或被消解淘汰的模块（架构不变量 15）；重名检查在同一个集合上进行。流名为空、长于 200 字节、不是合法的 UTF-8 或含 NUL 时，保留期为负时，启动失败，错误包装 `ErrInvalidStream`；两条声明同名时（同一个模块的两条也算），启动失败，错误包装 `ErrDuplicateStream`。错误都点名声明它的模块与流名，重名时点名两个模块。保留期为 0 的流不删除条目。

### 哨兵错误

本模块导出两个启动期的哨兵：`ErrInvalidStream`，声明的流名或保留期不合规；`ErrDuplicateStream`，同一个流名声明了不止一次。先例是 `jobs.scheduler` 的 `ErrInvalidSchedule` 与 `ErrDuplicateSchedule`。调用期的错误用接口包的五个哨兵；配置的错误在启动期报出，参数不合法的错误落在那一次调用上，都不带哨兵。

## 依赖

本模块 import `pkg/changelog`、`pkg/core`、`pkg/config`、`pkg/db`、`pkg/log` 与 GORM，不 import 任何驱动：PostgreSQL 的通知经 `db.Listen` 在数据库实现子包那一侧监听（[ADR-db-listen](../../../adr/adr-db-listen.md)）。它不依赖事件总线、事务发件箱与租户目录。方向满足架构不变量：本模块在数据库模块之上，读写变更日志的模块在本模块之上。

## UML 图

下图给出跨副本的一次追加与唤醒。它要固定的是：位置在追加时分配，计数行的锁一直持有到提交；通知在提交时才送达；读者醒来之后自己读表，通知里只有流名。

```mermaid
sequenceDiagram
    participant W as 写入方（副本 A）
    participant G as PostgreSQL
    participant L as changelog.db（副本 B）
    participant R as 读者（副本 B）
    R->>L: Changed(流)
    W->>G: 事务内把计数行加一，得到位置 n
    W->>G: 写下位置为 n 的条目
    W->>G: pg_notify(流名)
    W->>G: COMMIT，放开计数行
    G-->>L: 通知（流名）
    L-->>R: 关闭通道
    R->>G: Read(流, after)
    G-->>R: 位置不大于 n 的已提交条目
```

## 核心数据结构

三张表都在交付的库里，迁移随本模块的 `db.Migrations` 声明，两种方言各一份，表名与列名相同：

- `changelog_streams`：每个流一行，主键 `stream`，`last` 是已分配的最大位置，设过起点而没有追加过时是起点。第一次追加或设起点时插入。
- `changelog_entries`：每个条目一行，主键 `(stream, pos)`；另有 `kind`、`entry_key`、`tenant`、`data`（JSON 文本）与 `at_ms`（数据库时钟的 Unix 毫秒）。迁移 0002 为按键读取另建索引 `changelog_entries_key`，列为 `(stream, entry_key, pos)`，两种方言各一份，名称相同。PostgreSQL 上建这个索引期间对表持有阻止写入的锁，追加等到建完；迁移在 `Migrate` 阶段施加。表大的部署可以在升级之前用 `CREATE INDEX CONCURRENTLY` 手工预建同名的索引，迁移写的是 `IF NOT EXISTS`，届时什么都不做。为了放进这个索引，`Key` 至多 1024 字节：PostgreSQL 的 btree 索引一行至多 2704 字节，流名至多 200 字节，加上 `pos` 与行开销，1024 字节的 `Key` 远在这个上限之内。不设上限时，压缩不下来的约 2.6KB 以上的 `Key` 会让 PostgreSQL 上的追加以 SQLSTATE 54000 失败，SQLite 却照常写入，两种引擎的行为分开。已经存有超过 1024 字节 `Key` 的部署，这些条目照常由 `Read` 读出，`ReadByKey` 与 `NewestByKey` 却查不到它们，因为查询用的 `key` 超过上限会被拒绝。PostgreSQL 上已存有超过 1024 字节 `Key` 的部署，升级时 0002 可能以 SQLSTATE 54000 建不起索引，迁移失败；升级之前用 `SELECT stream, pos FROM changelog_entries WHERE octet_length(entry_key) > 1024` 查出这些条目，由写入它们的宿主决定删除还是改写，本模块不代为截短。SQLite 上存量的超长 `Key` 不妨碍建这个索引，迁移照常完成；新写入与 PostgreSQL 一样受 1024 字节的上限约束。
- `changelog_positions`：每个读者在每个流上一行，主键 `(consumer, stream)`，`pos` 是它写下的位置。

对这三张表的语句全部是原生 SQL，不经模型：审计捕获与租户过滤作用在模型路径上，经模型读写会给每次追加与读取留下审计行，并按调用方的租户过滤一张存着全部租户条目的表。

## 核心算法与流程

### 走查

流 `orders` 的保留期是 1 小时，表里还没有它。

1. 事务 T1 追加一条：计数行不存在，插入 `last = 1`，写下 `pos = 1` 的条目。T1 尚未提交，持有计数行。
2. 事务 T2 追加同一个流：它要把计数行加一，等 T1 的行锁。此时读者 `Read(after=0)` 读不到任何条目。
3. T1 提交。T2 读到 `last = 1`，改为 2，写下 `pos = 2` 的条目。读者此时读到 1；T2 提交之后读到 2。读者读到 1 之后，不会再出现不大于 1 而它没读到的条目。
4. 若 T2 回滚，计数回到 1，下一个追加者拿到 2，位置不留空洞。
5. 两小时后清理删掉 `pos` 为 1 与 2 的条目，计数行仍是 `last = 2`。读者 `Read(after=0)` 得到 `ErrBeforeFloor`，`Floor = 3`；`Read(after=2)` 交回空页，`Next = 2`。

### 位置的连续与读取的核对

计数行使一个流的已提交位置连续，清理只删最前面的一段，保留的条目因而也连续。`Read` 先在一条语句里求出下限，再读条目；两条语句之间清理可能删掉 `after` 之后的条目。读到的第一条位置不是 `after + 1` 时，`Read` 按 `after` 小于下限减一处理，重新求出下限后报 `ErrBeforeFloor`，不交回有空洞的页。

`ReadByKey` 交回的位置按 `Key` 挑过，本来就不连续，用不上这个判据，改为读完条目之后再求一次下限。清理只删前缀，下限只增不减：第二次求得的下限减一仍不大于 `after`，读条目时 `after` 之后就没有条目被删；否则按新下限报 `ErrBeforeFloor`。清理落在读条目之后、第二次求下限之前时，可能报出本可不报的 `ErrBeforeFloor`，但不会漏报。两条语句共用一个快照时看不到中途的清理，第二次求得的下限与第一次相同：PostgreSQL 上以 `REPEATABLE READ` 或 `SERIALIZABLE` 开启的事务是这样，SQLite 上同一事务的两条语句之间，事务持有的锁使清理提交不了。PostgreSQL 上 READ COMMITTED 的事务里或事务之外，每条语句各取快照，中途的清理由第二次求下限兜住。

### 清理

每个副本各跑一个清理循环，启动阶段先清理一次，此后间隔 `retire-every`。对保留期为正的每个流，它按数据库的时钟求出截止时刻，删掉位置小于“第一条不早于截止时刻的条目”的条目，没有这样的条目时删掉全部已提交的条目；每条语句至多删 1000 行，删满就接着删下一批。条目的时刻在追加时取，先后却按提交排定，一条时刻较早的条目可能排在一条较晚的后面；只删前缀使它多留一阵，保留的条目却始终连续。几个副本同时清理同一个流时删的是同一批行，结果相同。某个流的清理失败写一条 Warn 记录，其余流照常清理，下一个间隔再试。保留期向上取整到整毫秒，不会删去年轻于保留期的条目。

### 唤醒

PostgreSQL 上，本模块在启动阶段经 `db.Listen` 开一条连接池之外的连接，监听频道 `speed_changelog`，通知的内容是流名，收到就关闭那个流的通道。监听连接断开或开不起来时写一条 Warn 记录，隔一个 `poll-interval` 后重开一次；每次连上（包括第一次）都关闭每个流的通道，因为断开期间的通知已经丢了。监听开不起来不让启动失败，这段时间里唤醒只靠轮询。

SQLite 上，追加把流与位置交给本进程的唤醒循环，不等待，也不发出语句。同一个流的追加，在会话的连接池是指针且指针相同时并入同一项，保留这一项最低的位置，并从 5 毫秒重新起算退避；其他情形每次追加各留一项，分别结算。同一事务的追加一起提交，提交后的计数能达到那个最低位置，嵌套事务或保存点回滚时也不受影响。连接池是指针时，等待项的数目只随尚未结算的流与事务的配对增长，不随追加次数增长。循环在事务之外读这个流的计数：读到的位置达到某一项的位置就关闭通道，不等待同一流上后来开启的事务；还没到就隔一段再读，间隔从 5 毫秒起每次加倍，至多 `poll-interval`；同一轮里同一个流只读一次计数，这一次读结算它到达的每一个等待项，不论那一项是否到点。从追加起过了一个 `poll-interval` 仍没到的项放下，交给轮询；事务回滚时计数到不了它的位置，放下的项不关闭任何通道。

轮询循环每隔 `poll-interval` 用一条语句读出全部流的计数，与上一次读到的比较，变了的流关闭通道。

## 错误与失败语义

调用方要分开的失败是接口包的五个哨兵：`ErrNoTransaction` 与 `ErrOtherDatabase` 指出会话用错了，`ErrUnknownStream` 指出流没有声明，`ErrBeforeFloor` 指出读者要读的条目已被删去：它要另行重建自己的状态，再从 `Floor` 减一之后读起；`ErrStarted` 指出设起点时流已追加过或设过起点，且计数不等于要设的起点。语句失败时引擎的错误原样交回，错误带着流名；SQLite 上追加在保存点里执行，失败时回滚到保存点再交回错误，事务里此前的改动不受影响；SQLite 因磁盘满、读写出错、忙或内存不足而自行回滚整个事务时，事务已经结束，PostgreSQL 上失败的语句中止事务，调用方只能回滚。参数不合法（`limit` 小于 1、位置为负、`Data` 不是对象、`Kind`、`Key`、`Tenant`、按键读取的 `key` 或 `consumer` 含 NUL 或不是合法 UTF-8、`Key` 或按键读取的 `key` 超过 1024 字节、`consumer` 为空）当即拒绝，不发出语句。

后台循环的失败不交给任何调用方：清理、轮询与监听开不起来都写 Warn 记录，下一个间隔重试；监听连接断开也写 Warn 记录，隔一个 `poll-interval` 后重开。读者至多晚一些醒来，条目不会丢。

## 并发与事务边界

追加、设起点、认领与写下位置都在调用方的事务里，本模块不开事务，也不提交。PostgreSQL 上同一个流的追加者与设起点者在计数行上排队，一个长事务里的追加让这个流的其他追加者等到它结束；不同的流互不等待。PostgreSQL 上 `Append` 要求调用方事务为 READ COMMITTED：在 REPEATABLE READ 或 SERIALIZABLE 下，同一流的并发追加以序列化失败报错。`Claim` 锁住的位置行同样持有到读者的事务结束；`Position` 不取这把锁，也不等它。

`Changed` 与各个方法都可以从任意协程调用。后台循环（清理、轮询，PostgreSQL 上的监听，SQLite 上的唤醒）在启动阶段开始，在停止阶段结束，停止阶段先结束它们，再关闭监听连接。停止阶段的上下文先结束时，稍后的停止或关闭调用仍会等待循环结束并关闭监听连接。后台语句在本模块自己的上下文下执行，不借用调用方的连接；只开一条连接的 SQLite 库上，后台语句等调用方的事务放开那条连接，追加本身不等后台。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 模块登记、配置与流声明的校验 | 已实现 | `pkg/changelog/db/module.go` `Module`、`pkg/changelog/db/streams.go` `collectStreams` |
| 追加、读取与最新位置 | 已实现 | `pkg/changelog/db/log.go` `Append`、`Read`、`Latest`、`Changed` |
| 按 `Key` 过滤的读取与它的索引 | 已实现 | `pkg/changelog/db/keyread.go` `ReadByKey`、`NewestByKey`、`pkg/changelog/db/migrations` `0002_changelog_entries_key.sql` |
| 设起点 | 已实现 | `pkg/changelog/db/start.go` `StartAfter` |
| 读者位置的认领与写下 | 已实现 | `pkg/changelog/db/positions.go` `Claim`、`Commit` |
| 读者位置的只读查询 | 已实现 | `pkg/changelog/db/positions.go` `Position` |
| 提交之后的唤醒 | 已实现 | `pkg/changelog/db/signals.go` `pollLoop`、`watchLoop`、`pkg/changelog/db/listen.go` `listenLoop` |
| 按保留期清理 | 已实现 | `pkg/changelog/db/sweep.go` `sweepOnce`、`sweepLoop` |
