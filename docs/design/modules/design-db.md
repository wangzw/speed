# db

`pkg/db` 位于 `core`、`config` 与 `log` 之上、全部访问数据库的[模块](../../glossary.md)之下：它按配置建立连接，交付一个装好各模块声明的 GORM（[REF-gorm](../../references.md)）插件的句柄，并在 `Migrate` 阶段统一施加各模块声明的迁移。租户过滤、审计、迁移的编写与反向迁移都不归它：租户过滤与审计经插件扩展点接入，迁移的编写与反向迁移属于声明迁移的模块；事务由调用方用 GORM 的 API 或本模块的 `Transact` 开启。读职责清单前可以持有的心智模型是：本模块交出的是一个已装配、已迁移的数据库句柄，所有访问库的模块在它之后构造并共用它；额外的库由调用方自己 `Open`。

按正文次序，第一遍覆盖职责与非职责，划定插件能力的边界；外部接口契约给出 `Database`、`Connection`、`Transact`、`Migrations` 与 `Plugin` 的接口与字段；依赖与 UML 图是查阅用的；核心数据结构给出迁移记录表与方言，核心算法与流程开头的走查跟一次首次启动从建表到逐条施加迁移；错误与失败语义、并发与事务边界留作最后自检，覆盖启动期失败与事务、等锁的边界；扩展点说明新增方言与插件要满足什么，实现状态只回答某项能力落在代码的哪里。

## 职责

- 依据配置建立到数据库的连接，交付给需要访问库的模块。
- 承担不需要上层概念的语句级横切能力：软删除与字段级加密（[ADR-db-plugin-scope](../../adr/adr-db-plugin-scope.md)）。
- 安装各模块声明的 GORM 插件，装完才交付连接。
- 收齐各模块声明的迁移集，在 `Migrate` 阶段按依赖序应用，并记录已施加的部分使重复启动幂等。
- 答出一个库已施加了哪些迁移、这个二进制声明了哪些迁移，供宿主在装配之外查询；在施加之前报出库里有记录而没有任何已登记模块声明的迁移，并在第一条待施加的迁移之前调用宿主声明的迁移前步骤。
- 提供自建额外连接的途径，供访问交付的那个库之外的库。
- 提供在有界等待内取一条连接的途径，供模块在交给它的句柄上发出自己的语句（[ADR-db-waits](../../adr/adr-db-waits.md)）。
- 在连接池之外为调用方开一条监听连接，接收 PostgreSQL 在事务提交时送出的通知（[ADR-db-listen](../../adr/adr-db-listen.md)）。
- 收集写在事务里的模块留给提交之后的工作：最外层事务经 `Transact` 提交之后按登记次序执行，回滚时丢弃；开事务之后要自己安排次序的一方经 `WithAfterCommit` 收集，自己执行或丢弃（[ADR-db-after-commit](../../adr/adr-db-after-commit.md)）。
- 关闭连接，释放连接池中的全部连接，并在界内等在用的连接归还。
- SQLite 实现另提供两项不经装配的文件运维：离线的完整性检查与一致快照。

本功能目录由接口包与实现子包组成：`pkg/db` 根包提供功能接口、资源类型与各子包共用的逻辑，自身不注册模块；`pkg/db/postgres` 与 `pkg/db/sqlite` 各注册一个模块，模块名为 `db.postgres` 与 `db.sqlite`，交付同一个功能并各自声明排他。模块名是它在诊断输出与启用结果查询中的身份，与它的配置命名空间同名。下文的“本模块”指其中被启用的那一个。

本功能目录是 GORM 的封装，接口直接用 `*gorm.DB` 表达（[ADR-module-packaging](../../adr/adr-module-packaging.md)）。查询构造、模型映射、关联加载与事务 API 都由 GORM 提供，本模块在其上只加提交之后的工作这一层。

### 非职责

一种横切能力落在本模块之内还是之外，判据是它除了这条语句本身，还需不需要一个产生于依赖图上层的概念（[ADR-db-plugin-scope](../../adr/adr-db-plugin-scope.md)）。

- **不认识租户，不按租户过滤。** 按租户过滤要知道当前是哪个租户，而租户标识产生于本模块之上。租户隔离由[租户模块](tenant/design-tenant.md)实现，它定义自己的模型约定并声明相应的插件，经本模块的插件扩展点接入。
- **不提供审计。** 它要知道执行变更的一方是谁、记录写到哪里去，它们都产生于本模块之上，同样经插件扩展点接入。本模块不读取认证身份：本文称“执行变更的一方”，泛指发出这条语句的调用方，与[认证](authn/design-authn.md)身份上的实际操作者不是同一个词义（该文术语表有界定）。
- **软删除不记录删除者。** 删除时间本模块自己就能给出，删除者是执行变更的一方的身份，落在判据的另一边；需要它的宿主在自己的插件里补。
- **不传递事务句柄，不识别别处开启的事务。** 事务句柄由调用方自己传给它调用的模块，本模块不提供传递它的通道。经 GORM 直接开启的事务里登记提交之后的工作被拒绝，`Transact` 里经 GORM 直接开的保存点不约束其中的登记，本模块也不在驱动层观察提交（[ADR-db-after-commit](../../adr/adr-db-after-commit.md)）。
- **不承载运行期可变的参数。** 判据见 [ADR-config-scope](../../adr/adr-config-scope.md)：数据库可用之前被需要，或塑造启动结构、改变要重启；连接信息在其列，随后可调的参数不在。
- **额外的连接不进装配。** 经 `Open` 建立的连接不由本模块持有、不施加迁移、不参与依赖定序，也无法被别的模块按功能取用；它是调用方自己的东西（[ADR-db-multiplicity](../../adr/adr-db-multiplicity.md)）。`Listen` 开的监听连接同样不由本模块持有，由调用方关闭（[ADR-db-listen](../../adr/adr-db-listen.md)）。
- **不编写任何迁移。** 表属于声明它们的模块，本模块只应用。
- **不提供反向迁移。** 迁移只有前进方向。撤销一次已施加的变更，由声明它的模块写一条新的前进迁移完成，本模块不认识“回退到某个版本”这件事。
- **不安排检查与快照。** 何时检查、何时快照、保留几份、旧快照怎样清理，是宿主的运维策略；SQLite 实现只给出检查与快照这两个动作（见外部接口契约的 SQLite 文件的运维）。

## 外部接口契约

**交付的功能**。功能标识的元素类型必须是接口，而 `*gorm.DB` 是具体类型，因此交付的是一个窄接口，由它给出句柄：

```go
type Dialect string

const (
    Postgres Dialect = "postgres"
    SQLite   Dialect = "sqlite"
)

func (d Dialect) MaxBindVariables() int

type Database interface {
    DB() *gorm.DB
    Dialect() Dialect
    BlindIndex(plaintext string) string
    Open(ctx context.Context, dsn string) (*gorm.DB, error)
}

func Close(*gorm.DB) error

func CloseWithin(handle *gorm.DB, wait time.Duration) error

type ConnectionsHeldError struct {
    Remaining int
}

func OpenedFrom(*gorm.DB) (*gorm.DB, bool)

func Connection(ctx context.Context, handle *gorm.DB, wait time.Duration, fn func(session *gorm.DB) error) error

func PoolOf(session *gorm.DB) *sql.DB

func Listen(ctx context.Context, database Database, channel string) (Notifications, error)
```

本模块的产物经 `DB` 返回的句柄，已装好构造它的那次 `New` 收取的插件：驱动里的 `New` 按启用集收取，宿主在驱动之外对尚未消解的注册表调用的 `New` 收取那个注册表里全部已登记模块的声明（见插件的安装）；宿主预置的实例须是本模块的产物，见本模块自身的阶段行为。`Dialect` 供调用方在原生 SQL 上按方言分支：占位符写法与函数名在方言之间有差异，GORM 的查询构造器屏蔽了这部分，绕过它写的语句没有。`MaxBindVariables` 给出这个引擎一条语句能带的绑定变量的上限：SQLite 是 32766，PostgreSQL 是 65535，不认得的方言是 0。上限是引擎的事实，本模块不在连接上调低它，宿主自己调低了的以宿主的值为准。按上限分块执行 `IN` 查询并合并结果的辅助函数不归本模块：它属于查询构造，排序、分页、去重怎样合并也因调用方而异；批量插入用 GORM 的 `CreateInBatches`。方言的取值同时是迁移集中子目录的名字，新增一种方言即在这个集合里增加一个取值。

实现子包的交付声明写作 `Provides: []core.Provision{{Token: (*Database)(nil), Exclusive: true}}`，排他即由此而来。

取用写作 `core.Resolve[db.Database](reg)`。访问库的模块在 `Requires` 中声明 `(*db.Database)(nil)`，因而排在本模块之后构造，此后每个阶段也都排在本模块之后，它自己的 `Migrate` 回调在迁移施加之后运行。依赖方的 `New` 不在其列：全部模块的 `New` 都早于第一个 `Migrate` 回调（见 [core](design-core.md)），首次启动时在 `New` 里读写自己的表会碰上表还不存在，读写库的工作要放在它自己的 `Migrate` 回调或其后的阶段里。

**额外的连接**。经模块机制交付的那个库（配置给出的，或宿主预置的）是唯一能被 `Requires` 声明和 `Resolve` 取用的；访问别的库（只读副本、另一个系统的库、一次性的数据来源）用 `Open` 自建。

从本模块构造的实例自建的连接与交付的那个连接在装配上一致：同一个方言，同样装好已声明的插件与加密序列化器，语句经同一个 logger 写出（见日志一节）。换一个库不会因此失去它们，代价是连不了另一种引擎的库：那要求那个引擎的实现也被启用，而排他不允许。宿主预置的实例若不是本模块构造的，在 `Migrate` 被拒收；拒收之前（推进不到 `Migrate` 的驱动全程都在这之前）从这样的实例自建的连接怎样装配，取决于那个实例自己的 `Open`（见本模块自身的阶段行为）。

它沿用同一份连接池参数：`max-open-conns` 这些输入项作用于本模块建立的每一个连接，不只是交付的那个。需要别的池结构的调用方，这里没有旋钮。定位符指向只属于单条连接的库时例外，见配置一节。

`Open` 收到的定位符为空白时判 `ErrConnectFailed`，与交付侧的 `dsn` 是同一条规则：一个连接必须说得出它连的是哪个库（[ADR-db-multiplicity](../../adr/adr-db-multiplicity.md)）。要一个临时库的调用方写 `:memory:`，这样的句柄按配置一节的例外只开一条连接。

它不施加任何迁移。迁移集是各模块声明给交付的那个库的，第二个库的 schema 由调用方保证，缺表的表现是运行期的查询失败。

插件自己的表也只在交付的那个库里，所以自建的连接比交付的那个多带一样东西：一个标记，记着它是从哪个交付句柄建出的。`OpenedFrom` 读这个标记：对自建连接派生出的每个会话（`WithContext`、`Session`、事务）答出那个交付句柄，对交付句柄本身及其会话、对不经本模块 `Open` 建出的句柄不作答。插件实例被多个句柄、乃至同一进程里的多个注册表共用，从一个会话上读不出它的来历，这个回答因而由建出连接的本模块给出。在语句所在的会话上写入自己的表的插件据它把那一行写到交付的库里，审计的语句捕获即是（见 [audit](audit/design-audit.md) 的语句级捕获）。标记在安装已声明的插件之前装上，插件的 `Initialize` 同样问得到。

标记存放在句柄的插件表里。派生出的每个会话都按引用共用这张表，标记因而跟着连接走：调用方的 `WithContext` 换掉上下文、一条新语句换掉设置，都不影响 `OpenedFrom` 的回答（[ADR-db-multiplicity](../../adr/adr-db-multiplicity.md)）。

它也不由本模块持有：自建的连接有自己的连接池，与交付的那个互不相干，调用方在自己的 `Close` 阶段用包级的 `Close` 释放它。`Close` 是包级函数而不是 `Database` 的方法，因为关闭一个句柄用不到本模块的任何状态；它可重入，重复调用不报错，传入 nil 同样返回 nil，`Open` 失败时调用方那条 `defer` 照样会执行。漏关就是连接泄漏，本模块无从代为释放。

`Close` 关掉连接池就返回：空闲的连接当即关闭，在用的连接（开着的事务、没关的结果集、`Connection` 钉住的那条）归还时才关，`Close` 不等它们。要在返回时确知库不再被这个句柄的连接持有，例如释放目录锁、复制库文件之前，用 `CloseWithin`：它同样关掉连接池，再在 `wait` 之内等句柄打开的连接全部关闭。等到了返回 nil；到时仍有连接没有归还，返回 `*ConnectionsHeldError`，`Remaining` 是还开着的连接数，`errors.Is(err, context.DeadlineExceeded)` 成立。`wait` 不为正时它与 `Close` 相同；它同样可重入，传入 nil 返回 nil。本模块的 `Close` 回调对交付的句柄就这样等，界是配置一节的 `close-wait`。

**有界的连接**。模块替调用方在库上发出的语句（插件写自己的行，订阅方在发布方的协程里读表，经交付句柄读表作答的调用）可能在调用方开着的事务里、或在它迭代结果集的循环里被调到。那时调用方占着池里的连接：只开一条连接的库上占着唯一的那条（见配置一节），更大的池在每条连接都被这样占着时处境相同。这样一条语句去池里取连接，等的是调用方，而调用方在等它返回，一直等到语句的 `ctx` 到期，没有时限就永远等下去。这类语句经 `Connection` 取连接（[ADR-db-waits](../../adr/adr-db-waits.md)）。

`Connection` 在 `wait` 之内从句柄背后的连接池里取一条连接，在钉住这条连接的会话上、在 `ctx` 下运行 `fn`；由这个会话派生的会话与事务（`WithContext`、`Session`、`Begin`、`Transaction` 与事务里的保存点）都在这条连接上。GORM 在句柄打开时的那个池上建出的东西不在：以 `PrepareStmt` 派生的会话，以及事务的 `DB` 交回的 `*sql.DB`。它们的语句像句柄上的任何语句一样去那个池里取连接，这段等待没有界，只开一条连接的库上等的正是 `fn` 占着的那条连接。取不到连接时返回的错误包着 `context.DeadlineExceeded`，而调用方自己的 `ctx` 还没结束，调用方据此把“界到了”与自己的取消分开。`ctx` 带着更早的期限时，界随它收短。

`PoolOf` 交回一个会话的语句所落的连接池：句柄自己的池，事务开启所在的池，或者 `Connection` 取出那条钉住的连接的池；都不是时交回 `nil`。比较连接池的调用方凭它认出经 `Connection` 交来的会话。钉住的会话本身不向 GORM 交出池，在它上面调 `DB()` 与 `Connection` 照旧失败，由它派生的一切都留在那条连接上。

句柄的 `ConnPool` 是 `*sql.DB`，或经 `gorm.GetDBConnector` 交出一个（GORM 的预编译语句池就是）都从那个池里取，不论是不是本模块打开的，宿主用 `gorm.Open` 自建的句柄、测试替身交出的句柄都算。句柄已经在一条连接上时（一个事务，一个已钉住的会话，`fn` 自己拿到的会话也在其内）`fn` 就在这个句柄上运行，什么也不等。`ConnPool` 包装了连接池、却不经 `GetDBConnector` 交出它时，本模块认不出背后的池，`fn` 同样在这个句柄上运行，它的语句取连接的等待没有界；宿主的包装实现 `GetDBConn`，就在界内。

**界只管取连接。** `fn` 的语句等别的连接占着的锁，照引擎自己的设置等，`Connection` 不读、不设、不放回等锁设置（见并发与事务边界）：SQLite 上每一条语句至多等连接的忙等时限，方言默认 5 秒（定位符可改），写语句先在进程内排队，排队与之后的等锁合计在这个时限之内，语句带着会结束的上下文时，上下文结束会以它的错误结束这段等待；PostgreSQL 上等到 `ctx` 结束，或由会话的 `lock_timeout`（一条语句等的每一把锁各计一次）、`statement_timeout`（整条语句）结束，它们都来自定位符或服务端，都不设时一直等到锁放开。一次调用的等锁不合计：`fn` 发几条语句，每条各按引擎自己的规矩等。等锁到时，那条语句以引擎自己的错误失败，SQLite 的 `SQLITE_BUSY`（上下文结束时是上下文的错误），PostgreSQL 的 `lock_not_available` 或语句超时；经 GORM 报回时，前两者带 `ErrBusy`，语句超时与上下文的错误不带（见等锁放弃）。

**界是失败而不是答案**（[ADR-db-waits](../../adr/adr-db-waits.md)）。只开一条连接的库上、调用方的事务里，经 `Connection` 的调用等满 `wait` 才失败，这段时间里调用方的事务与那条连接都被占着；一次本可以据表作答的调用，这时得到的是一个既不是答案、也不是拒绝的失败。要它作答，调用方先放开占着的连接：提交事务、关掉结果集。调用方的事务占着的是锁而不是连接时（SQLite 文件库上，不以 `DEFERRED` 开启的事务从开启起就占着写锁，读没读过、写没写过都一样，其余情形见并发与事务边界）经 `Connection` 的语句等的同样是调用方，只是这一段不在界内：SQLite 文件库上，带着会结束上下文的语句等到忙等时限或上下文结束才失败，替调用方写的事务与事务外的写在开启或执行之前排在调用方之后，等满忙等时限以 `SQLITE_BUSY` 失败，或在调用方的上下文结束时以它的错误失败（定位符让事务以 `DEFERRED` 开启时，先读后写的那一种当即失败，见并发与事务边界），PostgreSQL 上写调用方写过的那一行，`ctx` 没有期限、会话又没有 `lock_timeout` 与 `statement_timeout` 时永远等下去。

