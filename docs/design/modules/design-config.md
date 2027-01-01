# config

`pkg/config` 位于装配的最前一步：驱动尚未开始，它已经遍历[注册表](../../glossary.md)收齐全部输入项声明，按宿主写出的命令树确定每条命令纳入哪些模块，并把命令行、环境变量、主配置源与宿主默认文档层叠成一份启动期快照。它交付读取接口，模块经它在 `Prepare` 与 `New` 中解出自己那份配置；命令树的执行也由它在装配之前完成。设置、热重载与传输、格式实现都不归它：设置归[设置模块](settings/design-settings.md)，配置是启动时的快照、变更需要重启，传输与格式位于按 import 引入的子包。读职责清单前可以持有的心智模型是：`config` 把“这份二进制里有哪些输入项”与“这条命令运行哪些模块”汇成一次启动的输入，配置数据本身不含模块清单。

按正文次序，第一遍覆盖职责、术语表与外部接口契约；依赖与 UML 图是查阅用的；核心数据结构从命令树与参与集的划分、输入项清单的收集走到配置数据的层叠，核心算法与流程开头的走查给出一次加载各步留下的结果；错误与失败语义、扩展点留作最后自检，覆盖启动期失败与新增子包的判断；实现状态只回答某项能力落在代码的哪里。

## 职责

`pkg/config` 承载启动期的值的加载（数据库可用之前就需要，或塑造启动结构、改变要重启），以及命令树的组装：

- 定义输入项声明、传输与格式这些资源类型，遍历注册表收齐它们，汇总为完整的输入项清单并校验冲突。
- 组装命令树。宿主在其上写出子命令，并列举每个命令纳入哪些模块；本模块据此得出命令树为每一层决定的参与集与该层的命令行参数（[ADR-command-tree](../../adr/adr-command-tree.md)）。命令树上另有[客户端命令](../../glossary.md)：它不运行模块、不加载配置，参数与位置参数由它自己声明（[ADR-command-tree-client-commands](../../adr/adr-command-tree-client-commands.md)）。
- 把清单交给解析工具，不自行解析：命令行与命令树交给 pflag（[REF-pflag](../../references.md)）与 cobra（[REF-cobra](../../references.md)），主配置源与层叠交给 viper（[REF-viper](../../references.md)），文本到目标类型的转换交给 mapstructure（[REF-mapstructure](../../references.md)）（[ADR-config-parsing](../../adr/adr-config-parsing.md)）。环境变量层是例外：viper 每次取值都重新读一遍进程环境，与配置是启动时的快照相悖（[ADR-config-lifecycle](../../adr/adr-config-lifecycle.md)），本模块因此在加载开始时取下一份进程环境，环境变量层从这份快照里读，在层叠中的位置不变。各输入项只从自己声明的来源取值，这一约束由本模块施加在解析工具之上。
- 给出了配置定位符时，按其 scheme 选定主配置源、按格式选定解析器并读入数据；未给出则跳过这一层。
- 读入宿主随二进制编译进来的默认文档，把它的取值折进默认值层。文档可缺席，一次运行至多一份。
- 登记 `config` 模块，向各模块交付按路径取回自己那份值的功能。

根包定义传输与格式扩展点的接口，组装命令树，收集声明并驱动解析工具，登记 `config` 模块。具体的传输与格式实现位于子包。

配置的加载由宿主在装配开始之前发起，不是装配流程中的一个阶段（[ADR-assembly-bootstrap](../../adr/adr-assembly-bootstrap.md)）。`config` 模块只声明交付读取接口这一功能，没有 `New`：产出的读取接口是它的预置实例，由 `Execute` 预置（[ADR-supplied-instance](../../adr/adr-supplied-instance.md)）。注册表中没有按名称识别它的分支，也没有哪个模块享有隐含的被依赖关系。

### 非职责

- **不承载运行期参数。** 归设置承载的那些参数由[设置模块](settings/design-settings.md)承担；配置与设置的划界判据见 [ADR-config-scope](../../adr/adr-config-scope.md)。
- **不提供热重载。** 配置是启动时的快照，变更需要重启进程（[ADR-config-lifecycle](../../adr/adr-config-lifecycle.md)）。
- **不合并多个主配置源。** 主源唯一，同层不合并（[ADR-config-source](../../adr/adr-config-source.md)）。宿主默认文档不是第二个主配置源：它只在默认值层给出取值，主源仍至多一个（[ADR-config-defaults](../../adr/adr-config-defaults.md)）。
- **不实现任何具体的传输与格式。** 文件、远程配置中心、JSON、YAML 均位于子包，按 import 引入。
- **不自行解析命令行、环境变量与配置源。** 解析委托给成熟库；本模块提供的是清单、命令树与读取接口（[ADR-config-parsing](../../adr/adr-config-parsing.md)）。
- **不定义任何子命令。** 命令树上有哪些命令、每个命令纳入哪些模块，都由宿主写出（[ADR-command-tree](../../adr/adr-command-tree.md)）。
- **不在 `Execute` 之外预置读取接口。** `Load` 只产出读取接口而不预置它，`Run` 不加载配置；调用方要让驱动里的模块取到读取接口，自己预置它（`Supply`，见 [core](design-core.md)）。
- **不做跨键与跨模块的取值校验。** 值约束只判一个叶子自己的值（见取值与校验）；几个键之间的关系由模块在 `Prepare` 中自己判定。一次 `Decode` 报出它解的那部分配置的全部失败，模块之间不汇总：模块从 `Prepare` 返回错误，启动按 [core](design-core.md) 的规则终止（[ADR-config-value-constraints](../../adr/adr-config-value-constraints.md)）。

## 术语表

以下术语的含义限于本模块，以及配置主题的决策记录。

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 输入项 | input item | 本模块与配置主题的决策记录 | 一个启动期参数。它有一条路径、一组来源与一份元信息，来源可以是主配置源、环境变量、命令行中的任意组合。 |
| 输入项声明 | Schema | 本模块与配置主题的决策记录 | 本模块定义的资源类型，承载一个模块的全部输入项。它描述该模块接受哪些键及其类型，同时承载默认值：承载结构体中字段的取值即该字段的默认值。 |
| 配置数据 | config data | 本模块与配置主题的决策记录 | 各来源逐层覆盖后得到的完整配置。任何一层都可以缺席，包括主配置源。 |
| 主配置源 | primary config source | 本模块与配置主题的决策记录 | 配置数据的来源，形如文件或远程配置中心。一次运行中至多一个，也可以没有。 |
| 宿主默认文档 | host defaults document | 本模块与配置主题的决策记录 | 宿主随二进制编译进来、以 `Defaults` 资源声明的一份配置文档。它只在默认值层给出取值，不构成主配置源；一次运行至多一份，也可以没有。它点名的叶子算作有人给出取值，`Required` 因此可由它满足；写成空值的键不算给出。 |
| 配置定位符 | config locator | 本模块与配置主题的决策记录 | 指明主配置源的 URI，其 scheme 决定由哪个配置源模块解析。可以不给出，此时没有主配置源。 |
| 值约束 | value constraint | 本模块与配置主题的决策记录 | 输入项声明里对一个叶子取值的要求，只看这一个叶子自己的值：数值范围、枚举、正数、非空四种，集合封闭。`Decode` 在叶子取到值之后检查它；几个键之间的关系不在其内。 |
| 前置步骤 | prelude | 本模块与配置主题的决策记录 | 宿主用 `Before` 挂在命令树节点上的一步。选中的服务端命令读完主配置源之后、驱动开始之前，命令路径上的前置步骤按祖先在前的次序运行；它可以拒绝这次运行，取得的资源由它交回的释放函数在驱动返回之后释放。 |

## 外部接口契约

传输扩展点，一个实现对应一个 scheme：

```go
type Source interface {
    Scheme() string
    Fetch(ctx context.Context, locator *url.URL) (data []byte, format string, err error)
}
```

格式扩展点，一个实现对应一种格式：

```go
type Format interface {
    Name() string
    Unmarshal(data []byte) (map[string]any, error)
}
```

传输与格式正交：传输回答“从哪里取得字节”，格式回答“这些字节怎么解析”。文件源与远程配置中心共用同一批格式解析器。

**`Fetch` 的错误归类由实现自己给出**：返回的错误若已能 `errors.Is` 到 `ErrMalformedLocator`、`ErrUndeterminedFormat` 或 `ErrSourceUnavailable`，根包保持该归类；其余一律包成 `ErrSourceUnavailable`。“这个形态我不支持”与“我读不到”都出自同一个返回值，接口上没有别的地方能区分它们，而只有实现知道自己拒绝的是哪一种。不定这条，各子包会各写各的，宿主的 `errors.Is` 也就失去意义。

**两者都以资源声明交付，不作为功能取用。** 子包在自己的 `init` 中注册一个只含 `Resources` 的模块，把实现放进去：

```go
core.ProcessRegistry.Register(core.Module{
    Name:      "config.source.file",
    Resources: []any{fileSource{}},
})
```

资源按可赋值性匹配，`fileSource` 实现了 `Source` 就会被 `core.Resources[Source](reg)` 收到，无需也无法在声明处标注它以哪个接口交付：放进 `[]any` 时接口壳即被抹除。

本模块在加载时用 `core.Resources[Source](reg)` 与 `core.Resources[Format](reg)` 收齐它们（[ADR-assembly-bootstrap](../../adr/adr-assembly-bootstrap.md)）。资源在 `init` 完成后即确定，任何时刻查询都给出同一结果。传输与格式是无状态的解析器，没有生命周期需求。

两个扩展点的实现都位于子包，按种类分置，避免只从包名分不清它是传输还是格式：

| 子包 | 提供 | 子包自身新增的第三方依赖 |
|---|---|---|
| `config/source/file` | `file://` | 无 |
| `config/format/json` | `json` | 无，标准库 |
| `config/format/yaml` | `yaml` | 有，YAML 解析库 |

这一列计的是子包在根包之上新增的那些。每个子包都经根包的资源类型交付自己的实现，根包的解析工具因而已在它们各自的闭包内（[ADR-config-parsing](../../adr/adr-config-parsing.md)）。`config/format/json` 那一行由 `pkg/config/format/json/json_test.go` 守住：它以“标准库 ∪ 本仓库模块 ∪ 根包的当前闭包”为预算扫描该子包，预算之外的一个包即失败，YAML 解析库因而进不来。

JSON 与 YAML 分为两个子包（[ADR-config-parsing](../../adr/adr-config-parsing.md)）。格式解析停在这一层，解析出的键值树交给层叠工具，不经由它自己的格式支持。

本模块定义资源类型 `Schema`，模块把它放进描述符的 `Resources` 中。它声明本模块接受哪些输入项、各自从哪些来源取值：

```go
type Schema struct {
    Namespace string            // 本模块在配置数据中的挂载位置，空表示顶层
    Mounts    []Mount           // 承载结构体，可以有多个
    Items     map[string]Item   // 路径 -> 来源与元信息；未列出的取默认
}

type Mount struct {
    Path  string   // 相对命名空间的路径前缀，空表示挂在命名空间根
    Value any      // 承载结构体，字段的当前取值即默认值
}

type Origin uint8

const (
    OriginPrimary Origin = 1 << iota   // 主配置源，文件或远程配置中心
    OriginEnv                          // 环境变量
    OriginFlag                         // 命令行
)

type Item struct {
    Origins     Origin   // 零值表示默认，即 OriginPrimary | OriginEnv；容器项的零值解析为仅 OriginPrimary，读环境变量须显式声明
    FlagName    string   // 含 OriginFlag 时必填，不派生
    FlagShort   string   // 短名，可空
    EnvName     string   // 钉死环境变量名；空则按规则派生
    Placeholder string   // 帮助输出中的取值占位符
    Description string
    Required    bool     // 主配置源、环境变量、命令行与宿主默认文档都没有给值时，Decode 返回错误；承载结构体的字段取值不算给出
    Sensitive   bool     // 帮助输出不回显默认值，值转换失败或违反约束时错误文本不复述该值；必须带 Description
    Constraints []Constraint // 值约束，Decode 在叶子取到值之后按次序检查；不适用于叶子类型的约束即 ErrInvalidSchema
}

// Constraint 是一条值约束。它只有未导出的方法，只能由下面四个构造函数得到。
type Constraint interface{ /* 未导出的方法 */ }

func Range(min, max float64) Constraint // 数值落在闭区间 [min, max] 内；界可以取正负无穷
func OneOf(values ...string) Constraint // 字符串逐字等于其中之一，区分大小写
func Positive() Constraint              // 数值大于零
func NonEmpty() Constraint              // 字符串、字符串列表或容器不为空
```

主配置源、环境变量与命令行不是各自独立的机制，而是同一批输入项的不同来源。绝大多数输入项取默认来源，因而根本不必出现在 `Items` 里。

**本包登记一个 `config` 模块，它只声明交付读取接口这一功能，实例由 `Execute` 预置**（[core](design-core.md)、[ADR-supplied-instance](../../adr/adr-supplied-instance.md)）。包导出模块名常量 `ModuleName` 与返回描述符的 `Module`，`init` 把它登记到进程级注册表，与 [log](design-log.md) 同一做法：

```go
const ModuleName = "config"

func Module() core.Module   // Provides: (*Reader)(nil)；没有 New，不声明 Exclusive
```

手工搭建的注册表不继承 `init` 期的登记，须自己 `Register(config.Module())`，且要早于 `NewApp`：`NewApp` 在注册表里找不到该模块时当场 panic，信息写明要先登记 `config.Module()`，不拖到解析命令行之后。其余模块的登记只须早于 `Execute`，输入项清单在 `Execute` 开始时收集。

读取接口不由构造阶段产生：`Execute` 在装配开始之前加载并产出它，运行完所选命令的前置步骤（若有）之后，以 `Supply(读取接口, ModuleName)` 把它指名预置给 `config` 模块。其余模块照常用 `core.Resolve[config.Reader](reg)` 取到它。取用不按 `Requires` 过滤，读取接口自预置起就存在，`Prepare` 与 `New` 中都取得到（[core](design-core.md)），读取接口另有交付者时的情形见下文。宿主不必在命令树上点名这个模块：预置了实例的模块不看命令树是否纳入，一律进入参与集。

**`Execute` 指名 `config` 模块，不经按实例认领**（规则见 [core](design-core.md) 的预置实例，取舍见 [ADR-supplied-instance](../../adr/adr-supplied-instance.md)）。指名之后注册表只核对读取接口满足该模块声明的功能，归属不取决于注册表里另外登记了哪些模块。按实例认领在手工搭建的注册表里可能认不出 `config` 模块：那里记下的登记包是调用 `Register` 的包，调用它的代码不在 `pkg/config` 里、又另有功能清单被读取接口满足的模块时，候选不止一个，而读取接口类型所在的 `pkg/config` 不是其中任何一个的登记包。指名的预置不受这一点影响，这样的注册表照常可以经 `Execute` 执行命令树。

该模块不声明排他。对读取接口声明了 `Requires` 的模块经依赖闭包把它纳入参与集，漏掉预置时，报错指明 `config` 模块没有 `New`、宿主也没有预置实例。读取接口另有交付者并进入参与集时，按功能取用的通则不变，没有专为读取接口设的规则：另一个交付者也有预置实例时，`Prepare` 中单值的 `core.Resolve[config.Reader]` 已经得到 `ErrAmbiguousProvider`；它的实例由构造阶段建立时，`Prepare` 中存在的只有预置的读取接口，那个实例建立之后单值取用才得到 `ErrAmbiguousProvider`，构造序在它之前的模块取得到读取接口，在它之后的取不到（见 [core](design-core.md) 的预置实例）。

