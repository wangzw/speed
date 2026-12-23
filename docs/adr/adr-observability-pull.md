# 指标的拉取式读取以读数器扩展点承载，Prometheus 出口是交付读数器的导出后端

## 背景

装配器为每个指标导出器构造一个周期读数器，指标只在每个导出周期推给导出后端（本模块设计文档的 provider 的构造次序一节）。单机部署常常没有采集端：只能推，就等于没有指标。Prometheus 这类既有监控系统按自己的节奏抓取，要的是抓取那一刻的累计值，正文是它的文本格式（[REF-prometheus-exposition-format](../references.md)）。

装配器交付的 meter provider 是上游 API 的只写接口，读不回记录过的值。上游 SDK 的指标 provider 可以挂多个读数器，手动读数器按需收集当前的累计值；上游另有一个 Prometheus 导出器，它本身就是一个读数器，被抓取时收集，并换算成 Prometheus 的指标名与标签（[REF-opentelemetry-go](../references.md)）。上游的读数器接口带未导出的方法，上游以外的类型只能内嵌上游的读数器来满足它。

导出目的地一个目的地一个模块，非排他交付导出器功能（[ADR-observability-packaging](adr-observability-packaging.md)）。装配器只在导出周期到来时调用导出器，导出器没有按需读取的途径。

## 考虑过的选项

### 指标只经导出后端推出

采纳它意味着没有采集端的部署要么另起一个采集端，要么不看指标。

**否决**：使用方为了让本机部署也有指标，只能在本模块之外另存一份平行的累加，再自写文本渲染与路由，同一次记录有了两个来源。

### 宿主登记一个自定义导出后端，把每个周期收到的累计值存成快照供抓取

采纳它意味着本模块不加任何东西，宿主的导出后端在每次导出时留下一份快照，抓取时渲染它。

**否决**：装配器只在导出周期到来时调用导出后端的导出器，抓取读到的是上一个周期的值，至多滞后一个 `metric.interval`；把周期调短，只是用更多的导出换更小的滞后。

### 装配器的产物另交出收集方法

采纳它意味着装配器的产物除两个 provider 接口之外再交出 `Collect`，宿主取用一个本模块自定义的功能来读当前值。

**否决**：要另立一个只在本模块出现的功能标识与产物类型，等于在上游 SDK 的读数器之外另造一份等价抽象（[ADR-observability-library](adr-observability-library.md)）；它也只给出一种读法，Prometheus 文本仍要另写。

### 本模块自写 Prometheus 文本渲染

采纳它意味着本模块从手动读数器取数，自己换算指标名、写直方图的 `le` 区间、转义与排序标签。

**否决**：这些上游的 Prometheus 导出器都已做了；自写一份，就要随 Prometheus 的格式与上游语义约定一起维护，与本模块只装配上游、不另造信号形态的定位相背（[ADR-observability-scope](adr-observability-scope.md)）。

### 把读数器开放为扩展点，Prometheus 出口是交付读数器的导出后端

采纳它意味着接口包新增上游读数器接口的别名作为功能标识，交付它的模块非排他；装配器把收到的读数器挂到指标 provider 上；新增子包 `observability.prometheus` 交付上游的 Prometheus 导出器，在配置点名的端上挂一条路由答出它。

**采纳**：见决策。

## 决策

采纳：**指标的拉取式读取以读数器扩展点承载，Prometheus 出口是交付读数器的导出后端。** 接口包以 `MetricReader` 别名上游 SDK 的读数器接口，`(*observability.MetricReader)(nil)` 是非排他的功能。装配器收下每一个读数器，原样挂到指标 provider 上，不套转发包装，读数器随指标 provider 的关停释放。`observability.prometheus` 交付上游的 Prometheus 导出器，导出器登记在本模块自己建的注册表上，不登记到 Prometheus Go 客户端库进程级的默认注册表（[REF-prometheus-client-golang](../references.md)），并在 `observability.prometheus.endpoints` 点名的每个端上以 `GET` 挂 `observability.prometheus.path`。要在进程内读当前值的宿主登记一个交付手动读数器的模块，本模块不为此另立接口。

## 后果

没有采集端的部署纳入 `observability.prometheus` 就能让抓取方读到指标，读到的是抓取那一刻的累计值；一次记录只有一个来源，使用方不必再存一份平行的累加。

**接受的代价：**

- **`pkg` 模块多了 Prometheus 的依赖。** 上游的 Prometheus 导出器与 Prometheus 的 Go 客户端库进入 `pkg` 的 `go.mod`。只有 import `observability/prometheus` 的宿主编译它们；接口包与装配器不触及它们，由依赖预算的测试判定。
- **读数器不受转发包装与截断点约束。** 上游的读数器接口包装不了，装配器原样挂上；拉取式的读数器没有导出可截。宿主经这个功能交付一个周期读数器时，它的导出失败交给上游的错误处理器，不经日志链；它的末次导出不受截断点约束；它的导出器由它自己在关停时释放。
- **指标在 Prometheus 一侧的形态由上游导出器换算。** 指标名、单位后缀、计数器的后缀、`target_info` 与作用域标签都取上游 Prometheus 导出器的默认，本模块不设选项；上游换版改了换算，抓取方读到的名字随之改变。
- **路由不认证抓取方。** 它经过所在端的全部层，本模块不为它豁免认证，也不加认证；挂在不设认证的端上时，能连到该端的任何人都读得到全部指标，包括路由模板与操作 ID。
- **没有装配器时路由答出空的正文。** 只纳入 `observability.prometheus` 而没有纳入装配器，或装配器被预置了实例时，读数器不挂在任何 provider 上：路由照常应答，正文不含任何指标。