`fn` 返回或 panic 之后，它在这条连接上开着的事务都在这条连接上回滚，没关的结果集都关掉，连接再回到池里；panic 照旧传给调用方。`fn` 要提交的事务得在返回之前提交。`fn` 的会话钉在一个包装了那条连接的连接池上，它的 `Statement.ConnPool` 不是 `*sql.Conn`，事务开启后语句都在那个 `*sql.Tx` 上，保存点与回滚到保存点照 GORM 的写法。`fn` 自己的错误原样返回。`wait` 不为正时拒绝，句柄为 nil 时同样拒绝，`fn` 都不运行。

**提交之后的工作**。写在调用方事务里的模块，有的工作要等这个事务提交之后才做，回滚时不做，例如提交之后才递增进程内的变化序号，等待方醒来才读得到这次变化。本模块用挂在 `context` 上的承接方收集这些工作（[ADR-db-after-commit](../../adr/adr-db-after-commit.md)）：

```go
var ErrNoAfterCommit = errors.New("db: no one will run this function after a commit")

func AfterCommit(ctx context.Context, fn func(context.Context)) error

func Transact(ctx context.Context, handle *gorm.DB,
    fn func(ctx context.Context, tx *gorm.DB) error, opts ...*sql.TxOptions) error

type Pending struct{ /* 未导出字段 */ }

func WithAfterCommit(ctx context.Context) (context.Context, *Pending)
func (p *Pending) Run(ctx context.Context)
func (p *Pending) Discard()
```

承接方有两种：`Transact` 开的事务，以及 `WithAfterCommit` 建的 `Pending`，后者由持有它的一方在提交之后 `Run`、回滚时 `Discard`。开事务的一方经其中之一开启，写在事务里的模块只调 `AfterCommit`。

`AfterCommit` 把 `fn` 交给 `ctx` 上最近的承接方。`ctx` 上没有承接方、承接方已经结束（提交、回滚、`Run` 或 `Discard` 之后），或者 `Transact` 判定外层事务不归它时，返回包着 `ErrNoAfterCommit` 的错误，不登记；调用方照例把这个错误从事务函数返回，写入随之回滚。`fn` 为 nil 是没有工作，返回 nil。承接方加锁，`fn` 里起的协程也可以登记：同一协程里的登记次序就是执行次序，不同协程之间不保证。

`Transact` 在不处于事务中的句柄上开事务，判据与 GORM 自己的相同：`Statement.ConnPool` 是非 nil 的 `gorm.TxCommitter` 即在事务中。它新建一个承接方，挂进交给 `fn` 的 `ctx`；这个 `ctx` 由 `ctx` 参数派生，经 `WithContext` 成为 `tx` 的语句上下文，替换句柄原来的语句上下文。`fn` 返回 nil 且提交成功后，它在自己的协程里、返回之前按登记次序把函数各执行一次；`fn` 出错、panic（回滚之后照旧向上 panic）或提交失败时全部丢弃，返回那个错误。提交之后连接已回到池里，函数在同一句柄上读得到刚提交的行，只开一条连接的库与经 `Connection` 钉住的会话都一样。

`Transact` 在已处于事务中的句柄上开 GORM 的保存点。`ctx` 或句柄的语句上下文里有属于这个事务的承接方时，内层另建一个子承接方：保存点成功后把它的函数按登记先后并入外层，保存点回滚时丢弃，函数因而只在最外层提交之后执行。`Transact` 建的承接方按 `ConnPool` 是否同一个值判定是否属于这个事务，动态值不可比较时当作不属于；`Pending` 不绑事务，由持有方担保，经 GORM 直接开的事务里嵌套的 `Transact` 因此并入 `ctx` 上的 `Pending`。没有这样的承接方时（外层是 GORM 直接开的事务，或 `ctx` 带的是另一个事务的承接方），`fn` 拿到标为无人承接的 `ctx`，其中的登记报 `ErrNoAfterCommit`，不会挂到别的事务上。PrepareStmt 会话上的事务对提交之后的工作是外来事务：`Transact` 的 `tx` 经 `tx.Session(&gorm.Session{PrepareStmt: true})` 派生的句柄，`ConnPool` 是 GORM 另包的一层，与 `tx` 的不是同一个值，同一事务的判定认不出；经 GORM 直接在 PrepareStmt 会话上开的事务，`ctx` 上没有承接方。在这两种事务里，包括其中嵌套的 `Transact`，登记都报 `ErrNoAfterCommit`，不静默丢弃；要在其中登记，不用 PrepareStmt 会话。保存点成功而外层承接方已经结束时，`Transact` 返回包着 `ErrNoAfterCommit` 的错误。在另一个不处于事务中的句柄上，`Transact` 开的是独立事务，它的函数在它自己提交之后执行。

`Pending` 用在两种场合：一是写在调用方交来的事务里、按 `...Tx` 约定把后续工作作为交回的 `after` 闭包交给调用方的方法；二是开事务之后还要按自己的次序做别的事的一方，例如[账户模块](authn/design-authn-account.md)提交之后先发事件、再执行这些工作、再调钩子。`Run` 用持有方给的 `ctx`；`Run` 与 `Discard` 都结束承接方，之后的登记报 `ErrNoAfterCommit`，重复调用不再执行任何函数。

函数拿到的 `ctx` 是最外层 `Transact` 交给 `fn` 的那个：带着调用方 `ctx` 的值，承接方已经结束，在其中再登记报 `ErrNoAfterCommit`。这个 `ctx` 可能已经取消或过期，要做完的函数自己 `context.WithoutCancel` 并自设上限。函数不交回错误，失败由登记它的一方处理，本模块不写错误文字。一个函数 panic 时，本模块经 `log.FromContext(ctx)` 写一条 Error 记录，消息是 `db: a function registered to run after a commit panicked; the functions after it still run`，属性 `panic` 是 panic 的值、`stack` 是恢复处的调用栈；其余函数照常执行，`Transact` 仍返回 nil：提交已经生效，无从回滚。这条记录经 `ctx` 的 logger 写出，不经本模块持有的 logger，不带 `module` 属性，也不是日志一节的语句记录。不承诺的部分见并发与事务边界。

下例中开事务的一方经 `Transact` 开启，写在它事务里的模块写完之后登记递增 [loop](design-loop.md) 的变化序号 `loop.Sequence`：

```go
err := db.Transact(ctx, database.DB(), func(ctx context.Context, tx *gorm.DB) error {
    return agents.Record(ctx, tx, change)
})

func (m *Agents) Record(ctx context.Context, tx *gorm.DB, c Change) error {
    if err := tx.Create(&c).Error; err != nil {
        return err
    }
    return db.AfterCommit(ctx, func(context.Context) { m.changes.Bump() })
}
```

**监听连接**。PostgreSQL 的通知只送到执行过 `LISTEN` 的会话，接收它要一条长期占着的连接。`Listen` 用交付实例的定位符在连接池之外开这样一条连接，对 `channel` 发出 `LISTEN`，交回 `Notifications`（[ADR-db-listen](../../adr/adr-db-listen.md)）：

```go
type Notifications interface {
    Wait(ctx context.Context) (payload string, err error)
    Close(ctx context.Context) error
}
```

`Wait` 等到这个频道上的下一条通知，交回它的内容；`ctx` 结束时以它的错误返回。以别的错误返回时连接已不可用，调用方关闭它、重开一条，并且要假定断开期间的通知已经丢了。`Close` 结束监听并关闭连接，可重入。两个方法不能并发调用，由一个协程持有它。通知在发出它的事务提交时送达，事务回滚则不送。

这条连接不进连接池，不受 `max-open-conns` 等池参数约束，也不由本模块持有，调用方在自己的停止或关闭阶段关闭它。频道名限于小写 ASCII 字母、数字与下划线，以字母或下划线开头，不长于 63 字节，其余一律拒绝。`database` 不是本模块的 `New` 构造的实例，或它的方言不支持通知（SQLite 即是）时，`Listen` 交回包着 `errors.ErrUnsupported` 的错误；开连接或发出 `LISTEN` 失败时交回包着 `ErrConnectFailed` 的错误，同样不回显定位符。`ctx` 只约束开连接与发出 `LISTEN` 这两步。

**软删除**。GORM 自带软删除：模型带 `gorm.DeletedAt` 字段即生效，查询自动排除已删除的行，`Delete` 改为写入删除时间而不是物理删除，`Unscoped()` 绕过这层过滤。本模块封装 GORM，这件事因而随句柄一并交付，模型按 GORM 的约定声明即可；本模块不另造一套标记接口，也不在其上加一层。

物理删除仍然是 `Unscoped().Delete`，本模块不对它设门槛：谁可以物理删除是授权问题，由认识执行变更的一方的那一层决定。

**约束拒绝**。一条语句被唯一约束（主键在内）拒绝时，本模块打开的每个句柄（交付的与 `Open` 自建的）交回的错误上 `errors.Is(err, gorm.ErrDuplicatedKey)` 成立；被外键拒绝时 `errors.Is(err, gorm.ErrForeignKeyViolated)` 成立。每个引擎上是同一条判断，宿主据此把业务唯一键的冲突答成冲突应答，不必 import 驱动（[ADR-db-errors](../../adr/adr-db-errors.md)）。

驱动自己的错误留在同一条错误链上，错误文本也是驱动的原文：`errors.As` 仍取得到 PostgreSQL 的 `*pgconn.PgError`（[REF-pgx](../../references.md)），被违反的约束名就在它上面。这条保证覆盖经 GORM 报回错误的每一条路：模型路径的插入、更新与删除、`Exec`、以 `Raw` 写的 `INSERT … RETURNING` 经 `Scan` 读取、事务里的语句，以及延迟检查的外键在 `COMMIT` 时的拒绝。

只分类唯一约束与外键约束的拒绝。检查约束、非空约束、写了表里没有的列，这些拒绝在各引擎上都保持驱动错误原样，不带任何一个 GORM 哨兵。经 `Row` 的 `Scan` 以及宿主自己迭代 `Rows` 时由 `rows.Err()` 报出的错误来自 database/sql，不经 GORM，也不带分类；要分类就用 `Scan`、`Find` 这类由 GORM 收尾的方法读结果。

哪些驱动错误属于唯一约束或外键约束由方言判断，实现子包经 `Spec.ConstraintViolation` 交给本模块。

**等锁放弃**。一条语句要的锁在别的连接手里，引擎不再等而拒绝它时，本模块打开的每个句柄（交付的与 `Open` 自建的）交回的错误上 `errors.Is(err, db.ErrBusy)` 成立（[ADR-db-errors](../../adr/adr-db-errors.md)）。SQLite 上是结果码的主码为 `SQLITE_BUSY` 或 `SQLITE_LOCKED` 的拒绝，扩展码都在内；PostgreSQL 上是 SQLSTATE `55P03`（等锁超过 `lock_timeout`，或 `NOWAIT` 取不到锁）与 `40P01`（死锁检测选中这条语句）。驱动的错误与它的原文照旧留在链上，覆盖的路径与约束拒绝相同，经 GORM 开启事务的 `BEGIN` 与提交的 `COMMIT` 也在内。语句的上下文结束时，错误是上下文的错误，不带 `ErrBusy`；PostgreSQL 的语句超时（`57014`）也不带，它与对后端的取消是同一个代码。

`ErrBusy` 不区分等满了界与不等就放弃：SQLite 上以 `DEFERRED` 开启、读过之后再写的事务当即收到的 `SQLITE_BUSY` 同样带它。它也不说事务还能不能用：PostgreSQL 上这条语句失败，整个事务随之作废，重试要从开启事务重来。`SQLITE_LOCKED` 也出现在同一条连接自己的冲突上，那时重试无济于事。哪些驱动错误属于这一类由方言判断，实现子包经可选的 `Spec.Busy` 交给本模块；`ErrBusy` 是运行期的类别，不进启动期的哨兵表（见错误与失败语义）。

**字段级加密**。模型字段标注 `gorm:"serializer:encrypted"` 即落库前加密、读出后解密，密钥来自配置。序列化器由本模块注册到 GORM，时机与插件安装相同：建立连接之后、交付句柄之前。

注册到 GORM 的序列化器是进程级的，且不持有任何状态：`schema.RegisterSerializer` 写的是进程级的一张表，而序列化器接口的方法拿到的是一个字段与一个上下文，拿不到 `*gorm.DB`。本实例的密钥由每次装配安装的一条注入回调放进语句的上下文，序列化器从那里取（[ADR-db-encryption](../../adr/adr-db-encryption.md)）。

这条机制有一个必须交代的后果：同进程里两个各自装配的数据库、各持不同根密钥时会不会互相串。不会，且由构造保证：进程级那张表里存的是一个空结构体，没有任何实例状态可串；密钥随每条语句的上下文到达，语句由哪个句柄发出就带哪个句柄的密钥。

**序列化器只在 GORM 经模型字段读写一个值时起作用**，而 GORM 为同一列的写入与读出另有不经模型字段的路径。本模块在写入、查询与取结果集的回调链上补上这个缺口，规则是：指明了模型的语句，要么加解密正确，要么拒绝并点名字段；不把明文写进加密列，也不把密文当作值交出去。不指明模型的语句见下文的边界。

写入侧，经模型本身的写入（`Create`、`Save`、以模型为参数的 `Updates`）由 GORM 调用序列化器。以值而不是以模型给出的写入（`Update(列, 值)`、`Updates(map)`、`UpdateColumn` 与 `UpdateColumns`、从 map 或 map 切片 `Create`、`ON CONFLICT DO UPDATE` 按值给出的赋值、调用方自己写的 `SET` 子句）GORM 原样绑定，本模块在生成 SQL 之前把其中落到加密列的值封装为密文，`Select` 与 `Omit` 排除掉的列不动。更新用的 map 在一份副本上封装，调用方的 map 全程只读：GORM 更新时只读这个 map，同一个 map 因而可以交给并发的多次更新，把密文写进它会让另一次更新把密文当作值再封装一遍。插入用的 map 就地封装、在 SQL 生成之后恢复成原来的明文，因为 GORM 插入之后要把生成的主键写回调用方的 map，这份写回照常保留；同一个 map 交给并发的插入，本来就因 GORM 的这次写回而不安全。落到加密列上而本模块封装不了的值一律拒绝：SQL 表达式与子查询由数据库求值，求值发生在本模块能加密之后；指向不加密列的列引用把那一列的原文带进来。指向另一个加密列的列引用照常放行，例如 upsert 取插入值的 `excluded` 列，那一列本来就是密文。以另一个结构体给出的 `Updates` 按那个结构体自己的字段取值，其中写到加密列而不带 `serializer:encrypted` 的字段会被拒绝：该不该加密由那个结构体的声明决定，本模块只能指出它漏了。

值落到哪一列，按语句所在引擎解析列名的方式判断，而不只按 GORM 认得的名字（[ADR-db-encryption](../../adr/adr-db-encryption.md)）。GORM 按字段名、列名与命名策略解析 map 的键和赋值的列，解析不了的原样写进 SQL，随后决定它是哪一列的是数据库。GORM 写模型的列、写它解析出的列名都加引号，模型的一列因此就是字段声明的那个列名。各引擎解析语句里的名字有各自的规则，已有实现的引擎如下：

- SQLite 比较标识符只折叠 ASCII 字母的大小写，带不带引号都如此。
- PostgreSQL 把不带引号的标识符的 ASCII 字母折成小写，带引号的按引号里的内容原样认，都只保留前 63 字节。

判据是：列名去掉引号之后的最后一段，按语句所在引擎的规则与某个加密列的列名相同，就按那一列封装。规则按引擎写在接口包里（`namesColumn`），语句所在的引擎从句柄上的引擎标记读出；没有给出规则的引擎取 SQLite 与 PostgreSQL 的规则之并，一个名字按其中任一引擎的规则与加密列的列名相同，就认作那一列。在 SQLite 上，`Updates(map[string]any{"eMaIl": v})`、键写成带引号的列名、列为原样文本的 `SET` 子句都落到加密列上，本模块同样封装它们。在 PostgreSQL 上，GORM 加了引号的 `EMAIL` 与自带引号的 `"EMAIL"` 是另一列，照原值写入；原样写入、不带引号的 `EMAIL` 折成 `email`，按加密列封装；与加密列的列名前 63 字节相同的长名字同样落到加密列上。原样文本不是标识符的（表达式、函数调用、PostgreSQL 的 `U&"…"` 转义写法）本模块不解析 SQL，判断不了它落到哪一列，在带加密字段的模型上一律拒绝并点名那一列：它可能正是加密列，放行就是把明文写进去。以另一个结构体给出的 `Updates` 同样按它实际写出的列名判断，那个结构体的字段列名被语句所在引擎视为加密列时，照样被拒绝。

模型自己也可能在加密字段之外另有一个不带标签的字段，列名被语句所在引擎视为那个加密列：在 SQLite 上，例如只差大小写；在 PostgreSQL 上只差大小写的两个列名是两列，各写各的，不在此列。经模型结构体的写入把加密字段与那个不带标签的字段写成同一条语句里的两列，SQLite 插入时留第一个值、更新时留最后一个，哪个落进加密列取决于字段的声明次序，明文因而可能被存下。写出这样一个字段的模型写入，即从模型插入（`ON CONFLICT` 在内）、`Save`、以模型类型的结构体为参数的 `Updates` 与 `UpdateColumns`，一律拒绝，并点名加密字段与那个不带标签的字段；`Select` 与 `Omit` 把它排除在外的照常执行，写出与否按 GORM 的取舍判断：插入经 GORM 绑定每一列的那个字段写出每个未被排除的列，默认值由数据库给出的字段（绑定到列与否）只在有一行给了它值时写出；更新写出被 `Select` 点名的与值不为零的。以 map 按这个字段写入不在此列：那一列在语句里只有这一个值，按列名的判据封装。