`config` 模块自己不声明 `Resources`：它出现在 `Load` 的参与集里、出现在 `IncludeAll` 与 `IncludeAllDeclarations` 展开的全部可用模块里，都不增减任何输入项、参数与必填判定。传输与格式的子包登记的模块只含 `Resources`，不交付功能。

`config` 模块也不声明 `Stop` 与 `Close`：读取接口持有的是本次加载得出的取值与加载开始时取下的环境快照，不持有连接、文件之类要释放的资源。`Execute` 预置的读取接口如此，调用方经 `Load` 取得、自行预置的读取接口同样如此；驱动开始与否，宿主都不必为它做任何释放（释放的通则见 [core](design-core.md) 的预置实例）。

宿主用一个资源声明自己的身份，它先于一切配置读取，无处可从配置获得：

```go
type HostIdentity struct {
    Prefix         string   // 环境变量前缀
    DefaultLocator string   // 配置定位符的默认值
}
```

注册表中至多一个，多于一个即冲突。

宿主还可以用一个资源声明自己的默认文档：一份随二进制编译进来、只给出默认值的配置文档。它与主配置源形态相同（同样是一份手写的配置文档），但落在默认值层，不构成第二个主配置源（[ADR-config-defaults](../../adr/adr-config-defaults.md)）。

```go
type Defaults interface {
    Format() string    // 已注册 Format 的名字，按小写精确匹配
    Data() []byte      // 文档本身
}
```

一次运行至多一份，多于一份即 `ErrConfigConflict` 并点名两个声明它的模块。文档的格式由 `Format` 给出，选定规则与主配置源相同：名字折为小写后精确匹配，不做内容嗅探；名字为空或不被任何已 import 的 `Format` 认领即 `ErrUnknownFormat`，解析失败即 `ErrMalformedConfig`。文档的键按与主配置源相同的判据校验，值在 `Decode` 中走与其余来源相同的类型转换。文档的内容属于宿主：它承载平台拓扑，本模块不解释其中任何一个模块的配置。

模块取自己那份值的接口，按挂载点各解一次。`Prepare` 与 `New` 两个阶段都用它：`Prepare` 据此判断自己能否启动，缺项即启动失败；`New` 据此构造产物。

```go
type Reader interface {
    Decode(path string, target any) error   // path 是完整路径：命名空间加挂载路径
}
```

`path` 是配置数据中的完整路径，不是相对本模块的路径。模块自己拼出它：命名空间与挂载路径都是本模块声明的，无需经由模块名反查。模块名不参与输入项的路径，用它定位路径会多一层与路径无关的间接。

代价是命名空间在声明与取用各出现一次，改动要同步。把它写成常量可以消掉这一处重复。

`Mounts` 中的结构体是**原型**，只用于推导字段结构与默认值，不接收运行期的值。同一原型被两个注册表用到时，它们各自解出的值互不相干。

一个模块的声明与取用：

```go
const ns = "kv"

var (
    defaults      = options{TTL: 5 * time.Minute}
    redisDefaults = redis.Options{PoolSize: 10}
)

config.Schema{
    Namespace: ns,
    Mounts: []config.Mount{
        {Path: "",      Value: &defaults},
        {Path: "redis", Value: &redisDefaults},
    },
    Items: map[string]config.Item{
        "redis.addr":     {Required: true, Description: "Redis 服务地址"},
        "redis.password": {Sensitive: true},
    },
}

// New 中
cfg, err := core.Resolve[config.Reader](reg)
...
var opts options
err = cfg.Decode(ns, &opts)

var ropts redis.Options
err = cfg.Decode(ns+".redis", &ropts)
```

两个模块的命名空间可以相同，只要它们的输入项路径不相交。`Decode` 因此只解出调用方自己声明的那些键，配置数据中同一子树下属于别人的键不视为未知键。

`Items` 的键相对本模块的命名空间，`Decode` 的路径则是完整的。基准不同是因为用途不同：`Items` 声明自己的内部结构，`Decode` 在整份配置数据中定位。

模块通过按功能取用取得 `Reader` 的实例。接口上只有读操作，配置在启动后不再变化；注册表只把读取接口当作 `config` 模块交付的一个实例，`core` 因此不需要认识任何配置接口。

宿主还可以只读地询问某个已声明输入项的生效值来自哪一层：

```go
func EffectiveLayer(r Reader, path string) (Layer, error)

const (
    LayerDefault     // 默认值层：宿主默认文档给出，或原型中的字段取值
    LayerPrimary     // 主配置源
    LayerEnvironment // 环境变量
    LayerCommandLine // 命令行
)
```

它只读、只报层、不回传值：答案是层枚举本身，值不进入返回值，敏感项因此同样可以问，操作者知道一项凭据来自哪一层而不让它进入应答。层的判定与 `Decode` 的取值顺序同源（命令行高于环境变量、环境变量高于主配置源、主配置源高于默认值层），两处出自同一处逐层询问，不各写一套优先级。没有任何模块声明的路径返回错误，而不是落到默认值层。`r` 是 `Load`、`LoadWith` 返回或 `Execute` 预置的读取接口；其它交付者提供的 `Reader` 无法回答这个问题。

不组装命令树也可以发起加载：

```go
func Load(ctx context.Context, reg *core.Registry, args []string) (Reader, error)
func LoadWith(ctx context.Context, reg *core.Registry, args []string, opts LoadOptions) (Reader, error)

type LoadOptions struct {
    Stderr io.Writer // 接收这趟加载写出的诊断；nil 即 os.Stderr
}
```

它把全部已注册模块作为参与集，按一份扁平的参数集走完同一趟加载，产出同一个读取接口；`Execute` 内部走的就是这一步。用途是取到 `Reader` 而不必驱动一次生命周期，例如某个模块的包外测试。**环境一律取进程自身，且只取一次**：加载开始时取下一份进程环境，选定主配置源的 `<前缀>_CONFIG`、各输入项的取值、必填项算不算给出、前缀下未被认领的变量，都出自这同一份快照，不由调用方另行传入。另开一个入口只能让其中一部分改道，一次运行的主配置源与取值会出自两份不同的环境，而正常路径上看不出来；快照之后再改动进程环境，也到不了本次运行已加载的配置：配置是启动时的快照（[ADR-config-lifecycle](../../adr/adr-config-lifecycle.md)），一个在运行期再次 `Decode` 的模块看到的仍是进程启动时的那一份。调用方要改动某个变量，就在加载之前把它写进进程环境（测试里是 `t.Setenv`）。

`Load` 产出读取接口而不预置它：调用方要让驱动里的模块取到它，自己 `Supply`，手工搭建的注册表还须先登记 `config.Module()`（[core](design-core.md)）。不给模块名时按实例认领：进程级注册表里 `config` 模块由 `pkg/config` 在 `init` 中登记，与读取接口的类型同包，认得出；手工搭建的注册表里可能认不出而 panic，情形见上文 `Execute` 指名一段，写上 `config.ModuleName` 即可。

**`LoadWith` 让调用方指定这趟加载的诊断写到哪里。** 它与 `Load` 是同一趟加载，产出同样的读取接口，区别只在诊断的去向：前缀之下未被认领的环境变量的诊断（见取值与校验）与每个 `Sensitive` 项的来源行（见容器项的环境来源）都写到 `opts.Stderr`，不写 `os.Stderr`；`Stderr` 为 nil 时取 `os.Stderr`，`Load` 即以零值 `LoadOptions` 调用 `LoadWith`。这些诊断照常写出，来源行照常不回显值，本模块不提供略去其中某种诊断的选项。经 `Execute` 加载时，这些诊断写到 `WithStreams` 指定的标准错误流。

宿主在 `main` 中用命令树组装这次运行。命令树是本模块面向宿主的接口，模块看不到它：

```go
func NewApp(reg *core.Registry) *App                // 注册表里没有 config 模块即 panic

func (a *App) Root() *Command
func (a *App) Execute(ctx context.Context) error
func (a *App) WithArgs(args ...string) *App          // 命令行参数，不含程序名；空表示无参数
func (a *App) WithStreams(stdout, stderr io.Writer) *App // 帮助、输出与错误使用的标准流；未设置时取进程标准流
func (a *App) WithoutCompletion() *App               // 不挂命令行库自带的 completion 命令与隐藏的补全请求命令

func (c *Command) Sub(use string) *Command          // 添加一条子命令
func (c *Command) Describe(short, long string)       // 上级命令列表里的一行说明，与本命令帮助的正文
func (c *Command) Do(depth core.Stage, action Action)
func (c *Command) Before(prelude Prelude)            // 驱动之前运行的前置步骤，每个节点至多一个

// 运行级纳入
func (c *Command) Include(names ...string)
func (c *Command) IncludeAll()

// 静态级纳入：只让声明进入收集范围
func (c *Command) IncludeDeclarations(names ...string) *Inclusion
func (c *Command) IncludeAllDeclarations() *Inclusion

// 修饰，作用于这一次纳入所列的模块
func (i *Inclusion) WithFlags() *Inclusion          // 参数出现在帮助里，仍不判必填
func (i *Inclusion) AllResources() *Inclusion       // 全部声明生效，覆盖消费点的裁定

type Action func(ctx context.Context, reg *core.Registry) error

type Prelude func(ctx context.Context, r Reader) (release func(), err error)
```

一个宿主的命令树：

```go
app := config.NewApp(core.ProcessRegistry)
app.Root().Include(log.ModuleName)          // 全局：每条命令都有日志

migrate := app.Root().Sub("migrate")
migrate.Include(postgres.ModuleName)        // 运行级：宿主 import 的那个引擎
migrate.IncludeAllDeclarations()            // 静态级：全部，不贡献任何参数
migrate.Do(core.StageMigrate, nil)          // 推进到迁移施加完毕即退出

serve := app.Root().Sub("serve")
serve.IncludeAll()
serve.Do(core.StageServe, nil)              // 推进到底，阻塞等待 ctx 取消

err := app.Execute(ctx)
```

**纳入分两级**（[ADR-command-tree-inclusion](../../adr/adr-command-tree-inclusion.md)）。运行级纳入的模块进入参与集，因而有资格表态、有资格被构造与驱动，其输入项出现在这条命令的参数里；静态级纳入的模块只让它声明的资源进入声明集，不构造、不表态、不展开依赖闭包，其输入项默认不出现在参数里，且**任何情况下都不判必填**。一个模块同时被两级纳入时按运行级处置。

**施加迁移那条命令只运行级纳入引擎。** 带表的模块依赖数据库，数据库不依赖它们，依赖闭包够不到它们；而迁移集按声明集取材（见 [db](design-db.md)），静态级纳入就够。

**`IncludeAllDeclarations` 是这类命令的推荐写法。** `IncludeAll` 那条代价（命令树决定的参与集重新成为 import 图的函数，而它决定帮助输出、可用参数与必填范围）对它不成立，静态级不碰人机界面。逐个列举静态级纳入的模块是另一条路，代价是宿主要维护一份“谁有声明”的清单，漏一个不报错：那一种不进启动诊断。

**`Include` 按模块名纳入。** 模块的身份就是它的名字；宿主 import 了那个包才能纳入它，**登记模块的包因此导出自己的名字常量**供这里引用（见 [core](design-core.md)）。运行级纳入一个模块即一并纳入它构造期依赖的提供者；**交付声明了排他的提供者不在此列**，闭包不替宿主挑，只取命令树上已经写下的那些，命令树上一个都没有、也没有为其中哪个预置实例时，该功能缺提供者、启动失败。

**两个修饰只对静态级纳入有意义，因此只有静态级的两个入口返回 `*Inclusion`**，运行级的两个不返回。这条约束交给编译器而不是运行期检查：`Include(x).WithFlags()` 根本编译不过，不必为它新立一个哨兵，也不必让宿主在启动时才发现。

**修饰的粒度是这一次纳入所列的模块**，不是单个模块名。对 `IncludeDeclarations(a, b)` 调用它作用于 `a` 与 `b`；对 `IncludeAllDeclarations()` 调用则作用于全部可用模块：要只对其中一个放开，就分两次纳入，把那一个单独写成一次 `IncludeDeclarations`。

`WithFlags` 让那些模块的输入项出现在帮助输出里并可在命令行上给出，必填仍然不判。

**它服务的是“一个模块都不运行、只报告或校验配置”这一类命令。** 这样一条命令要收齐全部模块的输入项、让操作者在它自己的命令行上给出覆盖值，同时不构造任何模块、不判任何必填。`IncludeAllDeclarations().WithFlags()` 配一个不构造任何东西的驱动深度，是这类命令唯一写得出的形态。

判断一个模块的输入项是否该在这一级可见，判据是**这条命令会不会去读它**：报告的读者是操作者，不是那个模块，所以读它的是命令的动作而不是模块的 `Decode`。

**这样的命令目前一个也没有**，本模块不定义子命令，写不写它由宿主决定。这项修饰因此是让那个形态写得出来，而不是当前某处的需要。它带一个必须先认下的代价：模块的必填项在这一级永不判，模块自己也不读它的参数，读到这个值的只有命令的动作，没有这样一个动作的命令上，给与不给都不改变任何结论。这条代价记在 [ADR-command-tree-inclusion](../../adr/adr-command-tree-inclusion.md) 里。

`AllResources` 令这一次纳入所列模块的全部声明生效，**覆盖各消费点自己的取材域裁定**（架构不变量 15）。它对每一种资源的后果都要由宿主自己承担：在 `db` 那一侧，它把一个不运行的模块的插件装到数据库句柄上，绕过“没启用就不生效”（见 [db](design-db.md)）；本模块定义的资源本就按完整清单收集，不受它影响；接口规格的结构校验同理。

**它够不到这条命令运行的模块：同时被运行级纳入的，以及预置了实例的。** 一个模块被两级同时纳入时按运行级处置，因而不在静态级的那一份清单里，`AllResources` 对它不生效：它的声明照常按各消费点的取材域裁定。预置了实例的模块，本模块不知道它被预置，照常把它列进静态级那一份；注册表一侧把它按运行级处置，调整同样作废（见 [core](design-core.md)）。`IncludeAll()` 与 `IncludeAllDeclarations().AllResources()` 同写时，这条命令运行的每一个模块都落在够不到的那一半里，宿主要的是覆盖反而什么都得不到。**这个覆盖只作用于这条命令不运行的模块**，不是“二进制里的全部模块”。

**`Include` 与 `IncludeDeclarations` 收到一个未登记的名字，一律启动失败**，错误点名是哪条命令写下了它，并可 `errors.Is` 到 `core.ErrUnknownParticipant`（[core](design-core.md)）。两级同样处置：静态级那一侧放行拼错的名字，后果是该模块的声明静默缺席：迁移少建一批表而退出码为零，正是本模块要消灭的那种失效。本模块不为它另立哨兵：名字是否登记由注册表回答，这里补的只是注册表说不出的那一半：是哪条命令要的它。宿主写了常量却没 import 那个包，是一次合法的编译，因而只能在这里报出来。

纳入的是**登记模块的那个包**，不是功能目录。一种功能的多个实现各自登记一个模块，纳入哪个由宿主决定：它 import 了哪些实现，只有它知道；数据库的引擎子包正是这种形态，根包不登记模块，纳入的是 `postgres` 或 `sqlite`。

