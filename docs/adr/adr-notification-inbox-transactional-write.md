# 在调用方事务里写站内信的接口单列一个接口包，由 notification.inbox 交付

## 背景

宿主的一次写入要连带给某个账户写一条站内信，两者必须同成同败：写入回滚了，站内信不该出现；写入提交了，站内信不能丢。`notification.Inbox.Write` 在收件箱自己的短事务里提交，调用方只能在自己提交之前或之后调用它，两个时机都不成立：提交之后调用，两步之间进程终止，写入留下而站内信丢失；提交之前调用，站内信已经可见，调用方的事务仍可能回滚。

作业与事件已经有同一形态的接口：`txqueue.Queue.EnqueueTx(tx, ...)` 把作业行写在调用方的事务里（[ADR-jobs-transactional-enqueue](adr-jobs-transactional-enqueue.md)），`outbox.Outbox.Stage(tx, evt)` 在调用方的事务里暂存一条宣告，提交之后发布（[ADR-outbox-scope](adr-outbox-scope.md)）。收件箱表与调用方的数据在同一个库里，站内信行同样可以写进调用方的事务。

根包 `pkg/notification` 只依赖标准库与作业接口包，只构造通知类型的业务模块因此不背存储；而事务的会话是 GORM 的类型。

写进调用方事务的行要到调用方提交才可见，从插入到提交的间隔由调用方决定，MCP 事件的来源因此必须按提交的先后排出消息，按写入时刻排序就会漏送。收件箱的每次写入在写行的事务里向变更日志的 `notification.inbox` 流追加一条记录，事件位置就是记录的位置，按提交的先后可见（[ADR-changelog-event-source](adr-changelog-event-source.md)）；PostgreSQL 上一次追加持有这个流的计数行锁直到事务结束（[ADR-changelog-commit-order](adr-changelog-commit-order.md)）。

`notification.inbox.created` 要在写行的事务提交之后才发布，GORM 的事务没有提交之后的回调。装配了事件总线时，实时推送靠这条事件提示同一实例上的连接（REQ-notifications-013）。

## 考虑过的选项

### 调用方提交之后调 `Write`，失败由调用方补偿

**否决**：提交与写入之间进程终止时，没有任何一方知道站内信缺了；补偿要每个调用方各写一遍，而且只覆盖 `Write` 返回错误的情形。

### 调用方自建一张表，在事务里写，再由自己的循环调 `Write`

**否决**：每个宿主各建一张表、各写一个循环，收件箱的去重只在循环那一步生效；站内信的可见时间又多了一个循环周期。

### `notification.Inbox` 加一个带事务的方法

**否决**：根包因此依赖 GORM，每个只构造通知类型的业务模块都背上它；`Inbox` 加方法，对每个交付它的实现都是不兼容变更。

### 单列接口包，由 notification.inbox 交付

**采纳**，见决策。

## 决策

采纳：**在调用方事务里写站内信的接口是单列的接口包 `pkg/notification/inboxtx`，由 `notification.inbox` 排他交付。**

- `inboxtx.Writer.WriteTx(tx, recipient, m, dedupeKey)` 把行写在 `tx` 自己的会话上、在 `tx` 的上下文下，随调用方的语句一同提交或回滚，不另取连接；租户取自 `tx` 的上下文，去重与 `Write` 相同，行的变更日志记录追加在同一个事务里。
- `tx` 不在事务中，或不出自交付句柄的连接池，以本包的哨兵拒绝，什么都不写；判据与 `txqueue.Queue.EnqueueTx` 相同。
- 新落一行时，`notification.inbox.created` 经 `outbox.Outbox.Stage` 暂存，调用方提交之后发布；没有事件总线时与 `Write` 一样不发。
- 接口包只依赖根包与 GORM，根包仍然只依赖标准库与作业接口包。

## 后果

站内信与调用方的写入同成同败，`notification.inbox.created` 在调用方提交之后才发布；要原子写站内信的宿主不必自建表。

**接受的代价：**

- PostgreSQL 上一次追加持有流的计数行锁直到事务结束，所有收件箱写入因此串行提交；调用方在 `WriteTx` 之后把事务开得越久，投递流水线的写入等得越久。两个事务交叉命中对方的去重键时会被判出死锁。
- 有事件总线而要用 `WriteTx` 的装配，须同时装配发件箱。
- 只有收件箱表、变更日志与调用方的数据同在一个库时，`WriteTx` 才能写。

## 失效条件

站内信写入量大到同一个流的串行提交成为瓶颈，或者需要在收件箱以外的库里写站内信成为常态。