两个字段声明同一个列名时（嵌入结构体里有一个与模型自己的字段同列的字段，就是这样）GORM 把这一列绑定到其中一个：路径更短的那个，路径一样长时先声明的那个。这一列此后只经它读写，另一个字段不写出，也就不是这一列的第二个值；默认值由数据库给出、又有一行给了它值的除外，那时它被写出，按不带标签的同列字段的拒绝规则拒绝。字段名相同的两个字段在报错里以它们在模型里的路径区分，例如 `Customer.Email` 与 `Customer.Contact.Email`。

加密字段也可能输掉它的列：GORM 把那一列绑定到一个不带标签的字段，序列化器从不运行。经模型写入时存下的是那个字段的明文；按值写入即便由本模块封装，GORM 也把写入的值设回调用方模型上那个不带标签的字段；读出时库里的内容（密文在内）被当作那个字段的值交出。经这个模型写到或读到这一列的语句因此一律拒绝，写入的各种形态与扫进模型的读取都在其内，报错点名加密字段与 GORM 绑定的那个字段；避开这一列的语句照常执行。

读取侧，扫描进模型、或进一个对应字段带同一标签的结构体，由序列化器解密。查询链上目标在执行前已知的读取（`Find`、`First`、`Take`、`Pluck` 这一类）若会把加密列扫进 map、扫进对应字段不带标签的结构体、或扫进字符串这样的单值，就拒绝执行并点名字段。读不读这一列依据语句上写明的选择来判断：`Select`、`Omit` 与 `Pluck` 给出的列；避开加密列的读取照常执行。选择里只是一个列名的一项，按 GORM 写进语句的形式、以写入侧同一条引擎规则判断：在 PostgreSQL 上 `Pluck` 一个只与加密列差大小写的字段，读的是另一列，照常执行；写在表达式里的列名按字面找，宁可判为读到。没写选择时，map 与另一个结构体按 GORM 的做法视为读取全部列。

以别名、或在表达式里读到加密列时，结果列换了名字，GORM 按那个名字找接收它的字段：`Select("id, email AS email_index")` 把密文扫进模型自己那个不带标签的字段，扫进模型也不例外。选择里的这样一项，本模块按它的结果列可能叫的名字（调用方写下的别名，写不写 `AS` 都算，`clause.Column` 上单独给出的别名也算；以及函数名，那是 PostgreSQL 给不带别名的函数调用起的列名）在目标结构体上找字段，模型本身与另一个结构体都如此。找到的字段能装文本而不带同一标签时，拒绝并点名字段；装不了文本的字段（计数、长度、是否为 NULL）照常接收。

`Row`、`Rows` 与 `Scan` 把结果集交给调用方自己挑的目标，挑目标发生在本模块最后一个回调之后，语句上看不出列会扫进哪里：扫进模型由序列化器解密，扫进字符串、map 或不带标签的结构体得到的是密文，而且都报告成功。`Row`、`Rows` 与 `Scan` 经过模型、又读到加密列时一律拒绝并点名字段，扫进模型本身也在其内；选择避开了加密列的照常执行，读不读，依据的仍是语句上写明的选择，没写选择视为读取全部列。因此经模型的 `Scan` 与 `Rows` 连扫进模型的读取也用不了，要改用 `Find`、`First`、`Take` 或 `FindInBatches`：它们在执行前就把目标放在语句上，由查询链上的判断核对。拒绝的报错指出应改走 GORM 为序列化器设计的读取路径（[ADR-db-encryption](../../adr/adr-db-encryption.md)）。

`Row` 没有自己的错误返回值：它交回 GORM 行链那一步留在语句上的行，而语句已经失败时那一步不产出行，调用方的 `Scan` 对空指针取值而 panic，说不出原因。被拒绝的 `Row` 因此交回一行专门报出拒绝的结果：它的 `Scan` 与 `Err` 都以拒绝的错误失败并点名字段，扫描的目标不被写入，同一个读取经 `Rows` 与 `Scan` 报的同样是错误。这一行不到达任何库，也不占连接池里的连接，只开一条连接的库在那条连接被占着时同样立即作答。

不指明模型的语句在本模块够不到的地方：原生 SQL（`Raw`、`Exec`），以及只用 `Table` 给出表名的语句。本模块不解析 SQL，这些语句上也没有可查的模型，无从知道哪一列是加密列：读出的是库里存的密文，写入的是调用方给的值：`Table("contacts").Updates(map)` 把明文写进加密列，这一行此后经模型读不出来。读写加密列的语句因此要指明模型，用 `Model`，或以模型本身为参数。

`ScanRows` 不走任何回调链，它为扫描新建的语句只带发起它的句柄自身的上下文。本模块因此把密钥也放在交付句柄与每个自建句柄自身的上下文上，在这些句柄上以及在产生结果集的那个句柄上，`ScanRows` 照常解密；经模型读到加密列的 `Rows` 已被拒绝，这里说的是原生 SQL 与只给表名的结果集。调用方用 `WithContext` 换掉了上下文的句柄不在其列，在那里 `ScanRows` 报错，并指出应在哪个句柄上调用。

加密字段参与不了等值查询：同一明文每次加密的结果不同，`WHERE col = ?` 匹配不上。需要按这样的字段查找时，模型另带一个盲索引列，存放明文的确定性摘要，查询针对那一列。

摘要由 `BlindIndex` 算出。它是 `Database` 的方法而不是包级函数，因为它要用到密钥，而密钥随实例而来：包级设值被架构不变量排除。

未提供根密钥时装配照常完成（见配置一节），而 `BlindIndex` 因此没有可用的子密钥：这时它 panic，没有子密钥就拒绝作答，缺口暴露在调用点上；返回值里不会出现空摘要，也不会用零值密钥计算。

**盲索引列由写入方自己填。** 序列化器作用于单个字段，写不了第二列，本模块因此不会替模型填上它。漏填不报错：那一列留空，按它做的等值查询查不到任何行，而行本身已经正常写进去了：失效的形态是查不到，不是报错。

`BlindIndex` 对传入的字符串原样计算，不做任何规范化。大小写、空白、电话号码的写法这类差异因而必须由调用方在写入与查询两侧以同样的方式抹平；两侧不一致时，摘要不同，查询同样是查不到而不是报错。

字段加密与盲索引不共用密钥，二者各自使用从配置的那一份根密钥确定性派生出的子密钥；宿主因而只管一个根密钥，用途之间互相隔离。

密钥轮换时，退役的根密钥继续用于解密，旧密文因而仍然可读。盲索引没有这条退路：一列摘要只在一个密钥下匹配得上，换了根密钥就要把每一行重算一遍，这件事不由本模块触发。

多副本部署里，换根密钥要分两次发布。配置只在启动时读取，滚动重启期间新旧副本同时在跑：已经把新密钥设为 `encryption-key` 的副本写出的行，还在旧配置上的副本打不开。所以先在所有副本上把新密钥加进 `encryption-retired-keys`，此时它只解密、不写入；全部换完之后，再把它改为 `encryption-key`、把旧密钥挪进退役列表。盲索引从第二次发布起按新密钥计算，已有的摘要在逐行重写之前都匹配不上，这段时间里按盲索引查找查不到那些行。

**迁移集资源**。带表的模块声明它：

```go
type Migrations struct {
    FS fs.FS   // 按方言分子目录，每个子目录内是该方言的迁移文件
}
```

子目录名即方言名。不含当前方言子目录的声明视为该方言下零条迁移，不是错误：一个只支持某一种方言的模块由此表达它不支持另一种。

声明的类型是一个结构体，而不是 `fs.FS` 本身。资源查询按可赋值性匹配：`embed.FS` 满足 `fs.FS`，而国际化资源、模板资源这类声明大多也是 `embed.FS`，以 `fs.FS` 为资源类型会把它们一并收成迁移集。

**迁移的查询**。宿主在装配之外问得到一个库处在什么状态，不必读本模块的记录表，也不必照抄收集规则（[ADR-db-migration](../../adr/adr-db-migration.md)）：

```go
type MigrationRecord struct {
    Module    string
    File      string
    AppliedAt time.Time
}

func AppliedMigrations(ctx context.Context, handle *gorm.DB) ([]MigrationRecord, error)

type PlannedMigration struct {
    Module string
    File   string
    Body   string
}

func DeclaredMigrations(reg *core.Registry, dialect Dialect) ([]PlannedMigration, error)
```

`AppliedMigrations` 只读：在 `ctx` 下先查记录表在不在，在就读出全部记录，按模块名、再按文件名排序，`AppliedAt` 换成 UTC；表不存在时返回空的结果，不建表，也不发出任何写入。查不出表在不在或读不出记录时返回错误，不当作表不存在，也不带任何启动期哨兵；句柄为 nil 时同样返回错误。句柄可以是交付的、`Open` 自建的，也可以是宿主用 `gorm.Open` 配上实现子包的 `Dialector` 自己打开的，后者让宿主在装配之前就问得到。

`DeclaredMigrations` 不碰数据库，也不需要一次驱动：它只读注册表里的描述符，收取全部已登记模块为 `dialect` 声明的迁移，`Body` 是文件的内容。收集、准入与排序与施加时相同（见迁移的应用），出错也相同；它不看本次命令的纳入。一次运行施加的迁移，是它的结果按本次声明集筛过、再去掉已施加的部分，次序不变。

**迁移前的步骤**。宿主的模块声明这项资源，在施加之前做自己的一步（例如给库做快照），或者拒绝施加：

```go
type BeforeMigrate struct {
    Run func(ctx context.Context, pending []PlannedMigration) error
}
```

何时调用、交给它什么，见迁移的应用。

**插件资源**。承担语句级横切能力的模块声明它：

```go
type Plugin struct {
    Plugin  gorm.Plugin
    InForce func(reg *core.Registry) (bool, error)
}
```

本模块原样安装，不解释其内容。

**`InForce` 是声明方为本次运行给出的条件。** 为 nil 时，声明方的模块在本次运行里即安装这个插件；不为 nil 时，本模块在启用集判定之后、建立连接之前以本次运行的注册表调用它：答 `false` 则这条声明不装，交付句柄与 `Open` 建的连接上都没有它；出错判 `ErrPluginFailed` 并点名声明它的模块，此时连接都还没开。本模块不解释条件的含义：条件读哪一项配置、读错了会怎样，都在声明方那一侧（[ADR-db-plugin-scope](../../adr/adr-db-plugin-scope.md)）。审计的语句级捕获即以它读自己的开关（见 [audit](audit/design-audit.md) 的配置）。

同样包一层结构体，理由与 `Migrations` 相同而强度不同：`gorm.Plugin` 要求 `Initialize(*gorm.DB) error`，无关声明不易意外满足它，包装在这里主要是让资源的声明形态一致。

一条声明里没有可安装的东西，即 nil 接口或带类型的 nil 指针（`db.Plugin{Plugin: (*T)(nil)}`，普通 nil 判据挡不住），在收集阶段判 `ErrPluginFailed` 并点名声明它的模块，此时连接都还没开。

**SQLite 文件的运维**。SQLite 实现子包另导出两个函数与四个哨兵，供宿主在装配之前或装配之外检查、快照一个数据库文件：

```go
var ErrCorrupt, ErrIO, ErrUnreadable, ErrHotJournal error

func CheckIntegrity(ctx context.Context, dsn string) error
func Snapshot(ctx context.Context, dsn, target string) error
```

两者都按配置一节的读法读定位符，只取其中的文件名，只接受 SQLite 默认的操作系统 VFS，指定其他 VFS 的定位符直接失败。其余参数（`_pragma`、`_txlock`、`_time_format` 之类）不施加：那些是给交付连接的设置，其中改日志模式的一类会写库，而这两个函数只读源库。宿主因此可以直接传入配置里的 `dsn`。它们各自开一条只读连接，不经本模块的 `New`，不装插件，不写日志，返回之前关掉。只属于单条连接的库（内存库、临时库、私有的 `memdb` 库）与共用的 `memdb` 库没有可供另一条连接读的文件，两者对它们也直接失败。等锁的忙等时限是 5 秒，`ctx` 结束时以它的错误提前结束。

**完整性检查是离线的。** `CheckIntegrity` 跑 SQLite 的 `integrity_check`，库健康时返回 nil。它不改动库文件；库旁边没有 `-wal` 文件时，它一个文件也不新建；有 `-wal` 时，它读其中已提交的内容，不做检查点，只可能新建或更新 SQLite 读 WAL 所需的 `-shm`。它假定检查期间没有别的连接写这个库，有写入时结果没有保证，可能误报损坏。库旁边有热日志（写事务中断留下、下一次以写方式打开时要回滚的回滚日志）时，它不回滚，以 `ErrHotJournal` 失败。长度为零的文件是一个空库，旁边有热日志也如此：`CheckIntegrity` 不打开它，直接返回 nil，旁边的文件原样不动。有两种文件不是可用的库，`CheckIntegrity` 同样不打开，以 `ErrCorrupt` 失败，旁边的文件也原样不动：长度为零、旁边却有一个非空的普通文件 `-wal` 的库，以及长度大于零而不足 100 字节（SQLite 文件头的长度）、旁边又没有热日志的文件（[ADR-db-sqlite-file-shape](../../adr/adr-db-sqlite-file-shape.md)）。库文件经符号链接给出时，看的是链接所指文件旁边的 `-wal`；`-wal` 是空文件、目录或符号链接时不算，库仍是空库。不足 100 字节的文件旁边有热日志时，报的是热日志：它可能是崩溃留下、回滚即可恢复的库。

**快照是一致的。** `Snapshot` 在一个读事务里把源库完整复制到 `target`：内容是某一时刻已提交的全部数据，WAL 里尚未检查点的提交在内，未提交的不在内；复制期间的写入不破坏这份一致。源库处于 WAL 模式时，别的连接照常写；处于回滚日志模式时，快照整个复制过程一直持有共享锁，写方的提交要等复制结束，写方按它自己连接的忙等时限等待，等过了，提交以 `SQLITE_BUSY` 失败。快照不对源库做完整性检查：源库已有的损坏会原样带进快照，要确认快照完好，对它另跑 `CheckIntegrity`。它先写 `target` 所在目录里的一个临时文件，同步到盘后原子改名为 `target`，再同步目录；已有的 `target` 文件整个换成新快照。失败时临时文件删掉，`target` 原有的内容不变。`target` 的上级目录须已存在，本函数不建目录；`target` 是一个目录、与源库是同一个文件、是源库的 `-wal`、`-journal` 或 `-shm`，或者它旁边已有 `-wal`、`-journal` 或 `-shm` 文件时，直接失败，什么也不写。快照文件只允许属主读写。长度为零的源库是一个空库：`Snapshot` 不打开它，直接按与其他快照相同的临时文件、同步与改名规则写一个空的目标文件。源库是上文完整性检查以 `ErrCorrupt` 判定的那两种文件之一时，`Snapshot` 同样不打开它，以 `ErrCorrupt` 失败，不建临时文件，`target` 原有的内容不变。源库只在调用期间打开，库文件的内容不变，不做检查点；源库处于 WAL 模式时，SQLite 读它所需的 `-wal` 与 `-shm` 可能新建在库旁边。

**失败的分类。** 两者的错误按下表包裹至多一个哨兵，驱动的原始错误留在错误链上，`errors.Is` 与 `errors.As` 都可判。不属于下表的失败不包裹哨兵：等锁超时、`ctx` 结束、被拒的定位符、检查结果行的扫描失败、`target` 一侧的失败都是。错误文本点名库文件的路径，不回显定位符的其余部分。

| 哨兵 | 条件 |
|---|---|
| `ErrCorrupt` | 库已损坏（`integrity_check` 报告了问题，或 SQLite 报 `SQLITE_CORRUPT` 或其扩展码），文件不是 SQLite 库（`SQLITE_NOTADB`，或长度大于零而不足 100 字节），文件格式不受支持（SQLite 以 `SQLITE_ERROR` 报 `unsupported file format`），或长度为零的库旁边有非空的普通文件 `-wal` |
| `ErrIO` | 文件打开后读取时的 IO 错误（`SQLITE_IOERR` 或其扩展码，或读文件的系统调用失败） |
| `ErrUnreadable` | 库文件不存在、没有读权限、不是普通文件，路径解析失败（`ENOTDIR`、`ENAMETOOLONG`、`ELOOP`），或打开文件、读取文件信息时的其他系统错误（如 `EMFILE`） |
| `ErrHotJournal` | 库旁边有热日志 |

`integrity_check` 报告问题时，错误文本带上它报出的前几条。这四个哨兵属于 SQLite 实现子包，不进根包的哨兵表：那张表只给启动期的失败分类（见错误与失败语义）。

**驱动名不导出。** 要一条不经装配、不装插件的 SQLite 连接，写 `gorm.Open(sqlite.Dialector(dsn), …)` 之后取 `DB()`：它与交付的连接走同一个驱动、补同样的缺省设置。驱动注册用的名字是内部细节，不是接口的一部分。

**对外接口**。`Database`、`Migrations`、`Plugin`、`Connection`、`PoolOf`、`Listen`、`AfterCommit`、`Transact`、`WithAfterCommit` 与 `Pending` 是本模块与其他模块之间的接口，约束拒绝落在 `gorm.ErrDuplicatedKey` 与 `gorm.ErrForeignKeyViolated` 上、等锁放弃落在 `ErrBusy` 上、无人执行的登记落在 `ErrNoAfterCommit` 上，这些错误类别同属接口；`BeforeMigrate`、`AppliedMigrations` 与 `DeclaredMigrations` 是本模块与宿主之间的接口。`*gorm.DB` 出现在接口上，GORM 的不兼容升级因此直达依赖方，这是封装型模块接受的代价（[ADR-module-packaging](../../adr/adr-module-packaging.md)）。