**`Do` 指定驱动深度与到达之后的动作。** `action` 为空表示到达该深度即是这条命令的全部工作。深度取 `core.StageServe` 时驱动阻塞等待 `ctx` 取消（[ADR-lifecycle-drive](../../adr/adr-lifecycle-drive.md)）。已构造的实例由这次驱动负责释放，与深度无关，也与动作是否失败无关；宿主没有需要记得调用的第二步。宿主自己在 `Execute` 之前预置的实例，驱动开始之后同在其内，驱动对它执行所属模块的回调，回调做到哪一步见 [core](design-core.md) 的预置实例；`Execute` 没有发起驱动就返回时，它仍归宿主释放（见下文 `Execute` 一段）。

**`Before` 给服务端命令挂一个前置步骤**（[ADR-command-pre-drive-hook](../../adr/adr-command-pre-drive-hook.md)）。选中一条服务端命令时，`Execute` 读完主配置源、写出未认领变量与敏感项来源的诊断之后，在预置读取接口与发起驱动之前，按从根到选中节点的次序运行这条命令路径上每个节点的前置步骤。前置步骤收到 `Execute` 的 `ctx` 与这次运行将要预置的那个读取接口，可以解出宿主自己声明的输入项、检查运行条件、取得要持有到驱动结束的资源（例如数据目录的互斥锁）；这时还没有任何模块执行过 `Prepare`、`New` 或 `Migrate`。每个节点至多一个前置步骤：同一节点第二次调用 `Before` 与 `Do` 写两次一样 panic，`prelude` 为 nil、在客户端命令上调用 `Before` 同样 panic。

**前置步骤失败即不发起驱动。** 某个前置步骤返回错误时，排在它后面的不再运行，读取接口不预置，驱动不开始；在它之前已经成功的前置步骤交回的释放函数逆序调用。`Execute` 返回的错误点名声明这个前置步骤的命令，并以 `%w` 包住原错误，宿主自己的哨兵与错误类型仍可用 `errors.Is`、`errors.As` 判别；本模块不为它另立哨兵，拒绝的理由属于宿主。返回错误的前置步骤同时交回的释放函数不调用：它在返回错误之前自己放掉已经取得的东西。

**释放函数在驱动返回之后逆序调用，与驱动的结果无关。** 驱动正常结束、动作失败、启动途中失败并回滚，都在注册表做完它的 `Stop` 与 `Close`、`Drive` 返回之后调用，最后运行的前置步骤交回的释放函数最先调用；某个前置步骤、`Supply` 或这次驱动 panic 时，已经交回的释放函数同样在 panic 继续传出之前调用；某个释放函数自己 panic 时，其余释放函数照样各调用一次，panic 随后继续传出。释放函数为 nil 表示没有要释放的东西。宿主因此没有需要记得调用的第二步，这与驱动对已构造实例的释放是同一条性质（[ADR-lifecycle-drive](../../adr/adr-lifecycle-drive.md)）。

**前置步骤不改变参与集。** 这次驱动纳入哪些模块仍由命令树决定（[ADR-command-tree](../../adr/adr-command-tree.md)），前置步骤只能放行或拒绝这次运行；模块要按自己的配置退出，在它的 `Prepare` 里表态（[ADR-module-enablement](../../adr/adr-module-enablement.md)）。

**挂了前置步骤的节点之下至少要有一条服务端命令。** 子树里只有客户端命令时，这个前置步骤永远不会运行，`Execute` 在组装命令树时即失败并点名这个节点，与既没有 `Do` 也没有子命令的叶子同样处置。选中客户端命令时祖先节点的前置步骤不运行，与祖先节点纳入的模块对它不生效同一道理；只由命令行库应答的请求（帮助与补全）也不运行前置步骤。

**`Execute` 是宿主发起加载的入口。** 解析命令行、读取主配置源、确定命令树决定的参与集、校验，都在它内部按命令树逐层完成；随后它按祖先在前的次序运行这条命令路径上的前置步骤，以模块名 `ModuleName` 把产出的读取接口指名预置给 `config` 模块（`Supply`，规则见 [core](design-core.md)），再按选中那条命令的深度与动作发起驱动；驱动返回之后，它逆序调用前置步骤交回的释放函数。这一切发生在装配开始之前，因而不属于任何一个生命周期阶段（[ADR-assembly-bootstrap](../../adr/adr-assembly-bootstrap.md)）。

宿主或包外测试可以在调用 `Execute` 之前用 `WithArgs` 指定不含程序名的命令行参数，用 `WithStreams` 指定帮助、输出与错误使用的标准流；不设置时分别取进程的 `os.Args[1:]`、`os.Stdout` 与 `os.Stderr`。程序名仍取进程的 `os.Args[0]`，环境变量仍取 `Execute` 开始时的那一份进程环境快照，不另开注入入口。

**进程内启动宿主走的也是 `Execute`。** 测试框架在进程内调用宿主的启动函数时，那个函数照常建注册表、写命令树、用 `WithArgs` 与 `WithStreams` 给出参数与标准流，再调用 `Execute`：前置步骤、读取接口的预置、驱动与释放都在这一次调用里，与命令行上的运行是同一条路径，本模块不另开跳过或改排其中某一步的入口。服务端命令的动作在 `StageServe` 运行，可以经 [http](http/design-http.md) 的 `ListenerAddresses` 把实际地址交给调用方；调用方取消 `ctx` 即开始停机，`Execute` 返回时驱动与释放都已结束。一个 `App` 只执行一次、一个注册表只驱动一次，每次启动用新的注册表与新的 `App`。返回带停止与等待方法的句柄的启动入口不提供：那是把一次驱动拆成可分别调用的几段（[ADR-lifecycle-drive](../../adr/adr-lifecycle-drive.md)）。

**宿主自己算出的主配置源经 `Source` 交付。** 宿主要读入的不是现成的一个文件或远程地址，而是它自己算出来的内容（例如改写过的文件、测试框架在内存里拼出的文档）时，它在调用 `Execute` 之前往这次运行的注册表登记一个只含 `Resources` 的模块，交付一个 `Source`，由定位符的 scheme 选定；定位符照常出自宿主默认值、`<前缀>_CONFIG` 或 `--config`。这个 `Source` 与子包里的传输受同样的规则约束：scheme 与已 import 的传输重复即 `ErrConfigConflict`，`Fetch` 的错误照常归类，读入的数据照常经 `Format` 解析并按完整清单校验。宿主要改写 `file:` 定位符读到的内容时，它自己的 `Source` 声明 `file` 这个 scheme，二进制也就不 import `config/source/file`。本模块不另开绕过定位符、直接交入配置数据或读取接口的入口：那样交入的数据不经主配置源的校验，`EffectiveLayer` 也答不出一个值来自哪一层。

**驱动有没有开始，宿主在 `Execute` 返回之后查参与结果得知。** `Execute` 在发起驱动之前就返回的情形（只由命令行库应答了请求（帮助与补全即是），或命令行解析、主配置源读取、校验失败，或某个前置步骤返回了错误）与驱动正常结束、驱动途中失败，从返回值上分不开：命令行库应答请求与驱动正常结束都返回 `nil`，发起驱动之前的失败与驱动途中的失败都返回错误。宿主自己在 `Execute` 之前预置了实例时，这决定那个实例归谁释放（见 [core](design-core.md) 的预置实例）。判据是那个实例所属模块的 `Participating`：驱动开始时注册表把预置了实例的模块并入参与集，此后这个查询答真；`Execute` 在发起驱动之前已经校验过命令树上的每个名字，驱动开始之后不会在并入之前失败；驱动没有开始时，这个查询一律为假。

**客户端命令是命令树上的另一种叶子**（[ADR-command-tree-client-commands](../../adr/adr-command-tree-client-commands.md)）：

```go
// 叶子：不纳入模块，不加载配置，不驱动注册表。
func (c *Command) Client(spec ClientSpec, action ClientAction)

type ClientSpec struct {
    Short  string          // 父命令帮助里的一行说明
    Long   string          // 本命令帮助的正文
    Params any             // 承载结构体，字段的当前取值即默认值
    Items  map[string]Item // 路径 -> 来源与元信息，形态同 Schema.Items
    Args   []Arg           // 位置参数，按出现的次序
}

type Arg struct {
    Path     string // Params 里承接它的叶子
    Name     string // 帮助里的占位名
    Required bool
    Variadic bool // 收下余下的全部位置参数；只许最后一个，叶子必须是字符串列表
}

type ClientAction func(ctx context.Context, in Invocation) error

type Invocation interface {
    Decode(target any) error // 按 Params 的路径把本次的取值解进 target
}

func InvocationLayer(in Invocation, path string) (Layer, error) // 叶子本次的取值来自哪一层，只报层、不回传值
```

一条提交任务的客户端命令：

```go
submit := app.Root().Sub("task").Sub("submit")
submit.Client(config.ClientSpec{
    Short:  "submit a task",
    Params: &submitParams{},
    Items: map[string]config.Item{
        "project": {Origins: config.OriginFlag, FlagName: "project", FlagShort: "p", Required: true},
        "server":  {Origins: config.OriginFlag | config.OriginEnv, FlagName: "server", EnvName: "MYAPP_SERVER"},
    },
    Args: []config.Arg{{Path: "text", Name: "TEXT", Required: true}},
}, func(ctx context.Context, in config.Invocation) error {
    var p submitParams
    if err := in.Decode(&p); err != nil {
        return err
    }
    return submitTask(ctx, p)
})
```

**`Client` 把一个节点定为客户端命令，它此后只是叶子。** 对它再调用 `Sub`、任一纳入、`Do`、`Before` 或 `Describe`，对已有子命令、纳入、驱动深度、前置步骤或说明的节点调用 `Client`，或对同一节点调用两次 `Client`，都 panic：与同级重名同属调用点的编程错误。

**`Execute` 选中客户端命令时不加载配置、不驱动注册表。** 命令树的组装、全部已登记模块的输入项收集与冲突校验照常进行，它们是对这份二进制的静态检查；主配置源不定位、不读取，读取接口不预置，注册表不驱动，任何模块都不构造。命令行解析完毕，`Execute` 以本次的取值调用 `action`，原样返回它的错误。祖先节点纳入的模块对客户端命令不生效：它们的参数不在这条命令上，`--config` 也不在，给出即 `ErrUnknownKey`。根节点同样可以是一条客户端命令，选定它即执行它的动作。

**参数沿用输入项的声明形态，来源只有命令行与环境变量。** `Params` 按 `Mount` 的规则展开：字段名到路径、可解码字段、`TextUnmarshaler`、容器与字符串列表都照“名字的派生与映射”与“取值与校验”。`Items` 给出每个叶子的来源与元信息，`Origins` 必须显式给出，且只能是 `OriginFlag` 与 `OriginEnv` 的组合；含 `OriginEnv` 的项必须给出 `EnvName`，客户端命令的环境变量名不派生。每个叶子要么在 `Items` 里声明了来源，要么由一个 `Arg` 承接，不能两者兼有。

**位置参数按 `Args` 的次序承接。** 必填的排在可选的之前，`Variadic` 只许最后一个，承接它的叶子必须是字符串列表。用法行里必填的位置参数写作 `NAME`，可选的写作 `[NAME]`，可变的写作 `NAME...`。

**名字按命令判定冲突。** 客户端命令的长名与短名只需在这条命令上唯一，且不与 `--help`、`-h` 相同；两条客户端命令可以各有一个 `--project`。环境变量名可以由几条客户端命令共用，同一个服务地址变量因此供每条客户端命令读取；但它不得与完整清单里的任何环境变量名相同，也不得是 `<前缀>_CONFIG`。

**声明自身的缺陷在 `Execute` 的静态检查阶段报告，不在 `Client` 的调用点 panic。** `ClientSpec` 的校验要对照完整清单判定环境变量名是否撞车，而清单到 `Execute` 开始时才完整；越出上述规则的 `ClientSpec` 因此与其余 schema 检查在同一阶段失败，归 `ErrInvalidSchema`，环境变量名撞车的归 `ErrConfigConflict`。`Client` 调用点的 panic 只留给用法错误：`Client` 两次，节点已有子命令、纳入、驱动深度或说明，在客户端命令上再加其中任何一样。**根节点也可以是一条客户端命令**：`Client` 不要求节点挂在别的命令之下。

**取值分三层**：命令行与位置参数高于环境变量，环境变量高于 `Params` 的字段取值。环境变量取自 `Execute` 开始时的那一份进程环境快照。`Required` 的项在命令行、位置参数与环境变量都没有给出时，`Decode` 返回 `ErrMissingRequired`；必填的位置参数缺席同样如此。`Items` 里声明了 `Constraints` 的项取到值之后按约束检查，违反即 `ErrConstraintViolated`；`Invocation.Decode` 同样检查全部叶子之后才返回，规则与读取接口的 `Decode` 相同（见取值与校验）。位置参数没有约束可以声明：承接它的叶子不在 `Items` 里。`Invocation.Decode` 的 `target` 非法时 panic，判法与读取接口的 `Decode` 相同。

**`InvocationLayer` 回答客户端命令的一个叶子本次的取值来自哪一层**，与服务端命令的 `EffectiveLayer` 同构：命令行参数或位置参数给出的叶子答 `LayerCommandLine`，环境变量给出的答 `LayerEnvironment`，都没有给出的答 `LayerDefault`，即 `Params` 的字段取值；客户端命令没有主配置源，不会答 `LayerPrimary`。给了空值也算给出：`--server=` 答 `LayerCommandLine`，快照里设为空串的环境变量答 `LayerEnvironment`，“给了空值”与“没给”因此对任何类型的字段都分得开。层的判定与 `Decode` 的取值出自同一处逐层询问，不各写一套优先级。它只报层、不回传值，敏感项同样可以问。`path` 与 `Items` 的键、`Arg.Path` 同一基准，相对承载结构体；不是这条命令叶子的路径返回错误，而不是落到默认值层；`in` 必须是 `Execute` 交给动作的那个 `Invocation`，其它实现与 `nil` 都返回错误。查询是函数而不是 `Invocation` 的方法：接口加方法，对它已有的其它实现是破坏性变更。本次选中的命令路径不另报：动作绑在命令节点上，闭包本来就知道。

**对外接口**：`Source` 与 `Format` 是子包作者与根包之间的接口。新增一种传输或格式不修改根包。`App`、`Command`、`Prelude`、`ClientSpec`、`Arg`、`ClientAction`、`Invocation`、`ModuleName` 与 `Module` 是本模块与宿主的接口；`WithArgs` 与 `WithStreams` 是 `App` 上供宿主与包外测试注入命令行参数和标准流的方法；`Load` 与 `LoadWith` 是不组装命令树取得读取接口的入口，`LoadOptions` 指定 `LoadWith` 的诊断写到哪里；`HostIdentity` 与 `Defaults` 是宿主声明的资源类型，同属这一组。

## 依赖

`pkg/config` 依赖 `pkg/core` 与一组解析工具：命令行与命令树用 pflag 与 cobra，主配置源与层叠用 viper，文本到目标类型的转换用 mapstructure（[ADR-config-parsing](../../adr/adr-config-parsing.md)）。

**这些依赖落在根包上，因而落到每一个声明了配置的模块的下游。** 这是委托解析所付的价钱，换来的是本模块不再自行实现解析。`pkg/core` 不在此列：命令树由宿主写出，解析工具不进 `core`，它不含第三方依赖这条不变量不受影响。

传输与格式的第三方依赖仍然全部位于各自的子包，落入宿主 `go.mod` 的只有实际 import 到的那些。宿主的 `go.sum` 与实际下载则会经被 import 包的测试闭包带上别的子包所绑的库，只有读整图的操作会看到全部子包所绑的库（[ADR-module-layout](../../adr/adr-module-layout.md)）。

## UML 图

