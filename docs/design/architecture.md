# 架构

## 概览

### 核心概念

speed 以库的形式交付。`pkg` 是一个 Go module，其下每个目录是一个包；功能目录的根包承载该功能的接口与公共逻辑，该功能的多种实现拆为它的子包，每个实现子包各自绑定自己的第三方库并登记为一个[模块](../glossary.md)（[ADR-module-layout](../adr/adr-module-layout.md)）。一个功能目录也可以容纳依附于该功能的另一项功能，它的接口包是这个目录下的子包，实现是那个子包的子包，事件目录里的事务发件箱即是（[ADR-outbox-packaging](../adr/adr-outbox-packaging.md)）。**并非每个顶层目录都承载功能**：`pkg/internal/` 不承载功能，住在它之下的是共享单元。一个共享单元或封装第三方客户端，供多个实现子包共用；或提供测试夹具，供多个模块的测试共用，功能目录根包的测试也在其内。共享单元不登记模块（[ADR-shared-backend-unit](../adr/adr-shared-backend-unit.md)）。

宿主编写自己的 `main`，import 所需的模块，驱动启动与停止。speed 不接管程序入口，也不规定应用的形态：HTTP 服务、gRPC 服务、不对外暴露入口的后台进程，都由模块与宿主自己组成（[ADR-core-scope](../adr/adr-core-scope.md)）。

`pkg/core` 承载模块化的基础设施（描述符、注册、预置、查询、生命周期驱动），以及零第三方依赖的公共基础设施。`pkg/config` 承载启动期的值的加载，以及宿主用来写出子命令的命令树，并登记交付配置读取接口的 `config` 模块。其余功能目录各提供一种功能，对外入口也是模块；不承载功能的共享单元不在此列。

| 概念 | 与其他概念的关系 | 生命周期与存续 |
|---|---|---|
| 模块 | 向[注册表](../glossary.md)登记一份描述符；按功能标识取用别的模块交付的功能；由宿主的装配决定是否参与某次驱动 | 编译期随 import 进入可用集；驱动期间建立实例，`Close` 之后实例释放，描述符留在注册表里直到进程结束 |
| 描述符 | 模块向注册表登记它，注册表按它认识模块；其中的构造期依赖决定构造顺序 | `init` 期写入进程级注册表，此后不变，随进程存续 |
| 注册表 | 持有全部描述符与各模块实例；驱动按阶段建立并关闭实例 | 描述符部分在驱动之前写入；实例部分随驱动建立，`Stop` 与 `Close` 之后释放 |
| 功能 | 模块在描述符里声明交付它，别处按功能标识取用 | 类型在编译期确定；运行期由启用集里的提供者兑现，提供者退出后不再可解析 |
| 排他交付 | 标注在模块对某个功能的交付声明上；多个提供者并存时由消解裁决，声明排他的提供者不被依赖闭包自动纳入 | 随描述符在 `init` 期冻结；消解之后仍启用且仍有其他启用的提供者即启动失败，被禁用的一方不再主张独占 |
| 预置实例 | 由宿主在驱动之前生成并预置给恰好一个已登记模块；不看命令树是否纳入，驱动开始时并入参与集 | 经 `Supply` 写入注册表；自驱动开始即视为已构造，`Stop` 与 `Close` 对它照常执行 |
| 可用集 | 是声明集、参与集与启用集的超集，声明集、参与集与启用集都从它收窄得出 | 进程级注册表的可用集由 import 决定，启动后不再变化；另建的注册表由宿主在驱动前手工登记 |
| 声明集 | 参与集与静态级纳入的模块之并，是资源消费点可选的取材域之一 | 每次驱动在第一个 `Prepare` 之前确定，驱动结束后不再有意义 |
| 参与集 | 运行级纳入的模块连同依赖闭包，或 `Run` 入口下的全部已登记模块，加上预置实例；启用集从这里减去自行关闭与消解禁用的模块得出 | 每次驱动在第一个 `Prepare` 之前确定 |
| 启用集 | 参与集中未自行关闭、也未被消解禁用的模块，这次运行实际被构造与驱动的集合 | 消解完成之后确定，驱动期间不变 |
| 阶段 | 模块的阶段回调落在它上面，注册表逐个推进；驱动深度从阶段集合里选一个终点；`Stop` 与 `Close` 不是可选阶段 | 固定集合，每次驱动按顺序执行；深度之后的阶段不执行 |
| 驱动深度 | 从阶段集合里选终点，决定本次驱动执行到哪个阶段；`Run` 固定为 `Serve` | 每次驱动一个值，由命令树指定；`Run` 入口固定 |
| 宿主 | import 模块决定可用集，写出命令树决定纳入与驱动深度，调用 `Run` 时参与集为全部已登记模块，并决定 `ctx` 何时取消 | 进程的拥有者；模块与注册表都在它的进程内 |

概念之间的关系如下图。

```mermaid
flowchart TD
    Host["宿主：写 main、命令树或 Run"]
    Module["模块：登记一份描述符"]
    Descriptor["描述符：名称、构造期依赖、功能、资源、阶段回调"]
    Registry["注册表：描述符部分与实例部分"]
    Capability["功能：模块之间取用的接口类型"]
    Exclusive["排他交付：交付声明上的独占标注"]
    Supplied["预置实例：宿主在驱动前 Supply"]
    Available["可用集：import 与手工登记的全部已登记模块"]
    Declaring["声明集：参与集与静态级纳入之并"]
    Participating["参与集：运行级纳入、依赖闭包与预置实例"]
    Enabled["启用集：参与集中实际被驱动的模块"]
    Stage["阶段：Prepare 到 Close 的固定时机"]
    Depth["驱动深度：Prepare 到 Serve 之一"]

    Host -->|"import"| Available
    Host -->|"命令树：运行级纳入"| Participating
    Host -->|"命令树：静态级纳入"| Declaring
    Host -->|"Run：全部已登记模块"| Participating
    Host -->|"指定"| Depth
    Module -->|"登记"| Descriptor
    Descriptor -->|"写入并冻结"| Registry
    Registry -->|"驱动阶段回调"| Module
    Descriptor -->|"构造期依赖决定构造顺序"| Module
    Module -->|"声明交付"| Capability
    Module -->|"标注"| Exclusive
    Capability -->|"按标识取用"| Module
    Exclusive -->|"消解时裁决"| Enabled
    Exclusive -->|"声明排他的提供者不被闭包自动纳入"| Participating
    Supplied -->|"驱动前写入"| Registry
    Supplied -->|"驱动开始时并入"| Participating
    Available -->|"本次运行纳入，收窄为"| Declaring
    Declaring -->|"去掉仅被静态级纳入的模块，收窄为"| Participating
    Participating -->|"减去自行关闭的模块，再消解，收窄为"| Enabled
    Registry -->|"逐阶段驱动"| Stage
    Depth -->|"限定推进到哪一阶段"| Stage
```

图与表未表达以下约束。集合逐级收窄：声明集含参与集，参与集含启用集，它们都在可用集之内；集合按每次驱动计算，不跨驱动存续。进程级注册表的可用集是编译的结果，不是宿主的一份声明，宿主的一个依赖 import 进来的模块同样在内；另建的注册表由宿主在驱动前手工登记。参与集的模块在 `Prepare` 中按自己的配置表态，可以自行关闭并给出原因；被纳入而无法启动是一次启动故障。启用集从参与集中减去自行关闭的模块，再减去消解禁用的模块；自行关闭来自模块自己的表态，消解禁用来自消解。预置实例绕开命令树进入参与集，并入的只是它本身，不为它展开依赖闭包。描述符在登记之后不可变，注册表原样保存资源而不解释其含义，资源声明是否生效由消费点按架构不变量 15 裁定。阶段集合固定，驱动深度只决定推进到哪个阶段，`Stop` 与 `Close` 在任何一次驱动结束时都执行。

### 设计主线