**配置**。输入项由各实现子包模块声明，**各自挂在自己的命名空间下**：`db.postgres` 与 `db.sqlite`。互斥的实现必须划分各自的输入项路径：清单收集自全部已注册模块，包含本次不会启用的那些，同一路径上的两份声明只要都被 import 就是冲突，且这个冲突在收集阶段检出，早于排他消解（见 [config](design-config.md)）。分开之后，同时 import 多个实现是常态：各个实现各自声明排他，依赖闭包因而不替宿主挑，只取命令树上已经写下的那些。宿主在运行级纳入里点名 `db.postgres` 或 `db.sqlite`，用哪个方言就是哪一个；未点名的实现不进参与集，宿主为它预置了实例的除外（见 [core](design-core.md)）。点名的那个必须配好它的连接信息才能启动，同时点名 `db.postgres` 与 `db.sqlite` 即排他冲突、启动失败；一个都没点名、也没有预置实例，而又有模块依赖数据库功能时，缺提供者、启动失败。

每个命名空间下的输入项相同：

| 键 | 作用 | 默认值 |
|---|---|---|
| `dsn` | 连接定位符，标为敏感 | 无 |
| `max-open-conns` | 连接池的最大连接数 | 25 |
| `max-idle-conns` | 连接池保留的空闲连接数 | 5 |
| `conn-max-lifetime` | 一条连接的最长寿命 | 30 分钟 |
| `slow-statement-threshold` | 慢语句的界：耗时超过它的语句写成 Warn 记录，`0s` 表示不写慢语句记录，不能为负 | 200 毫秒 |
| `encryption-key` | 派生加密与盲索引子密钥的当前根密钥，不短于 14 字节，标为敏感 | 无 |
| `encryption-retired-keys` | 仍用于解密的退役根密钥，标为敏感 | 空 |
| `close-wait` | `Close` 等在用的连接归还的界，`0` 表示不等，不能为负 | 5 秒 |

需要跨进程互斥的实现另有一项 `migration-lock-timeout`，默认 5 分钟，含义见迁移的应用一节；不需要互斥的实现不声明它。它必须为正：零或负的时限让等待只尝试一次，首次启动时除了拿到互斥的那个副本，其余都立即放弃，`Prepare` 因此拒绝它并点名该键。

`slow-statement-threshold` 每个命名空间都声明，负值同样让 `Prepare` 拒绝并点名该键。它只决定哪些语句写成 `slow statement` 记录（见日志一节），`Open` 自建的连接沿用产物的值。界按配置的值与实际耗时比较，不随构建方式换算：带竞态检测（`-race`）构建的二进制里，SQLite 的语句可能慢一个数量级以上，这样构建的装配在所在环境的配置里调高这一项，取多少由宿主定。

把数据库文件留给一个进程的实现另有一项 `exclusive`，布尔值，默认 `false`：只有交出 `Spec.Exclusive` 的实现才声明它，目前是 SQLite；PostgreSQL 没有这一项，写在它的命名空间下会当作未声明的键拒绝。含义见迁移的应用一节末尾。

连接池参数作用于本模块打开的每一个连接，只有一种例外：定位符指向的库只属于打开它的那条连接，SQLite 的内存库与临时库都是如此。这样的句柄只开一条连接、永不替换，不管池参数怎么写。池里每条连接打开的会是各自的库，迁移落在钉住的那一条上，其余连接上的请求找不到表；只开一条是这种定位符唯一说得通的做法。代价是这个句柄上的语句排成一队：那条连接被一个事务或一个没关闭的结果集占着时，同一句柄上的另一条语句要等它归还。在事务回调里、或在迭代 `Rows` 的循环里经外层句柄再发一条语句，因此会一直等到那条语句的 `ctx` 到期，没有时限就一直等下去；事务里的语句要走事务句柄。模块替调用方发出的语句不知道调用方是否正占着这条连接，经 `Connection` 取连接，等不到时在界内失败（见外部接口契约的有界的连接）。认出这类定位符是方言的事，由实现子包经 `Spec.ConnectionScoped` 交给本模块。SQLite 实现照驱动交给 SQLite 的样子、照 SQLite 自己解析 URI 的方式读定位符：驱动把第一个问号之后当作自己的参数，不是 `file:` URI 的定位符在那里截断，`file:` URI 整个交给 SQLite，交出的名字与驱动参数里的 VFS 都是 C 字符串，在第一个 NUL 处结束；SQLite 读到 `#` 为止，名字、参数名与取值里的 `%HH` 先解码，转义出的 NUL 截断它所在的部分，名字为空的参数连同取值跳过，同名参数取最后一个，经哪个 VFS 打开看 URI 的 `vfs` 参数，没有时看驱动参数里的。只属于打开它的那条连接的库按这个读法是：空文件名的临时库；不在共享缓存模式下的内存库，即 `:memory:`（`%3Amemory%3A` 解码后同样是 `:memory:`）或 `mode=memory`；不在共享缓存模式下、经 `memdb` VFS 打开的库，名字只有一个字符或不以斜杠、反斜杠开头。名字长于一个字符、以斜杠或反斜杠开头的 `memdb` 库在进程里的连接之间共用，照配置开池。

**SQLite 实现承诺的定位符键。** 下列驱动参数是本模块对 SQLite 定位符的契约，换驱动时这些键的含义与缺省都不变：`_busy_timeout`，忙等时限，单位毫秒，定位符没给出忙等时限时方言补 5000（驱动的别名 `_timeout` 与 `_pragma=busy_timeout(n)` 都算给出）；`_journal_mode`，日志模式，缺省照 SQLite，文件库用回滚日志，不默认 WAL（[ADR-db-waits](../../adr/adr-db-waits.md)）；`_foreign_keys`，外键检查，缺省照 SQLite，不检查；`_timezone`，写入与读回时间所用的时区，缺省 UTC；`_txlock`，事务的开启方式，缺省见并发与事务边界；`_time_format`，时间存成文本的格式，缺省 `sqlite`；以及原样交给 SQLite 的 `_pragma`。每个键作用于池里的每一条连接，`Open` 自建的连接也一样，结果与这些键在定位符里的书写顺序无关；同一项设置以两种写法同时给出时哪一个生效，不在承诺之内。`_timezone` 缺省为 UTC：写入的 `time.Time` 先换到 UTC 再按 `_time_format` 存成文本，读回的 `time.Time` 处于 UTC，与 PostgreSQL 的 `TIMESTAMPTZ` 一致；定位符写了别的时区就照它。库里已经存下的别的偏移的文本不改写，读回时同样换到 UTC。这些设置不另设结构化的输入项：同一项设置有两处来源就要定优先级，而驱动已经把这些键逐一作用于每条连接。

**SQLite 实现拒绝把连接放进共享缓存模式的定位符**（[ADR-db-waits](../../adr/adr-db-waits.md)）：按定位符的读法，最后一个 `cache` 参数为 `shared` 的 `file:` URI，内存库（`file::memory:?cache=shared`）、`memdb` 库与文件都在其内，写在 `#` 之后的参数不算；临时库不进共享缓存，不在其内；不是 `file:` URI 的定位符，参数由驱动截掉，不进共享缓存。交付的库与 `Open` 自建的连接一样，都以 `ErrConnectFailed` 失败，错误点明共享缓存模式而不回显定位符。共享缓存里，一条连接等缓存里另一条连接占着的表锁，驱动经 `sqlite3_unlock_notify` 一直等到那条连接的事务结束，忙等时限不约束这段等待，只有语句的上下文结束会以它的错误结束它；上下文没有期限时任何界在那里都不成立：替调用方发出的语句在调用方的事务之外取了另一条连接，就会一直等调用方。只属于进程自己的内存库写 `:memory:`，本模块只为它开一条连接；多条连接共用的库用文件。

`dsn` 不写入日志，帮助输出也不回显：它承载凭据。本模块另把它登记为日志的字面量匹配器，见日志一节的凭据的登记。各方言的 `dsn` 形态本就不同，服务器地址与文件路径不是一回事，键名随实现分开与此一致。

`encryption-key` 未提供时序列化器照常注册，此后任何一次加解密都失败。本模块无从在启动时判断这是不是缺陷：哪些模型带加密字段，GORM 要到第一次用到那个模型才解析，而那发生在启动之后。

根密钥提供了却用不了时，装配失败并点名该输入项。退役列表里短于 112 位的一项在 FIPS 140-only 模式下被 `hkdf.Key` 拒绝派生，属于这一类；补救是换一个更长的密钥，或退出那个模式。

`encryption-key` 短于 112 位（14 字节）时装配失败并点名该输入项，不论是否处于 FIPS 140-only 模式。这个下限是 NIST SP 800-131A（[REF-nist-sp-800-131a](../../references.md)）定的最低安全强度，也是 `hkdf.Key` 在 FIPS 140-only 模式下对输入的要求，FIPS 140-only 模式与其余模式因此接受同一批根密钥。更短的根密钥照样派生得出子密钥，可逐个试遍它那个长度的取值，就能找到它，封装在它下面的列等于明文，而每一次写入都报告成功。下限只约束当前根密钥：退役的根密钥只解密、不写入，拒绝一个短的退役密钥，等于让正在换掉它的部署读不出它封装过的行。

只含空白字符的 `encryption-key`，以及退役列表里为空或只含空白的一项，同样判装配失败并点名该输入项。它们派生得出子密钥，可谁都猜得到，封装在它下面的列等于明文，而每一次写入都报告成功；模板替换成空白留下的正是这样的值。除此之外根密钥逐字节使用，两端的空白也算在内：裁掉它会改变每一个密钥带尾随换行的部署的子密钥，已封装的列随之全部打不开。各副本的密钥只要差一个字节，失败出现在第一行打不开的数据上，不是静默的。

`dsn` 未提供时启动失败，错误点名该输入项，而不是照常启动：被运行级纳入的模块必须启动。数据库功能排他交付，依赖闭包不替宿主挑，命令树只在宿主点名这个实现时才把它纳入参与集：点名即承诺，连接信息不可省（不写命令树的调用方走 `Run` 入口，已登记的每个数据库实现都在参与集里，`db.postgres` 与 `db.sqlite` 都登记时这条命令启动不起来，没有“不写进命令树”这一步），不需要数据库就不把任何实现写进命令树，写进来就必须把它配好（[ADR-module-enablement](../../adr/adr-module-enablement.md)）。

只含空白字符的 `dsn` 等同未提供，同样启动失败并点名该键。

**日志**。本模块构造的句柄与从它自建的连接都携带本模块装上的 GORM logger（宿主预置的实例不是本模块构造的，则不在此列，见本模块自身的阶段行为）：语句的记录经日志模块的 `*slog.Logger` 写出，写出的内容里没有语句绑定的或读出的值，每个引擎上相同（[ADR-db-logging](../../adr/adr-db-logging.md)）。

**logger 的来历。** 本模块对 `Logger` 功能声明可选依赖，`New` 在打开连接之前取用它，产物持有取到的那一个。日志模块交付了该功能时，取它按本模块名交出的 `Named` logger，它绑着一个 `module` 属性，取值是本模块名，`db.postgres` 或 `db.sqlite`；装配没有交付它时，取进程根 logger 并盖上同一个属性。每条记录因而都带着它。查找以缺提供者之外的错误失败时启动终止，提供者交不出 logger 时也是（见错误与失败语义）。`Open` 自建的连接不另取 logger，沿用产物持有的那一个：移到别的库上的语句写在交付句柄的语句所在的地方，署同一个模块名。依赖、构造顺序与回退的代价见依赖一节。

**凭据的登记。** 本模块在 `New` 里把配置里承载凭据的值登记为日志的字面量匹配器：`dsn`，以及 `encryption-key` 与 `encryption-retired-keys` 的每一项。登记发生在取得日志功能之后、`Named` 之前，照 [log](design-log.md) 的取用顺序（先取日志功能、再登记、最后 `Named`）`Named` 绑定的模块名属性才会被这条规则约束（[ADR-log-secret-redaction](../../adr/adr-log-secret-redaction.md)）。登记落在根包的 `New` 里，两个方言相同。`dsn` 不写入本模块自己写出的记录是一条纪律，登记是另一件事：进程内别处写出的记录里出现的 `dsn` 也被遮蔽。标记 `Sensitive` 不代为登记：`config` 只约束它自己的输出（[config](design-config.md)）；本模块漏登记则这些值在日志里以明文出现而不报错。

**去向与级别。** 记录写到哪里、从哪一级写、什么格式，是这个 logger 的配置；遮蔽什么，取决于各模块向日志模块登记的脱敏规则。本模块不为它们设配置项，慢语句的界除外，那是配置一节的 `slow-statement-threshold`：装配带着日志模块时，日志配置的 `outputs` 为空表，这些记录不写到任何地方；装配没有日志模块时，记录写进程根 logger 的标准输出，日志配置的 `outputs` 不改变它。GORM 的 Info、Warn、Error 与 slog 的同名级别一一对应：失败的语句是 Error 记录，慢于 `slow-statement-threshold`（默认 200ms）的语句是 Warn 记录，`LogMode(logger.Info)` 派生的会话（`Debug` 即是）里其余的每一条语句是 Info 记录。错误是 GORM 的查不到行（`errors.Is(err, gorm.ErrRecordNotFound)`）或上下文被取消（`errors.Is(err, context.Canceled)`）、不带别的类别的语句不算失败，按没有出错的语句写：慢于界是 Warn 记录，`Debug` 会话里是 Info 记录，其余不写；界为 0 时不写慢语句记录，这样的语句与别的语句一样，只在 `Debug` 会话里写成 Info 记录；错误只带唯一约束或外键约束冲突这一类的语句同样不算失败，判别看类别：恰好是 `gorm.ErrDuplicatedKey` 或 `gorm.ErrForeignKeyViolated`，或者是这个哨兵加上引擎给这种冲突的一个代码，唯一约束对应 PostgreSQL 的 `SQLSTATE 23505` 与 SQLite 的 `result code 2067`、`1555`、`2579`，外键约束对应 `SQLSTATE 23503` 与 `result code 787`，与两个引擎的 `ConstraintViolation` 归类一致；再带别的类别的，例如不对应的代码、`ErrBusy`、取消或到期，仍是失败；事务里的语句，错误恰好是 `sql.ErrTxDone`、且它的上下文已因取消而结束的，同样不算失败：database/sql 先查上下文再查事务是否结束，取消落在两次检查之间时，语句交回的是 `sql.ErrTxDone`。这里按错误文本判断，与下述默认事务写入的处理相同，文本多于 `sql.ErrTxDone` 的仍是失败；期限到了（`context.DeadlineExceeded`）仍是失败；错误原样交给调用方（[ADR-db-logging](../../adr/adr-db-logging.md)）。GORM 为单条写语句开启的事务里，语句的上下文在提交之前结束时，database/sql 自行回滚这个事务，GORM 随后的提交或回滚得到 `sql.ErrTxDone`；本模块打开的每个句柄让这时的错误同时判得出上下文的错误与 `sql.ErrTxDone`，文本不变，日志因此按上下文取消与到期的规则写这条语句；写语句在此之前已因别的原因失败的，错误不变。`Debug` 会话的语句因而在日志配置的默认级别下看得见，级别高于 info 时持有的 logger 不写它们，高于 warn 时慢语句也不写。持有的 logger 判为不写的记录，语句的文本不渲染；`DB.Scan` 除外：它让方言在询问 logger 之前就把语句连同值渲染成文本，不论记录写不写，随后把文本丢掉，值只在这一刻存在于内存里，不写到任何地方。

**记录的词汇。** 消息是固定的词，变化的内容都在属性里：

| 消息 | 级别 | 属性 |
|---|---|---|
| `statement failed` | Error | `classes`、`elapsed`、`rows`、`statement`、`caller` |
| `slow statement` | Warn | `threshold`、`elapsed`、`rows`、`statement`、`caller` |
| `statement` | Info | `elapsed`、`rows`、`statement`、`caller` |
| `unknown migrations` | Warn | `count`、`migrations`（见迁移的应用） |
| `unknown migrations check skipped` | Warn | `module`、`error`（见迁移的应用） |
| `gorm info`、`gorm warning`、`gorm error` | Info、Warn、Error | `detail`、`caller` |

`classes` 是失败语句的错误带着的类别，一个也不带时省略；`threshold` 是慢语句的界，取配置里的 `slow-statement-threshold`；`elapsed` 是语句耗时；`rows` 是语句影响的行数，GORM 没有计数时省略；`statement` 是语句的文本，没有构造出文本时省略；`caller` 是发出语句的调用点，写作 `文件:行号`，取不到时省略；`detail` 是 GORM 自己的消息连同它的格式实参格式化成的文本，去掉末尾的换行。`elapsed` 与 `threshold` 是 slog 的时长：文本目的地写成带单位的形式，如 `146.375µs`、`200ms`，JSON 目的地写成整数纳秒。失败的语句同时慢于界时写成 `statement failed`。错误只是查不到行的语句不写成 `statement failed`，慢于界时写成 `slow statement`。语句的文本与 GORM 自己的消息放在属性里而不放进消息：日志模块的脱敏判属性，不判消息（见 [log](design-log.md)）。

每条记录报出发出语句的调用点，与 GORM 的默认 logger 报的相同：记录自带这一帧作为调用位置，开了源码位置输出的 handler 读它；同时写成 `caller` 属性，不依赖处理链是否输出源码位置。