```mermaid
classDiagram
    class Source {
        <<interface>>
        +Scheme() string
        +Fetch(ctx, locator) bytes, format, error
    }
    class Format {
        <<interface>>
        +Name() string
        +Unmarshal(data) map, error
    }
    class Defaults {
        <<interface>>
        +Format() string
        +Data() bytes
    }
    class Reader {
        <<interface>>
        +Decode(path, target) error
    }
    class App {
        +Root() Command
        +Execute(ctx) error
        +WithArgs(args) App
        +WithStreams(stdout, stderr) App
        +WithoutCompletion() App
    }
    class Command {
        +Sub(use) Command
        +Describe(short, long)
        +Include(names)
        +IncludeAll()
        +IncludeDeclarations(names) Inclusion
        +IncludeAllDeclarations() Inclusion
        +Do(depth, action)
        +Before(prelude)
        +Client(spec, action)
    }
    class Inclusion {
        +WithFlags() Inclusion
        +AllResources() Inclusion
    }
    class Loader {
        <<internal>>
        +Load(ctx, participants) Reader, error
    }
    class FileSource {
        +Scheme() string
        +Fetch(ctx, locator) bytes, format, error
    }
    class JSONFormat {
        +Name() string
        +Unmarshal(data) map, error
    }
    class YAMLFormat {
        +Name() string
        +Unmarshal(data) map, error
    }

    App *-- Command : 根节点与子命令
    Command ..> Inclusion : 每次纳入返回一个，供链式修饰
    App ..> Loader : 解析到叶子后加载
    App ..> Reader : 预置给 config 模块
    Command ..> Command : 子命令
    Loader ..> Source : 从资源收齐，按 scheme 选定
    Loader ..> Format : 从资源收齐，按格式名选定
    Loader ..> Defaults : 从资源收齐，至多一份
    Loader ..> Reader : 产出
    FileSource ..|> Source
    JSONFormat ..|> Format
    YAMLFormat ..|> Format
```

`App` 与 `Command` 是宿主在 `main` 中直接使用的类型：宿主在 `Command` 上写出子命令、列举该层纳入的模块、指定这条命令驱动到哪个阶段并做什么。`Loader` 只与 `Source` 和 `Format` 打交道，不认识任何具体的传输或格式，它本身不出现在对外接口上；它产出的 `Reader` 由 `App` 预置给 `config` 模块。图中的实现类位于子包，列出它们是为了标明实现关系的方向：子包依赖根包，根包不依赖子包。同一扩展点可以有多个实现并存，宿主 import 哪个就有哪个。

```mermaid
flowchart TD
    collect["遍历注册表，收集输入项声明、默认文档与传输、格式资源"] --> document["解析宿主默认文档，校验其键，折叠进默认值层"]
    document --> merge["汇总为完整清单，校验冲突"]
    merge --> boot["引导层：纳入根命令列举的模块，其参数注册为全局参数"]
    boot --> first["解析引导层，得到全局参数的值与选中的子命令；配置定位符只出自这一层"]
    first --> leaf{"选中的命令还有子命令？"}
    leaf -- 是 --> descend["纳入该层列举的模块及其依赖，其参数注册为该层参数"]
    descend --> next["解析该层，得到下一级子命令"]
    next --> leaf
    leaf -- 否 --> settle["命令树决定的参与集确定：命令路径上各层纳入的模块及其依赖"]
    settle --> locator{"给出了配置定位符？"}
    locator -- 是 --> read["按 scheme 选定 Source、按格式名选定 Format，读入并解析语法。整轮只读一次"]
    locator -- 否 --> unknown
    read --> unknown["校验未知键：主配置源按完整清单，命令行按命令树决定的参与集"]
    unknown --> prelude["按祖先在前的次序运行命令路径上的前置步骤；一个失败即逆序释放已取得的资源，不发起驱动"]
    prelude --> supply["预置读取接口：Supply 指名 config 模块"]
    supply --> drive["驱动装配：注册表并入预置了实例的模块，随后 Prepare 表态、消解启用集、解析依赖、构造"]
    drive --> act["推进到该命令声明的深度，执行它的动作"]
    act --> release["驱动返回之后，逆序调用前置步骤交回的释放函数"]
```

**收集先于一切。** 不先掌握完整的输入项清单，就无法判断某个来源给出的键是未知键还是拼错的键。清单的收集因此一次完成、覆盖全部已注册模块，与命令无关。主配置源与宿主默认文档的键校验一次报出文档里的全部键级问题，不在第一个问题处停下。

**解析按命令树逐层推进。** 每一层只注册该层纳入的模块的参数，解析出的下一级子命令决定下一层纳入什么。递归终止于没有子命令的那一层，命令树决定的参与集此时才完整（[ADR-command-tree](../../adr/adr-command-tree.md)）。

**主配置源整轮只读一次，读在命令树决定的参与集确定之后。** 配置定位符只能出自宿主默认值、环境变量或 `--config`，而 `--config` 是保留的全局参数，因此它在引导层解析完就已确定，不随更深的层改变：读得晚不改变它是谁定的。读在它之后，是因为紧随读入的未知键校验要用到它（命令行那一侧按它判定），而读入与校验之间没有别的事可做；语法本身的失败当场报告，连键值树都得不到时推迟没有意义。

传输缺失与格式缺失是同一类失败：定位符点名了一个未编译进二进制的 scheme 或格式。错误信息要给出那个 scheme 或格式名，以及按约定承载它的子包路径（`config/source/<scheme>` 与 `config/format/<名字>`）。**那是约定推出的一条线索，不是保证**：第三方完全可以把实现放在别处，本模块无从枚举有哪些实现，这一点与 `core` 报缺失提供者时只能给出接口所在的包同源（[core](design-core.md)）。

## 核心数据结构

### 命令树与参与集

命令树由宿主写出：每个节点是一条命令，节点上列举该层纳入哪些模块，以及这条命令驱动到哪个阶段、到达之后做什么。声明只有这一侧：模块不知道自己被哪条命令纳入（[ADR-command-tree](../../adr/adr-command-tree.md)）。

**参与集是命令路径上各层运行级纳入的模块，连同它们的依赖闭包；不写命令树的调用方走 `Run` 入口时，它是注册表里已登记的每一个模块**（见 [core](design-core.md)）。另有一类模块不经命令树进入参与集：预置了实例的模块，由注册表在驱动开始时并入，表态固定为启用，`config` 模块即是。**本模块按参与集判定的各项，用的都是命令树决定的那一部分**：命令行参数、帮助输出与必填判定在驱动开始之前就已定下。只因预置而参与的模块因而不在本模块的人机界面之内：命令行上没有它的参数，帮助输出不列出它，读取接口不判它的必填项（[ADR-supplied-instance](../../adr/adr-supplied-instance.md)）。命令树静态级纳入了这样一个模块时，本模块照静态级处置它，`WithFlags` 照常把它的参数放上命令行，必填仍不判；注册表一侧把它按运行级处置，作废的是 `AllResources`（见 [core](design-core.md)）。运行级纳入一个模块即一并纳入它在 `Requires` 中声明的功能的提供者；**声明排他交付的提供者不在此列**，闭包不替宿主挑，只取命令树上已经写下的那些，命令树上一个都没有、也没有为其中哪个预置实例时，该功能缺提供者、启动失败。根命令纳入的模块对每条子命令都有效，这一层的参数因而是全局参数。

**声明集是参与集加上各层静态级纳入的模块。** 静态级纳入不展开依赖闭包：那些模块不构造，没有构造期依赖可言。两级都沿命令路径向下继承。

宿主也可以让一条命令纳入全部可用模块，两级各有自己的“全部”。可用集由 import 决定（[architecture](../architecture.md)），“全部”指的是这一集合，而不是宿主逐一列举出来的那些。

**运行级纳入是宿主写下的意图，不是“它一定运行”。** 参与集决定哪些模块有资格表态，其中每一个都有机会在本次运行中启动；是否真的启动由模块在 `Prepare` 中依据自己的配置表态，关闭的模块退出启用集（[ADR-module-enablement](../../adr/adr-module-enablement.md)）。一条命令纳入某个模块，写下的是这条命令允许它运行；缺的是可以缺席的配置项时它自行关闭并进入启动诊断，缺的是不可缺省的项时启动失败。静态级纳入不给予表态的资格：那些模块不执行 `Prepare`。

**配置层不判断模块是否运行。** 本模块只回答某个叶子被哪些来源给过取值，以及它最终取到什么；“这组取值算不算已配置”取决于每个模块对自己缺省语义的定义，同一组取值在一个模块那里意味着照常工作，在另一个模块那里意味着这次不提供那项能力。因此“未配置”不是本模块的一个状态，`Required` 也不等于“缺了就一定启动失败”：模块可以在 `Decode` 拿到 `ErrMissingRequired` 之后自行关闭，而不是把缺项当成故障。哪些取值构成缺席、哪些构成故障，由模块在自己的表态里判定，`core` 只按返回的 `Enablement` 或错误处置。

**本模块之内**，按命令树决定的参与集判定的是下面这几件，其余一律按完整清单判定：

| 按命令树决定的参与集 | 按完整清单 |
|---|---|
| 这一层命令行上有哪些参数（外加 `WithFlags` 打开的那些静态级模块） | 输入项路径、命令行名与环境变量名的冲突 |
| 帮助输出列出哪些参数（同上） | 主配置源中哪些键是未知键 |
| 哪些模块的必填项会被判到（经各自的 `Decode` 触发，不是一次扫描） | 环境变量前缀下哪些变量算被认领 |
| | 本模块定义的各资源（`Schema`、`HostIdentity`、`Defaults`、`Source`、`Format`）的收集 |

右列中主配置源与命令行的判定范围相反，判定规则见“取值与校验”一节。

**必填项只对命令树决定的参与集内的模块判得到，静态级纳入的与只因预置而参与的模块永不判必填**：读取接口按这一份参与集判必填，不看是谁在解那条路径：静态级纳入的模块不构造，不会自己去 `Decode`；只做报告的命令在动作里解它的路径时同样不判，`WithFlags` 打开参数可见性也不改变这一点。

参与集在本模块之外还决定别的事情：哪些模块有资格表态、消解的取材域、启动诊断的覆盖面，都在 [core](design-core.md) 与 [architecture](../architecture.md) 里。反过来，**不是每一种按模块过滤的机制都按参与集走**：资源声明的取材域由消费点自行裁定（架构不变量 15）。本模块定义的资源全部按完整清单收集，判据是它们描述的东西跟着这个二进制走、不跟着这一次命令；**取可用集的消费点不做减法**（架构不变量 15），本模块因此不移除消解落选模块的声明。这一点与“它们的收集跑在装配开始之前、此时还没有启用结果”是两件事：时机决定了此刻无从过滤，判据决定了即便可以过滤也不过滤。把 `Schema` 的收集改按启用结果过滤，一个消解落选的实现其命名空间下的键会立刻变成主配置源里的未知键，同一份配置文件在另一个实现被选中时启动失败。

### 输入项清单

输入项是叶子：一个可以被赋值的标量或容器，嵌套结构体只贡献路径的中间段，本身不是输入项。清单由 `core.Resources[config.Schema](reg)` 得到：每个模块的 `Schema` 贡献一组输入项，挂在它声明的命名空间下；未声明命名空间的模块，其输入项直接落在顶层。清单是此后一切的依据：环境变量名由它派生，各层的命令行参数由它组装，键的合法性按它判定。**清单的收集覆盖全部已注册模块，与本次选中哪条命令无关**；随命令变化的是校验的范围，不是清单本身。

命名空间默认不加，所以输入项不会因模块名不同而自动互斥，冲突是可能的，收集阶段逐一检出：

| 冲突 | 判据 |
|---|---|
| 输入项路径相交 | 一个输入项展开后的路径是另一个的前缀，含完全相同 |
| 节与输入项同路径 | 一个模块声明的命名空间（含无输入项的）与另一个模块的输入项展开为同一路径 |
| 命令行长名重名 | 两个输入项的 `FlagName` 相同 |
| 命令行短名重名 | 两个输入项的 `FlagShort` 相同 |
| 环境变量名重名 | 派生名与钉死名相同，或两个钉死名相同 |
| 与保留名冲突 | 命令行长名为 `config` 或 `help`、短名为 `h`，或环境变量名为 `<前缀>_CONFIG`（派生与 `EnvName` 钉死同等对待） |
| 宿主身份不唯一 | 注册表中有多于一个 `HostIdentity` 资源 |
| 传输 scheme 重复 | 两个 `Source` 资源声明同一个 scheme |
| 格式名重复 | 两个 `Format` 资源声明同一个格式名 |
| 默认文档不唯一 | 注册表中有多于一个 `Defaults` 资源 |

判据取前缀关系而非相等，是因为冲突不止于同名：一个模块的标量输入项落在 `kv.redis`，另一个模块的输入项展开为 `kv.redis.pool-size` 时，同一路径既是叶子又是内部节点，主配置源无法同时表达两者，而两条路径并不相同。

挂载点之间的重叠不单列判据：挂载路径互为前缀是正常形态，根挂载点与具名挂载点并存正是多挂载的典型用法，真正的冲突只在展开后的输入项上体现。

**命名空间即使没有任何输入项也仍是节。** 一个模块的全部输入项迁到设置后仍声明它的命名空间：该命名空间及其祖先仍登记为配置节，主配置源在它下面写的键按完整路径报未知键，而不是被当作未知命名空间。一个节与另一个模块展开出的输入项不得同路径：同一路径成为一方的节、另一方的叶子，与上面的前缀相交一样无法由一份主配置源表达，收集阶段即冲突。两个模块共用同一命名空间或同一节不在此列：那只是划分路径，不是冲突。

**同一功能的互斥实现也必须划分各自的输入项路径。** 清单收集自全部已注册模块，其中包含本次不会启用的那些，因而两个实现即便永远不会同时运行，它们的声明仍然同时在清单里：内存实现与远程实现若都在 `kv` 下声明 `ttl`，只要都被 import 就是冲突，进程起不来。互斥实现各自挂在自己的命名空间下，或各自加前缀。

命令行与环境变量都处于全局命名空间，它们的重名与输入项路径是否冲突无关：分处不同命名空间的两个输入项，仍可能给出同名的命令行参数。**重名按完整清单判定，与两者是否被同一条命令纳入无关**：同一个名字在不同命令下指不同的东西，代价高于让其中一方改名。

`--config`、`--help`、`-h` 与 `<前缀>_CONFIG` 是保留的名字，模块声明不得占用，否则配置定位符或帮助输出会被静默劫持。`--help` 与 `-h` 由命令行库在每条命令上提供，不出自任何输入项声明。

传输与格式按精确匹配选定，同一个 scheme 或同一个格式名有两个实现时无从取舍，因此在收集阶段即判冲突并点名两个声明它的模块，而不是留到读取主配置源时才发现。

单个声明自身的缺陷不是冲突，归 `ErrInvalidSchema`。**判据是：不涉及第二方，仅凭这一份声明就能判定它不可用。** 符合判据的新情形直接归入该哨兵，不必修订下面这份示例：含 `OriginFlag` 却无 `FlagName`，`FlagShort` 不是单个 ASCII 字符，命令行长名以短横线开头或含等号，环境变量前缀或钉死的变量名不是 shell 能导出的名字，标 `Sensitive` 却无 `Description`，键名违反字符集，展开中出现类型环，容器声明 `OriginFlag`，以及 `Items` 中的键不对应任何叶子：所有输入项都住在承载结构体里且都有路径，`Items: {"redis.addres": ...}` 这样的拼写错误因此是确定的缺陷，不判它就会让一个写错的 `Required` 或 `Sensitive` 静默失效。敏感项必须带说明，是因为帮助输出不回显它的默认值，没有说明读者就完全不知道该给什么。