| 问题 | 机制 | 展开位置 |
|---|---|---|
| 模块之间如何在不相互 import 的前提下取用彼此 | 功能以接口类型表达，声明与取用都用功能标识，构造期依赖决定顺序 | [core](modules/design-core.md) |
| 一次运行如何从已编译的全部模块中选出参与者与启用者 | 可用集、声明集、参与集与启用集逐级收窄，纳入分运行级与静态级 | [装配与驱动](#装配与驱动) |
| 多个实现交付同一功能时如何选出唯一生效者 | 排他交付与消解：显式启用的竞争者让默认实现退让，仍并存多个排他者即启动失败 | [core](modules/design-core.md) |
| 启动期的值如何与运行期可变的参数分开 | 配置承载启动期读取一次的值，设置承载运行期可变、可按租户取值的参数 | [config](modules/design-config.md)、[settings](modules/settings/design-settings.md) |
| 生命周期如何按固定次序展开并在停机时先排空入口 | 固定阶段集合与驱动深度；入口模块的 `Stop` 等排空结束才返回 | [core](modules/design-core.md)、[http](modules/http/design-http.md) |
| 一个进程如何对外暴露一组确定的请求路径 | 入口模块按配置的监听、端点与认领前缀组装分派，中间件按阶段与阶段内约束排序 | [http](modules/http/design-http.md) |
| 横切能力如何取得业务事实而不耦合每个业务模块 | 事件总线按类型订阅，审计经捕获通路把事实写入自有表 | [event](modules/event/design-event.md)、[audit](modules/audit/design-audit.md) |
| 一个模块如何按提交顺序处理另一个模块的事实，每个只处理一次 | 写入方在写入的事务里向日志流追加，读者在自己的事务里认领读者位置、读取、写下结果并提交新位置 | [changelog](modules/changelog/design-changelog.md) |
| agent 如何以与 HTTP 调用相同的准入调用接口操作 | operation 声明导出为工具，MCP 模块从契约片段生成工具，工具调用经进程内分派在目标端点的整条链上重放 | [mcp](modules/design-mcp.md)、[http](modules/http/design-http.md) |
| agent 如何在工具调用之外得知新的事件，断线期间的事件如何补上 | 模块声明 MCP 事件并登记能按位置读取的来源，MCP 模块以一个已有读取接口的答复决定能否订阅，再从来源读出事件写在订阅的应答流上 | [mcp](modules/design-mcp.md) |
| 业务后端如何让 agent 的命令在隔离环境里执行，并在自身重启之后查到结果 | 沙箱与命令各落一行记录，计算实例经后端接口建立并可重建，命令由注入沙箱的监督程序监督、结果写在沙箱内的文件里 | [sandbox](modules/design-sandbox.md) |
| 平台的代码与执行环境里的命令如何取得第三方凭据，凭据过期或被工具刷新之后如何保持可用 | 一份凭据有一个原件所在与一把锁，刷新只发生在原件所在；要用凭据的一方登记为使用者，核心按使用者记账、续期与撤销；送进执行环境的由投放层按计划写成环境变量、文件或助手程序，工具会自己刷新的凭据以工具读写的目录为原件 | [credential](modules/credential/design-credential.md) |

### 装配与驱动

模块的选择分层进行，每层回答一个问题：

| 层次 | 输入 | 回答 |
|---|---|---|
| 编译期 | 被 import 进来的模块 | 这个二进制里存在哪些模块（可用集） |
| 驱动选定 | 运行级纳入的模块及其依赖闭包，加上预置了实例的模块；`Run` 入口下是全部已登记模块 | 本次运行哪些模块有资格表态（参与集） |
| 驱动选定 | 参与集，加上静态级纳入的模块 | 本次运行哪些模块的声明进入收集范围（声明集） |
| 运行期 | 参与集减去在 `Prepare` 中自行关闭的模块，再经排他消解 | 本次运行驱动哪些模块（启用集） |

可用集由 import 决定，但不限于宿主 `main` 里那几行：模块的注册发生在 `init`，凡被 import 进来的模块包都会执行，所以宿主的某个依赖 import 了一个模块，它同样进入可用集，宿主未必知情。可用集是编译的结果，不是宿主的一份声明。

**纳入分两级**（[ADR-command-tree-inclusion](../adr/adr-command-tree-inclusion.md)）。运行级纳入的模块进入参与集、有资格表态，其输入项出现在这条命令的参数里；静态级纳入的模块只让它声明的资源进入收集范围，不构造、不表态、不展开依赖闭包，其输入项默认不出现在参数里且永不判必填。不写命令树的调用方经 `Run` 进入，那里的纳入不分级：参与集就是全部已登记模块，静态级纳入为空，声明集因而等于参与集（[ADR-drive-entry](../adr/adr-drive-entry.md)）。

**声明集是参与集加上静态级纳入的模块**，因而含依赖闭包拉进来的与预置了实例的那些。定义成“宿主写下的两级名字之并”会让包含链断掉：一个经闭包拉进参与集、或因预置了实例而进入参与集的模块同样会运行，却将落在声明集之外，于是它的插件照装而它的表不建：插件对着不存在的表发语句。

参与集必为声明集的子集。写出命令树的宿主，参与集出自它写在命令树上的运行级纳入，注册表据此展开依赖闭包：运行级纳入一个模块即一并纳入它构造期依赖的提供者，但**交付声明了排他的提供者不在此列**：一个必需功能的提供者声明排他时，展开不替宿主挑，只取命令树上已经写下的那些，命令树上一个都没有，也没有为其中哪个预置实例时，该功能缺提供者，启动失败，宿主在命令树上点名哪个实现，参与的就是哪个，预置了实例的排他提供者不经点名也在参与集里，与点名的实现之间按消解的普通规则处置；非排他的功能照旧展开，多个校验后端并存正是这种形态。展开规则是确定的，不引入新的决定：不替宿主挑，恰是不做决定；代价是参与集里会出现宿主没有写下的名字，而这条代价在排他功能上不成立，那里宿主不写就没有。`Run` 入口不经命令树，它把全部已登记模块作为参与集，服务于不写命令树的调用方（包外测试与嵌入式宿主），那里没有“哪条命令用得上哪些功能”这回事，参与集因而取到注册表里已登记的每一个模块（[ADR-drive-entry](../adr/adr-drive-entry.md)）。**预置了实例的模块另有一条不经纳入的路**：宿主在驱动之前为某个已登记模块预置了实例，该模块不看命令树是否纳入它，一律进入参与集，表态固定为启用，消解淘汰不了它（[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。启用集必为参与集的子集，由参与集减去在 `Prepare` 中自行关闭的模块、再经排他冲突消解得出：消解只让排他的默认实现在一个显式启用的竞争者面前退让。**参与集里的一个模块不能启动时，启动失败而不是静默缺席**：缺不可缺省的配置项、缺依赖与部署前提不满足都是启动故障；缺可以缺省的配置项时，模块表态 `StateDisabled` 并给出原因，那是一次合法的表态禁用，不是启动故障（[ADR-module-enablement](../adr/adr-module-enablement.md)）。

参与集决定的是那些答案取决于“这次运行问没问过它”的事：谁表态并参与消解、谁被构造与驱动、依赖解析在哪个域上判、这一层命令行上有哪些参数。命令行参数只在使用命令树的那条入口下由它决定，按的是命令树决定的那一部分：只因预置而参与的模块，命令行上没有它的参数，读取接口也不判它的必填项（[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。**它不自动决定资源声明是否生效**：那由消费该资源的一方按不变量 15 裁定。

**一个被运行级纳入的模块必须装配**。它可以因缺可以缺省的配置项而自行关闭并给出原因；缺不可缺省的配置项、缺依赖或部署前提不满足时它不能退让：那是一次启动故障，不是一次合法的表态禁用。宿主写下一个名字就是承诺这个进程装配它，经依赖闭包拉进参与集的模块同样如此，因此一个未被配置的依赖不因提供者自己会让开而被消化（[ADR-module-enablement](../adr/adr-module-enablement.md)）。`Run` 入口下的参与集是全部已登记模块，这条规则同样覆盖它们：不写命令树不等于可以少装配一个模块。

## 模块依赖图

```mermaid
graph TD
  host["宿主 main"]
  core["pkg/core"]
  config["pkg/config"]
  source["传输与格式子包<br/>pkg/config/source/*<br/>pkg/config/format/*"]
  iface["功能模块接口包<br/>pkg/*"]
  impl["功能实现子包<br/>pkg/*/*"]
  ops["pkg/ops<br/>运维模块"]

  host --> core
  host --> config
  host --> source
  host --> iface
  host --> impl
  host --> ops

  config --> core
  iface --> core
  iface --> config
  impl --> config
  source --> config
  source --> core
  impl --> iface
  impl --> core
  ops --> iface
  ops --> core
```

箭头表示 import。依赖方向自上而下收敛于 `pkg/core`，`core` 不 import 任何模块。

运维模块 `ops`（[ops](modules/design-ops.md)）是 `pkg` 里的一个实现：它不 `Provides` 任何功能，靠生命周期回调与一份 `speedhttp.Spec` 资源登记为一个模块。它 import `pkg/core` 与 `pkg/http` 的接口包，以及可选的 `pkg/log`、`pkg/db`，方向与其余实现子包一致，不 import 任何更上层的能力目录。

MCP 模块 `mcp`（[mcp](modules/design-mcp.md)）同样是 `pkg` 里的一个实现，交付登记 MCP 事件来源的 `events.Registry`。它 import `pkg/core`、`pkg/config`、`pkg/http`、`pkg/authn` 根包，可选的 `pkg/log`、`pkg/clock`、`pkg/tenant` 根包与 `pkg/authz` 根包；接口包 `pkg/mcp/events` 只 import 标准库，提供 MCP 事件的模块 import 它，不 import `pkg/mcp`；纯子包 `pkg/mcp/manifest` 只 import `pkg/core`、`pkg/http` 与官方 MCP SDK（[REF-mcp-go-sdk](../references.md)）。它不被任何模块 import，SDK 与它的依赖只进 import 本模块或 `pkg/mcp/manifest` 的包的依赖闭包：宿主、为取得 `Instructions` 类型而 import `pkg/mcp` 的模块，以及离线生成工具清单而 import `pkg/mcp/manifest` 的构建工具。

时间源模块 `clock`（[clock](modules/design-clock.md)）是根包自身即实现的能力目录：它只 import 标准库与 `pkg/core`，交付 `clock.Clock`，依赖方以可选依赖取用，取不到时用真实时钟；测试支持子包 `pkg/clock/clocktest` 只 import 标准库与 `pkg/clock`。静止报告 `pkg/quiesce`（[quiesce](modules/design-quiesce.md)）是只有一个接口的接口包，只 import 标准库，不登记模块；测试支持子包 `pkg/quiesce/quiescetest` 另 import `pkg/core`。两处测试支持子包都只供测试 import，`pkg/core` 不 import 这两个目录（不变量 2）。

信号运行器 `pkg/hostrun`（[hostrun](modules/design-hostrun.md)）是一个不登记模块的独立包，只 import 标准库，只有宿主的 `main` import 它；`pkg/core` 与所有模块都不 import 它（[ADR-core-scope](../adr/adr-core-scope.md)）。

后台循环原语 `pkg/loop`（[loop](modules/design-loop.md)）是不登记模块的库包：它只 import 标准库、`pkg/clock`、`pkg/log` 与 `pkg/quiesce`，由需要每副本后台循环的模块 import；循环由模块自己持有，在模块自己的 `Start` 与 `Stop` 里启停。`pkg/core` 不 import 它（不变量 2）。

图中编码了以下约束。

实现子包 import `pkg/core`（`init` 中注册所需）与自己的接口包，跨功能目录的依赖一律指向对方的接口包，不 import 任何其他功能目录的实现子包。实现所绑定的第三方库因此不进入不 import 它的依赖方的 `go.mod`；宿主的 `go.sum` 与实际下载则会经被 import 包的测试闭包带上同一 module 内兄弟实现所绑的库，只有读整图的操作会看到全部实现所绑的库（[ADR-module-layout](../adr/adr-module-layout.md)）；接口包自己封装的那个库则会传染，取用该功能即承受它（不变量 11）。

声明配置的模块还要 import `pkg/config`，因为配置声明与取用都用到它的类型。`config` 与 `core` 因而同属被广泛依赖的底层，区别是 `core` 被每一个模块 import，而 `config` 只被声明了配置的那些 import。

宿主同时 import 接口包与实现子包：接口包供业务代码取用，实现子包供其 `init` 完成注册（[ADR-module-registration](../adr/adr-module-registration.md)）。图中画的是宿主自己 import 的典型情形；实现子包也可能由宿主的某个依赖引入，注册的效果相同。

配置源与功能实现在结构上相同，都是接口包加实现子包，配置源因而不需要独立于模块机制的引入方式。配置的加载在装配开始之前完成，产出的读取接口是 `config` 模块的预置实例：`pkg/config` 的根包登记这个模块，它只声明交付读取接口，没有 `New`，实例由宿主在驱动之前预置（[ADR-assembly-bootstrap](../adr/adr-assembly-bootstrap.md)、[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。

**认证与租户之间的依赖方向**。上图按层次画出全部模块共有的收敛方向；认证与租户两个功能目录之间的方向另画一张，节点是包的归类，不逐包罗列。

```mermaid
graph TD
  subgraph authn["pkg/authn"]
    aroot["根包<br/>接口与数据类型"]
    aleaf["子包<br/>网关、账户、会话、令牌、登录、多因素、<br/>短信、企业 SSO、代为操作、管理面"]
  end
  subgraph tenant["pkg/tenant"]
    troot["根包<br/>租户标识与上下文"]
    resolve["resolve<br/>租户解析"]
    admission["admission<br/>租户准入"]
    catalog["catalog<br/>名册与隔离插件"]
  end
  authz["pkg/authz"]
  http["pkg/http"]
  audit["pkg/audit"]
  ratelimit["pkg/ratelimit"]
  lower["pkg/db、pkg/kv、pkg/settings、<br/>pkg/event、pkg/observability、pkg/log"]

  aleaf --> aroot
  aleaf --> http
  aleaf --> audit
  aleaf --> lower
  resolve --> aroot
  resolve --> troot
  resolve --> http
  admission --> aroot
  admission --> troot
  admission --> http
  admission --> audit
  admission --> ratelimit
  catalog --> troot
  catalog --> lower
  audit --> aroot
  audit --> troot
  ratelimit --> aroot
  ratelimit --> troot
  ratelimit --> audit
  authz --> aroot
  authz --> troot
  authz --> http
  authz --> lower
```

箭头表示 import。

图中没有从 `aleaf` 或 `aroot` 指向租户任何包的边，方向是租户指向认证（不变量 17）。租户的解析与准入子包、审计与限流读身份，只经 `pkg/authn` 根包，不 import 认证的任何子包；根包只放接口与数据类型，非测试代码只依赖标准库与自己的内部包，因而被它们 import 不把认证的任何第三方库带进它们的闭包（[ADR-authn-packaging](../adr/adr-authn-packaging.md)）。

认证的叶子包各自 import 它取用的功能所在的接口包（图中归为 `pkg/http`、`pkg/audit` 与下层各包）；每个叶子包取用哪些功能、哪些必需哪些可选，由 [authn](modules/authn/design-authn.md) 的模块清单承载。

授权由 [authz](modules/design-authz.md) 承载，它 import 认证与租户的根包、`pkg/http` 与下层各包，方向是授权指向它们，认证与租户都不 import 它。授权坐在准入层之上（不变量 17）：`authz.guard` 声明授权阶段，以 `After` 指向 `(*tenant.Admission)(nil)`，在同一阶段内排在准入层之后、handler 之外。

**i18n 功能目录的依赖方向**。它同样按功能目录的形态拆分：根包是接口包，只依赖标准库，子包各自 import 根包与 `pkg/core`，并按其用途 import `pkg/http` 或 `pkg/authn` 的根包。

```mermaid
graph TD
  subgraph i18n["pkg/i18n"]
    iroot["根包<br/>接口与数据类型"]
    engine["catalog<br/>引擎 i18n"]
    ihttp["http<br/>i18n.http"]
    iaccount["account<br/>i18n.account"]
  end
  core["pkg/core"]
  http["pkg/http"]
  authnroot["pkg/authn 根包"]

  engine --> iroot
  ihttp --> iroot
  iaccount --> iroot
  engine --> core
  ihttp --> core
  iaccount --> core
  ihttp --> http
  ihttp --> authnroot
  iaccount --> authnroot
  http --> iroot
```

箭头表示 import。根包只依赖标准库，因而一个只读语言偏好的模块 import 它不拉进任何第三方库；引擎 `pkg/i18n/catalog` 是这一能力目录里唯一用到 `golang.org/x/text`（[REF-golang-x-text](../references.md)）的地方：它用 `language` 在受支持语言集中匹配、用 `feature/plural` 选一条消息的复数类别、用 `message` 与 `number` 按语言格式化数字，`i18n.http` 经 `i18n.Negotiator` 取用协商结果而不自己拉这个库。`i18n.http` 取用 `pkg/http` 的登记接口在每个端挂两层中间件，并以 `(*authn.Gate)(nil)` 作为它内层中间件的 `After` 锚点，因而 import 认证的根包；`i18n.account` 经认证根包的 `Accounts` 读账户属性、并实现根包的 `Provisioner`，因而同样指向它。**认证的根包不 import `pkg/i18n`**，方向是 i18n 指向认证这一侧：需要同时读身份与语言的子包（如 `pkg/authn/login`）import `pkg/i18n`，而认证根包只依赖标准库与自己的内部包这一点不变（[authn](modules/authn/design-authn.md)、不变量 17 的同向精神）。**`pkg/http` import `pkg/i18n` 的根包**：它渲染自己写出的六类拒绝（无匹配路由的 404、方法不允许的 405、请求体超限的 413、接住 panic 的 500、请求体解码失败的 400、内容编码不受支持的 415），把 `i18n.Localizer` 作为可选依赖取用；取用只到根包，根包只依赖标准库，因而不使入口模块的依赖预算增长（[ADR-i18n-error-rendering](../adr/adr-i18n-error-rendering.md)、[ADR-i18n-locale-type](../adr/adr-i18n-locale-type.md)）。

**特性功能目录的依赖方向**。声明特性的模块分布在多个功能目录里，图中把它们归为一个节点，不逐包罗列。

```mermaid
graph TD
  subgraph feature["pkg/feature"]
    froot["根包<br/>Spec、Board、名字规则"]
    fboard["board<br/>feature.board"]
  end
  declarers["声明或报告特性的实现子包<br/>如 pkg/authn/admin、pkg/audit/admin、<br/>pkg/notification/delivery"]
  core["pkg/core"]
  config["pkg/config"]
  http["pkg/http"]
  authnroot["pkg/authn 根包"]
  authzroot["pkg/authz 根包"]

  declarers --> froot
  fboard --> froot
  fboard --> core
  fboard --> config
  fboard --> http
  fboard --> authnroot
  fboard --> authzroot
```

箭头表示 import。**根包只依赖标准库**，声明特性的模块 import 它不带进任何第三方库，认证的子包 import 它也不违反不变量 17。`feature.board` 取用 `pkg/http` 的登记接口挂出特性文档的路由，经认证根包的 `Gate` 把该路由登记为可代为操作，经授权根包的 `Gate` 把它登记为开放，方向是它指向这些包；`pkg/http`、认证根包与授权根包都不 import `pkg/feature`，`core` 也不 import 它（不变量 2）。`feature.board` 不被任何模块 import，声明模块只经注册表取用它交付的 `feature.Board`（[feature](modules/design-feature.md)）。

## 逻辑部署架构

```mermaid
graph TD
  cli["命令行参数与环境变量"]
  primary[("主配置源<br/>文件或远程配置中心")]
  client["外部调用方"]
  backend[("外部后端<br/>数据库、键值存储、对象存储、容器运行时")]
  remote[("外部身份与消息服务<br/>企业 IdP、社交登录提供方、短信厂商")]

  subgraph proc["宿主进程"]
    main["main：宿主代码"]
    exec["命令树的执行<br/>config.App"]
    registry["注册表"]
    cfg["配置读取接口"]
    entry["入口模块"]
    chain["中间件链<br/>网关、租户解析、审计、限流、租户准入"]
    instances["功能模块实例"]
    main -->|写出命令树| exec
    main -->|预置读取接口，调用 Run| registry
    exec -->|加载产出| cfg
    exec -->|预置读取接口，发起驱动| registry
    cfg -->|config 模块的预置实例| registry
    registry --> entry
    registry --> instances
    cfg --> instances
    cfg --> entry
    entry --> chain
    chain --> instances
    instances -.->|启动期登记层与路由| entry
  end

  cli --> exec
  primary --> exec
  client --> entry
  instances --> backend
  instances --> remote
```

speed 不引入进程边界。宿主是单一进程，注册表与全部模块实例都在该进程内，模块之间的调用是进程内的直接调用，不经过序列化、网络或服务发现。

图中的箭头不表示 import：`cli` 与 `primary` 指向命令树的执行表示数据在装配开始之前流入，`main` 指向它表示宿主写出命令树并交其执行，`main` 直接指向注册表表示不写命令树的宿主自己预置读取接口，再调用 `Run`：两条边是同一个宿主二选一的入口，走 `Run` 那条边时不经过命令树的执行，读取接口由宿主自己生成；命令树的执行指向 `cfg` 表示加载产出读取接口、指向注册表表示预置读取接口并发起驱动，`cfg` 指向注册表表示读取接口是预置给 `config` 模块的实例，`registry` 指向各模块表示驱动其生命周期，`cfg` 指向其余模块表示提供配置，`entry` 指向 `chain` 表示请求期入口模块按次序把请求交给链上各层，`chain` 指向 `instances` 表示链内放行后进入 handler 与各模块挂出的路由，虚线表示启动期的方向相反的登记：模块实例把自己的层与路由登记到入口模块，登记不是请求期调用，也不经过 `registry`。链上各层的次序由各层的 `After` 与 `Order` 声明推得，认证相关层的次序与锚点见 [authn](modules/authn/design-authn.md)。

命令行、环境变量与主配置源在装配开始之前由命令树的执行读入（[ADR-assembly-bootstrap](../adr/adr-assembly-bootstrap.md)）。写出命令树那条入口里，产出的读取接口随即指名预置给 `config` 模块，装配开始时它已经在注册表里，`Prepare` 阶段即可取用（[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。**发起驱动有两个入口**。写出命令树的宿主由选中的那条命令发起：宿主把深度与动作写在命令树上，由命令带进驱动，读取接口也由它预置。不写命令树的宿主（嵌入式宿主、包外测试）直接调用 `Run`：注册表把全部已登记模块作为参与集，深度固定为 `StageServe`，没有动作。这一类宿主不经命令树，也没有配置加载这一步，读取接口因此要由它自己预置：`config` 模块一经登记便在 `Run` 的参与集里，而它没有 `New`，漏掉预置即启动失败：有模块在轮到 `config` 模块构造之前取用读取接口时报 `ErrMissingProvider`，否则轮到它构造时报 `ErrUndeliveredCapability`（[ADR-drive-entry](../adr/adr-drive-entry.md)）。注册表不认识配置，也不认识命令：它只知道某个已登记模块的实例由宿主预置，以及这一次驱动的参数：运行级纳入连同依赖闭包展开出的名字清单、深度与动作。

外部调用方只经由入口模块进入。入口是否存在、是 HTTP 还是 gRPC，都由宿主 import 了哪些模块决定：不含任何入口模块的进程就是一个纯后台应用（[ADR-core-scope](../adr/adr-core-scope.md)）。

进程的外部依赖是启动期读取的主配置源，模块实例在运行期访问的外部后端，以及认证模块在登录与校验时访问的外部身份与消息服务（企业 IdP、社交登录提供方、短信厂商）；后一类只在装配了对应模块时才会被访问。主配置源在启动期读取一次后不再访问（[ADR-config-lifecycle](../adr/adr-config-lifecycle.md)）。

主配置源可以没有。配置是默认值、主配置源、环境变量与命令行逐层叠加的结果，缺了这一层，其余各层照常给出配置，只用内存实现的进程因此可以不依赖任何外部配置来源。装配由配置驱动，不由配置源驱动。

进程内有一个进程级注册表，`init` 期的注册写入它。另建的注册表不继承这些登记，其中的模块需手工登记，因而适用于测试中只装配一小组模块的场合。这类注册表由调用方自己登记，预置须晚于登记：先登记实例所属的模块，再预置，要预置读取接口就先登记 `config` 模块（[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。登记之后，或用一份手工构造的 `Drive` 给出名字清单与深度（清单要连同依赖闭包一并列出，可先用注册表的 `Closure` 展开，驱动本身不再展开），或用 `Run` 纳入全部已登记模块（[ADR-drive-entry](../adr/adr-drive-entry.md)）。

## 跨切面设计

### 错误模型

错误按启动期与运行期划分，边界是入口开始接受流量的时刻。

启动期错误一律终止启动，不降级、不跳过。帮助输出请求不走这条路径：它由命令行库在装配开始之前应答，从未进入启动流程。帮助点名的命令不存在时不算帮助输出请求，它与命令行上写了不存在的命令一样，是一次启动期失败（见 [config](modules/design-config.md)）。模块的组成是配置驱动的，其最危险的失败不是启动不起来，而是启动起来了却缺失一部分功能且无人察觉，因此依赖缺失、配置缺失与排他冲突一律表现为启动失败：一个被纳入的模块装不起来，进程就不启动（[ADR-module-enablement](../adr/adr-module-enablement.md)）。预置了实例的模块不经纳入进入参与集，它的 `Prepare` 不执行，配置缺失因而不经 `Prepare` 判定；依赖缺失与排他冲突对它照常判定，同样终止启动（[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。

启动期错误使用哨兵错误，调用方以 `errors.Is` 判别类别，错误文本承载定位所需的具体信息。宿主需要按字段取用定位信息时，一层可以为自己的一类失败另给一个导出的错误类型，调用方以 `errors.As` 取出字段；这个类型经 `Unwrap` 留住哨兵，`errors.Is` 的判别与错误文本都不因它改变。配置的 `KeyError` 是一例，它带出键的路径、值来自哪一层、期望的类型与给出的值（[ADR-config-key-error](../adr/adr-config-key-error.md)）。**每一层为自己产生的失败提供哨兵，并保持穿过它的错误链完好**。一层的哨兵表是封闭的：该层新判定出一类确定失败，要么并入某条既有哨兵（当宿主的补救动作与它相同），要么补一条，不允许留下它自己造出却说不出名字的失败。

**约束到此为止，不延伸到经由这一层返回的一切失败**。模块回调失败时，类别由模块自己的错误定义给出，`core` 原样外传，不为它发明一个自己的名字：真去发明，`core` 就得认识每个模块的每种失败，与“不认识任何功能”直接相悖。宿主仍然 `errors.Is` 得到有意义的类别，只是那个类别出自模块而不是 `core`，这正是包裹一律用 `%w` 所保证的。

同理，**单条哨兵之下的具体情形不必穷举**。封闭的是哨兵的集合，不是每条哨兵的触发清单；文档给出判据，符合判据的新情形归入该哨兵，不必为此修订一份列举。

**包裹错误一律用 `%w`，不用 `%v`**。哨兵的判别力依赖整条错误链完好，链上任何一层改用 `%v`，其下的哨兵就再也 `errors.Is` 不到，而调用方看到的错误文本与包裹正确时几乎一样：这类缺陷不会在文本上显形，只会在判别时静默失效。配置源把底层错误归类为哨兵（见 [config](modules/design-config.md)）正依赖这一点。`core` 自身定义的哨兵错误清单见 [core](modules/design-core.md)。

**每一层为自己产生的启动期错误给出修复动作**。原样外传的失败不在此列：`core` 不加工它，也无从知道它的修法。模块因自行关闭或消解禁用而未进入启用集时，诊断要给出它退出的原因，而非仅报告某个功能没有提供者。

**用户可见的错误文案由产生它的模块渲染**。一条消息由产生它的模块渲染：入口模块 [http](modules/http/design-http.md) 自己写出的六类拒绝（无匹配路由的 404、方法不允许的 405、请求体超限的 413、接住 panic 的 500、请求体解码失败的 400、内容编码不受支持的 415）从它自己声明的消息目录渲染 `Problem` 的 `Title`；各领域模块在它们有文本要给出时渲染自己的文本，只发机器字段（`Type`、`Status`）的模块不承载文本（[ADR-i18n-rendering-ownership](../adr/adr-i18n-rendering-ownership.md)）。机器码 `Problem.Type` 与状态码 `Problem.Status` 原样保留、不随语言变化；`Problem.Title` 与 `Problem.Detail` 是渲染好的成品文本。决定错误响应结构的接口 `ErrorResponder` 只决定结构、不承载语言（[ADR-i18n-error-rendering](../adr/adr-i18n-error-rendering.md)）。

### 并发模型

注册表的描述符部分在驱动之前写入，此后只读。生命周期驱动自身是单协程的：阶段之间严格有序，阶段内逐个调用回调，需要顺序的阶段按依赖序。停机是一处例外：声明了 `Serve` 的入口先于其余模块收到 `Stop`，入口的 `Stop` 等它放进来的请求排空之后才返回，其余模块都在那之后才停止接收工作（[ADR-lifecycle-shutdown-order](../adr/adr-lifecycle-shutdown-order.md)）。宿主为入口模块预置的实例不是它的产物时，排空不随之而来，那个实例放进来的请求不在这条先后之内（见 [core](modules/design-core.md) 的入口单独成一个阶段）。

模块实例自身的并发安全由模块各自负责；`core` 不为模块调用加锁，也不保证模块方法的调用来自单一协程。

### 失败与降级

启动期不降级。运行期的降级行为由各模块自行定义，`core` 不提供统一的降级机制。

可选依赖是唯一的例外：模块显式声明某依赖可选时，该依赖缺失是一种合法配置，模块据其文档所载的默认行为继续运行（[ADR-dependency-resolution](../adr/adr-dependency-resolution.md)）。

可选依赖因此不参与闭包展开：替模块把提供者纳入进来，它就再也不会缺席，而宿主并没有在命令树上列举过它。**接受的代价**：宿主列举了某模块、却没列举它可选依赖的提供者，也没有为那个提供者预置实例时，那个提供者不进参与集，模块按依赖缺席的默认行为运行，而这不进启动诊断：未被纳入的模块本就不在诊断覆盖之内。察觉它的途径与察觉任何一个未纳入的模块相同，见下节。

### 可观测性

启动诊断是装配期由 `core` 与 `config` 产出的可观测信号。`core` 写的部分固定写 `os.Stderr`；`config` 写的部分写到调用方指定的标准错误流，未指定时也是 `os.Stderr`（见 [config](modules/design-config.md)）。它不是装配期唯一的输出：日志模块的引导链在其构造之前即可用，写标准输出，与诊断分处不同的文件描述符且没有次序关系（见 [log](modules/design-log.md)）。**启动成功时**，未进入启用集的模块必须在诊断中列出，并给出它未启用的原因：自行关闭的模块给出自己的原因，消解禁用的模块带上消解给出的原因；注册表另提供按名查询最终启用结果的方法，宿主据此把同一批信息接进自己的日志，因为传入一个接收端只能经由驱动的参数或包级设值，而驱动的参数承载的是这一次驱动要做什么，不是一份长存的声明，包级设值则被不变量排除。这是“启动起来了却缺一部分功能且无人察觉”这一失败的防线，覆盖模块自行关闭与排他消解裁决出的退让。**它不覆盖已登记而未被本次命令纳入、也没有预置实例的模块，也不覆盖只被静态级纳入的模块**。这些模块不进启用集都不是意外：纳入哪些模块、纳到哪一级，起于宿主写在命令树上的决定，因而不进诊断。`Run` 入口下未被纳入的已登记模块与只被静态级纳入的模块都不存在：诊断因此覆盖启用集之外的全部模块。代价是由此而来的功能缺失不会主动告知，但并非无从察觉：按名查询启用结果对它们给出禁用，原因说明它不在这条命令的参与集里。察觉它因而要么主动查询，要么回头读命令树（[ADR-module-enablement](../adr/adr-module-enablement.md)）。

这一条同时是资源消费点裁定取材域时的一项输入：把“没被纳入”视为“模块说了不”的消费点，其功能缺失没有任何一层会说出来，而按名查询回答的是**模块**的状态，不是某一份**声明**的去向：它说得出某个模块不在这条命令里，说不出这条命令少建了三张表。误判代价的这份不对称是不变量 15 那条判据的依据（[ADR-module-resource-scope](../adr/adr-module-resource-scope.md)）。

启用集算不出来时没有这一轮诊断，也没有可查的启用结果：消解失败即终止启动，进程不会带着残缺的功能跑起来，该由错误文本承担的是点名冲突双方与其中的排他主张方。**接受的代价**：消解在传播阶段已经让某些模块退让，而随后的裁决失败会让这些退让的原因一并不输出；操作者拿到的是冲突本身，不是那一轮消解的全过程（[ADR-module-enablement](../adr/adr-module-enablement.md)）。

运行期的日志、指标与追踪不由 `core` 提供，它们是各自模块的事。日志由 [log](modules/design-log.md) 承担，它在 `New` 阶段才构造，因而接不到装配期的诊断；分界见该文档。指标与追踪由 [observability](modules/design-observability.md) 承担。

### 安全边界

标注为敏感的输入项，`config` 不把它写进自己的诊断，帮助输出中也不回显其默认值。**`config` 的保证到此为止**：模块 `Decode` 之后拿到的是普通结构体，那个值此后去了哪里，由拿到它的模块负责。跨模块的脱敏由日志模块承担，它保证经它的处理链写出的记录经过脱敏层，而遮蔽什么取决于各模块登记了哪些规则：覆盖面是装配的结果，不是日志模块的承诺；宿主为日志模块预置的实例不是它的产物时，各模块经那个实例写出的记录不在这条保证之内，是否经过脱敏层由预置的一方决定（[log](modules/design-log.md)）。

配置定位符会出现在命令行、进程列表与诊断输出中，因而不得承载凭据。

**隔离的覆盖面同样是装配的结果，不是框架的承诺**。按租户过滤由租户模块声明的一条插件承担，它只装在数据库模块自己构造的句柄上；承担它的模块不被装配时，遗漏过滤不会被任何一层拦下（[ADR-db-plugin-scope](../adr/adr-db-plugin-scope.md)），判据与失效形态见 [tenant](modules/tenant/design-tenant.md)。宿主为数据库实现预置的实例不是数据库模块的产物时，数据库模块在 `Migrate` 拒收它，启动失败；拒收之前的取用不经过这道检查，推进不到 `Migrate` 的驱动全程如此，更深的驱动里先于它执行的回调同样如此；拒收只核对来历，出自数据库模块 `New` 的实例，句柄带着那次 `New` 收取的插件，与本次运行的启用集不一定相同（[ADR-db-supplied-instance-refusal](../adr/adr-db-supplied-instance-refusal.md)、[ADR-supplied-instance](../adr/adr-supplied-instance.md)，见 [db](modules/design-db.md)）。

**审计的覆盖面同样是装配与配置的结果，不是框架的承诺**。审计的各条捕获通路分别依赖在场的模块，以及配置里点名的类型与请求模式。类型名与端名都没有点名时，任一条通路缺席都不会被任何一层拦下，也不进启动诊断；点了名而对应的模块取不到，则是启动失败（[audit](modules/audit/design-audit.md)）。

**沙箱的隔离强度同样是装配与部署的结果，不是框架的承诺**。沙箱里执行的是不受信任的命令，隔离由装配的后端与部署者的配置共同给出：Docker 后端以非特权、去掉全部 capability 的容器承载沙箱，与主机共享内核；出站网络不受限，沙箱之间缺省互通、声明了隔离的除外，能挂进沙箱的内容不出部署者声明的各个挂载源，一个挂载源之内不再隔离。阻断沙箱对主机所在内网的访问、限制挂载目录的用量都不在任何模块之内（[sandbox](modules/design-sandbox.md) 的装配契约与非保证）。

**进了执行环境的凭据不受框架保护**。[credential](modules/credential/design-credential.md) 的投放层把凭据以明文送进沙箱与主机上的运行环境，那里的任何进程都读得到；框架只承诺凭据在数据库里是密文、不进它自己的日志。泄露之后的损失由凭据自己的权限与寿命决定，这两项由登记凭据的一方控制（[ADR-credential-plaintext-delivery](../adr/adr-credential-plaintext-delivery.md)）。

**请求路径的 panic 兜底是这条取向的一处例外：它是入口模块的承诺**。兜底层由 [http](modules/http/design-http.md) 内建、每端唯一，不装任何别的模块的进程同样有它。判据是这条能力不需要任何产生于依赖图上层的概念：不要身份、不要租户、不要执行变更的一方，只要接住一次调用并写出一次错误响应（结构由默认的 `application/problem+json` 或已交付的 `ErrorResponder` 决定，[REF-rfc9457](../references.md)），这里的“执行变更的一方”泛指发出调用的一方，与[认证](modules/authn/design-authn.md)身份上的实际操作者不是同一个概念，该文术语表有界定。因而按横切归属的判据落在持有拦截点的模块（[ADR-http-recovery](../adr/adr-http-recovery.md)、[ADR-http-errors](../adr/adr-http-errors.md)）。宿主为入口模块预置的实例不是它的产物时，这份承诺不随之而来，那个实例怎样对外提供服务由预置的一方负责（见 [http](modules/http/design-http.md)）。

**同一个二进制、同一份配置下，未认证者借 HTTP 应答的差异判断不出一个路由模块是否在运行，只要它不对端点上的每个请求起作用、在各端点上也没有[匿名路由](../glossary.md)；模块内随装配挂载、不含匿名路由的路由组同样如此**。这是入口模块与认证网关合起来的承诺：入口模块只按端点在配置里写的[认领前缀](../glossary.md)为请求选端，选端不随装配变化（[http](modules/http/design-http.md) 的分派 handler）；受守端点上不命中匿名登记的未认证请求，网关一律写出与匹配了哪条路由、有没有匹配都无关的同一个拒绝（[authn-gate](modules/authn/design-authn-gate.md) 的请求期判定）。承诺带前提：网关与入口模块的路由器都由各自的模块构造，两次运行中对端点上每个请求起作用的模块相同、配置与运行期状态相同，链上排在网关之外的层不按路由作答，同一端点上匿名路由与其余路由的匹配域不相交；任一条不成立时不作承诺，逐条见 [http](modules/http/design-http.md)（[ADR-http-dispatch](../adr/adr-http-dispatch.md)、[ADR-authn-unmatched-request](../adr/adr-authn-unmatched-request.md)）。**承诺不覆盖对端点上每个请求都起作用、不按路由区分的模块**，它们的在场体现在每个应答上，例如凭据后端、`http.cors`、`http.hostguard`、i18n 与 `ratelimit` 的来源地址层，判定见 [http](modules/http/design-http.md) 术语表的应答塑形模块；**也不覆盖带匿名路由的模块**：匿名路由本就对未认证请求作答，所属模块的在场可经这些路由本身探出（[authn](modules/authn/design-authn.md) 的非保证）。

### 认证与授权边界

认证交付身份系统：登录、会话、令牌、多因素、企业 SSO、代为操作、账户存储，以及客户端程序经用户批准取得的授权码与工作负载的令牌交换；授权由 [authz](modules/design-authz.md) 承载，接口只有 `Decider` 一处（[ADR-authn-scope](../adr/adr-authn-scope.md)、[ADR-authn-decision-seam](../adr/adr-authn-decision-seam.md)、[ADR-authz-decision-seam](../adr/adr-authz-decision-seam.md)）。归属认证的判据是判定所需的输入：只需要凭据、账户、标识、会话、令牌、因素、IdP 配置与代为操作记录这类认证事实的归认证，还需要资源、动作与策略的归授权。判定接口 `Decider` 缺席即全拒：认证自己的管理面与代为操作的开始都不在它缺席时放行。网关与 `tenant.admission` 不写 403，认证强度不足答 401，非成员与代为操作范围不符答 404，403 出现在认证自己的处理器里与 `authz.guard`（[authn](modules/authn/design-authn.md)、[authn-failure](modules/authn/design-authn-failure.md)、[authz](modules/design-authz.md)）。

**MCP 工具调用不另设判定点**。一次工具调用在进程内重放成一次 HTTP 请求，带着 MCP 请求的凭据，经目标端点的网关、租户解析、准入、限流、审计与授权，与以同一凭据经 HTTP 调用同一操作走同一条链；订阅 [MCP 事件](../glossary.md)同样不另设判定点：MCP 模块以订阅者的凭据重放一个已有的读取接口，按它的答复决定能否订阅、已有的订阅能否继续。MCP 模块自己不读权限，从身份取[限定租户](../glossary.md)，用来填写重放的租户（[mcp](modules/design-mcp.md)、[ADR-mcp-tools-from-operations](../adr/adr-mcp-tools-from-operations.md)、[ADR-authn-bound-tenant](../adr/adr-authn-bound-tenant.md)）。限流按[接入端点](../glossary.md)分开计数，一次工具调用只计一次，记在 MCP 服务器所在端点名下，租户取令牌的限定租户（[ADR-ratelimit-dimension](../adr/adr-ratelimit-dimension.md)）；各端点的额度与窗口可以单设，也可以按租户调（[ADR-ratelimit-endpoint-limits](../adr/adr-ratelimit-endpoint-limits.md)）。

**身份由网关盖章**。校验后端只交出判决，不写请求上下文；网关在出口检查全部成立之后才把身份写进上下文，注入口不导出（[ADR-authn-verdict](../adr/adr-authn-verdict.md)）。身份的实际操作者 `Actor()` 是真正动手的账户，代为操作时与生效账户 `Account()` 不同；授权的判定取生效账户 `Account()`，代为操作期间替谁行事就按谁的权限判，发起者的权限不生效；限流、审计与设置的归责取责任键 `Key()`，即实际操作者（[ADR-authn-identity](../adr/adr-authn-identity.md)）。

**会话与令牌的撤销入口只有登录会话**。登录会话权威存放在 db，撤销以会话行的撤销标记为准；刷新令牌与代为操作记录挂在会话上，撤销会话即撤销它们；访问令牌不另设撤销清单，校验时核对它所属的会话与账户的 `valid_after`。账户停用与删除经认证模块自己的事务、`AccountLifecycle` 钩子与事件补偿清理，清理没做完时，`valid_after` 与账户状态兜底，残留的行不能用于认证（[ADR-authn-session](../adr/adr-authn-session.md)、[ADR-authn-account-lifecycle](../adr/adr-authn-account-lifecycle.md)）。撤销在各副本上的生效有上界，上界取自校验缓存的有效期，属于下文有界放宽的一部分。

**认证在依赖不可用时拒绝，放宽只有一个有界的封闭集**。db、kv、签名密钥、短信发送方、IdP 与工作负载签发方不可用时，对应路径答 503，不答 200，也不答 401。放宽限于校验缓存的有效期、`check-session` 的显式放宽、设置变更的传播延迟与 IdP 元数据的证书陈旧窗口，各自带设置与上界，清单与取值见 [authn-failure](modules/authn/design-authn-failure.md)（[ADR-authn-failure](../adr/adr-authn-failure.md)）。放宽开关是设置项，缺省取严的一端。经 `settings.admin` 管理面写全局层时，写入由平台域判定并留强制档审计；设置被改到放宽的方向时，认证不阻止，另写警告并经审计接口记一条 `authn.settings.relaxed`，记录只含键名与方向（[authn-config](modules/authn/design-authn-config.md)、[ADR-authn-settings-and-secrets](../adr/adr-authn-settings-and-secrets.md)）。

**秘密只以封闭的几种形态存放**。认证自己持有的机密只以哈希、数据库加密列与文件这几种形态存放，这是封闭集：口令、令牌、授权码、验证码与服务密钥存哈希，因素种子与 IdP 客户端密钥存加密列，JWT（[REF-rfc7519](../references.md)）签名私钥与 SAML（[REF-saml2](../references.md)）私钥存文件。提供方发给宿主的客户端密钥与厂商密钥存在配置的敏感项里；配齐时它们是启动必须项，未配置时对应能力自行关闭。秘密不进命令行、不进设置，也不进日志、事件、审计与指标；配置的 `Sensitive` 不向日志登记脱敏，持有秘密配置值的模块各自把该值登记为日志的字面量匹配器。签名私钥不放 db，使 db 根密钥这个单点不连带令牌的签名（[authn-config](modules/authn/design-authn-config.md)）。

**代为操作与审计绑定在一起**。开始代为操作之前先写强制档审计，写不成功代为操作不开始；`authn.impersonation` 与 `authn.admin` 把审计功能当必需依赖，装配里没有审计即启动失败。代为操作期间的请求级与语句级审计行，`actor` 列取开始代为操作的管理员，明细带被代为操作的账户、代为操作范围与会话。代为操作限定在一个租户内，由下列执行点合起来保证：代为操作模块在装配期必需租户准入层交付的 `ScopeGuard`，网关只放代为操作身份进准入层所守的端与登记为可代为操作的路由，准入层核对代为操作身份的范围等于请求的租户。缺任何一个执行点，换一个不带租户解析的端就越过了租户边界（[ADR-authn-impersonation](../adr/adr-authn-impersonation.md)、[authn-impersonation](modules/authn/design-authn-impersonation.md)）。

**成员准入的覆盖面同样是装配的结果，不是认证的承诺**。账户是全局的，用户账户可属多个租户，[服务账户](../glossary.md)恰属一个租户（[ADR-authn-service-account-tenant](../adr/adr-authn-service-account-tenant.md)），租户仍取自请求侧，不从身份派生；账户是不是租户成员由租户目录里的准入层判定，认证只存成员关系。不装准入层的装配没有任何一层核对成员关系与代为操作范围，是开放的越权路径，没有一层会报错（[ADR-tenant-admission](../adr/adr-tenant-admission.md)、[tenant-admission](modules/tenant/design-tenant-admission.md)）。认证网关的覆盖面也是装配与配置的结果：它默认守入口模块声明的全部端，显式收窄的清单之外的端没有认证层，成因与察觉手段见 [authn](modules/authn/design-authn.md) 的非保证。

### 性能与容量目标

生命周期驱动是启动时的一次性开销，与请求处理无关。依赖解析在构造之前完成，规模是启用集及其依赖边数。

### 前端

前端应用是交付内容的一部分：脚手架 [starters](modules/design-starters.md) 带一棵前端应用，它的构建产物由 [webui](modules/design-webui.md) 按 HTTP 交出。下面这些关切不为任何一个 `pkg/` 模块所有，由统一的口径承载。

- **客户端错误模型与 `ApiError` 归一**。服务端写出的错误响应都是 RFC 9457 的问题文档，结构由入口模块 [http](modules/http/design-http.md) 定义、经 `ErrorResponder` 接口可定制。客户端把响应体归一到单一的 `ApiError`：机器码 `Type` 与状态码 `Status` 原样保留、不随语言变化，`Title` 与 `Detail` 是后端渲染好的成品文本。界面据 `Type` 分类、据文本呈现，不依赖任何不在对外接口内的字段。
- **认证与租户边界**。身份的取得与刷新经认证模块交出的路由（[authn](modules/authn/design-authn.md) 的会话与令牌）；租户由请求侧解析（[tenant](modules/tenant/design-tenant.md)），不由客户端在请求体里指定。客户端不缓存跨租户的响应。
- **缓存与租户切换的逐出**。客户端缓存以租户为键的一部分；租户切换时逐出上一个租户的缓存，不从缓存里读出不属于当前租户的数据。
- **并发与竞态**。离开界面时发出的请求随上下文取消，晚到的响应按发起它的上下文丢弃；并发写入以服务端能判定的方式收口，不由客户端据先后顺序猜定。

### 特性与前端定制

前端按本进程的装配定制自己：一张页面、一个区块或一个入口控件所依赖的后端能力在不在，由服务它的模块自报为[特性](../glossary.md)，前端据此决定渲染与否（[ADR-feature-document](../adr/adr-feature-document.md)）。

- **一个前端界面在不在由装配决定时，这一存在性以特性表达**。模块是否在本进程运行：声明模块进入启用集，它的静态特性即在场。模块内由配置或装配决定的子能力，例如手机号自助、邮件渠道与认证管理面里随能力挂出的分组，声明为条件特性，由声明模块在 `Init` 中报告（不变量 18）。`feature.board` 在 `Start` 按启用集与 `AllResources` 覆盖算出本进程的[特性文档](../glossary.md)，经 `GET /api/v1/features` 发布（[feature](modules/design-feature.md)）。
- **特性文档只承载存在性**。取值集合、渲染形式与登录前就要用的事实，归拥有该事实的模块自己的发现接口；只是参数、经流程应答送达或会暴露租户、IdP、账户维度的事实不发布。同一事实只有一个发布点，判据见 [feature](modules/design-feature.md)（[ADR-feature-ownership](../adr/adr-feature-ownership.md)）。
- **特性文档是进程级的**。取值由装配决定、在 `Start` 冻结，与调用者身份无关，也不按权限过滤。租户级定制只能从进程集里做减法，接入位置见 [feature](modules/design-feature.md) 的扩展点。

**匿名档边界**。特性文档只对已认证调用者可读，网关由网关模块构造时匿名请求恒得 401。登录前的事实不经特性文档，只经拥有该事实的模块自己的、结构封闭的匿名发现接口发布，例如认证的 `GET /api/v1/auth/methods`（[authn-login](modules/authn/design-authn-login.md)）；一个模块的登录前事实不借别的模块的发现接口发布，语言集归 i18n，不进 `/api/v1/auth/methods`。一个事实进匿名发现接口，须同时满足下列各条，这份清单是穷举的：

- 某个登录前的前端界面靠它决定怎么渲染；
- 它已经能由一条匿名可达的路由（`Exempt` 或 `Optional` 登记的路由）探测出来，发布它不增加匿名者能得到的信息；
- 它不带账户、租户或 IdP 维度。

往一个匿名发现接口里加字段，是拥有它的模块对外接口的变更。

**前端门控的分工**。

- 特性文档由 auth-core 随会话提交一起取回、一起生效；取回失败是一个独立的状态，既不当作特性缺席，也不当作特性在场（[auth-core](modules/web/design-web-auth-core.md)）。
- 只有宿主读特性态；能力 UI 包经属性或上下文组件接收特性在场的信息，不读特性态（[web](modules/web/design-web.md)）。
- route-kit 按宿主给出的特性在场判定处理带 `requires` 的路由声明：特性缺席的页面与未登记的路径走同一个 `fallback`，导航里也不出现（[route-kit](modules/web/design-web-route-kit.md)）。
- 判定次序是先存在性、后权限。特性缺席的界面不渲染；特性在场而调用者无权限的写入控件照常渲染，授权由服务端判定。
- 特性名在编译期对齐：宿主的 `gen` 命令写出 `contracts/features.json`，`@speed/api-sdk/features` 据它生成特性名类型，名字拼错即编译不过；运行期遇到不认识的名字一律忽略（[api-sdk](modules/web/design-web-api-sdk.md)、[ADR-feature-vocabulary](../adr/adr-feature-vocabulary.md)）。

## 架构不变量

以下规则的违反都是可识别的，评审据其裁定。

1. **`pkg/core` 不含第三方依赖**。它被每一个模块 import，其依赖会落到每一个宿主头上。这条同时是 `core` 作为公共基础设施容器的边界：零依赖的公共基础可以放进来，带依赖的不行。
2. **`pkg/core` 不解释任何资源，也不认识任何功能**。模块声明的资源由它原样保存供查询，含义归定义该资源类型的模块；任何功能接口都不出现在其中，新增一种功能或一种横切机制都不修改 `core`。
3. **描述符不可变**。登记之后不再变化，实例由注册表在生命周期驱动中建立，预置实例则由宿主在驱动之前经 `Supply` 预置。
4. **描述符上保留具名字段的判据是注册表自身是否要解释它**。其余对外元数据一律作为资源声明（[ADR-module-resources](../adr/adr-module-resources.md)）。
5. **宿主向装配提供的声明一律经由模块机制**。宿主注册自己的模块，把要交给框架的声明放进它的 `Resources`，不经由包级设值函数或其他旁路。宿主身份（环境变量前缀与默认配置定位符）走的正是这条路。宿主声明因此随注册表而非随进程，同一进程内的多个注册表互不干扰。**这一次运行要做什么则是驱动的参数**：纳入哪些模块、驱动深度、到达深度后要做的动作与 `ctx` 描述的是这一次驱动，不是一份随注册表长存的声明。把它们放进资源表达不出来：资源在 `init` 期随登记冻结，而哪条命令被选中要到解析命令行之后才知道。因此，宿主在模块机制之外的只有两样：发起驱动（或写出命令树并由选中的那条命令发起，纳入哪些模块、驱动到哪个深度、到达后做什么都写在它上面，或不写命令树而直接调用 `Run`，把这几个参数固定为全部已登记模块、`StageServe` 与没有动作（[ADR-drive-entry](../adr/adr-drive-entry.md)）），以及决定 `ctx` 何时取消。
6. **`core` 的注册、预置、查询与生命周期一律是注册表的方法**。**导出的**包级函数与变量限于：注册表的构造函数、进程级注册表变量、哨兵错误，以及需要类型参数的泛型封装（Go 不允许方法带类型参数）。类型与常量不受此限，未导出的实现辅助函数同样不受此限：本条约束的是对外契约接口。
7. **描述符与 `Prepare` 都不得依赖执行顺序**。Go 的 `init` 顺序只保证包依赖偏序；`Prepare` 阶段内不保证顺序。**判据落在读的一侧**：一个模块在 `Prepare` 中的表态以及它据以表态的值，不得以别的模块的回调是否先执行过为条件。写进程级状态不在此列：一个模块可以在 `Prepare` 中写它自己持有的进程级状态，每个写者写的是自己的值，多个写者并存时最终落到哪个值取决于顺序；这份顺序敏感性由写它的模块在自己的设计文档中交代。
8. **声明集是可用集的子集，参与集是声明集的子集，启用集是参与集的子集**。参与集由命令树上运行级纳入的模块经依赖闭包展开得出（**声明了排他交付的提供者不自动展开，由宿主在命令树上点名，不声明排他的照旧展开**），或由 `Run` 入口下的全部已登记模块得出；预置了实例的模块不看命令树是否纳入，一律加入参与集；声明集是参与集与静态级纳入的模块之并（**含闭包拉进来的与预置了实例的那些**），启用集由参与集减去在 `Prepare` 中自行关闭的模块、再经排他消解得出：参与集里未自行关闭的模块一律启动，退让来自模块自己的表态与消解，预置了实例的模块表态固定为启用，消解淘汰不了它（[ADR-module-enablement](../adr/adr-module-enablement.md)、[ADR-command-tree-inclusion](../adr/adr-command-tree-inclusion.md)、[ADR-drive-entry](../adr/adr-drive-entry.md)、[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。排他交付的冲突在消解阶段暴露，不留到构造期。
9. **模块之间只按功能取用彼此，构造期依赖显式声明且无环**。不按名称取用，不使用全局变量传递实例；相互引用推迟到接线阶段。**本条约束的是取得另一个模块实例的途径**：凡是由注册表持有的模块实例，无论由模块在 `New` 中构造还是由宿主预置，一律经注册表取得。模块自己内部的状态不在此列；根包自行构造、不来自任何模块的对象也不在此列。
10. **消解之后，仍然启用的提供者中若还有排他者，该功能不得有多于一个提供者**。违反即启动失败。未声明排他的提供者之间可以并存，只能整体取出；被消解禁用的排他者不再主张独占。
11. **接口包可以暴露它所封装的第三方库；实现子包绑定具体的后端与驱动**。一个模块常常就是某个第三方库的封装，数据库模块之于 GORM（[REF-gorm](../references.md)）、遥测模块之于追踪的 API 包都是如此，此时用那个库的类型表达接口是它的正常形态，另造一层等价抽象只会让依赖方在两套类型之间来回转换。传染由 import 边界挡住：模块是可选的，未被 import 的实现子包所绑的第三方库不进宿主的 `go.mod`；宿主的 `go.sum` 与实际下载则会经被 import 包的测试闭包带上它们，只有读整图的操作会看到全部实现所绑的库（[ADR-module-layout](../adr/adr-module-layout.md)）。没有这条退路的只有 `pkg/core`，它被每一个模块 import，因而零第三方依赖（不变量 1）。接口包暴露了哪些第三方类型，由它自己的设计文档交代。
12. **生命周期的阶段集合是固定契约**。`Prepare`、`New`、`Migrate`、`Init`、`Start`、`Serve`、`Stop`、`Close`，新增阶段会改变全部既有模块的假设（[ADR-lifecycle-stages](../adr/adr-lifecycle-stages.md)）。一次驱动推进到 `Prepare` 到 `Serve` 中的哪一个为止，是该次驱动的参数；`Stop` 与 `Close` 不可选，任何一次驱动结束时都要执行。阶段集合与它们的顺序不因此改变（[ADR-lifecycle-drive](../adr/adr-lifecycle-drive.md)）。
13. **`core` 不认识配置，也不按名称识别任何模块**。注册表里没有针对哪个具体模块名的分支，也没有模块享有隐含的被依赖关系。配置在装配开始之前由宿主加载，产出的读取接口是 `config` 模块的预置实例：命令树的执行预置它时指名 `config` 模块，名字由 `pkg/config` 给出，注册表按名字找到登记项的做法对任何模块都相同；注册表只知道某个已登记模块的实例由宿主预置，不知道那是配置。任何已登记模块都可被预置：宿主给出模块名时以名字为准，否则按实例认领；`config` 模块不享有特殊处理，注册表中也没有独立于模块机制的预置通道（[ADR-assembly-bootstrap](../adr/adr-assembly-bootstrap.md)、[ADR-supplied-instance](../adr/adr-supplied-instance.md)）。
14. **配置承载启动期的值**。判据为两条之一：该值在数据库可用之前就被需要，或它塑造一个启动结构、改变它要求重启；其余的值归设置，能在不重启时生效的优先放设置（[ADR-config-scope](../adr/adr-config-scope.md)）。
15. **每一处按类型收集资源的消费点自行裁定取材域，并把它写在该消费点所属模块的设计文档里**。取材域在可用集、声明集、参与集与启用集之间选定：只校验声明而不让它生效的消费点取可用集；让声明生效的，判据是这份声明所描述之物的生命周期跟着这个二进制、跟着这次命令还是跟着这次运行，其中跟着这次命令的，按只被静态级纳入的模块是否同样携带该声明分取声明集与参与集。**减法只属于这样的消费点：这份声明所描述之物由这次运行产生或改写**：取材域之内，未启用的模块，其声明退出：那是本次装配给出的否定，自行关闭与消解落选都在其内；只被静态级纳入的模块没有表态，不因此退出。**取可用集的消费点不做减法**：它读的是这个二进制的一份静态事实（结构，或一份与命令树无关的清单），减法会让同一个声明在一条命令下合法、在另一条下非法，而声明本身没变。未被本次命令纳入、也没有预置实例的模块由取材域决定去留，不在减法这一步表达：取声明集的消费点它不进来，取可用集的消费点它照常进来。同一种资源在不同消费点上可以有不同的取材域。`core` 不代任何消费点过滤：`Resources` 遍历全部已登记模块，它不解释资源，也就无从知道某一种该按哪个集合裁断（不变量 2）。未写明取材域的消费点，以及与所写不符的实现，都是缺陷（[ADR-module-resource-scope](../adr/adr-module-resource-scope.md)）。**宿主可以越过这一裁定**：命令树上带 `AllResources` 的静态级纳入，令所列模块的全部声明当作在册处理，消费点读到它时越过自己那个取材域。这一覆盖只对不在参与集里的静态级纳入模块生效：同时被运行级纳入的与预置了实例的都在参与集里，一律不生效；它不改写取材域，与消费点自己那份裁定并存。
16. **凡丢失之后会使身份认定或准入校验比没有它时更宽的状态，一律放在 `pkg/db`**。丢失只会让一次流程失败的状态才可放 `pkg/kv`，并带有界有效期；丢失只让一次计算或一次读取重做的状态只放进程内存，只作缓存、不作依据；方向无法判定的按会放宽处理，放进 `pkg/db`。本条约束的是身份认定与准入所依赖的状态：撤销标记、失败退避计数、验证码尝试计数与断言标识去重集属于它；不属于身份认定与准入的防滥用计数不在此列，放置与失败方向由各自模块的设计文档承载（[ratelimit](modules/design-ratelimit.md)）。口令表后端 `authn.static` 不接数据库，它的失败退避计数因此留在进程内，见 [design-authn-failure](modules/authn/design-authn-failure.md) 与 [design-authn-account](modules/authn/design-authn-account.md)。判据落在丢失的方向，不落在存活期的长短（[ADR-authn-state-placement](../adr/adr-authn-state-placement.md)）。
17. **`pkg/authn` 的任何子包都不 import `pkg/tenant`，方向是租户指向认证**。认证根包只依赖标准库与自己的内部包；租户的解析与准入子包 import 认证根包，不 import 认证的任何子包；授权位于准入层之上，认证不 import 授权。需要同时读身份与租户上下文的层放在租户目录，不放进认证目录（[ADR-authn-scope](../adr/adr-authn-scope.md)、[ADR-tenant-admission](../adr/adr-tenant-admission.md)）。
18. **模块声明的[静态特性](../glossary.md)，必须是它进入启用集、且本进程有路由器时无条件成立的面**。在此之上成立与否仍取决于配置或装配的面，一律声明为[条件特性](../glossary.md)，并在 `Init` 中、在决定它是否成立的同一处判定里经 `feature.Board` 的 `Post` 报告：面是路由的，在挂载该路由的分支里报告；面是路由内一个分支的，在与该分支同源的判定处报告；面由不挂路由的模块兑现的，在该模块据以决定能否兑现的判定处报告。例外：宿主经带 `AllResources` 的静态级纳入令其声明在册的静态特性，声明模块不在本进程运行时同样计为在场（不变量 15）（[feature](modules/design-feature.md)、[ADR-feature-document](../adr/adr-feature-document.md)、[ADR-feature-ownership](../adr/adr-feature-ownership.md)）。

## 实现状态

| 模块 | 状态 |
|---|---|
| [core](modules/design-core.md) | 已实现 |
| [config](modules/design-config.md) | 已实现 |
| [log](modules/design-log.md) | 已实现 |
| [clock](modules/design-clock.md) | 已实现 |
| [quiesce](modules/design-quiesce.md) | 已实现 |
| [loop](modules/design-loop.md) | 已实现 |
| [db](modules/design-db.md) | 已实现 |
| [http](modules/http/design-http.md) | 部分实现 |
| [authn](modules/authn/design-authn.md) | 部分实现 |
| [tenant](modules/tenant/design-tenant.md) | 部分实现 |
| [authz](modules/design-authz.md) | 部分实现 |
| [kv](modules/design-kv.md) | 已实现 |
| [sms](modules/design-sms.md) | 已实现 |
| [mail](modules/design-mail.md) | 已实现 |
| [event](modules/event/design-event.md) | 已实现 |
| [changelog](modules/changelog/design-changelog.md) | 已实现 |
| [audit](modules/audit/design-audit.md) | 已实现 |
| [settings](modules/settings/design-settings.md) | 已实现 |
| [ratelimit](modules/design-ratelimit.md) | 部分实现 |
| [observability](modules/design-observability.md) | 已实现 |
| [i18n](modules/design-i18n.md) | 已实现 |
| [jobs](modules/jobs/design-jobs.md) | 部分实现 |
| [notification](modules/notification/design-notification.md) | 已实现 |
| [objectstore](modules/design-objectstore.md) | 已实现 |
| [sandbox](modules/design-sandbox.md) | 部分实现 |
| [credential](modules/credential/design-credential.md) | 部分实现 |
| [feature](modules/design-feature.md) | 已实现 |
| [ops](modules/design-ops.md) | 已实现 |
| [mcp](modules/design-mcp.md) | 已实现 |
| [web](modules/web/design-web.md) | 部分实现 |
| [webui](modules/design-webui.md) | 已实现 |
| [hostrun](modules/design-hostrun.md) | 已实现 |
| [starters](modules/design-starters.md) | 部分实现 |