`statement` 属性写 GORM 为日志渲染的文本，占位符不填：口令哈希、邮箱、密文这些绑定到占位符上的值一个也不写，PostgreSQL 的占位符照 GORM 的渲染写作 `$1$`；GORM 的终结方法 `DB.Scan` 执行的语句除外，它不带文本写出。失败的语句不写错误文本，只写错误带着的、文本固定的类别：GORM 的查不到行、唯一约束与外键约束的哨兵，本模块的 `ErrBusy`，上下文的取消与到期，PostgreSQL 的 SQLSTATE、SQLite 的结果码；错误文本可能引用值（PostgreSQL 拒绝格式不对的输入时引用那个输入，database/sql 扫描不了一个读出的值时引用那个值）完整的错误原样交给调用方。

GORM 的终结方法 `DB.Scan` 执行的语句（`db.Raw(…).Scan(&dest)`、`db.Model(…).Where(…).Scan(&dest)`）不带文本写出：失败的、慢的、`Debug` 会话里的那条记录照写错误的类别、耗时、行数与调用点，`statement` 属性写一段固定的说明（`withheldStatement`）：语句因 GORM 在 logger 看到它之前已填入值而不写出；语句没有构造出来时，不写这个属性。只有这个终结方法在此列：`Row`、`Rows` 与泛型接口 `gorm.G[T]` 的 `Scan` 方法执行的语句带占位符的文本写出。语句带值的缘由、认出这条路的办法与不设 GORM 包级变量的理由见 [ADR-db-logging](../../adr/adr-db-logging.md)。

语句文本里本来就有的东西（调用方写进 SQL 的字面量、拼进文本的值、迁移文件的正文）是文本而不是绑定值，照写，`DB.Scan` 执行的语句除外，它整条不带文本。GORM 自己的消息格式化成文本放进 `detail` 属性，脱敏的判定依据只有这个属性，脱敏链像判别别的属性那样判别它。这类消息按来源列举，这里只举例，不求穷尽：回调注册表的移除与重复登记（`gorm warning`）、替换（`gorm info`），回调链编译失败，迁移器解析不了的模型，`Row` 在 `DryRun` 下的不支持报告。`detail` 里的细节是 GORM 自己的文本，数据已格式化在内：GORM 报告的错误文本在里面，迁移器解析失败的那一条还带着调用方交给它的那个模型值，字段取值连同失败的原因。没有绑定值或读出值、没有错误文本、没有 `DB.Scan` 的文本，这几项保证属于语句的记录，不及于这些消息。模型解析不了时，模式解析器自己往标准输出写报错的行，不经任何句柄的 logger，每次解析都写，一次迁移因而不止一行；到 `detail` 的只有迁移器随后的消息。受支持的用法里没有 `gorm info` 记录：回调注册表经根句柄的 logger 写日志，根句柄的 GORM 级别是 Warn，替换消息只有根句柄自己的 logger 被调到 Info 才写，那要改根句柄的配置，本模块不支持；`Debug` 与别的会话把级别调到 Info，回调注册表也不经它们。移除与重复登记是 `gorm warning` 记录。

代价原样写在这里：记录的去向、级别与格式跟日志配置走，装配带着日志模块时 `outputs` 为空表、级别高于 info 或高于 warn，有些记录不写（见去向与级别）；日志模块不在场时，记录经进程根 logger 写标准输出，不产生失败信号；记录不带请求的关联字段，持有的 logger 不带请求的 logger 带的追踪标识与租户标识；`DB.Scan` 执行的语句在日志里没有语句的文本，要到调用点指的那一行去看；慢 SQL 把整条语句连同注释原文照发（`DB.Scan` 执行的语句除外），迁移文件的正文随被写出的那条语句整份进入一条记录，写到日志配置的每个目的地，滚动的文件也在内；失败的原因在记录里只有类别，约束名与错误原文在调用方拿到的错误里，语句的文本在记录里、写着表名，`DB.Scan` 执行的语句除外。本模块不交出替换它的口子，`gorm.Config` 在 `openHandle` 里构造。依赖方可以在自己的语句上换掉它：`DB().Session(&gorm.Session{Logger: ...})` 只作用于由这个会话派生的语句，换上的 logger 不在这一保证之内：它内嵌 `logger.Interface` 而不露出 `ParamsFilter` 时，GORM 为它转手的每条语句（不止 `DB.Scan` 的）先把值填进文本，再交给本模块的 logger，GORM 的迁移器在 `DryRun` 下装的 logger（`printSQLLogger`）就是这样一个：它内嵌 `logger.Interface`、不露出 `ParamsFilter`、把 `Trace` 转给原来的 logger，并自己用 `fmt.Println` 把语句的文本连同 GORM 填进去的值写到标准输出，不论有没有记录写出。直接改交付句柄上的 `Logger` 不受支持：那份配置由每个模块的语句共用，交付之后再改，会与在途的语句竞争，也与此后句柄只读相悖。

**GORM 有几条路径不经任何句柄的 logger 写出**，日志配置的目的地、级别、置空的 `outputs` 与脱敏都管不到它们，也在保证之外：模式解析器报告解析不了的模型与签名不对的钩子，经 GORM 包级的默认 logger，由标准库 `log` 写标准输出，文本写着失败的原因；`DB.Scan` 执行期间 GORM 的记录器顶替句柄，把 Warn、Error 交给 GORM 的默认 logger（它只写 Warn 及以上，Info 在那里被丢弃），期间经句柄的 logger 发出的 Warn 与 Error 因而落到标准输出，本仓库的代码走不到这里，只有宿主自己的回调经语句的 logger 写消息才会；`DryRun` 下的迁移器自己用 `fmt.Println` 打印每一条语句。本模块不替换 GORM 的包级 logger，缘由见 [ADR-db-logging](../../adr/adr-db-logging.md)。

**测试支持**。`pkg/db/sqlite/sqlitetest` 导出 `Open(t testing.TB, modules ...core.Module) db.Database` 与 `OpenWith(t testing.TB, opts Options, modules ...core.Module) db.Database`，是给宿主的测试用的 SQLite 数据库夹具（[ADR-shared-backend-unit](../../adr/adr-shared-backend-unit.md)）：它在 `t.TempDir` 下建一个数据库文件，用真实的配置加载器预置 `db.sqlite` 的定位符，登记 `config`、`db.sqlite` 与给定的模块，缺省时让它们都作为参与者把装配驱动到 `Migrate` 阶段，因此给定模块声明的迁移已施加、声明的插件已装上；句柄持有到测试清理时才关闭，装配随之停机，连接池关闭。交出的是 `db.sqlite` 自己的 `New` 构造的实例，句柄上有引擎标记、约束分类与字段加密，经 `Migrate` 的来历核对。每次调用是各自独立的装配与数据库文件。夹具不收配置项：缺省时，给定的模块声明的输入项有缺省值的照常取缺省，必填而没有值的使这次打开失败；`DeclarationsOnly` 下的不同见本段后文。装配到不了 `Migrate`（迁移失败、缺提供者、必填项没有值）时，测试以驱动返回的错误失败。`Open(t, m...)` 就是 `OpenWith(t, Options{}, m...)`。`Options.Query` 经 `url.Values` 的编码写成夹具那个 `file:` 定位符的查询串，库文件的路径不变；参数按配置一节的读法由驱动与 SQLite 判读，与写在 `dsn` 里的参数无异，`_pragma=foreign_keys(1)` 因而对池里的每条连接生效，引擎拒绝的参数（`cache=shared` 即是）使这次打开失败。`vfs`、`modeof` 与 `mode` 三个参数指名 VFS 或文件、或决定库是不是文件，夹具在装配之前以 panic 拒绝，点名该参数：`mode=memory` 与 `vfs=memdb` 都会让库不落在夹具建的文件上，而且不报错。`Options.Log` 非空时，夹具在装配里多登记一个提供 `log.Logger` 的模块并让它作为参与者，把装配里经日志能力写的全部记录（含 `db.sqlite` 的语句日志，例如测试故意触发的被拒写得到的 `statement failed`）以文本写到这个 `testing.TB` 的 `Log`，不带脱敏规则，`DeclarationsOnly` 下也一样；给定的模块若也提供 `log.Logger`，该功能有两个提供者，装配以歧义提供者的错误使测试失败。缺省不登记，记录走进程默认 logger（写到标准输出）。`Options.SlowStatementThreshold` 不为零时，夹具以 Go 时长文本把它写成 `db.sqlite.slow-statement-threshold`；为零时不写这一项，`db.sqlite` 取缺省，所以零不能关闭慢语句记录，要少记就传一个比任何语句耗时都大的值；负值使 `db.sqlite` 拒绝配置，这次打开失败。`Options.DeclarationsOnly` 为真时，参与者只有 `db.sqlite`，给定的模块带 `AllResources` 列进 `DeclaringOnly`（见 [core](design-core.md)）：它们的迁移在声明集内，按依赖序施加，`BeforeMigrate` 步骤照常调用；插件经 `AllResources` 越过启用集这个取材域装上（见插件的安装）；它们的回调一个也不运行，`Requires` 不检查，依赖闭包不展开，它们交付的功能也取不到；读取接口只载入 `db.sqlite` 的输入项，它们的必填项不判。夹具只带进 SQLite 驱动，不 import PostgreSQL 实现子包；PostgreSQL 的对应夹具暂不提供。

## 依赖

`pkg/db` 根包 import GORM、`pkg/core`、`pkg/config` 与 `pkg/log`：GORM 出现在接口上，`core` 用于资源与实例查询，`config` 用于声明输入项，`log` 提供可选依赖的功能标识与进程根 logger。

本模块声明对 `Logger` 功能的可选依赖：日志模块在场时，语句的记录经它按本模块名交出的 logger 写出，不在场时经进程根 logger 写出，日志模块在场与否，记录都带本模块名的 `module` 属性。可选依赖的缺失是一种合法配置，模块按文档所载的默认行为继续运行，这是架构允许的唯一降级形态（见 [architecture](../architecture.md)、[ADR-dependency-resolution](../../adr/adr-dependency-resolution.md)）。声明保的是构造顺序：日志模块在场时先于本模块构造，`New` 取用时它已就绪，停止与关闭的次序相反；少了这条边，本模块按模块名排在日志模块之前，取用得到缺提供者，按缺席回退，装配带了日志也没有任何迹象（见 [log](design-log.md)）。**代价**：没有日志模块时，语句的记录照常写出，但进的是进程根 logger 的目的地即标准输出，按引导链的级别过滤，而不是配置的目的地，且这不产生任何失败信号（[ADR-db-logging](../../adr/adr-db-logging.md)）。

**这条代价在真实宿主里到得了。** 根包 import `pkg/log`，而它在包初始化时把自己注册进进程级注册表，于是凡 import 了本功能目录的宿主都传递地拿到一个**已登记**的日志模块。已登记不等于在场：取用只认已有的实例，一条只运行级纳入数据库引擎、没有列举 `log.ModuleName` 也没有预置日志实例的命令里，日志模块不进参与集、不构造，本模块也就取不到它；施加迁移的那条命令按设计就是这样（见迁移的应用）。这一支的表现与手工构造注册表时相同：语句的记录进进程根 logger 的目的地，而不是配置的目的地，且不产生失败信号。

已登记对宿主还有这些后果。宿主向进程级注册表登记自己的名为 `log` 的模块，登记时因重名 panic。宿主的模块声明的输入项与日志模块声明的相同（`log.level`、`log.outputs`、旗标名 `log-level`）或其中一条路径的前缀或延伸，装配在收集清单时以 `ErrConfigConflict` 失败（见 [config](design-config.md)）。配置文件里的 `log` 段，在没有别的途径带上 `pkg/log` 的宿主里会被当作没有模块声明的键拒绝，导入本功能目录的宿主接受它；命令树不点名日志模块、入口又不取全部已登记模块时，它不被读取，写下的级别与目的地不起作用。

可选依赖在对方在场时照常参与定序。交付 `Logger` 功能、自己又对 `db.Database` 声明依赖的模块（日志的目的地放在数据库里即是）经这条可选的边与本模块成环，装配以 `core.ErrDependencyCycle` 启动失败，错误点名这个环。日志模块自己不依赖任何功能，本仓库里也没有这种形态的模块（见 [core](design-core.md)）。

实现子包 import 根包与自己那个方言的驱动，`pkg/db/postgres` 与 `pkg/db/sqlite` 互不 import。驱动不出现在接口上，换一个实现子包不改变任何依赖方的代码。`pkg/db/sqlite/sqlitetest` 是 SQLite 实现子包下的测试夹具子包，import `pkg/db/sqlite`，不 import PostgreSQL 实现子包，`pkg` 内也没有非测试代码 import 它（见外部接口契约的测试支持）。

SQLite 实现子包绑定纯 Go 的驱动 `modernc.org/sqlite`（[REF-modernc-sqlite](../../references.md)），GORM 方言由仓库自己在 `pkg/internal/sqlitedialect` 维护（取自 `glebarez/sqlite` v1.11.0，MIT）：构建不要求 C 工具链，`CGO_ENABLED=0` 的宿主同样用得了这个方言。

迁移的应用与插件的安装是各实现子包共用的逻辑，位于根包；实现子包自身不写任何阶段回调，它交出的是一份 `Spec`，阶段回调一律由 `NewModule` 写出并对所有实现一致。方言特定的部分是驱动的打开、连接池的设置、约束拒绝的识别、迁移的跨进程互斥、SQLite 数据库文件的进程级锁（经 `Spec.Exclusive` 交出，由 `NewModule` 在 `New` 与 `Close` 里取放）、PostgreSQL 通知的监听，以及 SQLite 事务的开启与被拒提交的回滚。

方向满足架构不变量：本功能目录位于 `core`、`config` 与 `log` 之上、全部访问库的模块之下，不 import 任何访问库的模块；`log` 同样不 import 本功能目录。承担插件能力的模块 import 根包，根包不反向 import 它们：它不认识任何一种插件实现的能力。

## UML 图

下图给出交付的接口与资源类型的关系。`Database` 是唯一被取用的功能，`database` 是根包里满足它的类型，各实现子包的产物都是它的指针；`Migrations` 与 `Plugin` 由别的模块声明、由本模块消费，箭头方向因而与取用相反。图中画不出的约束是时机：插件在 `New` 内安装完毕，早于任何依赖方的构造；迁移在 `Migrate` 中应用，早于任何依赖方自己的 `Migrate` 及其后各阶段，依赖方的 `New` 则在它之前。`Pending` 挂在 `context` 上，与句柄没有结构上的关系。

```mermaid
classDiagram
    class Database {
        <<interface>>
        +DB() *gorm.DB
        +Dialect() Dialect
        +BlindIndex(plaintext) string
        +Open(ctx, dsn) *gorm.DB
    }
    class Dialect {
        <<enumeration>>
        Postgres
        SQLite
    }
    class Migrations {
        +FS fs.FS
    }
    class Plugin {
        +Plugin gorm.Plugin
        +InForce func
    }
    class Pending {
        +Run(ctx)
        +Discard()
    }
    class database {
        -handle *gorm.DB
        -dialect Dialect
    }
    Database <|.. database : 实现
    database --> Dialect : 报告
    database ..> Migrations : 应用
    database ..> Plugin : 安装
```

下图给出装配期的次序。它要固定的是：`New` 在建立连接之前先取用 `Logger`，取用是可选的，取不到时回退到进程根 logger，句柄上的语句日志因而在句柄打开时就已定下；连接建立与插件安装同在 `New` 内完成，经本模块构造的句柄不存在未装插件就被取用的路径（宿主预置的实例不经这一次 `New`，见本模块自身的阶段行为）；`Migrate` 先核对实例出自本模块的 `New`，再取迁移互斥，不是的在本模块对它发出任何语句之前就被拒收；迁移在全部产物构造完成之后才施加，失败的构造不会改动库结构；访问库的模块依赖本模块的功能，因而排在它之后，它们自己的 `Migrate` 回调都在迁移施加之后运行。只声明迁移集、自己不访问库的模块没有这条依赖，其回调与本模块的相对次序不保证：它的表照常建立，因为建表由本模块统一完成，与该模块自己是否有回调无关。

```mermaid
sequenceDiagram
    participant R as 注册表
    participant D as db 模块
    participant G as 数据库
    R->>D: Prepare
    D->>D: 无 dsn 则报故障，否则表态启用
    R->>D: New
    D->>R: 查询 Plugin 资源与启用结果
    D->>D: 对启用集内的声明问条件，答否的不装
    D->>R: 取用 Logger（可选），取不到则回退到进程根 logger
    D->>D: 把 dsn 与根密钥登记为日志的字面量匹配器
    D->>G: 建立连接并校验连通
    D->>D: 注册加密序列化器
    D->>D: 按依赖序安装留下的插件
    D-->>R: 交付 Database
    R->>D: Migrate
    D->>D: 核对实例出自本模块的 New，不是则拒收
    D->>G: 取得迁移互斥
    D->>G: 记录表不存在则建立
    D->>R: 查询 Migrations 资源、参与结果与启用结果
    D->>D: 按依赖序排定，只排除参与集内未启用的
    loop 每条未施加的迁移
        D->>G: 执行并记录
    end
    D->>G: 释放迁移互斥
```

## 核心数据结构

**迁移记录表**。一行记录一条已施加的迁移，主键是声明它的模块名与文件名两列的组合。模块名从资源查询结果中取得：资源是被动数据，无法自报身份，归属由查询结果携带。

该表自身用一条无条件可重入的建表语句创建，应用迁移时表不存在才执行，不经由任何模块的迁移集。它没有能被自己追踪的时机：读它才能知道哪些迁移已施加，而它得先存在（[ADR-db-migration](../../adr/adr-db-migration.md)）。建表语句不使用任何方言特有的语法，因而不分方言。