### 配置数据

**配置是各层叠加的结果，不等同于主配置源的内容。** 一个输入项的值可能来自默认值、主配置源、环境变量或命令行中的任意一层，取到哪个值由覆盖顺序决定，而不由它出自哪一层决定。装配由配置驱动，不由配置源驱动：主配置源缺席时配置照常存在，只是少了一层来源。

配置数据由自低向高的各层覆盖而成，同层不合并：

| 层 | 来源 | 覆盖粒度 |
|---|---|---|
| 默认值（原型） | 承载结构体中字段的当前取值 | 字段 |
| 默认值（宿主默认文档） | 宿主编译进二进制的配置文档，可缺席 | 已声明的叶子逐个；容器值整体 |
| 主配置源 | 配置定位符指向的文件或远程配置中心，可缺席 | 已声明的叶子逐个；容器值整体 |
| 环境变量 | 声明了 `OriginEnv` 的输入项 | 标量条目；容器项整体（JSON） |
| 命令行 | 声明了 `OriginFlag` 的输入项 | 标量条目 |

缺少某一来源的输入项跳过该层。不进主配置源的输入项没有那一层，其余照旧。

默认值层的两段在必填判定上待遇不同：宿主默认文档给出的叶子算作有人给出取值，原型中的字段取值不算；文档把某个键写成空值等同于没有给出，那样的键也不满足 `Required`（见取值与校验）。

**默认值层由两段构成：原型中的字段取值，以及宿主默认文档。** 文档是一份宿主随二进制编译进来的配置文档，由宿主注册的一个模块以 `Defaults` 资源声明；一次运行至多一份，也可以没有。它是默认值层的第二份来源，不是第二个主配置源：主配置源仍至多一个，文档不参与主配置源那一层，配置定位符也不指向它。

文档按已声明的叶子逐个替换原型给出的默认值，写法与主配置源相同：一个键可以写成含点的路径，也可以逐段嵌套。文档把某个键写成空值等同于没有给出，该叶子保留原型中的值。文档给出容器值时，容器整体替换，原型中的同名容器不被逐键合并；主配置源给出同一容器时，它仍整体替换，文档中的条目一并被替换。

文档的键按与主配置源相同的判据校验：清单中没有这个键，或清单中有而该输入项不接受主配置源，都是启动失败；同一条路径用两种写法各给一次，归 `ErrMalformedConfig`。文档因此只能给出主配置源能给出的键；容器值里，映射的键是使用者自己的数据，结构体成员的键按该元素既有的字段名规则校验（见“容器内部的键分两类”）。文档不是一种 `Origin`：接受它的输入项就是声明了 `OriginPrimary` 的那些。

**文档满足 `Required`。** 宿主在文档里点名一个取值，与在配置文件里写出它是同一个动作，都是宿主明确声明了这项取值；原型中承载结构体的字段取值不满足 `Required`：字段总有取值，把它算作一个来源，必填与取到零值就无从区分。文档把某个键写成空值等同于没有给出，因此用空值写下的键既不替换原型中的取值，也不满足必填。

帮助输出渲染的命令行参数默认值随之取自文档：文档给出取值的必填项按普通默认值交出该取值，也不再带必填标记；文档没有给出取值的必填项不交默认值。`Sensitive` 的输入项照旧不回显默认值。

文档随二进制分发，因此不放凭据；凭据由环境变量、主配置源或命令行给出。

**主配置源按已声明的叶子逐个覆盖，不整体替换子树。** 嵌套结构体的键集出自输入项声明，每个叶子都是独立的输入项，因此主源给出 `kv.addr` 不会把同一结构体里未给出的 `kv.ttl` 打回零值。映射与结构体列表则整体替换：它们的键不在清单里，逐叶合并无从谈起，而“要改就改那里”正是容器类型不以扁平形式接受环境变量与命令行的同一条理由；环境变量给出容器时取 JSON 并整体替换（见“容器项的环境来源”）。

**配置数据为每个叶子记住它的值来自哪一层。** 必填判定认主配置源、环境变量、命令行与宿主默认文档四个来源；若只留最终值，默认值层总有值这一事实会让“无人给出”与“取到零值”无从区分（见取值与校验）。默认值层的两段在必填判定上待遇不同：文档是宿主明确写下的声明，算给出；原型中的字段取值是模块自己的占位，不算给出。层叠工具本身不公开某个键的值来自哪一层，这项事实由本模块分别查询各来源后自行维持，不是工具的保证。

配置数据的顶层键是各模块的配置项，按各自声明的命名空间分布：

```yaml
log-level: info      # 未声明命名空间的模块，配置项直接在顶层

kv:                  # 声明了命名空间 kv 的模块
  addr: localhost:6379
```

配置里没有模块清单。哪些模块运行由宿主决定（命令树上的纳入，以及宿主为哪些模块预置了实例），配置不参与这项判断，模块名因此完全不出现在配置数据里，也不参与输入项的路径。配置数据的结构由各模块的命名空间声明决定，一个模块改名不会牵动它的配置段。

代价是顶层不再天然互斥。两个模块的配置项落在同一个键上即为冲突，在收集阶段检出。

## 核心算法与流程

### 走查

以配置项 `kv.redis.addr` 的一次加载为例。承载结构体不给它原型值，零值仍铺进默认值层，只是该值不算有人给出，因此不满足 `Required`；它也没有声明来源，零值按 `OriginPrimary|OriginEnv` 解析，环境变量名派生为 `MYAPP_KV__REDIS__ADDR`。宿主没有声明默认文档，这一层跳过。主配置源读入 `kv.redis.addr: redis-1:6379`，该叶子改为 `redis-1:6379`，来源记为主配置源；读入之后按完整清单校验未知键，清单之外的键在这一步报 `ErrUnknownKey`。加载开始时取下的环境快照里 `MYAPP_KV__REDIS__ADDR` 为 `redis-2:6379`，该叶子改为这个值，来源记为环境变量。`Decode` 交回 `redis-2:6379`，`EffectiveLayer` 对这一条答 `LayerEnvironment`。每一步只改这一个叶子，其余叶子的值与来源不动。

### 配置定位符

配置定位符指明主配置源。它必须在读取配置之前就确定，因此不能出自配置本身，取值顺序为：宿主设定的默认值、`<前缀>_CONFIG` 环境变量、`--config` 命令行参数；序列中靠后的覆盖靠前的。

环境变量前缀同样不出自配置：它是宿主身份的一部分，不随运行改变。

`--config` 与 `<前缀>_CONFIG` 都不进入配置数据：它们是保留名，不出自任何输入项声明，只用于选定主配置源。若让它们进去，未知键校验第一个撞上的就是它们自己。

这两项先于一切配置读取，无处可从配置获得，只能由宿主直接给出。宿主把它们作为资源声明，注册一个只含 `Resources` 的模块：

```go
core.ProcessRegistry.Register(core.Module{
    Name:      "host",
    Resources: []any{config.HostIdentity{
        Prefix:         "MYAPP",
        DefaultLocator: "file:///etc/myapp.yaml",
    }},
})
```

走资源而不是包级函数，宿主身份因此随注册表而不是随进程：同一进程内的两个注册表可以各有各的前缀与默认定位符，测试之间不互相干扰。本模块在收集输入项声明时用 `core.Resources[HostIdentity](reg)` 取它，那是加载的第一步，早于命令树的组装与命令行的解析，更早于任何生命周期阶段：加载不借助任何一个阶段回调发生，`config` 模块也不声明 `Prepare`；环境变量名的派生要用到前缀，所以它排在一切声明之前。至多一个，多于一个即冲突。

前缀缺席时，配置定位符的环境变量这一路整体不生效：`<前缀>_CONFIG` 是派生名，没有前缀就没有这个名字，与保留名冲突的那条判据同样不再触发，定位符只能由宿主的默认值或命令行给出。

前缀缺席时派生的环境变量名不生效，**`EnvName` 钉死的名字照常生效**：它本就不由前缀拼出，`NO_COLOR` 这类名字正是为此而设。前缀之下的陌生变量放行并列入诊断，那个扫描域是前缀之下的变量，与钉死名所在的集合并不重合。

默认定位符缺席时主配置源由环境变量或命令行给出，都不给出则没有主配置源。

**scheme 不区分大小写，登记与匹配都按小写的规范形式**（RFC 3986 如此规定，[REF-rfc3986](../../references.md)）。`Source` 声明的 scheme 由本模块小写化后入表，定位符那一侧的 scheme 经 URI 解析本就已是小写，两侧因此对得上。由此“传输 scheme 重复”这条判据把 `ETCD` 与 `etcd` 视为同一个 scheme，判据的措辞不变，变的只是它涵盖的范围。

定位符是 URI，其 scheme 选定传输：

```
file:///etc/myapp.yaml
file:config.yaml
etcd://10.0.0.1:2379/myapp/config
```

`file://` 接受空 host 与 `localhost`（RFC 8089 把 `localhost` 等同于本机，[REF-rfc8089](../../references.md)），其余非空 host 即 `ErrMalformedLocator`。不带斜线的 `file:config.yaml` 解释为相对进程工作目录的路径：定位符是人要在命令行上敲的东西，开发期用相对路径是常见需求，而三斜线的绝对形式表达不了它；这个形态是 URI 语法里现成的位置，不必为此发明新语法。

定位符只能有一个值，主配置源的唯一性因此无需额外校验即成立。

定位符是否可用由选定的 `Source` 判定，不只看它是不是合法 URI：`file://host/path` 形态完整，文件源却不支持远程主机。两者同归 `ErrMalformedLocator`，因为宿主要做的事情是同一件，改掉自己给出的那个定位符。

**主配置源可以缺席。** 宿主身份、环境变量与命令行都没有给出定位符是一种合法配置，此时配置数据少的只是主配置源这一层，默认值、环境变量与命令行照常参与。只用内存实现、参数全部来自命令行的进程因此不需要任何配置文件。

缺席与不可达是两回事：没有给出定位符是合法的，而给出了却读不到（文件不存在、远程不可达）仍然是 `ErrSourceUnavailable`。

### 来源矩阵

每个输入项声明自己从哪些来源取值，组合如下：

| 情形 | `Origins` | 进主配置源 | 补充 |
|---|---|---|---|
| 普通配置项 | 默认 | 是 | 不必出现在 `Items` 里 |
| 只读主配置源，禁止环境变量覆盖 | `OriginPrimary` | 是 | |
| 配置项兼作命令行参数 | `OriginPrimary\|OriginEnv\|OriginFlag` | 是 | 给 `FlagName` |
| 独立命令行参数 | `OriginFlag` | 否 | 给 `FlagName` |
| 独立环境变量 | `OriginEnv` | 否 | 通常给 `EnvName` |
| 命令行加环境变量 | `OriginFlag\|OriginEnv` | 否 | |
| 容器项兼读环境变量 | `OriginPrimary\|OriginEnv` | 是 | 变量值取 JSON，整体替换（见“容器项的环境来源”） |

不进主配置源的输入项仍然住在承载结构体里，也仍然有路径。路径此时只用于 `Items` 索引与环境变量名派生。

### 容器项的环境来源

映射与结构体列表可以声明 `OriginEnv`。变量值是一份 JSON，**整体替换**该容器：它不是逐键补丁，默认值与主配置源里的同一项都不再保留。这与主配置源、宿主默认文档给出容器时的覆盖粒度相同，也是容器内部的键不必进入清单的同一条理由。命令行在当前版本仍只支持标量：容器声明 `OriginFlag` 在收集阶段即 `ErrInvalidSchema`。

```text
MYAPP_KV__NODES='[{"addr":"redis-1:6379","pool-size":16},{"addr":"redis-2:6379","pool-size":16}]'
MYAPP_KV__LABELS='{"Zone":"EU-West","TierName":"Cold"}'
```

**JSON 是映射与结构体列表唯一的编码。** 逗号分隔只属于字符串列表；这两类容器没有通行的扁平写法，容器因此只认 JSON 这一种。变量本身仍是 shell 里的一个值，整段 JSON 由引号包起来即可。

**不做 `@file` 间接。** 变量值就是要读的 JSON 本身，没有“以 `@` 开头则读同路径文件”这类写法：它把一次环境变量读取变成任意文件读取，也让变量值是不是 JSON 取决于一个前缀字符。大段的或带凭据的容器改用主配置源或挂载（见下文“大容器与敏感容器”）。

**JSON 本身也严格。** 一个对象里重复出现的键拒绝，映射只放得下其中一个值，静默取后一个会让前一个键下没被覆盖的设置全部失效；`null` 在任何位置都拒绝，它没有落点；纯空白与空变量不是一回事，前者拒绝；JSON 值之后还有内容拒绝；映射只接受字符串键，否则解码器会把 JSON 的成员名转成来源从未写过的键。数字经 `json.Number` 交给既有转换器，不先落到 `float64`：2^53 以上的整数在任何字段见到它之前就会被舍入。

**解码严格。** 成员名按容器叶子既有的字段名规则匹配（`config` tag 优先，其次 `json` tag，否则字段名转小写短横线），环境变量这一侧的匹配不折叠大小写：写错大小写的成员落到未知成员，不会被当成另一个名字收下。匹配不到成员的键是错误。这一条对主配置源与宿主默认文档同样成立：三处走同一个解码器，容器内部的成员不在清单里，没有第二道未知键校验能看见它们，放行只会留下一个取零值的字段（对主配置源与宿主默认文档，这是不兼容变更，见“容器内部的键分两类”）。类型转换走与其它来源相同的转换器；标注 `Required` 的容器项照常由变量满足，写下变量就是给出了值，空变量也算。

**空变量。** 列表与映射取空容器，即空列表与空映射，与字符串列表取到空串的读法一致；结构体没有空形态，空变量对它判 `ErrTypeMismatch`，不静默清零。

**键名原样。** 映射内部的键是使用者自己的数据，按 JSON 的原文交付：大小写、点、空格与其它字符都不改写。主配置源给出的容器同样如此。与强制小写键名的配置框架相反，是为了让写错立刻可见。

**诊断。** 变量不是 JSON、成员不认识、元素类型不符，都在 `Decode` 时判 `ErrTypeMismatch`，错误点名变量与输入项路径。`Sensitive` 的容器项不把值写进错误文本：解析器与转换器都会引用它们收到的值，包装层换成只点名变量、路径与目标类型。

**敏感项允许来自环境变量。** 标注 `Sensitive` 只是不回显默认值、不出现在错误文本与帮助输出里，并不禁止某个来源；平台机密正是以环境变量交给进程的。启动时为每个 `Sensitive` 项输出一行“输入项路径 + 来源”，来源是命令行、环境变量名、主配置源、宿主默认文档或声明默认值之一，**不回显值**：操作者要能看出这次运行取了哪个机密、从哪来，而不必让机密本身进入诊断。

**路径段的限制。** 派生变量名用双下划线分隔路径段，因此配置路径的段名不得含连续两个下划线。收集阶段把段名限定为小写字母、数字与短横线，下划线一律不接受，这条限制比“不含 `__`”更严，由 `segmentDefect` 执行：它在声明期就拒绝，不靠运行到那一次取值才暴露。