**方言**。取值是一个封闭集合，每个实现子包固定其中一个。运行时用哪一种由参与集决定：import 了哪些子包决定有哪些可选，宿主在命令树上点名的那个决定谁被构造，而配好它的连接信息是它启动的前提；宿主为某个实现预置了实例时，它不经点名也参与，不经构造，本模块也不检查它的连接信息，不用它建立连接（见本模块自身的阶段行为）。同时点名 `db.postgres` 与 `db.sqlite` 而都配好连接信息时，都表态启用，消解判启动失败，不由配置在它们之间择一。

## 核心算法与流程

### 走查

以首次启动、库为空的 `migrate` 命令为例。命令运行级纳入引擎，带表的模块经静态级纳入；`Migrate` 先核对实例出自本模块的 `New`，通过后在 `migration-lock-timeout` 内取得跨进程互斥，整个过程钉在同一条物理连接上。先查记录表：不存在则建立，随后读出已施加的条目，此时为空。模块按依赖序排定、模块内按文件名排定，第一条迁移在一个事务里执行，它的记录行也在同一事务里写入并提交，库里留下该迁移建出的对象与一条记录。后续每条迁移照此执行并记录，已施加的条目不再重做。全部施加完毕后释放互斥。若某一条迁移失败，它所在的事务回滚，此前已提交的迁移与记录留在库里，启动以 `ErrMigrationFailed` 终止；下一次启动读到记录表，跳过已施加的那些，从失败的那一条重来。

### 本模块自身的阶段行为

以下是实现子包模块的阶段行为，各子包相同。

`Prepare` 表态：自己命名空间下的 `dsn` 已提供则表态启用，没有则报故障并点名该键，启动终止。

`New` 取用日志、登记配置里承载凭据的值，再建立连接，随后注册加密序列化器并安装插件，都在本阶段内完成；实现交出了 `Spec.Exclusive` 且 `exclusive` 为 `true` 时，进程级锁在建立连接之前取得，此后任何一步失败都先释放它。取用日志是可选的：日志模块交付了功能就取它按本模块名交出的 logger，没有就取进程根 logger 并盖上本模块名；查找以缺提供者之外的错误失败、或提供者交不出 logger 时启动终止，那时连接还没有开（见日志一节）。`Prepare` 不取用日志：那时驱动构造的实例都还不存在。本阶段只建立连接，不读写数据：其余模块的构造仍可能失败，而失败的启动不该已经改动过库结构。连接的建立与连通性校验绑定到本阶段收到的 `ctx`，宿主要给它设时限就设在发起驱动时传入的那个 `ctx` 上；本模块不另立一个连接超时的输入项，驱动自己的超时参数写在 `dsn` 里。GORM 打开时自带一次不接受 `ctx` 的连通性检查，碰上一个接受了连接却一直不回话的服务器，它会一直等下去；本模块关掉那次检查。PostgreSQL 的驱动打开时不建立连接，第一次触及连接的因此就是绑定 `ctx` 的那一次。SQLite 的驱动打开时自己查一次库的版本，那一次不带 `ctx`，打开的是本地文件，不在网络上等待。`Open` 在运行期建立的连接同样绑定调用方传入的 `ctx`。

`Migrate` 核对实例出自本模块的 `New`，再应用迁移集。

`Close` 关闭连接池，再在 `close-wait` 之内等在用的连接归还：[core](design-core.md) 不给停机设时限，`Close` 收到的 `ctx` 也不带取消，界只能由本模块自己给。等到了正常返回；到时仍有连接没有归还，返回 `*ConnectionsHeldError`，写出残留的连接数。`close-wait` 为 0 时不等，为负时 `Prepare` 拒绝并点名该键。本模块只观察连接归还，不替别的模块排空。界取自构造这个实例的那次 `New` 读到的配置；不是本模块的 `New` 构造的实例只关连接池，不等。进程级锁在连接池关闭之后释放，释放的错误与关闭连接池的错误合并返回；宿主自己实现的 `Database` 不持有这把锁，`Close` 对它不释放任何东西。`Stop` 无动作：排空是各模块对自己在途工作的责任，连接在 `Close` 中统一释放。`Close` 可重入：回滚路径会在一个从未走到 `Init` 的实例上调用它。

宿主为某个实现预置了实例时，本模块的 `Prepare` 与 `New` 都不执行：不查 `dsn`，不建立连接，也不在预置实例的句柄上注册加密序列化器、安装插件或装上 GORM logger（[ADR-supplied-instance](../../adr/adr-supplied-instance.md)）。`Migrate` 与 `Close` 照常执行。本模块的 `New` 在另一个注册表里造出的产物被预置进来时，句柄上装的是造它的那个注册表给它的 logger：它的语句与它的 `Open` 自建的连接的语句经那个 logger 写出，不经预置它的这个注册表里的日志模块。造它的那个注册表的日志模块被释放之后，产物写的记录被日志模块丢弃（见 [log](design-log.md) 的关停期的写入），既到不了那个注册表的目的地，也到不了接收产物的注册表的目的地。

**`Migrate` 只接受本模块的 `New` 构造的实例**（[ADR-db-supplied-instance-refusal](../../adr/adr-db-supplied-instance-refusal.md)、[ADR-supplied-instance](../../adr/adr-supplied-instance.md)）。宿主自己实现 `Database` 的实例（测试替身即是）以及别的实现的 `New` 构造的实例都不是：`Migrate` 在取迁移互斥之前核对出来，不发出任何语句，返回 `ErrForeignInstance`，启动终止。宿主用本模块自己的 `New` 造出实例再预置时，核对通过，迁移照常施加在它上面。

核对的是实例的来历，不是句柄上装着哪些插件。预置实例的句柄上装的是造出它的那次 `New` 收取的插件（见插件的安装），与本次运行的启用集不一定相同，可能少，也可能多，本模块不核对句柄上的插件与启用集是否一致。少的一侧：在一个不装配租户模块的注册表上造出、再预置进来的实例照样通过，句柄上没有租户过滤。多的一侧：那次 `New` 收取了本次运行不启用的模块的插件时，这些插件照样作用于经这个句柄发出的每一条语句，那个模块本次不运行，它的声明却在这个句柄上生效；审计的捕获插件即是，它照样写审计表，库上没有那张表时，被捕获的写语句本身失败（见 [audit](audit/design-audit.md)）。

拒收落在 `Migrate`：它是本模块在 `New` 之后按阶段顺序推进的第一个回调，预置跳过了 `Prepare` 与 `New`，推进经过的回调里它就是第一个经手预置实例的。核对之前的取用不受它约束，这是接受的代价（[ADR-db-supplied-instance-refusal](../../adr/adr-db-supplied-instance-refusal.md)）：推进不到 `Migrate` 的驱动全程都在核对之前，它的回调与动作照常取得到外来的实例；推进得更深的驱动里，先于本模块 `Migrate` 执行的回调（别的模块的 `Prepare` 与 `New` 即是）同样取得到它（见 [core](design-core.md) 的预置实例）；驱动在 `Migrate` 之前就结束时，先经手预置实例的是回滚的 `Close`，它不核对来历。

`Close` 收到的可能不是本模块构造的实例，`Migrate` 拒收之后的回滚即是：它只经 `Database` 取出句柄来关，关掉它背后的连接池，取不出句柄的实例、句柄背后没有可达连接池的实例不处理。驱动开始之后，预置实例的句柄背后连接池的释放归驱动。

### 插件的安装

**本消费点的取材域是启用集**（架构不变量 15、[ADR-db-plugin-scope](../../adr/adr-db-plugin-scope.md)）。从 `core.Resources[db.Plugin](reg)` 取得声明，只留启用集内的；启用集之外的一律不安装，即消解落选的、只被静态级纳入的，以及未被本次命令纳入、也没有预置实例的。插件改写的是本次运行发出的每一条语句，一个本次不运行的模块的声明不生效。迁移集的取材域是声明集，与此不同（见迁移的应用）。

**取材域之内，一条声明还要过声明方的条件**（[ADR-db-plugin-scope](../../adr/adr-db-plugin-scope.md)）。带 `InForce` 的声明过了取材域这一关才被问，取材域之外的声明不问；答 `false` 的不装，出错即以 `ErrPluginFailed` 终止启动。条件只能去掉取材域里的声明，不能让取材域之外的声明装上，取材域因此不变。收取在 `New` 里做一次，交付句柄与此后 `Open` 建的连接用同一份结果，条件不再被问。

宿主可以用 `AllResources` 令某个静态级纳入的模块全部声明生效，那会把这个模块的插件也装上，带条件的声明照样先问条件（见 [config](design-config.md)）。那是宿主写下的一次显式覆盖，不改变本消费点的默认取材域。

**代价**：一个只声明插件、自己不访问库的模块未进入本次启用集时，它提供的那项横切能力静默消失，依赖方随后发出的语句在无人过滤、无人审计的状态下照常执行。它不在启用集里，本模块就没有向它要过那项能力。

插件装在本模块 `New` 构造的句柄上。宿主为某个实现预置了实例时，这一次驱动里 `New` 不执行，本模块不向预置实例的句柄安装任何插件：它出自本模块的 `New` 时，句柄上是那次 `New` 收取并安装的插件；不出自本模块的 `New` 的实例在 `Migrate` 被拒收，推进过 `Migrate` 的驱动因而不会带着一个未经本模块装配的实例运行下去。那次 `New` 收取的插件与本次运行的启用集不一定相同，`Migrate` 之前的取用也不经这道核对：插件承担的横切能力（租户过滤、语句级审计）缺席时没有任何一层报出，本次不启用的模块的插件在场时同样没有（见本模块自身的阶段行为）。

**宿主在驱动之外、对一个尚未消解的注册表调用本模块的 `New` 时，本消费点的取材域是那个注册表的可用集。** 尚未消解时启用结果查询对每个名字都答不出，本消费点因而不按启用结果丢弃声明，收取的是那个注册表里全部已登记模块的插件声明，带条件的照样以那个注册表问过条件。宿主先自己造出实例、再把它预置进来，走的就是这条路；驱动里的 `New` 照常按启用集取材。这样装进句柄的插件里，属于本次运行不启用的模块的那些照样生效，这是预置一侧接受的代价（见本模块自身的阶段行为、[ADR-supplied-instance](../../adr/adr-supplied-instance.md)）。`New` 要从注册表取读取接口，经命令树执行的宿主因而只能在另建的注册表上这样调用：同一个注册表在 `Execute` 之前还没有读取接口，宿主先自己预置读取接口又会让 `Execute` 里的那次预置 panic（见 [config](design-config.md)）。

资源查询按模块名字典序返回，而安装次序影响 GORM 回调链的次序，因此按声明它们的模块的依赖序重排：依赖序由各模块 `Requires` 构成的偏序给出，从 `reg.Modules()` 得到。同层之间没有依赖关系，仍按模块名字典序，使结果在各次构建之间稳定。

注册到同一处理器的多个插件，其相互次序由它们所属模块之间的依赖声明决定；没有这条声明就没有次序保证。

迁移的应用走交付的那个句柄。它出自本模块的 `New`，宿主预置的外来实例在施加之前就被拒收（见本模块自身的阶段行为），插件因而在施加之前已经装好。施加迁移时的每一条语句（记录表的查找、建立与读写，每个迁移文件的正文）都经过那次 `New` 安装的插件在原生 SQL 回调链与 `Row` 回调链上的回调。一个注册在这些回调链上、拒绝某类语句的插件，同样会拒绝迁移，那次启动以 `ErrMigrationFailed` 结束。

### 迁移的应用

记录表不存在时建立它，随后读出其中已施加的条目。先查再建，是因为 PostgreSQL 执行这条建表语句时先检查在该模式下建表的权限，再看表在不在：每次都执行，就等于要求每一条深度越过 `Migrate` 的命令都持有 DDL 权限。施加迁移用一个角色、提供服务用另一个只能读写行的角色，是最小权限部署的常规形态；先查再建之后，全部迁移都已施加的那次运行只读记录表、不改任何东西，服务角色需要的只是对记录表的读权限，取互斥用的咨询锁不需要另行授权。还有未施加的迁移时，这样的角色照样施加不了，失败为 `ErrMigrationFailed` 并点名那个文件，补救动作是先跑施加迁移的那条命令。

**本消费点的取材域是声明集**（架构不变量 15）。从 `core.Resources[db.Migrations](reg)` 取得全部声明，**先只留声明集内的**：本次命令两级都没有纳入、也没有预置实例的模块不在其内，其表不建；**再排除其中运行级纳入了、而后消解落选的模块**，那是这次装配自己给出的否定（[ADR-module-enablement](../../adr/adr-module-enablement.md)）。只被静态级纳入的模块没有表态，留在集合里，其表照常建立。

**取材域比启用集宽、比可用集窄**：库结构跟着这个二进制走，比任何一次运行长寿，建哪些表是宿主写得出的一件事（[ADR-db-migration](../../adr/adr-db-migration.md)）。施加迁移的那条命令按设计只运行级纳入数据库引擎（见 [config](design-config.md) 的命令树示例）：带表的模块依赖引擎，引擎不依赖它们，依赖闭包够不到它们，命令树上的运行级纳入因而不会把它们带进那条命令的参与集：**因此那条命令要把它们静态级纳入，`IncludeAllDeclarations` 是推荐写法**；带表的模块成组出现时同样如此，[认证](authn/design-authn.md)目录的各个带表模块就是这样一组，那条命令要把它们全部静态级纳入，哪些模块带表见该文的模块清单。

判定由 `reg.Declaring`、`reg.Participating` 与 `reg.Enablement` 组合而成：`reg.Declaring` 说这个模块在不在本次声明集里，不在即跳过；在其中而 `reg.Participating` 为真时，再看 `reg.Enablement` 的裁决，为禁用才排除（见 [core](design-core.md)）。**不得省掉 `reg.Declaring`**：省掉它，取材域就退化成可用集，凡已登记模块的表一律建，两级纳入对建哪些表不再有任何影响；**也不得改用比对禁用原因文本的写法**，那是写给人看的诊断串，一次文案修订会改变建表行为。

该取材域的代价逐项列在下面，清单是穷尽的：

- **运行级纳入一个带表的模块，就要求它启动**：进了参与集就得真能启动，配置不齐时启动失败，那条命令根本走不到施加迁移这一步；同一个二进制下，只纳入引擎、其余走静态级纳入的 `migrate` 起得来，把全部模块都运行级纳入的那条，则要它们全都配好、全都启动。以施加迁移为目的的命令因此只运行级纳入引擎，其余走静态级。
- **静态级纳入漏写一个带表模块、也没有为它预置实例时，它的表不建，而本模块不报错**：那一种不进启动诊断（见 [architecture](../architecture.md) 的可观测性）。能说的只有带表模块自己：它在 `Start` 里探测自己的表是否存在，缺失即终止启动，认证目录的带表模块以此把这一失败提前到启动期（见 [authn](authn/design-authn.md) 的对宿主的要求）。`IncludeAllDeclarations` 存在正是为了让宿主不必维护那份清单。
- **不同命令可以收到不同的迁移集**：一条深度越过 `Migrate` 而没有写静态级纳入的 `serve`，其声明集等于参与集，它施加的迁移比 `migrate` 少。记录表按模块名与文件名去重、不记是哪条命令施加的，因此先跑这样的 `serve` 再跑 `migrate`，同一批迁移会分两批施加，批与批之间的次序不再是依赖序：依赖序只在一次收集之内成立（[ADR-db-migration](../../adr/adr-db-migration.md)）。

**深度越过 `Migrate` 的命令因此要与 `migrate` 写同一份静态级纳入。**

按依赖序排定模块，模块内按迁移文件名的字典序排定。文件名因此是模块内顺序的唯一依据，`0001_` 这样的前缀是让字典序与预期顺序一致的手段。

一个模块的多条 `Migrations` 声明之间出现同名文件时，在收集阶段判 `ErrMigrationFailed` 并点名该文件，在任何一条迁移施加之前拒绝（[ADR-db-migration](../../adr/adr-db-migration.md)）。

只读取与当前方言同名的子目录，**其中只能有扩展名为 `.sql` 的常规文件**。出现子目录，或出现别的扩展名，都是 `ErrMigrationFailed` 并点名那一项：白名单之外的东西是错误，不是可以忽略的东西。

一个迁移文件可以含多条语句。实现子包负责把文件里的语句全部执行，用驱动支持多语句的执行途径达成，**不自行切分 SQL 文本**：切分要正确处理字符串字面量与函数体里的分号，那是本模块不该承担的解析工作。

逐条比对记录表，未施加的执行并记录，已施加的跳过。一条迁移的执行与它的记录落在同一个事务里，“执行了但没记上”因而不会发生。

**这条保证依赖方言把 DDL 纳入事务**，PostgreSQL 与 SQLite 都如此。不具备这一点的方言，DDL 在事务之外生效而记录随事务回滚，留下一条已施加却没有记录的迁移；下一次启动重做它，重做一条已经生效的建表语句会失败，失败暴露在那一次启动而非施加的当时。方言是否把 DDL 纳入事务，因而是实现子包的准入条件。

它还依赖迁移文件自己不结束这个事务。文件里的 `COMMIT`、`ROLLBACK` 或 `BEGIN` 与本模块开的事务落在同一条连接上：`COMMIT` 把它之前的语句连同事务一起提交，其后的语句不再在事务里，此后一旦失败，已提交的部分留下而记录没有写上，下一次启动重做时在已存在的对象上失败，PostgreSQL 与 SQLite 上都是如此。本模块不解析迁移文件，无从在执行前认出这类语句，这因此是对迁移文件的要求：一个文件是一个事务里的内容，事务的边界由本模块给出。

**库里有记录、而没有任何已登记模块声明的迁移，在施加之前报出**（[ADR-db-migration](../../adr/adr-db-migration.md)）。读出记录表、排定本次的迁移之后，本模块先找出记录表里有而本次声明集里没有的记录；有这样的记录时，再按全部已登记模块对当前方言的声明核对（与 `DeclaredMigrations` 同一个回答），仍没有模块声明的，就是未声明的记录。判据不用本次声明集：不同命令可以收到不同的迁移集，一条命令没有收取的迁移由另一条施加过，是合法的形态。核对时要收集本次声明集之外的模块；其中某个模块的迁移目录读不出或通不过准入时，本模块写一条 `unknown migrations check skipped` 警告点名该模块，跳过它继续核对，这次运行不因核对而失败；记录表里没有本次声明集之外的记录时，不收集它们。

有未声明的记录时，本模块经产物持有的 logger 写一条 `unknown migrations` 警告，随后照常施加：`count` 是未声明记录的条数，`migrations` 列出其中至多 20 条，每条写作 `模块/文件`，次序与 `AppliedMigrations` 相同。本模块不因未声明的记录拒绝施加；要在这种情况下拒绝启动的宿主，自己比较 `AppliedMigrations` 与 `DeclaredMigrations` 的结果。库被更新版本的二进制施加过迁移、又被旧版本打开，是这条警告要提示的情形；宿主删掉一个带表的模块、或给已施加的迁移文件改了名之后，旧记录同样每次都被报出。

**整个应用过程在一次跨进程互斥之下进行**，从建立记录表起，到最后一条迁移施加完毕为止。多副本部署首次启动时，多个进程同时走到这一步：没有互斥，它们各自读记录表都得到“未施加”，随后第二个进程的建表语句因对象已存在而失败，该副本启动不起来。互斥把它们排成队列，后到的进程等前一个做完，此时它读到的记录表已是完整的，无事可做。

互斥的作用域是一个数据库：同一个数据库上的任意两个进程互斥，不同数据库互不相干。标识是固定的，不随装配派生，也不随会话状态（模式搜索路径一类）派生，互斥的范围因而与连接怎么配无关。同一个数据库上跑两套彼此独立的装配时，它们的首次迁移排在同一把锁上，代价是排队，而迁移是启动期一次性的。

**整个应用过程钉在同一条物理连接上**：取得互斥、建立记录表、逐条施加、释放互斥，都走从池里借来的那一条，中途不还。互斥是会话级的，与那条连接同生死，钉住它才谈得上“取得与释放在应用过程的两端”。

钉住的是同一条，迁移期间因而只占用池中一条连接，而不是两条：锁与迁移语句不争连接，它们本来就在一起。`max-open-conns` 取 1 的池由此照常跑得起来，那是宿主写得出的合法配置。

互斥由方言实现提供，取得与释放都在应用过程的两端，不在任何一条迁移自己的事务里面：会话级的锁跨事务保持，那条连接上的每一次 BEGIN 与 COMMIT 都不影响它。它协调进程之间的次序，不改变一条迁移执行与记录的原子性。等待是有界的：超过 `migration-lock-timeout` 仍未取得即 `ErrMigrationLockTimeout`，而不是无限等下去，一个卡住的副本因此不会让其余副本一起挂起。

**释放互斥失败终止启动**，即便此前每一条迁移都已成功施加。互斥是会话级的：释放失败而进程照常跑下去，锁就留到这个会话结束，而那可能是进程的整个生命周期：其余副本会一路挂到自己的时限。终止启动让进程退出，会话随之结束，锁一定被释放。

释放失败的成因不加区分，一律终止启动；持锁会话已被服务端断开时，锁其实已随会话消失，这一种也照此处理。

不出现在多副本部署中的方言不需要迁移互斥：多个进程共享一个 SQLite 文件不是它的部署形态。本模块默认不强制这个前提，宿主可以打开 `exclusive` 让它成为强制的（[ADR-db-sqlite-exclusive](../../adr/adr-db-sqlite-exclusive.md)）。

**SQLite 的进程级独占是选配的。** `db.sqlite.exclusive` 为 `true`，且定位符指向本模块可以写的文件库时，`New` 在建立连接之前取锁，因而也早于任何迁移：对库文件旁的 `<库文件>.lock` 取一把非阻塞的进程级咨询锁，一直持有到 `Close` 关闭连接池之后才释放。别的进程已经持有这把锁时，启动以 `ErrDatabaseInUse` 失败，错误用 `%w` 包着它，`errors.Is` 可判；文本只点名库文件的路径，不写持有者的 pid 与地址，那些是宿主自己的运维信息。`ErrDatabaseInUse` 属于 SQLite 实现子包，不在错误与失败语义的哨兵表里。内存库、临时库、`memdb`、`mode=ro` 与 `immutable` 的定位符，以及读不懂的定位符，不取锁，`exclusive` 对它们无动作也不报错；`Open` 自建的连接同样不取锁。释放时锁文件留在原处，内容为空。锁文件取在库文件解析后的路径旁。相对名字按实际工作目录解析，不按经过符号链接的逻辑工作目录。库文件名或它所在的目录经过符号链接时，按内核的解析方式求出真实路径：每一跳先解析当前名字所在目录的真实路径，再把相对链接目标接在这个真实目录后面，不按字面消去目标里的 `..`；这样沿链接链走到最终名字，跳数有上限，超限报错。最终名字不必已经存在，锁文件是它所在真实目录里的 `<最终名字>.lock`，悬空链接与它建出的目标、经目录链接写出的不同路径因而锁同一把。

锁只约束同样来取它的进程：别的程序照旧可以打开这个库文件。同一进程内的锁按解析后的库文件路径登记，重复取用共享同一把，所以同一进程里的第二个装配，或宿主在装配之前已用 `LockDatabase` 取了锁，都不与模块自己的取锁冲突；独占的是进程与进程之间，不是同一进程里的两个装配之间。需要在装配之外先持有这把锁的宿主（装配前的检查、自己的 migrate 命令）调用导出函数 `LockDatabase(dsn string) (release func() error, err error)`，取锁的规则与模块相同，`release` 可以重复调用。网络文件系统上的咨询锁不可靠，本模块不检测，也不为那样的部署承诺独占。取锁只有 Unix 上的 `flock` 与 Windows 上的 `LockFileEx` 两个实现；SQLite 引擎只在 Unix 与 Windows 上构建。宿主预置的实例不经本模块的 `New`，没有这把锁。

**迁移前的步骤在第一条待施加的迁移之前运行。** 待施加的迁移不为空时，本模块在互斥之下、未声明记录的核对之后，按声明它们的模块的依赖序、模块内按声明的次序，调用本次声明集内的每一条 `BeforeMigrate` 声明，取材域与迁移集相同；交给它的是待施加的清单，按施加的次序排列，每次交出一份新的副本，步骤改动它不影响这次运行。任何一个返回错误，其后的步骤不再调用，这次运行一条迁移也不施加，以 `ErrMigrationFailed` 终止，错误点名声明它的模块，并以 `%w` 保持步骤自己的错误。一条声明的 `Run` 为 nil 时同样以 `ErrMigrationFailed` 终止，有没有待施加的迁移都如此。没有待施加的迁移时不调用任何步骤。步骤在 `Migrate` 收到的上下文里运行，panic 照旧传出。它不在施加那次运行钉住的连接上：只开一条连接的库上，步骤经交付句柄发出的语句等的正是那条被钉住的连接，一直等到步骤的上下文结束；要读写数据库的步骤另开连接，或者不碰库。多副本部署里步骤拖得越久，其余副本等互斥越久。

**本模块不在事后报告“本次施加了哪几条”。** 施加之前，待施加的清单交给迁移前的步骤；施加之后，各副本看到的记录表、表与数据完全一致，因此任何事后观察都对称：一条没跑的迁移与一条跑过的迁移，在库上留下的痕迹由记录表抹平。需要可观察量的宿主经迁移文件自行建立：迁移自己的末尾记下执行它的会话身份（`current_setting('application_name')`），依赖方读回后与自己的会话身份比对；迁移文件因此承担了宿主记账。

## 错误与失败语义

启动期的失败一律终止启动。本模块自己判定的失败对应以下哨兵错误，每条都保持穿过它的错误链完好，包裹一律用 `%w`：

| 哨兵错误 | 触发条件 |
|---|---|
| `ErrConnectFailed` | 驱动打开失败，连通性校验未通过，`Open` 收到空白定位符，SQLite 的定位符把连接放进共享缓存模式，或 `Listen` 开监听连接、发出 `LISTEN` 失败 |
| `ErrPluginFailed` | 一个已声明的插件安装失败，一条插件声明里没有可安装的东西，或一条插件声明的条件出错 |
| `ErrMigrationFailed` | 一条迁移执行失败，迁移记录表读写失败，迁移目录含非 `.sql` 项，同一模块的声明之间有同名迁移文件，迁移前的步骤返回错误或没有给出 `Run`，或释放互斥失败 |
| `ErrMigrationLockTimeout` | 超时仍未取得迁移互斥 |
| `ErrForeignInstance` | `Migrate` 收到的预置实例不是本模块的 `New` 构造的 |

每条错误的文本给出修复动作所需的信息。`ErrConnectFailed` 点名方言与失败的环节，**不回显定位符本身，也从不含口令**：它承载凭据，且会出现在诊断输出中。驱动给出的原因原样保留，那就是诊断；PostgreSQL 的驱动在其中写出它尝试的用户名、库名与地址，不写口令。这一条同样用于 `Open` 在运行期建立连接失败：补救动作与启动期相同，都是检查那个定位符与它指向的服务，因而不另立一条。`ErrMigrationFailed` 落在某一条迁移上时，点名声明它的模块与文件名：要修的是声明它的那个模块，而本模块无从知道该怎么改它；落在记录表的读写上时没有这样一条可点名，文本给出失败的操作。这些共用一条哨兵，因为宿主的补救动作同属一类。释放互斥失败时，文本要写明迁移已经全部施加、失败落在释放上：不这么写，操作者会照着这条哨兵去查迁移文件，而迁移根本没有问题。`ErrMigrationLockTimeout` 单列，是因为它的补救动作不同：要查的是另一个副本为何迟迟没有做完，或者这个时限给得是否太短，而不是去改哪一条迁移。`ErrForeignInstance` 单列同理：要改的是宿主的预置（不为本模块预置实例，或改为预置本模块的 `New` 造出的实例）不是迁移文件；文本写明一条迁移也没有施加，并点名实例的类型。

取用日志的失败不在上表：缺提供者不是失败，本模块按缺席回退到进程根 logger；缺提供者之外的查找错误（有实例的提供者多于一个的 `core.ErrAmbiguousProvider` 即是）终止启动，错误点名本模块，并以 `%w` 保持查找自己的错误完好；提供者交不出 logger 时也终止启动，错误点名本模块（见日志一节）。

以上都是启动期的失败。加解密在运行期发生：密钥缺失、密文损坏、密钥与密文不匹配，以及字段级加密一节拒绝的那些读写，都在那时暴露，由 GORM 把错误带回调用点；被拒绝的 `Row` 经它交回的那一行报出（见字段级加密一节）。本模块不为它们另立哨兵：启动期的哨兵表供宿主在启动失败时分类，而运行期的错误落在具体那一次查询上，由发出它的代码处理。约束拒绝也是运行期的错误，同样不进这张表：它落在 GORM 已有的 `gorm.ErrDuplicatedKey` 与 `gorm.ErrForeignKeyViolated` 上（见外部接口契约的约束拒绝）。SQLite 文件的完整性检查与快照不经装配，它们的失败也不进这张表，落在 SQLite 实现子包自己的四个哨兵上（见外部接口契约的 SQLite 文件的运维）。

等锁放弃同样是运行期的错误，不进这张表。GORM 没有这一类的哨兵，本模块为它立一个运行期的类别 `ErrBusy`，与启动期的哨兵分开，附加在驱动错误旁边（见外部接口契约的等锁放弃）。无人执行的登记也是运行期的错误：`AfterCommit` 交回包着运行期类别 `ErrNoAfterCommit` 的错误，同样不进这张表（见外部接口契约的提交之后的工作）。

`Migrate` 中途失败会留下已施加的部分。该部分不在回滚范围内，也无法回滚：注册表的回滚只驱动 `Stop` 与 `Close`，而数据变更不因此撤销。这是迁移这件事本身的性质。

本次命令运行级纳入了而消解落选的模块，其表不建，而一个已启用模块的迁移可能引用它们。这类引用在启动时表现为 `ErrMigrationFailed`，不在声明时暴露：本模块不解析迁移文件的内容，无从预先判断一条语句引用了什么。只被静态级纳入的模块不落在这条代价里：它们不表态，表照常建立。未被本次命令纳入、也没有预置实例的模块另有一种失败形态：它根本不在取材域里，表不建，本模块与启动诊断都不说，只有带表模块自己的存在性探测会说（见迁移的应用）。

## 并发与事务边界

`*gorm.DB` 底层持有连接池，可被多协程并发使用，本模块不在句柄上另加锁；SQLite 实现在驱动层按数据库文件给写者排队（[ADR-db-sqlite-writer-queue](../../adr/adr-db-sqlite-writer-queue.md)）。加密序列化器同样会被多协程并发调用，它不持有可变状态：注册进 GORM 的那个序列化器是空结构体，密钥随每条语句的上下文到达，取出后只读。

装配期的建立连接、安装插件与应用迁移都发生在生命周期驱动的单协程中，此后句柄只读。

事务句柄由调用方自己传递，本模块不提供跨模块传递事务的通道。提交之后的工作以开事务的一方经 `Transact` 或 `WithAfterCommit` 开启为前提（见外部接口契约的提交之后的工作），以下都不承诺：经 GORM 直接开启（`Transaction`、`Begin`）的事务不识别，其中的登记报错；在 `Transact` 的 `fn` 里经 GORM 直接开的保存点（`tx.Transaction`）不识别，其中的登记挂在外层，保存点回滚后照样执行，要保存点的语义必须经 `Transact` 开；句柄设了 `DisableNestedTransaction` 时内层不开保存点，内层失败而外层照常提交，内层的函数已丢弃、写入却留下，这种句柄不支持；函数不持久、不跨进程，提交之后、执行之前进程退出，函数就不再执行，要至少执行一次的工作用事务发件箱或在事务内入队。声明了插件的模块要自己保证其回调在事务内外行为一致：插件的安装不区分句柄当前是否处在事务中。

一次提交被拒绝，这个事务就没有生效，它占用的连接回到池里时不在任何事务之中，不论被拒绝的原因是什么。SQLite 在拒绝 `COMMIT` 时让事务继续开着，以便应用修好再提交或稍后重试：延迟检查的外键在提交时发现违反是一种，提交在忙等时限内等不到写锁（回滚日志模式下另一个读者的事务占着共享锁）而以 `SQLITE_BUSY` 结束是另一种。database/sql 却在提交返回之后就把连接还回池里。本模块的 SQLite 实现因此在提交被拒绝时一律在同一条连接上回滚这个事务，再把连接交还；调用方收到的仍是提交的拒绝。不回滚的话，此后落到这条连接上的语句都报告成功却从不提交：别的连接看不见它们，连接关闭时一并丢失，在它上面开下一个事务则直接失败。PostgreSQL 在拒绝提交时自己结束事务，不需要这一步；它的驱动也不把停在事务里的连接交出去：提交出错而会话不在空闲状态时关闭这条连接，从池里取出的连接仍在事务里时丢弃它。

**语句运行中它的上下文结束时，SQLite 实现中断这条语句**（[ADR-db-waits](../../adr/adr-db-waits.md)）。驱动调用 `sqlite3_interrupt`，语句以上下文的错误失败，`errors.Is` 判得出 `context.Canceled` 或 `context.DeadlineExceeded`；它自己的改动不留下，连接照常可用。开启事务所用的上下文结束时，database/sql 回滚这个事务，此后在它上面的调用以上下文的错误或 `sql.ErrTxDone` 失败，什么也不提交，连接回滚之后回到池里。事务里的一条语句被中断，SQLite 因此自行回滚了整个事务时（显式事务里被中断的写语句即是），此后在这个事务上发的语句与提交都失败，错误包着那条语句的错误，这些语句不会在自动提交下执行，回滚照常返回；SQLite 因别的错误自行结束事务时也一样。中断与连接的关闭、事务的回滚以及 `Connection` 交还连接之间没有竞争。

**一条语句执行之前的等待，各段由不同的东西结束。** 它先等池里的一条连接，这段等待由语句的 `ctx` 界定，没有时限就一直等；只开一条连接的库上，调用方的事务或未关闭的结果集占着那条连接时，同一句柄上的另一条语句等的是它们（见配置一节）。SQLite 上的写语句接着在进程内排队（见本节 SQLite 实现给写者排队一段）：以 `IMMEDIATE` 或 `EXCLUSIVE` 开启的事务在 BEGIN 之前排队，事务外经 Exec 发出的语句在执行之前排队；排队随语句的上下文结束，以它的错误失败；排队与之后的等锁合计在一个忙等时限之内，排过队的那一条语句执行期间，连接的忙等时限取剩余时间，语句返回后仍是这个值就放回，语句自己改过的保留；排到时限仍没轮到，语句以零忙等时限发出，由 SQLite 以 `SQLITE_BUSY` 拒绝。它再等别的连接占着的锁：SQLite 在驱动里按连接上的忙等时限反复重试，方言默认给每条连接设 5 秒，定位符里的 `_pragma=busy_timeout(n)` 可改；语句带着会结束的上下文时，上下文结束会以它的错误结束这段等待，没有会结束的上下文时等满忙等时限才以 `SQLITE_BUSY` 失败。本模块自己发出的 BEGIN 随调用方的上下文，上下文结束会以它的错误结束这段等待，事务不开启；COMMIT 不带调用方的上下文，仍等满忙等时限。忙等时限按一条语句计，一条语句里先后等的锁都在它之内；一次调用发几条语句，就可能各等一个。共享缓存模式下的表锁不受忙等时限约束，只随语句的上下文结束，没有会结束的上下文时一直等，SQLite 实现因而不打开那种定位符（见配置一节）。PostgreSQL 的等锁随 `ctx` 结束，会话的 `lock_timeout` 另给每一把锁一个界，一条先后等几把锁的语句各等一个；`statement_timeout` 给整条语句一个界；它们来自定位符、角色与库的默认值或服务端配置，服务端默认都不设。本模块不改动 `lock_timeout` 与 `statement_timeout`：`Connection` 只给取连接设界，它的语句照引擎自己的规矩等锁（见外部接口契约的有界的连接）。