**大容器与敏感容器优先用配置文件或挂载。** 环境变量对同机进程可见（Linux 上是 `/proc/<pid>/environ`，权限合适时任何进程都能读），也被容器运行时记进 inspect 输出；Kubernetes（[REF-kubernetes](../../references.md)）的 ConfigMap 单份上限为 1 MiB。一份很大的容器、或带凭据的容器，写在配置文件里、由编排系统挂载成文件，或交给平台的机密机制（Kubernetes Secret 挂载、Fly 机密等，[REF-fly-io](../../references.md)）；环境变量适合小块、非敏感、随部署变化的容器。平台机密若只能经环境变量交付，则按上一条输出名字与来源，并在部署侧限制进程与 inspect 的可见范围。

### 格式的选定

`Fetch` 在返回数据的同时给出格式名，格式由该名字精确匹配选定，不做内容嗅探。**格式名同样不区分大小写，登记与匹配都按小写形式**：它出现在定位符的查询参数里由人书写（`?format=YAML`），也出自文件扩展名（`.YAML`），而大小写不是格式的区别。与 scheme 取同一条规矩，也省掉“为什么这两者规矩不同”这个问题。精确匹配说的是不做嗅探、不按优先级竞争，与大小写归一化是两回事。各传输自行决定这个名字从哪来：

- **文件源**按扩展名判定，`.json` 对应 `json`，`.yaml` 与 `.yml` 对应 `yaml`。无法识别的扩展名即失败。
- **远程配置中心**没有扩展名可依，由定位符的查询参数给出，形如 `etcd://10.0.0.1:2379/myapp/config?format=yaml`。未给出即失败。

远程传输自身的连接参数同样只能来自定位符：它在配置读出之前工作，没有配置可读。超时、重试这类非敏感项写进查询参数；**凭据不写进定位符**，定位符会出现在命令行、进程列表与诊断输出中。凭据由该传输实现自行约定的环境变量提供，这是本机制覆盖范围之外的一处，需要由各传输在自己的文档中写明。

扩展名与查询参数都不做猜测。内容嗅探在 JSON 与 YAML 之间尤其不可靠，因为合法的 JSON 同时也是合法的 YAML，嗅错的后果是用另一套语法规则解析同一份数据。

格式名未被任何已 import 的 `Format` 实现认领时，启动失败并指明缺失的 import。

**宿主默认文档的格式名由 `Defaults.Format` 给出，按同一条规则选定。** 它不来自定位符、扩展名或查询参数，因此没有“无法确定格式”这一情形；名字为空或不被任何已 import 的 `Format` 认领即 `ErrUnknownFormat`，文档无法按选定格式解析即 `ErrMalformedConfig`。

**`Unmarshal` 返回 `map[string]any`，非字符串键一律拒绝，嵌套层也不例外。** YAML 允许 `1: a` 这样的键，顶层放不进返回类型，嵌套层则会让 `map[any]any` 漏进类型转换层。由格式实现在解码后整棵树校验键类型，发现非字符串键即返回错误，根包映射为 `ErrMalformedConfig`。文档级形态一并定死：**多文档流拒绝**，交给库只会解出第一篇而静默丢弃其余，写下的设置毫无效果且无人告知；**经别名自引用的锚点拒绝**，它在库里解析得通并在节点树里留下一个环，而键类型校验要走完整棵树，遇环即无限递归；**同一映射里重复出现的键拒绝**，嵌套层同样：映射只放得下其中一个值，JSON 的标准库留下后一个，YAML 解析库在逐个节点遍历时不做这项检查，一个键下写了两节时，第一节里没有被第二节重写的设置全部退回默认值且无人告知；JSON 文档之后还有数据同样拒绝，理由相同；**空文档与顶层 `null` 视作空映射**，不是失败，JSON 的 `null` 同理：没有内容与内容为空是同一件事，配置数据少的只是这一层。

**同一条路径在主配置源里只给出一次。** 路径可以写成一个含点的键，也可以逐段嵌套，或两者混用，每种写法都落到同一个输入项上；同一份配置源里用两种写法各给一次，就是给同一个输入项两个值，读取时只取得到其中一个。根包在校验未知键时一并判定，归 `ErrMalformedConfig` 并点名两种写法；它与未知键同在一遍里判定，不打断其余键的检查。同一节用两种写法、各自给出不同的输入项不在此列。

YAML 的合并键 `<<` 随之一并拒绝：它的标签是 `!!merge` 而非字符串，落在同一条规则里，而这是有意的。合并键会在文件内部再引入一层叠加，而配置数据的层叠语义已经由来源层定义，必填判定也依赖每个叶子记住它来自哪一层；文件内部多出一个不受本机制管辖的合并来源，那条判定就失去依据。

静默转成字符串会让 `1` 与 `"1"` 再也分不开，而配置键本就限定为小写字母、数字与短横线，数字键无论如何都不是一个合法的键。

### 名字的派生与映射

规则如下，实现不得偏离：

- **字段名到路径**：优先 `config` tag，其次 `json` tag，都没有则字段名转小写短横线，`PoolSize` 成为 `pool-size`。tag 写作 `-` 的字段跳过，与 Go 的通行约定一致；不跳过的话 `json:"-"` 会派生出一个名叫 `-` 的键，它还恰好通过字符集校验，同一结构体里两个这样的字段更会撞成路径相同的冲突，让一份正当的第三方结构体直接起不来。
- **匿名字段内联**，不贡献路径段，与 `encoding/json` 的嵌入语义一致；带显式 `config` 或 `json` tag 的匿名字段则按该名字贡献一段。路径规则整体借自 json tag 的约定，嵌入语义一并借来才不会在第三方结构体上给出两套预期，而嵌入在第三方结构体里很常见。配置键因此限定为小写字母、数字与短横线，收集阶段逐段校验，违反即 `ErrInvalidSchema`。`Namespace` 与 `Mount.Path` 按 `.` 切段后适用同一规则，两者都可以是多段；它们同样进入环境变量名的派生，不受同一约束就会从另一头破坏分层。这条限制是“双下划线分层、单下划线属于键名”得以成立的前提：键名里一旦允许下划线，`a.pool_size` 与 `a.pool-size` 就会派生出同一个环境变量名，而两者路径不同，既不被输入项路径相交覆盖，也不被环境变量名重名的两条判据覆盖。
- **环境变量名**：前缀，加下划线，加完整路径各段以双下划线连接，段内短横线转为单下划线，整体大写。路径段本身不含下划线，双下划线因此不会与段内的字符混淆。

```
kv.redis.pool-size   ->   MYAPP_KV__REDIS__POOL_SIZE
```

双下划线用于分层，单下划线属于键名，两者不会混淆。`EnvName` 非空时钉死该名，不再派生，`NO_COLOR` 这类约定俗成的名字由此表达。

**前缀与钉死的名字限于 shell 能导出的变量名**：字母、数字与下划线，不以数字开头；钉死的名字保留原样的大小写，`http_proxy` 这类小写的约定名因此照常可用。派生规则把段内短横线转成下划线，为的就是让派生名落在这个集合里，前缀或钉死名越出它，就把这一点从另一头破坏掉：含等号的名字放不进任何环境，含短横线或空格的名字 shell 导不出来，本该由它给出的值于是一律退回默认值，却没有任何提示。两者都仅凭这一份声明即可判定，归 `ErrInvalidSchema`。

- **命令行长名不派生**，含 `OriginFlag` 的输入项必须给出 `FlagName`。命令行是人机界面，名字应当刻意选取，而由路径派生出的 `--kv-redis-pool-size` 往往不是想要的那个。
- **命令行语法以命令行库的 POSIX 约定为准**（[ADR-config-parsing](../../adr/adr-config-parsing.md)）。短名聚合、`--` 终止符、布尔项省略取值，以及其余每一处行为，一律照该库的语义，本模块不为任何一处另立规则。这里也不逐条复述那份语义：复述出来的是一份会过期的副本，而使用者对命令行的预期本来就来自其他命令行程序，不来自本项目的文档。子命令出自同一条语法。**服务端命令不接受位置参数**：命令携带的信息只有“是哪条命令”和“各输入项取什么值”，`Action` 收到的是上下文与注册表，没有承接位置参数的地方；给出位置参数即报错，由命令行库判定。位置参数只属于客户端命令，由它的 `Args` 承接（见“外部接口契约”）。
- **实现了 `encoding.TextUnmarshaler` 的类型按标量叶子处理，不展开**（类型本身或其指针实现均可）。`time.Time`、`netip.Addr` 这类能从文本解出自己的结构体若照嵌套结构体展开，只会碰到一片未导出字段，结果是该输入项消失，既不报错也不可配，属于静默失效。这与取值层“`TextUnmarshaler` 交由它自己解析”是同一条规则的两端。**判据是能不能从文本解出自己，不是有没有字符串表示**：`url.URL` 有 `String`，却只实现二进制形式的 `UnmarshalBinary`、不实现 `UnmarshalText`，因而照普通结构体逐字段展开成 `scheme`、`host` 这类子键，整个 URL 没有自己的键；URL 输入项因此声明为它的字符串写法，由模块自己解析。
- **不可解码的字段自动跳过**。判据是：该字段无法由任何来源给出，或者展开它得不到可读的默认值。符合判据的字段类型一律跳过，不限于下列这些：未导出字段，函数、通道、接口类型的字段，以及取值为 `nil` 的结构体指针字段，都不进清单，既不出现在配置数据里，也不产生环境变量名或命令行参数。未导出字段、函数、通道与接口类型的字段无法由任何来源给出；`nil` 的结构体指针则没有可读出的默认值，展开它只会产出一片无默认值的键。第三方结构体中的连接钩子由函数一类排除，未设置的 TLS 配置指针由 `nil` 一类排除。要让其中某些项可配，把该指针在承载结构体中设为非 `nil`，它随即按嵌套结构体展开，其字段的当前取值即默认值。
  跳过只针对**结构体**指针，因为跳过的是展开这个动作。`*int`、`*bool` 这类指向标量的 nil 指针照常作为叶子进入清单，默认值就是 `nil`，来源给出值时分配一个。
  展开按类型检测环：某个类型在自己的展开路径上再次出现即 `ErrInvalidSchema`，错误文本点名造成环的字段与类型。检测环而不设深度上限，是因为环是确定的缺陷而深度不是：合法的嵌套深度没有天然上界，任何选定的上限都可能拦住一份正当的声明。同一类型出现在两条不同的分支上不构成环，只有它出现在自己的祖先链上才是。
- **容器类型声明 `OriginFlag`，在收集阶段即 `ErrInvalidSchema`。** 这是单个声明自身的缺陷：映射与结构体列表没有命令行形式，声明了也给不出值。留到取值时才判，只有那条参数恰好被给出才会暴露，多数情况下是静默失效。环境变量不在此列：它取 JSON 并整体替换（见“容器项的环境来源”）。
- **字符串列表取到空串即空列表**，不是一个空元素。层与层之间整体替换：命令行给出的列表替换掉主配置源给出的那份，不与它合并。同一层内同一个参数重复出现则按命令行库的语义累积，`--host a --host b` 得到两个元素：层间替换与层内累积不矛盾：层间替换是覆盖顺序，层内累积是一次给出多个值的写法。
- **字符串列表可以从环境变量与命令行以逗号分隔的形式给出**，整体替换而非追加。映射与结构体列表从环境变量取 JSON，命令行仍只支持标量（见“容器项的环境来源”）。
  字符串列表开这个口子，是因为主配置源缺席时它也需要能被给出，而分隔符表达在配置领域是通行做法；映射与结构体列表没有同样通行的扁平表达，勉强支持只会产出一套只有本项目认得的语法。
  切分只按逗号，元素两端的空白原样保留，要不要去掉由读取该项的模块决定。分隔符不支持转义：元素本身含逗号时，这条扁平表达给不出，只能走主配置源。引入转义等于为一处便利发明一套本项目专有的引号规则，正是开口子时要避免的那件事。

### 帮助输出

帮助由命令行库渲染。本模块不实现渲染，也不因为帮助被请求而产生任何返回值上的特例（[ADR-config-parsing](../../adr/adr-config-parsing.md)）。帮助点名的命令不存在时不算帮助被请求：`help` 后面写了命令树上没有的命令，或服务端命令、分组命令带着 `--help`（`-h`）又在命令位置上写了它没有的子命令，`Execute` 都不输出帮助，返回 `ErrUnknownCommand`（见错误与失败语义）。带 `--help` 的那一种，返回的错误以及写到标准输出、标准错误的内容，都与去掉 `--help` 的同一行命令相同。每条命令各有自己的帮助，其中列出的是命令树为这条命令决定的参与集内的输入项对外提供的参数、经 `WithFlags` 打开的那些静态级模块的参数，以及它的子命令。

本模块在把输入项交给命令行库时决定下列各项，排布、去向与退出状态都由库承担：

**说明与占位符随输入项交出。** `Description` 成为参数的说明，`Placeholder` 成为取值的占位名。

**保留参数 `--config` 的占位符是 `LOCATOR`。** 它不出自任何输入项声明，没有 `Placeholder` 可交，而库在没拿到占位符时印的是它自己那一侧的类型名。帮助输出里其余每一条都是 `--log-level LEVEL` 这样的取值名，唯独本模块自己保留的这一条印成 `--config string`，读者看到的是实现细节而不是该给什么。

**`--config` 只出现在用得到它的命令上。** 一条命令自己要加载配置，或它下面有命令要加载配置，它才接受 `--config`，帮助里才有这一项。下面全是客户端命令的根命令和中间命令没有主配置源可选，不声明这个参数，给出即 `ErrUnknownKey`。`config` 在任何命令树里都是保留名，模块声明不得占用。

**默认值写成使用者能原样敲回去的形式，不是 Go 的打印形式。** `5m` 而不是 `300000000000`，字符串列表按逗号分隔的写法而不是 `[a b]`。判据的目标语法是命令行：读者把这一行里的值抄成该参数的命令行取值，应当恰好得到同一个默认值。配置源另有自己的类型系统，同一串文本在那里未必逐字成立（YAML 里 `42` 是数字，一个读自字符串的字段要写成 `"42"`），一份渲染不可能同时对两种语法都逐字为真。

**敏感项不把默认值交给命令行库。** `Sensitive` 的输入项只交出名字与说明，真实的默认值只进入层叠工具的默认层。库会原样打印它收到的默认值，而一个凭据出现在帮助输出里是泄露，因此这一项不交给它。敏感项必须带说明，正是因为这一栏空着时读者无从知道该给什么。

**没有默认值的输入项同样不交。** 标注 `Required` 而宿主默认文档没有给出取值的项不交默认值：读者要判断的是这条参数不给会不会启动失败，而这类项正是不给就起不来；文档给出了取值的必填项按普通默认值的规则交出，因为不给它照样启动（见“默认值层”）。默认值恰好是类型零值的项也不交，这与命令行库对它自己那几个类型的判断一致。两者都关乎读者而不关乎取值：空字符串按可原样敲回的形式渲染出来是一对引号，库随即把它印成一个该项并不拥有的默认值，读者由此读到的是“不给就是空串”。

**必填项在交出的说明文本里带标记。** 命令行库没有安放这个标记的栏位，而一个文档没有给出取值的必填项也不交默认值，那一栏对它是空的：不标记，一条必填参数与一条默认值为类型零值的可选参数在帮助里读起来毫无分别，而读者要判断的正是这条参数不给会不会连启动都启动不了。库原样打印它收到的说明，标记因此并入交给它的说明文本：

```
--remote-addr HOST:PORT   the address of the greeting service (required)
```

**文档给出取值的必填项不带标记。** 它的取值随文档进入默认值层，不给这条参数照样启动得了，标记说的正是相反的话。两类必填项由宿主默认文档是否点名该项区分，不由声明单独判定。