**SQLite 实现以 `IMMEDIATE` 开启事务**（[ADR-db-waits](../../adr/adr-db-waits.md)）。事务在开启时就要写锁，等满忙等时限，或在调用方的上下文结束时以它的错误失败，事务不开启；先读后写的事务因此在别的连接写着时等待，与 PostgreSQL 上同样的事务一样，要么最终提交，要么等满忙等时限或在上下文结束时失败，不会因为先读过而当即失败；同一进程内经本驱动打开的连接上，这些事务按到达次序取得写锁，别的进程的写者不在此列（见下一段）。开启的语句由实现子包发出，不经驱动。定位符的 `_txlock` 参数指明别的开启方式时照它：取第一个，`deferred`、`immediate`、`exclusive` 不分大小写，不认得的值拒绝打开，定位符带不带 `_time_format` 都如此。以只读方式开启的事务（`sql.TxOptions{ReadOnly: true}`）以 `DEFERRED` 开启，不论定位符怎么写，并在事务期间拒绝写入：数据的写入与 schema 变更都以 SQLite 自己的 `SQLITE_READONLY` 失败，本模块不给它分类（[ADR-db-errors](../../adr/adr-db-errors.md)）；被拒的只是那一条语句，事务照常可读，这一点与 PostgreSQL 不同，PostgreSQL 拒绝之后整个事务只接受回滚。事务结束时连接回到开启前的样子，`query_only` 本来开着的连接保持开着，池里别的连接不受影响；最后一个 `mode` 参数为 `ro`、又没写 `_txlock` 的 `file:` 定位符上的事务同样以 `DEFERRED` 开启。连接写不了库的定位符上，事务照常开启、照常读，其中的写入与这条连接上别的写入一样被 SQLite 拒绝：SQLite 把它以只读方式打开的库（`mode=ro`、`immutable=1`、进程没有写权限的文件）上的 `IMMEDIATE` 与 `EXCLUSIVE` 开启当作读事务开启；`query_only` 开着的连接上它拒绝 `IMMEDIATE` 与 `EXCLUSIVE` 开启，实现在那里改以 `DEFERRED` 开启，不论定位符写的是哪种方式，`query_only` 由定位符的 `_pragma` 打开还是由一条语句在这条连接上打开都一样。以 `IMMEDIATE` 开启的事务只读不写也占着写锁，同一个文件库上两个这样的事务一个等另一个结束；只读的工作以只读方式开启事务，或者不开事务。以 `DEFERRED` 开启的事务读过之后再写，写锁在别的连接手里时 SQLite 不等，当即以 `SQLITE_BUSY` 拒绝，WAL 日志模式下同样如此。GORM 为一次写入开的事务里，开启随调用方的上下文，开启时等别的写者放开写锁，上下文结束会以它的错误结束这段等待，事务不开启；回滚日志模式下提交不带调用方的上下文，还要等读者读完，一次写入因此至多等两个忙等时限。

**SQLite 实现在进程内按数据库文件给写者排队**（[ADR-db-sqlite-writer-queue](../../adr/adr-db-sqlite-writer-queue.md)）。排队的有两种：以 `IMMEDIATE` 或 `EXCLUSIVE` 开启的事务，排到之后持有到事务结束；事务外经 Exec 发出的语句，预编译的也算，持有到语句返回。经 Exec 发出的读与 PRAGMA 同样排队。查询、以只读方式或以 `DEFERRED` 开启的事务、事务里的语句与保存点不排队。文件按解析后的路径认作同一个库，解析失败时按定位符里的写法，进程内共用的 memdb 库按名字认；交付的句柄、`Open` 自建的句柄与宿主用 `Dialector` 自建的句柄都经同一个驱动，同一个库上共用一个队列，经 `Connection` 钉住的连接照样排队。只属于单条连接的库、共享缓存模式的连接、只读打开的连接（`mode=ro`、`immutable=1`）不排队。提交、回滚、提交被拒后的回滚、BEGIN 失败、SQLite 自行结束事务与连接关闭都放行下一个写者，panic 也一样。排队不可重入：排到的事务在回调里经同一文件的另一条连接再写，排在自己后面，等满忙等时限以 `SQLITE_BUSY` 失败，与等 SQLite 的写锁时相同；经 Exec 发出的读与 PRAGMA 同样排在后面，等满忙等时限才以零忙等时限执行，而它们本身不等写锁，不排队时当即返回。队列之外的写照旧经忙等回调与排队的写者争锁，彼此不按次序：经查询路径发出的写（`UPDATE … RETURNING` 经 `Raw().Rows()` 或 `Scan` 发出，中继与任务队列的认领即是），经 Exec 直接发 `BEGIN` 开的事务，别的进程与直接用驱动名打开的连接；经 Exec 发过 `BEGIN` 的连接此后在事务外的每条 Exec 逐条排队。完整性检查与快照经裸驱动打开，不排队。

**调用方开着的事务挡不挡另一条连接上的写入，看它占着什么锁。** 模块替调用方在另一条连接上写入时（见外部接口契约的有界的连接），文件库上的这次写入是这样：调用方的事务以 `IMMEDIATE` 或 `EXCLUSIVE` 开启时，从开启起就占着写锁，读没读过、写没写过都一样，写入等到忙等时限或上下文结束，以 `SQLITE_BUSY` 或上下文的错误失败（写入经 GORM 为一次写入开的事务时，开启随调用方的上下文，上下文结束会以它的错误结束这段等待，事务不开启；提交不带调用方的上下文，等满忙等时限才以 `SQLITE_BUSY` 失败），回滚日志模式与 WAL 日志模式下都如此。以 `DEFERRED` 开启的事务（以只读方式开启的，定位符写了 `_txlock=deferred` 的，连接写不了库的）还没读写过时不挡写入；读过之后，回滚日志模式下它占着共享锁，写入的提交等它读完，同样等满忙等时限失败，WAL 日志模式下不挡；写过之后（以只读方式开启的事务写不了）它占着写锁，写入等到忙等时限或上下文结束才失败（经 GORM 开的事务时，开启随调用方的上下文，上下文结束会以它的错误结束这段等待，事务不开启；提交不带调用方的上下文，仍等满忙等时限），只有一种例外：定位符写了 `_txlock=deferred` 时写入的事务同样以 `DEFERRED` 开启，先读后写的那一种当即失败。

迁移的事务边界见迁移的应用一节：一条迁移的执行与记录同属一个事务，条与条之间不是。进程之间的协调也在那里：同一个库上同时启动的多个进程，其迁移过程互斥。

## 扩展点

**插件。** 语句级的横切能力经此接入：声明一条 `Plugin` 资源，本模块在交付句柄之前安装它；声明可带本次运行的条件 `InForce`，由声明方按自己的配置决定这次装不装（见插件的安装）。这是[租户隔离](tenant/design-tenant.md)、[审计](audit/design-audit.md)这类需要上层概念的能力作用于本模块所交付句柄的唯一途径，也是本模块把它们排除在自身职责之外的前提（[ADR-db-plugin-scope](../../adr/adr-db-plugin-scope.md)）。

本模块不校验插件装对了：它不认识插件的内容，一个声明了却对某类模型不生效的插件，在这里表现为安装成功。这一层的校验属于声明该插件的模块。

**插件建议可被多次 `Initialize`，本模块不校验这一点。** `Open` 自建的连接复用同一批插件实例，而 GORM 的 `Use` 对每个句柄各调一次 `Initialize`：一个把首个 `*gorm.DB` 捕获进闭包的插件，在第二个句柄上表现为安装成功而不生效。这一条是写给声明方的建议，不是要求：插件是外部类型，本模块没有可观察的途径判断一个插件是否可重复初始化。不满足这条建议的插件，失效形态是静默的，判定它是否满足留在声明方那一侧（[ADR-db-plugin-scope](../../adr/adr-db-plugin-scope.md)）。

**方言实现。** 新增一种方言即新增一个实现子包，绑定该方言的驱动，交付 `Database`；接口包在此增加 `Dialect` 的一个取值，在 `namesColumn` 里给出这个引擎解析标识符的规则，在 `MaxBindVariables` 里给出它的绑定变量上限，功能接口与资源类型都不变。规则不经 `Spec` 交给本模块：加密列的判断发生在只拿得到语句的回调里，规则写在接口包，由句柄上的引擎标记选出。没有给出规则的引擎取 SQLite 与 PostgreSQL 的规则之并，按其中任一引擎的规则与加密列同名的名字都认作加密列（见字段级加密、[ADR-db-encryption](../../adr/adr-db-encryption.md)）：在那个引擎上，一个其实指向别的列的名字会被封装或拒绝，而明文不会写进加密列。各模块的迁移集增加一个同名子目录即支持该方言，不增加则视为不支持。方言实现要满足这些：把 DDL 纳入事务，否则迁移的执行与记录不再原子；能一次执行含多条语句的迁移文件，而不要求本模块切分 SQL 文本；出现在多副本部署中的，还要提供跨进程互斥。都见迁移的应用一节。它要经 `Spec.ConstraintViolation` 认出唯一约束与外键的拒绝，`NewModule` 拒绝不给出这一项的 `Spec`：少了它，同一种拒绝在这个方言上就认不出来（见外部接口契约的约束拒绝）。等锁放弃经可选的 `Spec.Busy` 认出，不给出时这个方言上的等锁放弃保持驱动错误原样，不带 `ErrBusy`（见外部接口契约的等锁放弃）。服务端能在连接之间传递通知的方言经 `Spec.Listen` 给出监听的做法，用它自己绑定的驱动开连接；不给出的方言上，`Listen` 交回包着 `errors.ErrUnsupported` 的错误（见外部接口契约的监听连接）。方言的定位符里有等锁不受忙等时限约束的形态时，实现子包在自己的 `Dialector` 里拒绝它，不交给本模块打开，SQLite 的共享缓存即是（见配置一节）。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 连接的建立与关闭 | 已实现 | `pkg/db/open.go` `openHandle`、`pkg/db/db.go` `Close`、`CloseWithin`、`ConnectionsHeldError`、`pkg/db/module.go` `closeInstance` |
| 只属于单条连接的库 | 已实现 | `pkg/db/module.go` `Spec.ConnectionScoped`、`pkg/db/sqlite/locator.go` `connectionScoped`、`readLocator`、`sqliteURI` |
| 共享缓存定位符的拒绝 | 已实现 | `pkg/db/sqlite/sqlite.go` `Dialector`、`sharesCache`、`refusedDialector`、`pkg/db/sqlite/locator.go` `readLocator` |
| SQLite 定位符的缺省与承诺的键 | 已实现 | `pkg/internal/sqlitedialect/sqlite.go` `withDefaults`、`pkg/db/sqlite/sqlite.go` 包文档 |
| 额外连接的自建 | 已实现 | `pkg/db/handle.go` `(*database).Open` |
| 额外连接的来历 | 已实现 | `pkg/db/plugins.go` `OpenedFrom`、`markOpened` |
| 有界的连接 | 已实现 | `pkg/db/connection.go` `Connection`、`pooledOn`、`pinnedConn`、`PoolOf` |
| 提交之后的工作 | 已实现 | `pkg/db/aftercommit.go` `AfterCommit`、`Transact`、`WithAfterCommit`、`Pending`、`ErrNoAfterCommit` |
| 连接池之外的监听连接 | 已实现 | `pkg/db/listen.go` `Listen`、`pkg/db/postgres/listen.go` `listen` |
| 软删除 | 已实现 | 由 GORM 提供，随 `pkg/db/handle.go` `(*database).DB` 交付 |
| 字段级加密与盲索引 | 已实现 | `pkg/db/serializer.go` `installEncryption`、`pkg/db/crypto.go` `deriveSubkey`、`pkg/db/handle.go` `(*database).BlindIndex` |
| 不经模型字段的读写 | 已实现 | `pkg/db/encryptedwrites.go` `sealUpdate`、`sealCreate`、`refuseUnsealedStruct`、`refuseSpelledInsert`、`insertWrites`、`shadowingField`、`pkg/db/encryptedreads.go` `guardReads`、`guardRowReads`、`refusedRow`、`refuseRenamedRead`、`mentions`、`pkg/db/identifiers.go` `sealedTarget`、`namesColumn` |
| 约束拒绝的识别 | 已实现 | `pkg/db/constraints.go` `classifyingDialector`、`installRowClassification`、`pkg/db/sqlite/sqlite.go` `constraintViolation`、`pkg/db/postgres/postgres.go` `constraintViolation` |
| 等锁放弃的识别 | 已实现 | `pkg/db/errors.go` `ErrBusy`、`pkg/db/module.go` `Spec.Busy`、`pkg/db/constraints.go` `classifyingDialector`、`installRowClassification`、`pkg/db/sqlite/sqlite.go`、`pkg/db/postgres/postgres.go` |
| SQLite 事务的开启方式 | 已实现 | `pkg/db/sqlite/transactions.go` `transactionConn.BeginTx`、`transactionConn.queryOnly`、`pkg/db/sqlite/locator.go` `beginStatement` |
| SQLite 写者的进程内排队 | 已实现 | `pkg/db/sqlite/writegate.go` `writeGate`、`holdWriteGate`、`dropWriteGate`、`writeGateKey`、`pkg/db/sqlite/transactions.go` `transactionConn.queueWrite`、`transactionConn.BeginTx`、`transactionConn.ExecContext`、`zeroResultStmt.ExecContext`、`transactionConn.Close` |
| SQLite 只读事务拒绝写入 | 已实现 | `pkg/db/sqlite/transactions.go` `transactionConn.BeginTx`、`transaction.Commit`、`transaction.Rollback` |
| 经日志模块写出的不带值的语句日志 | 已实现 | `pkg/db/logger.go` `statementLogger`、`failureClasses`、`pkg/db/module.go` `Spec.logger`、`pkg/db/handle.go` `database`、`pkg/db/open.go` `openHandle` |
| 凭据的脱敏登记 | 已实现 | `pkg/db/module.go` `(Spec).logger`；`pkg/db/secrecy_test.go` |
| SQLite 被拒提交的回滚 | 已实现 | `pkg/db/sqlite/transactions.go` `transaction.Commit` |
| SQLite 文件的完整性检查与一致快照 | 已实现 | `pkg/db/sqlite/integrity.go` `CheckIntegrity`、`ErrCorrupt`、`ErrIO`、`ErrUnreadable`、`ErrHotJournal`、`pkg/db/sqlite/snapshot.go` `Snapshot` |
| SQLite 语句被中断后的事务状态 | 已实现 | `pkg/db/sqlite/transactions.go` `transactionConn`、`transaction` |
| 插件的安装 | 已实现 | `pkg/db/plugins.go` `collectPlugins`、`installPlugins`、`pkg/db/handle.go` `newDatabase` |
| 插件声明的条件 | 已实现 | `pkg/db/resources.go` `Plugin.InForce`、`pkg/db/plugins.go` `collectPlugins` |
| 预置实例的拒收与 `ErrForeignInstance` | 已实现 | `pkg/db/module.go` `NewModule`、`Spec.ownProduct`、`closeInstance`、`deliveredHandle`、`pkg/db/errors.go` `ErrForeignInstance` |
| 迁移的查询 | 已实现 | `pkg/db/migrate.go` `AppliedMigrations`、`DeclaredMigrations`、`MigrationRecord`、`PlannedMigration` |
| 未声明记录的报告 | 已实现 | `pkg/db/migrate.go` `applyMigrations` |
| 迁移前的步骤 | 已实现 | `pkg/db/resources.go` `BeforeMigrate`、`pkg/db/migrate.go` `applyMigrations` |
| 迁移的收齐与应用 | 已实现 | `pkg/db/migrate.go` `collectMigrations`、`applyMigrations` |
| 给宿主测试用的 SQLite 已迁移数据库夹具 | 已实现 | `pkg/db/sqlite/sqlitetest/sqlitetest.go` `Open`、`OpenWith`、`Options`；`pkg/db/sqlite/sqlitetest/deps_test.go` |
| 迁移的跨进程互斥 | 已实现 | `pkg/db/migrate.go` `MigrationLock`、`pkg/db/postgres/lock.go` `NewMigrationLock` |
| SQLite 数据库文件的进程级独占 | 已实现 | `pkg/db/module.go` `Spec.Exclusive`、`pkg/db/handle.go` `newDatabase`、`pkg/db/module.go` `closeInstance`、`pkg/db/sqlite/lock.go` `LockDatabase`、`ErrDatabaseInUse` |
| 慢语句的界 | 已实现 | `pkg/db/config.go` `SlowStatementThresholdKey`、`pkg/db/logger.go` `statementLogger`、`pkg/db/open.go` `openHandle` |
| PostgreSQL 实现子包 | 已实现 | `pkg/db/postgres/module.go` `Module` |
| 引擎的绑定变量上限 | 已实现 | `pkg/db/db.go` `Dialect.MaxBindVariables` |
| SQLite 实现子包 | 已实现 | `pkg/db/sqlite/sqlite.go` `Module` |