**标记按帮助所属的那条命令判定。** 输入项所属的模块由这条命令运行级纳入时带标记；这条命令只为声明而静态级纳入它、经 `WithFlags` 把参数放上命令行时不带：那个模块不构造，不给这个值照样启动得了。同一个输入项在整棵命令树上只有一个取值，各条命令展示的是它的一个侧面：兄弟命令各有各的标记，同一路径上浅层只收集、深层才运行的，深层也有自己的那一面；无论参数写在哪条命令、路径上的哪一层，读到的都是同一个值。

命令行库还自行向命令树挂上 `help` 与 `completion` 两条命令。它们不由宿主写出，也不出自任何模块，是委托解析一并接过来的东西：[ADR-config-parsing](../../adr/adr-config-parsing.md) 在后果里记的“帮助输出、shell 补全、子命令的组织由命令行库提供”正是它们。这与本模块不定义任何子命令并不冲突：那一条说的是本模块与宿主的分工，这一句说的是库的贡献。宿主用 `WithoutCompletion` 可以不挂 `completion`，命令行库为补全脚本应答的隐藏命令 `__complete`（别名 `__completeNoDesc`）也一并不挂：这几个词此后与根命令没有声明的任何词一样处理，根命令是服务端命令或分组命令时由命令行库报告为未知的子命令，根命令是客户端命令时是它的位置参数。不调用时照常提供。

客户端命令的帮助与其余命令一致：自己的帮助输出以 `Long` 为正文，`Long` 为空时用 `Short`；`Short` 出现在上级命令的命令列表里；另有带位置参数占位名的用法行，以及它自己的参数。说明、占位符、默认值、敏感项与必填标记照上面各条，必填标记只看 `Required`，客户端命令没有宿主默认文档这一层。

其余命令的说明由宿主用 `Describe` 给出，根命令与中间命令也可以有。`short` 与 `long` 的用法与客户端命令的 `Short`、`Long` 相同；没有调用 `Describe` 的命令，在上级命令的列表里只有名字。

参数的分组不由声明表达。命令行库按命令组织参数，一条命令的参数就是命令树为它决定的参与集内的那些，`migrate` 的帮助里因而不会出现只有 `serve` 才运行级纳入的那些模块的参数，**而那些模块的迁移照样施加**，参数与声明的生效范围是两件事（见 [db](design-db.md)）。

### 取值与校验

各来源的值按类型转换到目标字段，转换失败即 `ErrTypeMismatch`。转换本身交给 mapstructure，下列各条是本模块施加在它之上的约束，实现不得偏离：每一条都是库的默认行为给不出的：

- **实现了 `encoding.TextUnmarshaler` 的类型交由它自己解析**，`time.Time` 因此按它自己的约定处理，无需本机制另立规则。
- **`time.Duration` 只接受 `time.ParseDuration` 可解的字符串**，`"5m"` 可以，裸数字 `300` 判 `ErrTypeMismatch`。`Duration` 的底层是 `int64` 纳秒，接受裸数字就等于让 `300` 在人眼里是五分钟、在机器上是三百纳秒，而它并不实现 `TextUnmarshaler`，这条规则只能由本机制给出。**这条规则按类型本身判定**：以它为底层定义的新类型（`type Timeout time.Duration`）在反射里只剩底层的 `int64`，与任何一个整数新类型无从区分，因而按整数项处理，裸数字即纳秒，`"5m"` 判 `ErrTypeMismatch`。要让自己的类型按时长解析，给它实现 `encoding.TextUnmarshaler`，它随即成为标量叶子、由它自己解析；或者直接把输入项声明为 `time.Duration`。
- **数值写入整数字段要求无损**。JSON 格式把写成整数的数按整数交出，一位不丢，与 YAML 解出的类型一致：按 `float64` 交出的话，2^53 以上的整数在任何字段见到它之前就已被舍入；写成小数或带指数的数按 `float64` 交出，写进整数字段是正常用法，`1e3` 即 1000。带小数部分或超出目标宽度的值判 `ErrTypeMismatch`，不做截断。**宽度按目标类型判定，与平台无关**：浮点数超出整数类型的范围时，Go 的转换结果由实现决定，先转换再比较会在截到边界的平台上把越界一位的值当作边界值放过，因此范围在转换之前按浮点数本身判定。
- **数值写入浮点字段同样不做舍入**。整数要求目标类型能精确表示它：`16777217` 写进 `float32`、`2^53+1` 写进 `float64`，存下的都会是它的邻居，判 `ErrTypeMismatch`。浮点数写进 `float32` 要求按 `float32` 最短的十进制写法读回仍是来源给的那个数：`0.1` 可以，`16777217.0` 读回是 `16777216`、`1e-50` 读回是零，都判 `ErrTypeMismatch`；写进 `float64` 的浮点数原样保存，它就是来源交出的那个值。NaN 与无穷照原样写入。**`float32` 的范围止于最近的 `float32` 变成无穷之处**，而不是最大有限值本身：最大有限值的最短写法 `3.4028235e+38` 比它略大，最近的 `float32` 仍是它，按读回的规则照收；默认值取最大有限值的字段，帮助输出写的正是这段文本，照抄回命令行得到的仍是默认值。最近的 `float32` 为无穷的有限数判 `ErrTypeMismatch`，在转换之前判定：浮点数超出目标类型的范围时，Go 的转换结果由实现决定。环境变量与命令行只给文本，文本按写法归类：能解成整数的按整数处理，其余按 `float64` 处理，与主配置源解出的类型一致，同一个值从哪一层来都得到同一个裁决。

**容器叶子内部的键按同一条字段名规则映射**：`config` tag 优先，其次 `json` tag，否则字段名转小写短横线。结构体列表整体替换，但把它解成目标类型仍然需要一条键到字段的规则，两处用同一条，配置文件里的写法才不分内外。

**规则给出的那个名字是承诺，解码工具多认的拼写不是。** 一个带 `json:"maxConns"` 的字段，规则给出的名字是 `maxConns`；解码工具为了查表也会认 `max-conns` 这类等价拼写，源那样写目前同样取得到值。那是工具的实现细节，不在本模块的承诺之内：声明方不该依赖它，读配置的人也不该从它反推规则。两种拼写同时出现在一节里则是确定的缺陷，本模块拒绝并点名两个键：两者都指向同一字段，放行就意味着其中一个值静默消失，而这一节别处不会再有人报它。

**容器叶子内部的键按主配置源的原文交付，不被改写。** 那些键是使用者自己的数据（标签、任意的键值对），不在清单里，也不属于本模块的命名空间；把它们规范化等于改写配置，而不是校正一个本模块拥有的名字。层叠工具会折叠它收到的键，因此容器叶子的值取自主配置源解析出来的原树，而不是取自它。主配置源没有给出该容器时，宿主默认文档给出的容器按同一条规则从它自己的原树交付；两者都没有给出时，原型中的容器是最后一层。

**容器内部的键分两类。** 映射的键是使用者自己的数据（标签、任意的键值对），不在清单里，也不属于本模块的命名空间，因此不参与未知键校验，按原文交付。结构体（含结构体列表的元素）的成员名则是本模块的命名空间：它们按上一条字段名规则映射，匹配不到任何成员的键是错误，主配置源、宿主默认文档与环境变量三处一律如此。容器内部的成员不在清单里，没有任何第二道未知键校验能看见它们，放行只会留下一个取零值的字段。**对主配置源与宿主默认文档，这是不兼容变更**：此前这些成员被静默丢弃，现在启动失败，错误点名输入项与成员；写错成员的配置需要改正后才能启动。同一个事实不能一边用来决定覆盖粒度、一边用来判未知键：整体替换说的是值不被逐键合并，不是说值里的成员名不被校验。

**主配置源、宿主默认文档或命令行给出了它不接受的键，即启动失败**：清单中没有这个键，或清单中有而该输入项未声明这一来源，两者都是同一件事：这个来源不该给出这个键。清单中有而未声明该来源的键若放行，等于静默吞掉用户写进配置文件的值，而来源矩阵专门列了三行不进主配置源的情形，正是这类键。错误文本要区分是哪一种。

**两个来源的判定范围相反。** 主配置源按**完整清单**判定：一份配置源由各条命令共用，按参与集判定会让它在任何一条命令下都含有未知键。命令行按**命令树决定的参与集**判定：这一层压根没有注册那个参数，给出它就是这条命令不接受的东西。宿主默认文档与主配置源同一范围，按完整清单判定：它同样由各条命令共用。

**主配置源与宿主默认文档一次报出全部键级问题。** 校验按遍历序走完整份文档：每一节内按键名排序，深度优先。清单之外的键、声明了却不从主配置源接受的键、清单里是配置节却给了标量的键，以及同一路径的两种写法，都各记一个问题，并继续检查其余的键。值不是映射的键没有下一层，清单之外的键的下一层无从判定，这两类不再下钻。只有一个问题时返回那个 `*KeyError` 本身，不包 `errors.Join`，类型、文本与 `errors.As` 的结果同只报第一个问题时一致；有两个及以上问题时返回 `errors.Join`，成员按遍历序排列，各是一条只含一个 `*KeyError` 的错误链。`errors.Is` 对每种哨兵都成立，`errors.As` 取到第一个成员，`Unwrap() []error` 取全部。文档里的值错误仍在校验通过之后由 `Decode` 判定，不在这一遍里汇总。命令行的未知参数仍停在第一个处，本条不涉及命令行。

**环境变量层例外：前缀之下的变量不参与未知键判定，放行并在启动诊断中列出。** 主配置源与命令行由宿主逐字写定，出现陌生键只可能是写错；环境变量所在的进程环境却不归宿主独有，编排系统会按服务名注入形如 `<前缀>_PORT`、`<前缀>_SERVICE_HOST` 的变量，把它们判为启动失败，等于让一个与配置无关的部署动作掐死进程。放行而列出，既不夺走察觉的途径，也不把无从控制的环境变成启动条件。**诊断按变量名所指分两种：** 变量名由某个已声明的路径派生、而该项的来源不含环境变量时，点名该变量与该路径，并写出该项接受的来源，例如只接受主配置源；变量名不对应任何已声明路径时报“未被认领、已忽略”。两种情形都不取值、都不中止启动。前缀下变量的枚举与比对由本模块做，用的是取值所用的同一份环境快照，诊断与取值因而不会各读各的环境。客户端命令声明的环境变量名同样算作被认领：即便这条命令不运行任何模块，它们也不出现在“未被认领、已忽略”的诊断里。

标注 `Required` 的输入项，在主配置源、环境变量、命令行与宿主默认文档都没有给出它时，`Decode` 返回 `ErrMissingRequired`。**默认值层的两段在必填判定上待遇不同。** 承载结构体中字段的取值不算给出：字段总有取值，若把它也算作一个来源，必填与取到零值就无从区分，判定失去依据。宿主默认文档算给出：宿主在文档里点名一个取值，与在配置文件里写出它是同一个动作，都是宿主明确声明了这项取值；文档把某个键写成空值等同于没有给出，那样的键不满足必填。**必填的校验发生在 `Decode`，不是先于装配扫描一遍。** 必填项属于各模块自己的声明，缺项与否则由它读自己那份配置时判定；扫描一遍完整清单则会连本次命令没有纳入的模块一并判失败，而它们的必填项与这条命令无关。**命令树决定的参与集之外的模块不在此列，静态级纳入的与只因预置而参与的都一样**：读取接口只判这次运行级纳入的模块的必填项。这是读取接口落实的一条规则，不是“它不构造、没有谁会去解它”的推论：命令的动作可以解任何一条路径，只做报告的命令正是这样读配置的，而那些模块的必填项与这条命令无关。

模块在 `Prepare` 中 `Decode` 自己那份配置，`ErrMissingRequired` 是它判断自己能否启动的输入之一：把缺项当作不可缺省的配置时，它报故障、启动终止，错误文本点名缺的是哪一项；把它当作可以缺席的配置时，它表态关闭并给出原因。判定归模块，不由加载器统一裁决（[ADR-module-enablement](../../adr/adr-module-enablement.md)）。必填因而是模块判断自己能否运行的依据，而不是一道先于判断的全局关卡。

未声明 `Prepare` 回调的模块等同于表态 `StateAuto`，它在 `New` 中才首次 `Decode`；缺项在那里是启动失败，只是暴露得晚一步，已构造的实例要随之回滚。要按配置缺席自行关闭的模块必须声明 `Prepare`，`New` 没有返回表态的位置。

**声明了 `Constraints` 的输入项，`Decode` 在它取到值之后按声明次序检查约束**（[ADR-config-value-constraints](../../adr/adr-config-value-constraints.md)）。约束只有四种，由构造函数给出，集合是封闭的：`Range(min, max)` 要求数值落在闭区间内，界可以取正负无穷，只限一侧时另一侧写无穷，NaN 不落在任何区间内；`OneOf(values...)` 要求字符串逐字等于其中之一，区分大小写；`Positive()` 要求数值大于零；`NonEmpty()` 要求字符串、字符串列表或容器不为空，只含空白的字符串不算空。检查的是写进字段之后的值，与它来自哪一层无关，原型给出的默认值同样要满足。**只有两种情形不检查**：没有任何一层给出取值而原型视为未设（空指针），以及缺了必填项，后者报 `ErrMissingRequired`。一个叶子声明了几条约束时，报它第一条不满足的约束；一个叶子至多报一个失败。

**约束与必填同一判定范围。** 读取接口只对这次运行级纳入的模块判约束；参与集之外的模块，取值照常解出而不判约束，理由与必填相同（见上文）。客户端命令的每个叶子都判约束。

**约束适用与否在收集时判定。** `Range` 与 `Positive` 只适用于整数、无符号整数与浮点数叶子，`time.Duration` 在其内，按纳秒比较，要求文本里的界写成时长；`OneOf` 只适用于字符串叶子；`NonEmpty` 只适用于字符串、字符串列表与容器叶子；指针叶子按它指向的类型判定。不适用于叶子类型的约束、`nil` 约束、下界大于上界或界为 NaN 的 `Range`、整数与无符号整数叶子上界不是整数的 `Range`、不带取值的 `OneOf`，都是单个声明自身的缺陷，归 `ErrInvalidSchema`，错误点名模块、输入项与那条约束。数值比较不舍入叶子的值：大于 2^53 的整数与界比较时照样精确；`float32` 叶子按 `float32` 的精度与界比较，界超出 `float32` 的表示范围时按 `float64` 比较。

**`Decode` 检查全部叶子之后才返回。** 一个叶子失败不打断其余叶子的解码：`Decode` 把各叶子的失败（类型不符、缺必填、违反约束）按承载结构体的字段次序用 `errors.Join` 合成一个错误返回，没有失败时返回 `nil`。只有一个失败时同样返回 `errors.Join` 的结果，错误文本与那一个失败相同。调用方用 `errors.Is` 判类别，用 `errors.As` 取出 `*KeyError`，或经 `Unwrap() []error` 逐项遍历。`Decode` 失败时，载体里解码成功的叶子保留解码后的值，失败的叶子逐个报出，失败叶子的取值不作约定。汇总止于一次 `Decode`：同一模块的几次 `Decode` 怎么报由模块自己决定，模块之间不汇总，`core` 在第一个返回错误的模块处终止启动。`target` 非法时的 panic 不在汇总之内，照旧当场发生。**按 `ErrMissingRequired` 表态关闭的模块要单独解那个必填项。** 合成的错误里只要有一项缺必填，`errors.Is` 就成立，同一次 `Decode` 里其余叶子的失败会随之落进“缺席”的分支；只含那一个必填项的结构体解出来的错误才只说缺没缺。

**违反约束的失败是一个 `*KeyError`，`errors.Is` 判为 `ErrConstraintViolated`。** 它带出错叶子的路径、取值所在的层、它没有满足的那条约束的要求文本，以及按帮助输出写默认值的方式写出的取值；`Sensitive` 的输入项不带取值，标为已隐去。

**`target` 非法时 panic，不返回错误**：传入非指针、传入 `nil`，或传入的结构体自身成环，都是调用点的编程错误，与数据无关，首次执行即确定暴露，宿主也无从处理：与取用时传入非法功能标识同一判法（[core](design-core.md)）。这类 panic 发生在阶段回调或动作里时，由驱动接住并照常回滚，驱动返回包裹 `core.ErrCallbackPanicked` 的错误（见 [core](design-core.md)）；它仍是编程错误，修法是改代码而不是处理错误。

**`target` 的默认值经配置数据的基底层传递，`Decode` 不回查 `Mount` 原型。** 收集阶段已把各 `Mount` 中字段的当前取值铺成配置数据的最低一层，宿主默认文档在它之上替换其中它给出的叶子；`Decode` 因而只从配置数据取值，调用方传一个零值结构体即可拿到默认值，示例中的 `var opts options` 正是这样得到 `5 * time.Minute` 的。

**`Decode` 的路径在配置数据中不存在时不报错**，`target` 保持调用方传入的内容。已声明的路径必然存在，默认值层已经把它们建立起来；路径不存在只发生在调用方解一条自己没有声明过的路径上。缺的是必填项这件事由 `Required` 单独表达，不靠路径存在与否推断。

每个挂载点各 `Decode` 一次是模块的义务：从不 `Decode` 的挂载点，其下的必填项永远不会被校验。

`Sensitive` 的输入项在帮助输出中不回显其默认值。**它的值转换失败或违反约束时，错误文本不复述那个值**，只点名该输入项与它要的类型或约束：这类错误随启动失败打印到标准错误，同样是诊断，而转换工具自己的错误文本会原样引用它收到的值。经环境变量、主配置源与命令行给出的值一律如此，客户端命令的参数与位置参数也一样。错误所带的 `KeyError` 同样不带那个值：`Redacted` 为真，`Value` 为空。

**`Sensitive` 的作用范围是封闭的，只含错误文本与 `KeyError` 的取值字段、帮助输出的默认值与“必须带说明”的校验，不及日志。** 本模块不向 [log](design-log.md) 登记任何脱敏规则，一个配置值是否进入日志记录，`Sensitive` 不改变。持有秘密配置值的模块要让值在日志里被遮蔽，自己把值本身登记为日志的值形态规则（`Redaction().AddPattern`），并断言错误路径写出的记录里没有这个值。

## 错误与失败语义

| 哨兵错误 | 触发条件 |
|---|---|
| `ErrMalformedLocator` | 配置定位符不合法：不是合法的 URI，或该 scheme 的 `Source` 不接受这一形态（例如文件源收到 `file://host/path`） |
| `ErrUnknownScheme` | 定位符的 scheme 没有匹配的 `Source` |
| `ErrUndeterminedFormat` | 无法确定数据的格式：文件扩展名不可识别，或远程定位符未给出 `format` 参数 |
| `ErrUnknownFormat` | 格式已确定，但没有匹配的 `Format` |
| `ErrSourceUnavailable` | `Fetch` 失败：文件不存在、远程不可达、权限不足 |
| `ErrMalformedConfig` | 数据无法按选定格式解析，或解析得通而同一个键、同一条路径给出了两次（见格式的选定） |
| `ErrConfigConflict` | 两份声明在同一个全局命名空间上撞车：路径、命令行名、环境变量名、传输 scheme、格式名、宿主身份、默认文档，判据与示例见输入项清单一节的冲突表；客户端命令的环境变量名与完整清单里的环境变量名或 `<前缀>_CONFIG` 相同 |
| `ErrInvalidSchema` | 单个声明自身的缺陷：不涉及第二方，仅凭这一份声明即可判定不可用（判据与示例见输入项清单一节末尾）；客户端命令的 `ClientSpec` 违反“外部接口契约”里客户端命令的各条声明规则，包括 `Origins` 未给出或超出 `OriginFlag` 与 `OriginEnv`、含环境来源的项缺 `EnvName`、叶子既在 `Items` 中声明来源又被一个 `Arg` 承接或两者都没有、`Arg` 的次序或可变性不合规、非可变的位置参数接到容器叶子、`Arg.Path` 重复或无对应叶子、`Arg.Name` 为空、命令行长名或短名在这条命令上重复或与 `--help`、`-h` 相同 |
| `ErrMalformedCommandLine` | 命令行库报告的语法错误，例如某个参数缺少取值，或客户端命令收到多于它声明的位置参数。具体形态由该库的语法决定，本模块只做归类，不在此枚举 |
| `ErrUnknownCommand` | 命令行写了命令树上没有的命令：服务端命令或分组命令的命令位置上出现它没有的子命令，由命令行库发现，库的原文带着命令路径留在错误链上；`help` 点名的命令不存在；服务端命令或分组命令带着 `--help` 或 `-h` 又写了它没有的子命令。`WithoutCompletion` 去掉的 `completion` 与其余没有的命令同样处理。客户端命令没有子命令，多出的位置参数仍归 `ErrMalformedCommandLine` |
| `ErrUnknownKey` | 主配置源、宿主默认文档或命令行给出了它不接受的键：清单中没有，或清单中有而未声明这一来源。主配置源与宿主默认文档按完整清单判定，命令行按命令树决定的参与集判定，环境变量层不触发（见取值与校验） |
| `ErrTypeMismatch` | 来源给出的值无法转换为目标字段的类型 |
| `ErrMissingRequired` | 标注 `Required` 的输入项在主配置源、环境变量、命令行与宿主默认文档中都没有值；文档写成空值的键不算给出。客户端命令的必填项在命令行、位置参数与环境变量中都没有值 |
| `ErrConstraintViolated` | 叶子取到的值不满足它声明的值约束：数值不在 `Range` 的区间内或不大于零，字符串不是 `OneOf` 列出的取值，字符串或容器为空。服务端命令只判运行级纳入的模块，客户端命令的叶子一律判定（见取值与校验） |

**关乎某一个键的失败另以 `*KeyError` 交出结构化字段。** 本模块产生的 `ErrUnknownKey`、`ErrTypeMismatch`、`ErrMissingRequired`、`ErrConstraintViolated`，以及同一条路径给出两次的 `ErrMalformedConfig`，都以 `*KeyError` 返回，主配置源、宿主默认文档、环境变量、命令行、读取接口的 `Decode` 与客户端命令的 `Invocation.Decode` 一律如此。宿主用 `errors.As` 取出字段，不从错误文本里截取键名（[ADR-config-key-error](../../adr/adr-config-key-error.md)）：

```go
type KeyError struct {
    Path     string     // 出错的路径；失败不指向任何输入项时为空
    Layer    Layer      // 给出这个键或这个值的层；没有哪一层可言时为 0
    Expected string     // ErrTypeMismatch 与 ErrMissingRequired 上是目标字段的类型名，ErrConstraintViolated 上是未满足的那条约束的要求文本，其余为空
    Value    string     // 来源给出的值，只在 ErrTypeMismatch 与 ErrConstraintViolated 上给出
    Redacted bool       // 输入项是 Sensitive；为真时 Value 为空
    Spelled  [][]string // 同一条路径给出两次时的两种写法，每种是一串键，按读到的先后
    Err      error      // 失败本身：以 %w 包着哨兵与底层原因
}

func (e *KeyError) Error() string // 即 Err 的文本
func (e *KeyError) Unwrap() error // 即 Err
```

**字段的取值。** `Path` 是读取接口所用的完整路径，客户端命令的叶子相对承载结构体，与 `Items` 的键、`Arg.Path` 同一基准；命令行上一个没有任何输入项声明的参数，以及下面全是客户端命令的命令收到的 `--config`，都不指向输入项，`Path` 为空，参数的写法只在文本里。`Layer` 取 `Layer` 的枚举值：主配置源是 `LayerPrimary`，宿主默认文档是 `LayerDefault`，环境变量是 `LayerEnvironment`，命令行与客户端命令的位置参数是 `LayerCommandLine`；`Decode` 中转换失败的值取它生效的那一层，与 `EffectiveLayer` 出自同一处逐层询问，客户端命令则出自 `Invocation.Decode` 取值所用的同一处逐来源询问；`ErrMissingRequired` 没有哪一层给出它，为 0。`Value` 是来源给出的原样：环境变量、命令行与位置参数给的文本照录，主配置源与宿主默认文档给的标量写成文本，容器值不录。

**文本与判别都不因它改变。** `Err` 就是本模块不带 `KeyError` 时会返回的那个错误，`Error()` 与 `Unwrap()` 都交给它：错误文本是 `Err` 的文本，`errors.Is` 判别哨兵、`errors.As` 取底层原因，都照常成立。本模块在一条错误链上只放一个 `*KeyError`；`Decode` 用 `errors.Join` 合成的结果里，每个成员各是这样一条链；主配置源与宿主默认文档的校验出现两个及以上键级问题时，同样是 `errors.Join` 的结果，成员各是这样一条链。不关乎某一个键的失败不带它：配置源或宿主默认文档整份解析不了、命令行的语法错误、`ErrUnknownCommand` 都是。别的模块自己以 `%w` 包着本模块哨兵造出的错误也不带它。

全部错误都发生在启动期并中止启动流程。客户端命令的动作返回的错误不在此列：`Execute` 原样返回它，不归类。前置步骤返回的错误同样不在此列：`Execute` 点名声明它的命令，以 `%w` 包住它返回，不归类。帮助的请求不在此列：它由命令行库处理后正常返回，不经由任何哨兵；点名了不存在的命令的帮助请求不算帮助的请求，归 `ErrUnknownCommand`（见帮助输出）。配置加载不重试：`Fetch` 的重试策略由各 `Source` 实现自行定义，远程配置中心的瞬时不可达属于该实现的职责范围。

`NewApp` 在注册表里没有 `config` 模块时 panic，不返回错误：缺登记是调用点的编程错误，与数据无关，首次执行即确定暴露，判法与 `target` 非法时的 panic 同一条（见取值与校验）。`Execute` 内的 `Supply` 另在以下情形 panic，规则见 [core](design-core.md)，下列是经 `Execute` 走得到的全部：注册表已经被驱动过，例如此前对它调用过 `Run` 或 `Drive`，或另一个 `App` 已在它上面执行过；`config` 模块已被预置过；读取接口不满足以 `config` 这个名字登记的模块声明的功能：`NewApp` 只按名字查登记，以这个名字登记的若不是 `config.Module()`，就可能如此。以这个名字登记的模块不声明 `Provides` 时，指名的预置照常成功，读取接口却不在任何功能的匹配域里，按功能取用取不到它。这些 panic 都发生在命令行解析与主配置源读取之后、本次 `Execute` 发起驱动之前：满足与否凭读取接口这个实例判定，而它到加载完成才存在；注册表是否已被驱动过也到这一步才查，此前 `Execute` 只读注册表的登记与资源。

## 扩展点

- **`Source`**：新增一种传输，例如远程配置中心。实现位于 `config/source/` 下的子包，以资源声明交付。
- **`Format`**：新增一种格式，例如 TOML。实现位于 `config/format/` 下的子包，以资源声明交付。

扩展点都不要求修改根包。新增实现对既有配置的解析结果没有影响：传输由 scheme 选定，格式由格式名选定，都是精确匹配而非优先级竞争。

第三方结构体可以直接挂载而不必镜像一份，代价是配置界面的结构由上游决定：上游改字段名、增删字段，配置数据的结构随之变化，而这不体现在本模块的代码里。面向使用者的稳定配置界面应当镜像，内部细节或本就预期与上游同步演进的部分直接挂载。

## 实现状态

| 功能 | 状态 | 代码 |
|---|---|---|
| 输入项声明与收集 | 已实现 | `pkg/config/schema.go`、`pkg/config/manifest.go` |
| 冲突判据 | 已实现 | `pkg/config/conflict.go` |
| 命令树与参与集 | 已实现 | `pkg/config/app.go`、`pkg/config/command.go`、`pkg/config/tree.go` |
| 前置步骤 | 已实现 | `pkg/config/command.go` `Prelude`、`Before`，`pkg/config/app.go` `(*App).run`，`pkg/config/tree.go` 对挂了前置步骤而子树里没有服务端命令的节点的检查 |
| 客户端命令 | 已实现 | `pkg/config/command.go`、`pkg/config/clientcmd.go`、`pkg/config/tree.go`、`pkg/config/app.go` |
| 纳入分级与两个修饰 | 已实现 | `pkg/config/command.go` `IncludeDeclarations`、`IncludeAllDeclarations`，`pkg/config/tree.go` `setsOf` |
| 读取接口交付 | 已实现 | `pkg/config/module.go` `ModuleName`、`Module`、`init`，`pkg/config/load.go` `Load`、`LoadWith`、`LoadOptions`，`pkg/config/app.go` `NewApp`、`(*App).run` |
| 配置定位符 | 已实现 | `pkg/config/locator.go` |
| 命令行与命令树 | 已实现 | `pkg/config/flagbind.go`、`pkg/config/flagvalue.go`、`pkg/config/tree.go` |
| 环境变量层 | 已实现 | `pkg/config/envbind.go`、`pkg/config/envcontainer.go` |
| 帮助输出 | 已实现 | 渲染由命令行库承担；`pkg/config/defaultvalue.go` 承载默认值的可回写渲染、敏感项遮蔽与必填标记；各命令各自的参数侧面由 `pkg/config/flagbind.go` `faceOf` 与 `pkg/config/tree.go` `added` 承载 |
| 传输扩展点 | 已实现 | `pkg/config/contract.go` |
| 格式扩展点 | 已实现 | `pkg/config/contract.go` |
| 文件传输实现 | 已实现 | `pkg/config/source/file` |
| JSON 格式实现 | 已实现 | `pkg/config/format/json` |
| YAML 格式实现 | 已实现 | `pkg/config/format/yaml` |
| 层叠与配置数据的产出 | 已实现 | `pkg/config/loader.go`；值来自哪一层（`pkg/config/provenance.go` `EffectiveLayer`、`(*loader).provenanceOf`）与 `Sensitive` 项的来源行（`pkg/config/provenance.go` `ReportSensitive`）由本包自行维持，主配置源的未知键校验在 `pkg/config/data.go` |
| 宿主默认文档 | 已实现 | `pkg/config/defaults.go` `Defaults`、`collectDefaults`、`applyDefaults`；`pkg/config/data.go` `validateDocument`；`pkg/config/decode.go` `(*reader).leaf` |
| 取值与类型转换 | 已实现 | `pkg/config/hooks.go` `decodeInto`、`decodeIntoStrict`、`durationHook`、`exactNumberHook`、`fitFloat`、`textScalarHook` |
| 按路径取值 | 已实现 | `pkg/config/decode.go` |
| 值约束 | 已实现 | `pkg/config/constraint.go`；收集时的适用判定在 `pkg/config/manifest.go` `(*expander).leaf`，取值后的检查在 `pkg/config/decode.go` `(*reader).leaf` 与 `pkg/config/clientcmd.go` `(*clientResolver).leaf` |
| 哨兵错误与 `KeyError` | 已实现 | `pkg/config/errors.go`；未知命令的归类在 `pkg/config/tree.go` 与 `pkg/config/app.go` |
