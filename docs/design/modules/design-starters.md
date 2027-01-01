# starters

本模块是仓库里那份可拷贝的产品骨架：它把 `pkg/` 交付的[模块](../../glossary.md)、一套前端应用与一组部署约定装成一个能跑起来的程序。它拥有这份装配本身：命令树、平台基线、部署栈、默认文档与端到端装配，不交付任何可被依赖的接口，也不承载模块机制。读职责清单前应持有的一句话心智模型是：它是一份空态起步的成品外壳，业务域由拷走它的人填进去。

第一遍的次序是职责、外部接口契约、依赖、UML 图、核心数据结构与核心算法与流程：职责与外部接口契约给出骨架的目录、命令树、平台基线与端点集合，依赖说明它与 `pkg/` 前端包的关系，UML 图给出构建产物与部署拓扑以及前端的路径判定，核心数据结构与核心算法与流程给出命令树、页面声明、启动与前端组合次序，核心算法与流程的走查先跟一次账户删除后的租户收尾的持久状态。错误与失败语义与扩展点属查阅用；实现状态放在最后，用代码锚点核对声称已实现的部分。竞态与边界情形（代为操作期间的壳、身份变更窗口、账户删除后的租户收尾）是最后的自检项，与错误与失败语义一并核对。

## 职责

`starters/demo` 是本仓库里一份可运行的示范程序，供拷走后当一个新产品的起点。它把“一个 speed 产品长什么样”写成可读、可编译、可部署的一整套：一个 Go 程序、一套前端应用、一组部署栈、一套构建与打包的约定。**`demo` 说的是它是什么，即一份示范**：它不演示某个功能，它本身就是产品骨架；使用者拷走 `starters/demo` 的一份副本、按自己的业务域改名，在其上长出业务。

它在仓库顶层与 `pkg/`、`tools/` 并列。库本身（`pkg/`）交付模块与扩展点，示范交付一个把它们装起来的程序。这是 [ADR-core-scope](../../adr/adr-core-scope.md) 失效条件段所指的那部分：该记录写明“组成什么样的应用”没有模板，把这块留给脚手架而不是 `core`。示范兑现那句话（[ADR-starters-skeleton](../../adr/adr-starters-skeleton.md)）。

### 非职责

- **不评估模块。** 示范为承载业务而建，它的业务切片是使用者的，不是一份覆盖全部模块的验收清单。它装在 `pkg/` 之上、用命令树纳入模块，验收是使用者自己的业务。
- **不是第二个 `pkg/`。** 示范不交付任何可被依赖的接口，不被任何模块 import，也不登记自己的模块边界；方向是它 import `pkg/`，`pkg/` 不认识它。
- **不承载模块机制。** 模块描述符、注册、查询、生命周期驱动与零依赖公共基础设施归 [core](design-core.md)；示范不改这些契约，只调用它们。
- **不内建业务域。** 示范的业务目录是空位，装使用者自己的业务模块；示范自身不带一个具体的业务域。
- **页面为空是设计使然，不是未完成。** 示范的基线不种任何业务数据，所以它在浏览器里以空态呈现：管理后台概览只有租户的统计（那几项读的是平台自己的名册）；通知的收件箱没有可展示的消息（基线不派发周期通知，只有所有权转移会写进收件箱；端到端装配打开通知夹具的开关，夹具按周期派发 `demo.notice`，见“端到端装配”）。偏好矩阵不在此列：它列出可用模块声明的每个通知类型，见“通知接口的授权是宿主侧的”。看到一个页面是空的，读到的不是“这条没做完”，而是“这份基线不带业务域，数据由产品与它的用户产生”。空态与特性缺席是两回事：一个页面因装配而不存在时，它的[特性](../../glossary.md)缺席，前端不以空态呈现它，而按不存在的路径处理（见“平台基线”与“前端的组合次序”）。

## 外部接口契约

这是宿主写下来、由命令行、部署脚本与前端构建读取的那一部分。

### 目录结构

```
starters/demo/
  server/           # Go 程序，独立 module：github.com/vislake/speed/starters/demo/server
    go.mod          # 取 pkg 模块；pkg 尚无发布版本时带一条指向兄弟检出的 replace
    main.go         # 命令树与 run()，只剩业务决定
    host.go         # envPrefix、HostIdentity、端点常量
    defaults.go      # 平台默认文档，以 Go 写成的 JSON，编进二进制
    defaults_seed.go # 默认文档的种子片段
    capabilities.go  # 能力名册：全部能力编入每次构建
    signingkey.go   # 签名密钥的路径与首次运行生成
    modules/        # 业务模块的空位
    testdata/       # 配置样例与夹具
    e2e/            # 端到端走查的辅助命令（SAML 签名、因素种子），示范程序不引用
    dist/           # 前端构建产物，被 go:embed 嵌进二进制
    var/            # 运行时产物：对象存储的本地根目录与生成的签名密钥
    .air.toml       # 本地开发回路：air 的构建与重启配置
  web/              # 前端应用的源码与构建，产物写进 server/dist
  Makefile          # 产品自己的构建入口，拷走后的树用它
  compose.yaml      # 部署栈外部后端的本地编排
  Dockerfile        # 容器镜像：先建前端产物，再建嵌入它的 Go 程序；构建上下文是仓库根
  fly.toml          # Fly.io 部署：单机、卷与检查
  deploy/           # 容器入口与它在启动时渲染的部署配置模板
  .gitignore        # 把运行时产物与构建输出挡在树外
  AGENTS.md         # 示范自己的契约
```

`AGENTS.md` 是示范自己的契约，随示范一起被拷走；`go.mod` 的 module 路径是 `github.com/vislake/speed/starters/demo/server`，使用者拷走后按自己的域改名。

**Go 程序与前端源码各占一棵树，构建产物落在 Go 那一棵里。** `go:embed` 只嵌得到内嵌包自己目录树下的文件，模式里不许出现 `..`，所以二进制要嵌的那份产物只能住在 Go 程序所在目录之内：前端源码在 `web/`，构建产物写进 `server/dist/`。

**裸运行不需要配置文件。** 平台默认文档由 `server/defaults.go` 以 Go 写成、编码为 JSON 后随二进制分发，落在默认值层；`demo sqlite serve` 不带 `--config`、也不设 `DEMO_CONFIG` 时，监听地址、端点表、库定位符、种子与签名密钥路径都由它给出，必填项因此已经满足。`--config` 或 `DEMO_CONFIG` 指向的配置文件只写部署差异，叠加在默认文档之上；环境变量与命令行再覆盖个别叶子。

**产品自己的构建入口是示范自带的 `Makefile`。** 仓库的门禁入口是根 `Makefile`，它经 `go.work` 覆盖示范这个模块；拷出去的树上面什么都没有，它的构建、测试与静态检查命令因此写在示范自己的这一份里。`make help` 列出它跑什么，`make check` 全跑一遍，先前端后 Go：Go 构建内嵌产物，这个顺序是硬约束。**它是产品的入口，不是本仓库的入口**：仓库内跑的是根 `Makefile` 的 `make check`，前端检查环节在 `make web-check` 里。两个检查环节的输入由拷贝方提供、仓库不跑：`web-install` 把前端依赖装在包所在处（仓库内该包是 `web/` 工作区的成员，安装走工作区那份唯一的锁文件），`lint` 读模块目录向上最近的 `.golangci.yml`（仓库把它放在根）。

**仓库根的 `make dev` 是本地开发回路。** 前台是 air（[REF-air](../../references.md)），构建默认二进制并在每次重建后先 `sqlite seed` 再 `sqlite serve`（`server/.air.toml`），启动命令不带 `--config`；后台是 vite（[REF-vite](../../references.md)）的开发服务器，把 API 命名空间代理到后端监听。编译默认值把后端监听与 ops 探针一起放在 `127.0.0.1:8081`、把开发服务器放在 `8080`；`DEMO_HTTP__LISTENERS` 换后端地址，`DEMO_WEB_PORT` 换前端端口，`DEMO_WEB_BACKEND_PROXY` 换代理目标，并发跑多个检出时三者在各自的 `.env` 里一并改。`DEMO_WEB_PORT` 的取值必须是合法端口，否则 vite 在加载配置时报错退出；`strictPort` 打开，端口被占用时启动失败而不静默换端口。开发服务器显式绑定 IPv4 回环 `127.0.0.1` 而不是 `::1`，因此 `127.0.0.1` 与 `localhost` 都能直连；宿主地址固定，不随 `DEMO_WEB_PORT` 的设置与否而改变。Ctrl-C 停掉 air，配方随即停掉 vite，一个中断结束两者。两者的环境变量由 `mise exec`（[REF-mise](../../references.md)）从根的 `.env` 载入；`.env` 不存在时跳过，程序跑在编进二进制的默认值上。`DEMO_CONFIG` 指定本地回路的主配置源：仓库的这一份是 `starters/demo/server/local.yaml`，其模板 `local.yaml.example` 随仓库，生效文件被忽略；只允许主配置源给出的项（短信模板表）与本地凭据落在那里。模板把 `authn.humanverify.mode` 与 `authn.humanverify.phone-mode` 都显式写为 `off`：`make dev` 的短信与邮件都经日志载体发送，声明缺省是其余面的 `pow` 与手机号面的 `captcha`，任一都会挡住每一次发送，两个都写出来使这条路径不随缺省值变化而改变。模板另给 `authn.invitemail.accept-base-url` 与 `mail.carrier: log`：日志载体只写进程日志、不把邀请通知交给收件人，`authn.invitemail` 因此把投递报为 `not_configured`，接受链接由管理面的一次性面板交出并指向本机前端。`mise exec` 把 `.env` 注入每一条命令，测试进程读同一批 `DEMO_` 变量，因此 `.env` 承载的是不进入测试的少量覆盖，`.env.example` 逐条列出这些派生变量名、取值形态与含义。端到端配置模板（`starters/demo/server/e2e/config.yaml`）及夹具逐次渲染出的配置自管监听端口、由夹具逐次改址，与 `make dev` 的默认端口之间没有避让义务，因此不参与“样例必须等于编译默认端口”的规则。

**Fly.io（[REF-fly-io](../../references.md)）部署取 `sqlite` 栈的单机形态。** 该栈的数据库落成文件、键值与事件后端都在进程内；部署配置在基线的配置之上给出 `mail.smtp` 的中继凭据与两个社交登录方法 `authn.login.google`、`authn.login.github` 的应用凭据，并因此启用 `authn.emailcode`。邀请通知的渲染器 `authn.invitemail` 也在二进制里，但部署模板不给 `authn.invitemail.accept-base-url`，邀请签发因此答 `not_configured`，操作者复制链接另行转交。这些能力本已在二进制里，配齐即启动；它的外部依赖是 SMTP relay 与这两家身份提供方。短信这一类取日志载体（`sms.carrier: log`），不增加外部依赖：验证码写到进程输出，由 `flyctl logs` 读取。基线已有的人机验证闸随基线进入部署，手机号面缺省 `captcha`、其余面缺省 `pow`：两种自托管机制都在进程内校验，只要进程内的键值后端与路由挂载口，不需要额外凭据；部署把任一面的模式改成 `turnstile` 时另加一个外部依赖 Cloudflare 的 siteverify（[REF-cloudflare-turnstile](../../references.md)），把该面改成 `off` 则它不设闸。一套部署由镜像、一台 Machine 与一个挂在 `/data` 的卷组成；卷承载数据库、签名密钥与对象存储的本地根，跨部署与停机保留。镜像的构建上下文是仓库根：前端产物来自 `web/` 工作区，Go 程序来自 `go.work` 声明的两个模块，两者都不在本目录之内；`fly.toml` 的 `[build] dockerfile` 相对该文件解析，根 `Makefile` 的 `fly` 目标把仓库根作为工作目录交给 `flyctl`。

容器入口 `deploy/entrypoint.sh` 把 `deploy/fly.yaml.tmpl` 渲染成 `/data/config.yaml`：公开来源由 `FLY_APP_NAME` 推出，自定域由 `DEMO_PUBLIC_URL` 给出；运营账户与库加密根键取自 Fly secret。模板不承载凭据，镜像不含开发值。SMTP 的主机、发件地址与凭据也取自 Fly secret：入口要求主机与发件地址，端口缺省 587、TLS 姿态缺省 `starttls`，用户名与口令为空表示不使用 AUTH。两家身份提供方的应用标识与密钥同取自 Fly secret，入口缺任一项即拒绝启动。两者登记给提供方的回调地址由公开来源推出，不另设配置项：`<公开来源>/api/v1/auth/callback/google` 与 `<公开来源>/api/v1/auth/callback/github`。人机验证的两个发送面各由一项环境变量选择：其余面取 `DEMO_HUMANVERIFY_MODE`、缺省 `pow`，手机号面取 `DEMO_HUMANVERIFY_PHONE_MODE`、缺省 `captcha`。两个自托管机制都不需要额外凭据；任一面的模式是 `turnstile` 时要求 `DEMO_TURNSTILE_SITE_KEY` 与 `DEMO_TURNSTILE_SECRET_KEY` 两项 Fly secret，入口只在某一面选择该模式时要求它们，控件必须运行的主机名取公开来源的域名，控件渲染时使用的 action 取 `DEMO_TURNSTILE_ACTION`、缺省 `login`，siteverify 的答案按它核对。入口渲染的这些值在交给进程之前从环境里删除，避免它们被当作未登记的配置项而报出诊断。模板的 `http` 节承载模块级的代理信任设置：可信代理网段取 Fly Proxy 进入 Machine 的地址段，来源地址头名取 `Fly-Client-IP`。入口取得卷的所有权后降权运行，先执行 `sqlite seed`，再把进程交给 `sqlite serve`；`seed` 只写缺失项，重启不覆盖运营者经界面做的修改。`serve` 带上基线的后台模块，不再另起进程。

**模板整份写出端点表。** 编译默认值把每个端点都挂在后端监听器上，`ops` 的探针端点也在其中；模板为部署另起一条 `ops` 监听（`0.0.0.0:8083`），端点表因此由模板整份声明，把 `ops` 端指向这条监听、独占它，其余端点留在后端监听器上。模板给 `ops` 写出三条探针前缀，与默认认领集一致。`http.endpoints` 是容器叶子：配置文件给出监听器而省略端点表时，端点表取编译默认值，`ops` 监听上没有端认领，成为空监听，`fly.toml` 在 `8083` 上探 `GET /ready` 的顶层就绪检查因此失效。

**Fly 部署开放注册，口令、社交与手机号入口都开。** 镜像是默认构建：全部能力都编译在内（`capabilityModules`），由入口渲染的配置决定哪些启动；`deploy/fly.yaml.tmpl` 的 `mail.smtp` 与 `authn.login` 节由入口从 Fly secret 渲染，`seed.settings` 把 `authn.account.password-signup` 与 `authn.account.signup` 都写为 `open`。手机号入口走同一条开户路径：`authn.account.signup` 为 `open` 使得首次手机号登录能开户，`authn.sms.allowed-prefixes` 写出可发送的 E.164 前缀，列表外的号码答 `unsupported-region`。入口缺 SMTP 主机或发件地址时拒绝启动，因此开放注册不会落在没有投递通道的机器上。社交首登开户只取提供方给的显示名，提供方声明的地址不写入账户：既不作标识，也不作联系方式或账户资料；该地址已登记在现有账户的邮箱标识上时，登录不进入该账户、也不另开账户，而答 `link-required`，当事人以自己的登录方式登录后在账户页显式绑定（REQ-signup-044、REQ-signup-048、REQ-signup-049、REQ-signin-017）。基线、Fly 部署与端到端装配各自由配置决定哪些能力启动，三套运行因此能力集不同而二进制相同。人机验证闸在基线里，部署与默认构建都带着它、两个面都取自自托管的缺省机制（手机号面人机验证码、其余面工作量证明）；把任一面改成 `off` 或 `turnstile` 是部署配置的选择，不改变点名集。

**地址盾缺省守在 `account` 端。** 平台默认文档把限流分成两层并各自点名端：配额层守 `api`，地址盾（`ratelimit` 的地址防护层）守 `account`。登录与注册这些身份落定之前的请求落在 `account` 端，地址盾在这里按来源地址限制单位时间内的请求数，让反复被拒的来源在打到认证后端之前被挡下。Fly 部署、基线与端到端装配都从这份默认文档继承这组分端，配置文件只写部署差异；端到端装配放宽发送预算的数值，但不把地址盾从 `account` 上撤下。发送预算与地址盾不是同一件事：前者按收件人、来源与账户限制消息数，归发送它的能力（[design-ratelimit](design-ratelimit.md)、[authn-login](authn/design-authn-login.md)）。跨渠道的小时上限是这条规则的一处例外：它跨两条发送渠道，声明与计数落在共享短信账本 `sms.budget`，两个发送渠道读同一个值，谁也不单独拥有它。

**卷上的数据库不做数据迁移。** 联系方式预留的 `(kind, value)` 全局唯一由 `0003_contact_claim.sql` 施加；该迁移只加约束、不对账已有数据，已有库里重复的联系方式预留会让它失败。升级到含这条迁移的版本时，Fly 部署删除 Machine 与卷、以空库重新部署，再由 `seed` 写入初始账户与租户；签名密钥与对象存储的本地根随卷一起重建（[ADR-authn-contact-claim](../../adr/adr-authn-contact-claim.md)）。

部署门禁是后端监听上 `GET /` 的检查，入口文档由嵌入的前端产物作答；就绪信号是运营端点的 `GET /ready`，以顶层检查声明：运营监听不是对外服务，顶层检查只报告 Machine 健康、不影响路由。**部署只经 `main` 上的手动触发进行，推送不部署任何提交。** `main` 上的 `check` 也只由手动触发（`workflow_dispatch`）运行，推送不触发它；`.github/workflows/ci.yml` 保留 `pull_request` 与 `merge_group` 触发。`.github/workflows/deploy.yml` 由 `workflow_dispatch` 触发，部署的是触发时的那个提交。在 `main` 以外的引用上触发时，只有 `refuse` 作业运行：它以错误失败，信息写明触发所在的引用，并要求在 `main` 上触发；`decide` 与 `deploy` 在这种触发下不运行，该次运行因此以失败结束，而不是全部作业被跳过。在 `main` 上触发时，`decide` 作业先以 `git ls-remote` 读公开来源上 `main` 的最新提交并与之比较，两者不同时以提示结束、不部署。两者相同时，`decide` 要求该提交的 `check` 至少有一次成功运行，且该运行由在 `main` 上的手动触发（`workflow_dispatch`）产生、分支为 `main`、提交就是待部署的这一个：工作流声明 `actions: read` 权限，该作业经 Actions API 按提交列出 `check` 工作流运行，再按事件与分支筛选；失败、被取消、仍在进行而没有结论、一次运行都没有，以及只有推送运行或只有针对合并提交的拉取请求运行，这几种情形一律拒绝，错误信息写出各次运行的状态，并指示对该提交在 `main` 上触发 `check`、通过之后再部署。该提交仍是 `main` 的最新提交时，无论该提交的 `check` 运行失败，还是从未运行过 `check`，都可以由在 `main` 上手动触发 `check` 补出结论。`deploy` 作业只在上述两条都成立时运行 `make fly`；它声明并发组 `deploy`，开始时再核对一次该提交是否仍是 `main` 的最新提交，不是则以提示跳过其后的全部步骤。该作业只安装 go（setup 动作的 `tools` 输入）：Makefile 在解析时执行 `go work edit`，`make fly` 另需的 flyctl 由独立步骤安装，`.mise.toml` 里的其余工具它都不用。`deploy` 作业声明 `production` 环境，`FLY_API_TOKEN` 是该环境的密钥，为空时作业失败并报出环境与密钥的名字。

### 命令树

命令树照 [ADR-command-tree-inclusion](../../adr/adr-command-tree-inclusion.md) 的形态：根命令不纳入任何模块，命令挂在部署栈节点之下，纳入沿命令路径向下继承。示范的命令是 `serve`、`worker`、`migrate`、`seed`、`gen`，外加命令组。

- **`serve`** 起 HTTP 入口并接受流量。
- **`worker`** 跑后台模块，不起 HTTP 入口。
- **`migrate`** 只跑数据库引擎，经静态级纳入取得各模块的声明、把全部表建起来。
- **`seed`** 先写配置 `seed.settings` 点名的运行期设置（`{key, value}` 列表，值取声明类型自己的文本形式，经公开的 `settings.Store` 写全局层）：这些值可能约束随后写入的账户，账户存储的口令策略就在其中，设置晚于账户就等于没有约束到它。再建立 `system` 租户（标识与平台域相同，登记进名册，不可停用、不可删除；显示名取配置 `seed.system-display-name`，示范的默认文档写 `Platform`；已登记的行显示名为空时补写，非空时不改，运营者在组织资料里改过的显示名因此保留），写配置 `seed.accounts` 点名的初始账户（凭据按项给明文口令或 PHC 条目，[REF-phc-string-format](../../references.md)；其中至少一个账户必须标 `platform-admin: true`，否则命令在写入前拒绝并点名 `seed.accounts`，因为没有平台管理员的管理后台没有一条回来的路）。种子为每个账户写一个用户名（REQ-account-060）：条目给出的标识不含 `@` 时它就是用户名；含 `@` 时它是该账户的邮箱，以 `admin` 渠道写成未证明的邮箱标识，用户名另由条目给出，缺用户名时命令在写入前拒绝并点名 `seed.accounts`；该邮箱不作登录方式也不作默认联系地址，登记即作为联系方式，账户因此视为未验证账户，直到持有人以证明渠道证明它（[authn-account](authn/design-authn-account.md)）。再配置 `seed.tenants` 点名的业务租户（每项给出名字与管理员清单，可选给出 `settings` 列表，逐项把 `{key, value}` 经同一个 `settings.Store` 写入该租户的层；各自登记进名册；不得列出 `system`，也不得列出带 `personal-` 前缀的标识（个人租户由账户创建产生，不归这张清单），列出即拒绝）、配置 `seed.members` 点名的成员关系（逐项点名 `seed.tenants` 里的一个租户与 `seed.accounts` 里的一个账户，缺省为有效，标 `suspended: true` 写为停用；经 `authn.Memberships.Put` 写，账户不存在或已删除由该接口答 `ErrAccountNotFound`）。标记为平台管理员的账户成为 `system` 租户的成员，在平台域持有 `platform-admin`，并在 `system` 域持有 `tenant-admin`：`system` 也是租户，它至少有一个租户管理员。每个业务租户按它的管理员清单写成员关系与 `tenant-admin` 绑定，清单的第一项是该租户的第一个管理员；业务租户不持有 `platform-admin`，该角色只在平台域存在。管理员清单里的每个账户在每次运行都对账：成员关系缺失即补写，`tenant-admin` 绑定缺失即补写；`seed.members` 则只在本次运行创建该账户时写入。平台管理员与租户管理员的授权集分开种：`platform-admin` 取 `authz.Catalog.Declared()` 的全量，永不被租户治理集收窄；`system` 与业务租户的 `tenant-admin` 取 `authz.Catalog.TenantGoverned()` 的治理集，写完再置 `builtin`。名册里每个非个人租户的 `tenant-admin` 角色、授予与内建标记都在每次运行对账，不止 `seed.tenants` 点名的那些；存量 `builtin` 的 `tenant-admin` 由宿主的 `authz.Reconciler` 收敛到当前版本的治理集：它先补后删、单事务、写后发布 `authz.policy.changed`；调用方同时给出目标集与本版本明确废弃的权限集，它只删除废弃集与当前持有集的交集，不按差集推断，滚动发布期间旧副本因此不会删掉新版本的授权。收敛之前由 seed 落一行强制档审计，动作 `seed.authz.tenant-admin.reconcile`，审计写不进即不收敛；这个动作名与它的中英标题由 `seed` 模块以审计取值词汇声明。成员关系与绑定只对点名的管理员对账。个人租户的 `tenant-admin` 由个人模块按宿主允许集写，不置 `builtin`：宿主用种入接口补授予、用 Manager 撤销允许集之外的授予，内建标记会让 Manager 的撤销被拒。它驱动到 `Start`，因此把迁移一并带上，一个从未迁移过的库一条命令即可就绪；声明集未变时重复执行不写任何东西，逐项报“跳过”（租户标识已存在是跳过；名称被另一个租户占用不是：那条标识没有登记，命令以点名原因的错误失败）；账户条目同时给出邮箱与用户名时，邮箱与用户名任一都可以作为认领该账户的钥匙：先按邮箱查、查不到再按该条目的用户名查，持有人从账户页删掉种子邮箱后运行按用户名认领该账户并跳过、不回写被删的邮箱；运行期设置的键在它要写入的层（全局层，或某个租户自己的层）已有显式行时同样跳过，重跑因此不覆盖操作者经设置页做的修改（REQ-deployment-011），键拼错或值越出声明的域由设置模块拒绝，命令失败而不写入；`seed.members` 的成员关系只在本次运行创建该账户时写入：账户已存在时其成员关系属运行期状态，运营者经成员管理面做的增加、停用、恢复或删除都由重跑保持，不回写声明状态、不补回被删掉的行，已有行的来源与 SSO 豁免也不改写（`seed.tenants[].admins` 与平台管理员的 `system` 成员关系不适用这一条，它们每次运行都对账补齐）；成员关系名单里出现未知租户、未知账户或同一对租户与账户重复声明时，命令在写入前拒绝并点名那一条。进程新声明了一条权限时，重跑把缺的那条授权经宿主的种入接口 `authz.Seeder` 补进已置 `builtin` 的角色，管理面仍然改不动它。seed 还纳入个人租户模块与它的审计依赖，账户创建事务因此在写预置账户时就建立个人租户：预置账户不会出现没有个人租户的窗口。配置里删去的账户、租户、管理员与成员关系既不失效也不删除。角色与绑定只由它写入：迁移不种策略数据，谁是部署的管理员是宿主的回答（[authz](design-authz.md) 对宿主的要求、[authn.admin](authn/design-authn-admin.md) 的引导）。
- **`gen`** 合并并写出 API 规格，并写出特性声明的清单，见“`gen` 命令”。
- **命令组** 承载一次性运维动作。

**部署栈**是命令树上的一层，纳入向下继承，栈节点点一次数据库引擎，其下每条命令都跑在它上面。示范的部署栈是封闭集：`sqlite`、`sqlite-memory`、`postgres`、`postgres-redis-nats`、`postgres-nats-redis`、`postgres-memcached-nats`。每个栈由同一段代码建起，两个栈之间不同的只是数据库引擎、键值后端、事件后端与遥测导出后端各取哪个模块名。`sqlite` 与 `sqlite-memory` 全部用进程内后端，起一套不需要任何外部服务；两者的模块名相同，区别在配置指向的数据库，一个落在文件上、一个只在进程内，因此前者能保存 `seed` 写入的账户而后者不能。`serve` 以名册里存在 `system` 租户为前提，因此任何栈都要在 `serve` 之前跑一次 `seed`；`sqlite-memory` 的库只在进程内，两个命令共享它要指向同一个文件定位符，测试因此为该栈写文件库。键值、事件与导出后端不在栈节点上而在具体命令上：`migrate` 只跑引擎，一个后端的输入项与可达性不该进一个部署前的作业。

**命令组**是把一次性运维动作分组的节点：每个组是一个词，组下的叶子各是一个一次性命令，每个叶子声明它驱动到哪个深度：只读的到 `Init`，写的到 `Start`。示范提供这套机制与一个占位的组骨架，使用者按业务填叶子的动作。

### 平台基线

`serve` 与 `worker` 各有两个点名集：`main.go` 的 `baselineServe` 与 `baselineWorker` 写**平台基线**，`capabilities.go` 的 `capabilityModules` 写**能力上限**。基线的判据是一句话：**一条平台能力若能不要凭据、不要外部账号、不要部署栈之外的外部服务就启动，它就在基线里**；不符合判据的能力仍编入每一次构建，由 `capabilityModules` 点名，交给它自己的配置决定这次是否运行。模块自己的契约是这个判据的落点：一项必需配置项给不出一个能启动的值，它就不进基线，由 `Prepare` 在配置缺席时自行关闭。

判据的两侧各有一组例证。落在基线里的，是只用进程内实现或栈内后端就起得来的平台能力：入站的身份系统（`authn.gate` 网关、`authn.login`、`authn.login.password`、`authn.mfa.totp`、`authn.session`、`authn.account`）、缺省取自自托管机制的人机验证闸 `authn.humanverify`、租户的 `tenant.resolve`、`tenant.admission` 与 `tenant.self`、`authz.guard` 授权层、`authz.self` 的调用方权限读取、`authz.tenantadmin` 的租户角色管理面与 `settings.tenantadmin` 的租户设置管理面、`settings` 设置、`audit.journal` 审计、`ratelimit` 限流、`feature.board` 特性文档的发布，以及任务（`jobs.db`、`jobs.scheduler`）、通知的收件箱、推送、偏好矩阵与投递流水线（`notification.inbox`、`notification.stream`、`notification.preferences`、`notification.delivery`）与对象存储的文件系统后端（`objectstore.fs`）。不进基线而由 `capabilityModules` 点名的，是一启动就要一份外部凭据或一份栈外服务的，即社交与企业身份提供方（`authn.login.google`、`authn.login.github`、`authn.login.wechat-web`、`authn.login.wechat-mp`、`authn.sso.oidc`、`authn.sso.saml`）、短信一类（`sms.admin`、`sms.registry`、`authn.login.sms`、`authn.mfa.sms`、`authn.sms`）与 SMTP 邮件（`mail.smtp`），连同与邮件能力同一族、把内容渲染成消息的 `authn.emailcode`、`authn.invitemail`，为本地走查准备的日志载体 `mail.log`、`sms.log`，以及通知夹具 `demo.notification`。`authn.invitemail` 只在配置了 `authn.invitemail.accept-base-url` 时才有一条可发出的通知；没有该值时它仍启用并答 `not_configured`，签发照常给出链接。它们每次 `serve` 都在参与集里：配置齐全的启动，配置缺席的自行关闭并写进启动诊断。共享短信账本 `sms.budget` 不由 `capabilityModules` 点名，而由投递流水线与 `authn.sms` 的必需依赖经依赖闭包带入每次 `serve`；它声明两条渠道共用的 `sms.ceiling-hourly`，两个使用方读同一个值。`worker` 不纳入这两个模块，也就不带它。S3（[REF-amazon-s3](../../references.md)）对象存储（`objectstore.s3`）不在 import 里，想用它的拷贝自行加入。

**一个二进制因此既能跑裸基线，也能跑完整配置的部署。** 同一份 `capabilityModules` 在每次构建里相同，`e2e` 构建标签只换内嵌的前端产物；默认运行、Fly 部署与端到端装配运行起来能力集不同，差别只来自配置，不来自二进制。

**口令注册在基线上关闭。** 注册路由 `POST /api/v1/auth/register` 归 `authn.login`，基线装配纳入该模块，但设置项 `authn.account.password-signup` 保持缺省的 `closed`；`authn.emailcode`、`mail.smtp` 与短信通道虽已编入并点名，基线配置不给它们凭据，它们自行关闭，因此没有可用的验证通道。开放注册会产生永远无法验证的账户。此时调用注册路由答 403 `signup-closed`，发现文档里不出现注册入口。开放它需要装配邮箱验证通道，见“注册与开户落点”；Fly 部署不是这条基线，它用上面的 `fly` 装配开放注册。

**WebAuthn（[REF-webauthn](../../references.md)、`authn.mfa.webauthn`）也在基线里，是判据放行、示范仍须点名的那一项。** 它的依赖方绑定在部署被访问的来源上（那是 `testdata/` 承载的一个配置项，不是外部凭据也不是栈外服务），所以它一启动不依赖任何外部事物，过得了判据（`AGENTS.md` 因此把它从“被排除”一栏移到基线）。点名它是因为平台管理面要能演示自身：只有 TOTP（[REF-rfc6238](../../references.md)）一种时，以口令加 TOTP 登录的会话做加强认证要先再证口令、再答一次 TOTP；TOTP 并上 WebAuthn，有通行密钥的账户可以直接答一个与本会话不相交的因素，没有口令的账户也有因素可点。示范自带的前端实现 WebAuthn 仪式：`@speed/auth-ui`、`@speed/account-ui` 与 `@speed/admin-ui` 都经 `@speed/auth-core/webauthn` 子路径驱动同一仪式，把 passkey 的创建或请求选项解码后交给浏览器，再把返回的凭据按后端解析的 JSON 结构序列化成响应。登记与升级因此都能在界面上走完，不需要界面之外的客户端（`AGENTS.md` 详述）。

**静态运营口令表（`authn.static`）是判据放行、示范却排除的那一项。** 它不需要任何外部服务，只需配置里的一张表，按判据本可入选；但它是唯一取 Basic 方案的后端，而浏览器只对 Basic 与 Digest 挑战弹原生口令框。示范把前端产物交给浏览器，一个受保护端点的 401 一旦带 Basic（会话或令牌过期时）就会在已登录用户面前弹出原生口令框，而不是让前端结束会话、回到自己的登录页。这里的每个调用方都由会话 cookie 与 bearer（[REF-rfc6750](../../references.md)）令牌承载，示范因此不接 Basic 后端，`testdata/` 也不带口令表；想给运营入口或探针留 Basic 认证的拷贝，自行把 `authn.static` 与它的 `authn.static.subjects` 表加回来：实现见 `main.go` 的 `baselineServe`，`authn.static` 不在其中。这样的主体没有成员关系行，但它们是部署自己配置的运营者、不是自助注册的账户，所以宿主的 `authz.MembershipChecker` 对 `static.*` 一律答真：否则部署把 `platform-admin` 绑给一个静态主体时，成员核对会因为它没有成员关系行而拒绝。

**命令树点名决定某个进程跑什么，import 可达决定契约文档覆盖什么，两者不是同一件事。** 一条不在基线启用集里的能力（`sms.admin`、`authn.sso.saml`），其 HTTP 片段仍属于平台契约：`gen` 与 `/openapi.json` 合并的是二进制 import 可达的全部片段，与命令树点名哪些模块跑无关。`authn.sso.saml` 与 `sms.admin` 都由 `capabilityModules` 点名，只在配置让它们运行时启动（前者要 `authn.sso.saml.enabled` 为真，后者要 `sms.admin.endpoints` 点名端；示范的配置里只有端到端装配让两者运行），两者的片段都进合并文档。因此宿主 import 每一个声明了 HTTP 片段的平台模块，即便其中一些在任何一次运行里都不启用，合并文档的 operation 集合才等于各片段之和（见 `AGENTS.md`）。

**特性按同一条线分在两处。** `gen` 写出的 `contracts/features.json` 列的是可用集里的全部特性声明，与命令树点名哪些模块跑无关；一个 `serve` 进程发布的[特性文档](../../glossary.md)只含本进程启用集里各模块所服务的特性（[feature](design-feature.md)）。示范的命令树不使用 `AllResources` 覆盖，`serve` 的特性文档因而不含任何本进程不运行的模块的特性。不在本次启用集里的能力，其特性名在 `contracts/features.json` 里，在基线 `serve` 的特性文档里则特性缺席，例如 `sms.admin`、`authn.phone`、`authn.admin.sso`、`authn.admin.sso.metadata`、`notification.channel.email` 与 `notification.channel.sms`。前端按特性缺席处理它们：依赖它们的页面不进导航，直达其路径得到与不存在的路径相同的 404，依赖它们的控件不渲染；产品在配置里启用对应模块后，这些特性随之在场，前端代码不变。`authn.admin.sso` 与 `authn.admin.sso.metadata` 缺席的原因不同：管理模块在基线启用集里，但它的 SSO 提供方组受 `authn.admin.sso.enabled` 门控，而该配置项缺省关闭；基线配置打开它之前，控制台不提供 SSO 页。`authn.admin.sso.metadata` 另要求一个元数据刷新器在场，刷新器由 `authn.sso.saml` 交付，只在 `authn.sso.saml.enabled` 为真时存在。端到端装配把两个开关都打开，部署按需打开。

`serve` 起 HTTP 入口，纳入全部带路由或中间件的模块；`worker` 纳入既不路由也不经网关就能启动的后台模块。`worker` 的基线带着审计（`audit.journal`）：后台路径会写审计行（账户删除的收尾、个人租户在事件补偿里的建立与删除），不带上它就静默丢掉这些行。没有入口模块的运行不服务任何请求，请求级捕获随之跳过，语句级、事件级与记录接口照常工作；入口模块在场时，配置点名的端名若不是入口声明的端，仍是启动失败（[audit](audit/design-audit.md)）。栈的数据库引擎、键值后端、事件后端与导出后端仍点在各命令上，不在栈节点。

**`feature.board` 只在 `serve` 里。** 前端只从 `serve` 读特性文档；`worker` 不服务前端，不纳入它。`notification.delivery` 在 `serve` 基线里而不在 `worker` 基线里，渠道特性（`notification.channel.email`、`notification.channel.sms`）因而由 `serve` 进程判定；把投递流水线移到别的进程的产品，须让两边的装配一致（[notification-delivery](notification/design-notification-delivery.md)）。

**前端不经特性门控就调用其路由的后端模块，`serve` 必须运行级纳入。** 前端调用这些模块的路由之前不查特性文档；它们不在时，前端的登录、会话与特性门控本身都无从成立。这些模块的清单，以及前端用到的其余后端接口怎样门控，见 [web](web/design-web.md#不经特性门控的后端模块)。

`testdata/` 的每份配置只写部署差异：监听地址、来源、路径、库定位符、种子与后端选择。平台默认文档 `server/defaults.go` 已经给出的取值不在每份配置里重复，其中包括文档里标了 `Required` 的项：文档由宿主明确写下，满足必填。文档没有给出、而模块又标了必填的项仍由每份配置写出。每份配置随骨架带一组开发用值（`seed.accounts` 的明文口令、库加密根键、`seed.settings` 里降到域下限的 `authn.mfa.sensitive-min-age`），由 `AGENTS.md` 点名、要求拷走后替换。签名密钥不由 `testdata/` 交付：`authn.token.signing-key-file` 指向工作目录下的 `var/token-signing-key.pem`，`run()` 在驱动生命周期之前发现该路径无文件时用 `pkg/authn/token` 的 `GenerateKey` 生成一份并写入，已有文件则沿用；该路径由 `.gitignore` 挡在树外，生产部署换成自己的密钥材料。平台默认文档 `server/defaults.go` 里审计的请求级捕获样例只点名由操作者发起的写入路由，不点名前端会自动轮询的读（会话与本人的读之类）：被轮询的读逐次落一行，审计表与概览的最近活动会被它刷屏，真正要留痕的代为操作、账号变更反而被淹没。样例同时避开已经由接口级审计记录的管理动作，不重复记同一件事。示范的 `AGENTS.md` 是这组值与该基线的契约。

### 端到端装配

端到端装配是端到端走查运行示范程序时用的配置，不是另一种构建。端到端的全局设置只构建一个服务端二进制，带 `e2e` 构建标签；该标签只把内嵌的前端产物从 `dist/` 换成全局设置先行构建的 `dist-e2e/`，能力名册与点名集不因它改变。同一个二进制按两份模板运行：端到端配置模板 `starters/demo/server/e2e/config.yaml` 给出本节所写的配置，部署夹具按 `deploy/fly.yaml.tmpl` 渲染出 Fly 部署的配置。端到端配置模板把两个发送能力都显式选到日志载体（`mail.carrier: log`、`sms.carrier: log`），所以走查从进程日志读验证码与短信通知；邀请通知不把消息交给收件人，`authn.invitemail` 因此报 `not_configured` 而不写日志。它还给出 `authn.invitemail.accept-base-url`，让管理面一次性面板交出的接受链接落在本装配自己的前端来源上。社交方法、企业 OIDC（[REF-openid-connect-core](../../references.md)）与企业 SAML、短信一类与通知夹具由这份配置的凭据与开关启动。

**端到端配置模板位于 `testdata/` 之外。** 它是一份覆盖文档，与 `testdata/` 的 sqlite 配置结构一致：只写部署差异，平台拓扑取自编译进二进制的 `server/defaults.go`；再加上这些模块需要的节：社交方法的一组假凭据（方法因此起得来并拼得出授权地址，对端不会被访问）、企业登录的两个启用开关 `authn.sso.oidc.enabled` 与 `authn.sso.saml.enabled`、出口接口（`authn.sso`，缺省取系统解析器与系统根证书）、短信模板注册表（zh-CN 与 en-US 各一组模板码）及其轮询间隔、日志短信载体的审核判定表 `sms.log.approvals`、通知夹具的开关 `demo.notification.enabled`、种子设置里的 `authn.account.signup` 与 `authn.account.password-signup` 为 `open`，以及放宽到可送达号码的 `authn.sms.allowed-prefixes`。按来源的短信发送预算抬到各自取值域内高于声明缺省的值，新维度与旧维度同批：`authn.sms.per-source-hourly`、`-daily`、`per-source-distinct-hourly`、`per-source-distinct-daily` 与 `per-source-attempt-hourly`。一次走查从同一个回环地址发往许多号码，声明缺省的不同目的地数会让走查被拒；这批键与 `starters/demo/server/e2e_budget_test.go` 的 `e2eWidenedBudgets` 同表，`TestE2EWidensTheSendBudgets` 断言每个键都已种子、高于声明缺省且落在声明取值域内。`authn.humanverify.mode` 与 `authn.humanverify.phone-mode` 都显式写为 `off`：声明缺省是其余面的 `pow` 与手机号面的 `captcha`，两个都写出来使端到端走查里的每次发送都不经证明，并在缺省值将来改变时保持这条路径不变；部署夹具把部署模板的同一组值同样渲染成 `off`。库落在 `server/var/e2e.db`，与基线的 `var/demo.db` 分开；`testdata/` 里的基线配置保持原样。模板带公开的种子管理员口令与开放注册，它的监听写在回环地址 `127.0.0.1` 上；这是模板的取值，二进制不核对监听地址。

**企业登录入口在端到端装配的每个登录页上都出现。** `authn.sso.oidc` 由 `capabilityModules` 编入每次构建并由 `serve` 点名；端到端配置模板把 `authn.sso.oidc.enabled` 写为真，端到端装配因此始终交付企业方法。同一份配置的 `authn.sso` 出口接口三项只写缺省值，缺省没有企业提供方。发现文档总带一条企业方法，登录页始终渲染企业入口（工作邮箱与“继续”），即使没有任何提供方可选。端到端走查的定位器因此落在它所在的那个页面上：第二因素的“继续”定位到密码渠道的面板，企业入口的“继续”定位到企业入口本身；在整张登录页上做不设边界的角色查询会同时选中第二因素的“继续”与企业入口的“继续”，这是走查规格的缺陷，产品与端到端装配不因此改变。

**企业 SAML 方法只在端到端装配里运行。** `authn.sso.saml` 由 `capabilityModules` 编入每次构建，是否交付由 `authn.sso.saml.enabled` 决定，缺省关闭（[authn-sso](authn/design-authn-sso.md)）；端到端配置模板把它写为真，默认配置与 Fly 部署模板都不写，这两种运行的登录发现里不出现 `saml`。端到端走查借它在 Chromium 里走 SAML 的 SP 发起登录：本地身份提供方（`web/e2e/fixtures/saml-identity-provider.ts`）收下重定向绑定上的 AuthnRequest，对该请求的标识与 `RelayState` 签出应答，再由页面自动提交到 ACS。身份提供方在 `https://127.0.0.1` 上，另有一个明文 http 的“攻击者来源”，它们与 `http://localhost` 上的产品互为跨站，与部署里的拓扑相同。签名由 `server/e2e/samlsign` 完成，它用产品校验用的 goxmldsig（[REF-goxmldsig](../../references.md)），由端到端的全局设置构建，不被示范程序引用。

**验证码由短信模块生成，不写死。** `sms.log` 经 `sms.NewModule` 提供载体的发送与模板两个接口，只读一项配置，即审核判定表 `sms.log.approvals`（[sms](design-sms.md)）；短信模块把消息的 `code` 参数交给它，它把这一行写进进程日志的 `verification_code` 字段。该字段不叫 `code`，因为 `code` 是进程已登记的敏感键名，日志层会把值打码。号码仍经过真实的预算、挑战行与校验，流程跑的是产品自己的状态机。

**短信模板上线走查的审核结果写在配置里。** 端到端配置模板在 `sms.log.approvals` 里把通知模板 `demo-notice` 的 en-US 厂商编号写为 `approved`，zh-CN 的编号不写，日志载体对它答 `pending`；`sms.registry.poll-interval` 写为 `200ms`，注册表在一个轮询间隔内读到这两个结果。走查不触发派发，而是等通知夹具的周期派发：夹具每 10 秒按租户为可寻址的成员各派发一条 `demo.notice`，en-US 收件人的短信照常发出；zh-CN 收件人的模板仍在待审，注册表拒绝那条发送，拒绝留有记录。

**日志邮件与短信承载注册验证的走查。** `mail.log` 实现 `pkg/mail.Sender`，把渲染后的邮件写进进程日志，验证码落在 `verification_code` 字段（同样避开已登记的敏感键名 `code`）。注册走查链是：登录页切到注册模式，提交用户名、邮箱与口令后自动登录，落在 `/account?verify=1`（账户页的邮箱验证节；应用栏之下的验证提示也指向那里），从 `mail.log` 的日志读邮箱验证码，提交验证，`verification.state` 变为 `verified`，注册限制解除。个人租户在账户创建时已由 `AccountCreated` 钩子建立，不依赖这次验证。手机走查仍可在账户页经 `sms.log` 的日志读码验证手机，但手机验证不解除注册限制，只作为登录方式与额外安全因素。

**邀请通知不经日志邮件走查。** `authn.invitemail` 把 tenant、接受链接与期限渲染成主题、纯文本与 HTML，但日志邮件载体不把消息交给收件人：邀请通道把它当作未配置，签发应答因此报告 `not_configured` 并交出令牌，管理面的一次性面板显示接受链接。通知不写进进程日志，令牌也不进入日志。走查从面板取得链接，打开它落到 `<accept-base-url>/invitations/<token>`。重发在同一行换令牌，旧链接随之失效。接受页是前端声明 `/invitations/:token`，不是 API 路由。

**匿名口令重置在端到端装配里打开。** 端到端配置模板把 `authn.login.password-reset` 写为 `open`，并在 `sms.registry.templates` 里声明 `authn.code.reset`；邮箱重置由 `authn.emailcode` 的 `EmailResetCodeSender` 提供，码仍落在 `mail.log` 的 `verification_code`。邮箱走查链是：注册并证明邮箱，退出，进登录页的“忘记口令”，选邮箱，从日志读码，设新口令，再用新口令登录。短信走查链在邮箱链之前加一步“在账户页添加并验证手机”（经 `sms.log` 的日志读码），否则该账户没有 `sms-code` 手机，短信分支只会走抑制路径。第二个浏览器上下文的旧会话在本副本立即失效，其他副本最多一个 `check-ttl` 之后失效。基线不打开该设置，也没有投递载体，发现文档因此不发布该能力。Fly 部署把该设置写为 `open`，邮件由 `mail.smtp` 投递；短信这一类不在部署里，部署只有邮箱渠道。

**代为操作旅程的已满时长因素由端到端的种子命令写入。** 代为操作的发起者须持有启用已满 `authn.mfa.sensitive-min-age` 的非短信因素（[authn-impersonation](authn/design-authn-impersonation.md)），走查里刚登记的因素达不到这个条件。`server/e2e/factorseed` 为点名的账户写入一个 TOTP 因素，激活时间早于该时长，种子取固定值，走查据它算出动态码；它也为该账户写一个 SMS 因素，绑定其已证明的手机号。它与 `server/e2e/samlsign` 同属端到端的辅助命令：由端到端的全局设置构建，只写该用例的库，不被示范程序引用；`seed` 命令不写任何因素。它只驱动写因素要用的模块，但在驱动之前登记示范程序装配里所有声明迁移的模块，只登记不参与，示范程序施加过的迁移因此不被报为未知；库里有示范程序没有声明的迁移时，照常报出。操作者邮箱的证明走产品自己的验证码流程：走查从 `mail.log` 的日志读码并提交。

**构建与运行**：端到端的全局设置（`web/e2e/global-setup.ts`）以 `go -C starters/demo/server build -tags e2e` 构建 `demo-e2e`，产物落在端到端自己的运行目录，不写工作树；同一次设置构建 `server/e2e` 下的辅助命令。每个用例的夹具把模板复制进临时目录并改写监听端口与库定位，再以 `--config file:<副本>` 先执行 `sqlite seed`、再执行 `sqlite serve`；`seed` 幂等。模板本身也能直接运行：在 `starters/demo/server` 下以默认构建的二进制加 `--config file:e2e/config.yaml` 执行同样两条命令，相对路径落在该目录的 `var/` 下。

**程序化访问在端到端配置模板里的取值。** 模板在 `authn.authorize.clients` 里登记客户端 `e2e-cli`，名字 `E2E CLI`，回跳地址只有回环回跳地址 `http://127.0.0.1/callback`：比对不看端口，扮演客户端的夹具在任意空闲端口上收回跳。模板写出 `mcp.servers`，只有服务器 `agent`，挂在 `mcp` 端的 `/mcp/agent`；通知能力导出给服务器 `agent` 的收件箱列出与未读数工具，以及 [MCP 事件](../../glossary.md) `notification.inbox.message_created` 因此在场，模板把 `demo.context.enabled` 写为真时 `agent` 另有工具 `demo.context.get`。授权码与工作负载的出站一节写出缺省值：`authn.authorize.allow-loopback` 与 `authn.workload.allow-loopback` 为假，两个 `root-ca-file` 为空，`authn.workload.issuers` 与 `demo.workload.bindings` 为空，与企业 SSO 的出站一节同一写法；要用本地签发方或自述客户端的用例在副本里替换这一节，模板本身保持关闭。模板的种子设置不写 `ratelimit.endpoint-limits`，`mcp` 端取通用额度；核对 `mcp` 端额度的用例在运行中经平台设置接口写入一个小额度。

**客户端程序与 agent 由夹具扮演。** 浏览器走查只驱动产品的界面，`tools/check_e2e_honesty.py` 不许规格与辅助层直接发 HTTP；客户端程序本来就在产品之外，它的 HTTP 由 `starters/demo/web/e2e/fixtures` 下的夹具发出。OAuth 客户端夹具生成 PKCE（[REF-rfc7636](../../references.md)）、在回环地址上收回跳、在令牌端点兑换；MCP 客户端夹具只拿到服务器的 URL，按 MCP 授权规范（[REF-mcp](../../references.md)）从网关的 401 出发，经受保护资源元数据与授权服务器元数据找到授权入口，再发 `initialize`、`tools/list` 与 `tools/call`。夹具按规范的步骤自行实现，不引入 MCP 的客户端 SDK。自述客户端的元数据文档由同一层夹具在回环地址上以 https 发布，证书由夹具自签的根证书签出，与企业身份提供方的夹具同一做法。

**程序化访问的需求由浏览器走查与服务端用例分担。** 浏览器走查是 `starters/demo/web/e2e/specs` 下的规格，由 `make e2e` 运行，每个规格挂在一份旅程文档上；服务端用例指 `starters/demo/server` 包里以端到端配置运行示范二进制、经 HTTP 驱动它的 Go 用例，由 `make test` 运行，承担没有浏览器参与的路径。服务端用例经口令登录取得浏览器会话，再经授权端点、同意接口与令牌端点取得令牌。下表是穷举的：

| 需求 | 档位 | 用例 |
|---|---|---|
| REQ-programmatic-access-001 | 浏览器走查 | `starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts` 的 `client-program-authorization: a user approves a registered tool for one organization and revokes it`、`client-program-authorization: a redirect sign-in returns to the same request`、`client-program-authorization: a denial leaves the tool without access` |
| REQ-programmatic-access-001 | 服务端用例 | `starters/demo/server/e2e_authorize_test.go` 的 `TestE2EAnImpersonatedSessionCannotDecide` |
| REQ-programmatic-access-002 | 浏览器走查 | `journey-client-program-authorization.spec.ts` 的 `client-program-authorization: a user approves a registered tool for one organization and revokes it`、`client-program-authorization: the tool loses access with the user's` |
| REQ-programmatic-access-003 | 浏览器走查 | `journey-client-program-authorization.spec.ts` 的 `client-program-authorization: a user approves a registered tool for one organization and revokes it` |
| REQ-programmatic-access-004 | 浏览器走查 | `journey-client-program-authorization.spec.ts` 的 `client-program-authorization: an unknown tool or a foreign return address stops on the consent page`、`client-program-authorization: a self-described tool is accepted only while the operator allows it` |
| REQ-programmatic-access-005 | 服务端用例 | `starters/demo/server/e2e_authorize_test.go` 的 `TestE2EACodeIsRedeemedOnceAndOnlyWithItsVerifier`；授权码到期不在端到端档位，由 `pkg/authn/authorize` 的包内用例覆盖 |
| REQ-programmatic-access-006 | 浏览器走查 | `starters/demo/web/e2e/specs/journey-agent-calls-tools.spec.ts` 的 `agent-calls-tools: an agent given only the endpoint address authorizes and calls a tool`、`agent-calls-tools: a tool call outside the approval returns an error result` |
| REQ-programmatic-access-006 | 服务端用例 | `starters/demo/server/e2e_mcp_test.go` 的 `TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall`、`TestE2EToolCallsCountAgainstTheMCPEndpoint` |
| REQ-programmatic-access-007 | 浏览器走查 | `journey-agent-calls-tools.spec.ts` 的 `agent-calls-tools: an agent given only the endpoint address authorizes and calls a tool` |
| REQ-programmatic-access-007 | 服务端用例 | `starters/demo/server/e2e_authorize_test.go` 的 `TestE2ETheMetadataIsServedFromTheBackendListener` |
| REQ-programmatic-access-008 | 服务端用例 | `starters/demo/server/e2e_workload_test.go` 的 `TestE2EWorkloadExchangeTrustsOnlyTheDeclaredIssuer`、`TestE2ERunWithoutIssuersRefusesTheExchange` |
| REQ-programmatic-access-009 | 服务端用例 | `starters/demo/server/e2e_workload_test.go` 的 `TestE2EWorkloadTokenCarriesTheHostsDecision` |
| REQ-programmatic-access-011 | 服务端用例 | `starters/demo/server/e2e_mcp_test.go` `TestE2EInboxToolsReadOnlyTheBoundTenantsInbox`、`TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall`；不存在与已删除的限定租户由 `pkg/mcp` 的包内用例覆盖，跨租户隔离另由 `pkg/notification/inbox` 的包内用例覆盖 |
| REQ-programmatic-access-015 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription`；不存在的 MCP 事件与不合结构的订阅参数由 `pkg/mcp` 的包内用例覆盖 |
| REQ-programmatic-access-016 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsResumeAfterADisconnect`、`TestE2EInboxEventsResumeAfterARestart` |
| REQ-programmatic-access-017 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsResumeAfterADisconnect`；时间下限由 `pkg/notification/inbox` 的包内用例覆盖 |
| REQ-programmatic-access-018 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsNeedAccessToTheInbox` |
| REQ-programmatic-access-019 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsNeedAccessToTheInbox` 核对失去成员关系之后不能再订阅；核对间隔是 5 分钟，示范的用例不等它，打开的订阅随之结束由 `pkg/mcp` 的用例缩短间隔后经 HTTP 覆盖；访问令牌到期后的结束与核对得不到结果由 `pkg/mcp` 的包内用例覆盖 |
| REQ-programmatic-access-020 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription` 核对两种协议下的声明；更早协议的列出与订阅请求由 `pkg/mcp` 的包内用例覆盖 |
| REQ-programmatic-access-021 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsResumeAfterARestart` |
| REQ-programmatic-access-022 | 服务端用例 | `starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription`、`TestE2EInboxEventsStayWithTheirRecipient`；过期的消息与跨副本的信号由 `pkg/notification/inbox` 的包内用例覆盖 |

工作负载的服务端用例在回环地址上起一个以自签根证书出 https 的 OIDC 签发方，发布发现文档（[REF-openid-connect-discovery](../../references.md)）与 JWKS（[REF-rfc7517](../../references.md)），为每个用例签出身份令牌；用例在副本里写出 `authn.workload.issuers` 与两个出站开关，启动进程后经租户组的服务账户路由在用例的租户里建出承接的服务账户，把它的账户标识写进 `demo.workload.bindings`，再重启进程使绑定生效：`bindings` 只取主配置源，而账户标识要到建立之后才有。签发方与示范进程各取空闲端口，各用例的签发方与根证书互不共享。

MCP 事件的服务端用例直接以 HTTP 请求订阅，不经 MCP 的客户端 SDK。核对消息到达打开的订阅的用例使用通知夹具，等它派发一次；需要写入消息的其余用例在副本里关闭 `demo.notification.enabled`，在用例自己的进程里装配数据库、租户名册、变更日志与收件箱模块，经收件箱的 `Write` 把站内信写进该用例的库，消息因此在变更日志里有一条记录；用例再带着之前的事件位置重新订阅，因此不等派发；核对失去访问的用例不改动夹具开关，也不写消息。

### `gen` 命令

`gen` 把二进制里各模块声明的 OpenAPI（[REF-openapi](../../references.md)）片段合并成一份文档并写出。它调 [ops](design-ops.md) 的导出包 `pkg/ops/openapi` 里的 `Merge`，即**一个纯函数**，模块在 `Init` 里合并、`/openapi.json` 交出的是它的结果，`gen` 写出制品时用的也是它。**不驱动生命周期、不绑端口、不构造任何模块**：合并读的是各模块的静态声明，不需要把任何模块跑起来，也不需要入口模块的登记接口。这与 `ops` 模块在 `Init` 里合并、在运行期经 `/openapi.json` 交出是同一份合并逻辑的两种用法：运行期服务于一个活着的进程，`gen` 服务于构建与发布，把这份文档写进制品，供前端据它生成自己的 API 接口。

**`gen` 同时写出特性声明的清单。** 输入项 `--features` 点名一个路径，`gen` 把可用集里的全部 `feature.Spec` 声明写到那里，每项带名字、声明模块、所有者与是否条件特性，按名字排序。所有者按声明所在的包判定：取描述符第一个非空生命周期回调所在的包，在平台的模块路径之下为平台所有，其余为应用所有，经平台导出的工厂构造的宿主模块（端到端装配里的短信载体）因此按平台所有；没有生命周期回调的模块使 `gen` 报错而不是猜测。合并文档里应用所有的操作**只带**标签 `speed.application`：`gen` 把合并器写下的模块标签换成所有者标签，并把该模块名从顶层 `tags` 里摘掉，再添上所有者标签。一条 operation 因此只属于一个分组：带两个标签的操作会在按标签分组的文档里出现两次。`gen` 写出的文档因此与运行期的 `/openapi.json` 在这个标签以及 `gen` 缺省填写的 `info.description` 与 `servers` 上不同（运行期这两个成员来自 `ops.description` 与 `ops.servers`，且没有所有者标签的替换）。它与合并文档同源：两者读的都是同一个二进制里已登记模块的静态声明，同样不构造模块、不推进生命周期。示范把它写成 `contracts/features.json`，与 `contracts/api.json` 并列，示范前端的 `api:gen` 写出 `contracts/api.json` 时一并写出它。`@speed/api-sdk/features` 的特性名类型由平台级再生成命令（`web/package.json` 的 `api:gen`）从它生成；应用所有的名字由示范 `api:gen` 运行的骨架副本 `starters/demo/web/scripts/feature-names.mjs` 写到应用自己的 `src/app-api/features.ts`（[api-sdk](web/design-web-api-sdk.md)）。`starters/demo/server/treecheck` 的 `TestCommittedFeatureVocabulary` 比对已提交的 `contracts/features.json` 与本二进制 `gen --features` 写出的文件，两者不一致即失败（[ADR-feature-vocabulary](../../adr/adr-feature-vocabulary.md)）。`contracts/api.json` 的比对也在这个包里：`TestCommittedMergedDocument` 比对已提交的 `contracts/api.json` 与本二进制 `gen` 当前写出的合并文档，不一致即失败，使 Go 侧新增或改动一个平台路由而没有重新生成时，门禁变红，而不依赖前端生成流程的某条测试恰好读到被改动的一端。

### 端点集合

端点是产品自己划的流量边界：`api`、`account`、`admin`、`ops`、`mcp`、`web`。哪个端装哪些层是配置，示范在这里说的是哪类流量属于哪个端。基线在这些端上装好网关、租户解析与准入、鉴权、限流、审计、平台管理面与特性文档，逐端的固定装法写在编译进二进制的平台默认文档 `server/defaults.go` 里，配置文件只写部署差异。分离部署下拉起前端的那条通配路由独占 `web` 端（[webui](design-webui.md)）。

**通知接口的授权是宿主侧的。** 通知能力（`notification.inbox`、`notification.stream`、`notification.preferences`）按设计不声明任何权限点（[notification](notification/design-notification.md)）：它的路由不带权限闸，谁可读由宿主决定。示范作为宿主把这个决定写下来：`server/notification.go` 的 `notification.access` 模块在 `Init` 里把 `/api/v1/notifications` 下的收件箱、偏好与推送路由在 `authz.guard` 的声明接口上登记为开放：网关照常认证、授权层放行、handler 按调用方身份作答；不登记时它们落在缺省关闭的授权层下答 403。登记为开放而非挂权限点，是因为这些路由按调用方身份划界而不是按谁的权限划界：收件箱与推送读的是调用方自己的账户，偏好矩阵读的是宿主身份与授权侧给出的收件人（`preferences.WithRecipient`）。这个收件人同样由 `notification.access` 给出，每次 `serve` 都接线，与通知夹具的开关无关：`wireDemoRecipient` 在 `api` 端的记录阶段加一层 `notification.access.recipient`，它在认证网关之内、授权层之外，把调用方的有效账户写进 `preferences.WithRecipient`，代为操作期间写的是被代为操作的账户；没有身份的请求原样放过，匿名调用方仍在偏好 handler 之前被拒。偏好矩阵在基线里并不为空：分类法按可用模块收集，而不是按运行中的模块收集，所以基线列出所有权转移的四个必要通知，也列出 `server/notification_fixture.go` 声明的 `demo.notice`（默认渠道为收件箱、邮件与短信，可退订），夹具关闭时也不例外，成员照样能写它的渠道。端到端装配另把夹具打开：端到端配置模板打开 `demo.notification.enabled`，由定时任务每 10 秒按租户为可寻址的成员派发一次 `demo.notice`。

**这些端点由一条监听承载。** 端点挂在监听上，一条监听是一个监听套接字，`pkg/http` 据此把多个端点并在一个地址上（[http](http/design-http.md)）。示范的平台默认文档把这几个端都挂在 `backend` 监听上，监听本身与它的地址由每份配置声明；部署可以把端点重新拆到多条监听上，差分用例的 split 拓扑就把 `web` 与 `ops` 拆到各自的监听。前端与 API 因而同源，浏览器直接访问 `web` 与 `api` 无需 CORS（[REF-whatwg-fetch](../../references.md)）。

**`backend` 监听上的各端由平台默认文档写出[认领前缀](../../glossary.md)，按能力命名空间认领。** 监听按认领为请求选端，不看本次装配挂了哪些路由（[http](http/design-http.md) 的分派 handler、[ADR-http-dispatch](../../adr/adr-http-dispatch.md)）。这张表由编译进二进制的 `server/defaults.go` 给出；`testdata/` 的每份配置与示范测试的配置都不再重复它，经加载器读到的是同一张表：

| 端 | `prefixes` |
|---|---|
| `api` | `/api` |
| `account` | `/api/v1/auth`、`/api/v1/features`、`/api/v1/orgs`、`/.well-known/oauth-authorization-server`、`/.well-known/oauth-protected-resource` |
| `admin` | `/api/v1/system/audit`、`/api/v1/system/auth`、`/api/v1/system/permissions`、`/api/v1/system/settings`、`/api/v1/system/sms`、`/api/v1/system/tenants` |
| `ops` | `/health`、`/ready`、`/openapi.json` |
| `mcp` | `/mcp` |
| `web` | `/`：`backend` 监听的[兜底端点](../../glossary.md)，`webui` 的通配路由挂在这里 |

`ops` 与其余端同挂 `backend` 监听，因此显式写出三条探针前缀，而不是靠省略 `prefixes` 认领 `/`：`/` 已由 `web` 认领，同一监听上只能有一个端认领一个前缀。

每条 API 路由以 `/api/v1` 为根：普通接口直接在 `/api/v1/<能力>` 下，平台管理面在 `/api/v1/system/<能力>` 下，租户管理面在 `/api/v1/tenants/<租户>/<能力>` 下（[ADR-http-api-prefix](../../adr/adr-http-api-prefix.md)、[ADR-http-api-path-scopes](../../adr/adr-http-api-path-scopes.md)）；ops 探针留在 `backend` 监听的 `/health`、`/ready` 与 `/openapi.json` 上。

认证这一类模块的作用域挂载端同样由平台默认文档写出：普通接口挂在 `account`，平台管理作用域挂在 `admin`（它认领 `/api/v1/system/auth` 与 `/api/v1/system/tenants`，代为操作记录的路由落在这一段之下），租户管理作用域挂在 `api`（`authn.gate.mount.endpoints`）。

**两个租户管理面模块挂在 `api` 端，接线已落。** 平台默认文档给出 `authz.tenantadmin.endpoints` 与 `settings.tenantadmin.endpoints`，取值都是 `["api"]`；两个模块的配置缺省也是 `["api"]`，默认文档把它们显式写出，部署不必重复写。`baselineServe` 点名 `authz.tenantadmin` 与 `settings.tenantadmin`，并纳入它们的必需依赖（`authz.policy`、`authn.account`、`tenant.catalog`，宿主提供的 `authz.MembershipChecker` 与必需的 `authz.WriteSettings`）；宿主可选取用 `authz.WriteGuard` 收紧个人租户的策略写。示范宿主为 `authz.WriteSettings` 提供一个独立模块，拒绝个人租户的设置写：`authz.WriteSettings` 与 `authz.WriteGuard` 各自声明 `Denied`，一个 Go 类型不能同时实现两者。`api` 端在租户作用域的每个路由组上挂路径租户核对，覆盖两个模块与复用的成员、邀请、SSO 与服务账户路由组。两个模块各声明静态特性 `authz.tenantadmin` 与 `settings.tenantadmin`；`gen` 把它们写进 `contracts/features.json`，并据此生成 OpenAPI 片段、合并文档与 SDK。租户管理路由在该租户的策略域判定，落在 `api` 上才与 `tenant.resolve`、`tenant.admission` 所守的端一致；`/api/v1/tenants` 由 `api` 的 `/api` 认领覆盖，不是 `account` 的一条认领。平台管理作用域的路由在平台域判定，落在 `admin` 上，该端不在租户两层之内。租户管理路由的判定在 handler 内经 `authn.Decider` 做出，`api` 端的授权守卫不为其再判一次：`authz.tenantadmin` 与 `settings.tenantadmin` 各自在 `Init` 里把自己的路由在声明接口上登记为开放；宿主的 `management.access` 模块只登记 `authn` 的租户管理路由组（成员、邀请、SSO 与服务账户），列表与提交的契约双向核对。代为操作记录的路由在 `admin` 端，该端不在授权守卫之列，无须这份声明。留在 `admin` 端的租户相关接口按判定域划分：名册的单行路由、授权与代为操作记录按租户寻址而判定在平台域，租户是数据；名册的集合路由不按租户寻址；审计在整张表上读，设置的租户层由查询串点名，都不落在 `api` 的租户两层里（[ADR-http-api-path-scopes](../../adr/adr-http-api-path-scopes.md)）。

**名册管理面与它的组织写一起点名。** `baselineServe` 点名 `tenant.admin` 与 `tenant.ownership`：前者挂平台域的名册路由与账户级的目标路由，后者交付 `tenant.OrganizationWriter` 与 `tenant.OwnershipTarget`，把所有者转移的确认与组织删除做成跨名册、策略与成员关系的一条事务，并把转移请求记在 `tenant_owner_transfers`（[tenant-ownership](tenant/design-tenant-ownership.md)）。`tenant.admin` 把两个接口列为必需依赖，命令树只点名名册管理面而不点名组织写时在依赖解析处失败；`tenant.ownership` 不挂路由、不要配置，取用名册、策略与成员关系的事务写面，并可选地取用宿主提供的 `authz.TenantLock` 与通知派发面。名册管理面落在平台域的 `admin` 端，目标面落在账户端。

- **认领是产品固定的命名空间表，去掉一项能力不删它的认领。** 撤出运行集也好，删掉 import 也好，那项能力的命名空间都留在认领里：示范的二进制 import 了 `sms.admin` 而基线不运行它，`admin` 仍认领 `/api/v1/system/sms`；从示范拷出、删掉 `tenant.admin` import 的产品，仍认领 `/api/v1/system/tenants`。认领表覆盖可用集里每个 operation 的命名空间，以及平台前端包会寻址的命名空间。
- **前端页面路径不落在 `/` 以外的任何认领之下。** 落在这类认领之下的页面路径，整页导航得到那个端的应答，拿不到入口文档。
- **开发代理由共享清单生成。** `starters/demo/web/backend-prefixes.json` 列出 `backend` 监听上全部非 `/` 的认领，ops 探针的三条前缀随其一并列出；`vite.config.ts` 的 `server.proxy` 由它生成按段边界匹配的正则键（`/api/v1/orgs` 的键不匹配 `/api/v1/orgs-old`），前端测试据它核对页面路径。

**认领由测试守住。**

- **认领覆盖平台命名空间。** 示范测试读在服的 `/openapi.json` 与本程序 `gen` 写出的合并文档，对其中每个 operation 取 `x-endpoint`，在该端所在的监听上按请求期的选端规则核对：配置的认领选中的正是这个端；已提交的 `contracts/api.json` 与这份合并文档一致，由 `treecheck` 的 `TestCommittedMergedDocument` 保证。`testdata/` 的每份配置都过同一判定。
- **清单与配置一致。** `backend-prefixes.json` 这份手写清单、差分测试里写定的前缀归属表，以及每份配置的非 `/` 认领，彼此相等：`treecheck` 包把清单与归属表双向比对，主包把每份配置与归属表双向比对。配置这一侧的相等带监听维度：除 `ops` 的三条探针前缀外，归属表里每条前缀都由表上点名的端认领在与 `web` 认领 `/` 相同的监听上，`ops` 的三条前缀改为落在只有 `ops` 一条端声明的监听上也可以；归属表里没有的前缀一律报错。两份比对合起来保证清单、归属表与配置认领彼此相等。
- **页面路径不相交。** 前端测试断言页面表里的每个页面路径与页面前缀，按段边界都不落在清单的任何前缀之下；每个代理键匹配前缀之下的路径，不匹配任何页面路径。
- **去掉路由模块前后的未认证应答逐字节比较。** 差分测试在合一与分离两种拓扑下，以去掉若干路由模块的变体进程与基线进程比较未认证请求的应答，要求除 `Date` 外逐字节相同。凭据后端这类对端上每个请求都起作用的模块不在去掉之列；至少在一次运行中命中[匿名路由](../../glossary.md)的请求不发送、不比较。同一端上匿名路由与其余路由的匹配域不相交，由同一测试从网关冻结的登记表与在服的 `/openapi.json` 静态核对（[authn-gate](authn/design-authn-gate.md) 的对宿主的要求）；这一核对通过时，不发送的请求正是 [http](http/design-http.md) 术语表所界定的豁免请求。

**特性文档挂在 `account` 端。** `testdata/` 的每份配置都以 `feature.board.endpoint: account` 点名它：该端受认证网关守卫、不解析租户，并认领 `/api/v1/features`，满足 [feature](design-feature.md) 对宿主的要求，匿名者读不到特性文档，选定租户之前的前端读得到（[ADR-feature-document](../../adr/adr-feature-document.md)）。

### 程序化访问

示范把程序化访问的各条途径装进同一个 `serve`：[客户端程序](../../glossary.md)经授权码取得代表用户的访问（[authn-authorize](authn/design-authn-authorize.md)），[工作负载](../../glossary.md)以外部签发的身份令牌换取访问令牌（[authn-workload](authn/design-authn-workload.md)），服务账户凭[服务密钥](../../glossary.md)换取访问令牌或直接出示（[authn-serviceaccount](authn/design-authn-serviceaccount.md)），agent 经 MCP 端点调用导出为工具的 operation（[mcp](design-mcp.md)），其中收件箱的只读操作导出给服务器 `agent`；agent 也可以在同一个服务器上订阅新到的站内信，即 MCP 事件 `notification.inbox.message_created`。对应的需求是[程序化访问](../../prd/features/prd-programmatic-access.md)的全部条目。

**点名按平台基线的判据分在两处。** `baselineServe` 点名 `authn.authorize` 与 `authn.serviceaccount`：两者都不要凭据、不要外部账号，也不要部署栈之外的服务就能启动；`authn.workload` 以 `authn.serviceaccount` 交付的 `authn.ServiceAccounts` 为必需依赖（[authn-workload](authn/design-authn-workload.md)）。`capabilityModules` 点名 `mcp`、`authn.workload`、宿主的承接模块 `demo.workload` 与工具夹具 `demo.context`：基线配置不写 `mcp.servers`，通知能力的导出工具即使存在也指向未配置的服务器 `agent`，`mcp` 自行关闭（见“基线不运行 `mcp`”一条）；工作负载的签发方是部署栈之外的服务，`authn.workload.issuers` 为空时 `authn.workload` 自行关闭；`demo.workload` 交付 `authn.WorkloadResolver`，没有开关，`authn.workload` 关闭时它没有调用方；`demo.context` 由 `demo.context.enabled` 决定是否运行，只有端到端配置模板打开它。`worker` 不纳入其中任何一个模块：它们只服务请求。

**授权码的路由都在 `account` 端。** `authn.gate.mount.endpoints.default` 是 `account`，授权端点 `GET /api/v1/auth/authorize`、同意接口 `/api/v1/auth/authorize/requests/:id` 与令牌端点 `POST /api/v1/auth/token` 都落在该端认领的 `/api/v1/auth` 之下，受地址防护层限制。示范不为授权端点与令牌交换另设限额，它们按来源的上界就是这一层（[authn-threats](authn/design-authn-threats.md)）。`authn.token.issuer` 与 `authn.token.audience` 不写，取 `authn.gate.mount.public-url` 推出的缺省值：签发方没有路径，授权服务器元数据因此在 `/.well-known/oauth-authorization-server`；受众是公开来源本身，MCP 服务器的 URL 在它之下，是受众之内的地址（[authn-token](authn/design-authn-token.md) 的 grant 登记点）。

**登记客户端由配置给出，平台默认文档不登记任何客户端。** 基线与 Fly 部署的 `authn.authorize.clients` 为空，`authn.authorize.client-metadata` 取缺省的关闭，这两种运行里没有客户端能发起授权，启动诊断为此写一行说明；拷走示范的产品在配置里登记自己的命令行工具。端到端配置模板登记一个客户端，见“端到端装配”。同意页的路径取设置 `authn.authorize.consent-path` 的缺省值 `/oauth/consent`，前端的同意页声明写同一条路径（见“前端的页面表”）；部署改这项设置时，前端的声明一并改。

**元数据路由由 `account` 认领。** 授权服务器元数据与受保护资源元数据挂在 `mount.Mounter.Endpoint()` 那个端上，即 `account`；平台默认文档因此给 `account` 加上 `/.well-known/oauth-authorization-server` 与 `/.well-known/oauth-protected-resource` 的认领，元数据路由才落在该端的认领之内，否则入口模块在 `Serve` 以 `http.ErrUnclaimedRoute` 终止启动。监听按认领从长到短选端，这些前缀之下的请求在落到 `web` 的兜底认领之前就交给了 `account`；`webui` 为 `.well-known` 保留的静态资源命名空间（[webui](design-webui.md)）只接住其余的 well-known 路径，答 404。元数据路由经网关豁免，匿名可读。后端前缀清单 `backend-prefixes.json` 与差分测试的前缀归属表随之列出这些前缀与 `/mcp`，开发代理把它们转给后端。

**MCP 服务器挂在专用的 `mcp` 端上。** 平台默认文档在 `backend` 监听上声明端点 `mcp`，认领 `/mcp`，端点表因此在每种运行里相同；端到端配置模板的 `mcp.servers` 只有服务器 `agent`，挂在该端的 `/mcp/agent`，它的 URL 是公开来源加 `/mcp/agent`。该端在端点与限流上满足 [mcp](design-mcp.md) 对宿主的要求：列在 `authn.gate.endpoints` 里，未认证的 MCP 请求得到网关的 401；列在 `ratelimit.endpoints` 里，MCP 是单独的限流单元，协议消息与工具调用都记在 `mcp` 名下。它不列在 `tenant.resolve.endpoints`、`tenant.admission.endpoints`、`authz.guard.endpoints` 与 `audit.journal.endpoints` 里：租户、准入、授权与审计都落在重放所到的目标端点上，一次工具调用的审计行只由重放写出。`demo.context.get` 是租户作用域的 operation，`mcp` 经 `tenant.Addresser` 把租户名写进重放：`tenant.resolve` 选定的取法 `header` 实现写入，`tenant.catalog` 交付 `tenant.NameResolver`，这个工具因此在 `mcp` 的 `Start` 之后仍留在 `agent` 上。通知能力导出的收件箱只读操作不在 `/{tenant}/` 路径下，目标端点 `api` 却由 `tenant.resolve` 解析租户；`mcp` 经 `tenant.EndpointTenancy` 认出这个目标端点，同样把限定租户的名称写进重放，调用方不能点名组织。整份写出端点表的配置（Fly 部署模板）同样写出 `mcp` 端与它的认领，以及 `account` 新增的认领。浏览器的站内信推送是 `api` 端上的长连接，`api` 所在的 `backend` 监听因此写 `write-timeout: 0`，否则默认 30 秒会切断它；示范默认文档、端到端模板与 Fly 模板都写出这一项。

**`mcp` 端的额度由运行 MCP 的部署单设。** agent 在一次任务里连续发出的工具调用多于一页浏览器请求，`mcp` 端的额度经 `ratelimit.endpoint-limits` 单设，例如 `{"mcp": {"limit": 300}}`，没写的窗口取通用的 `ratelimit.window`（[ratelimit](design-ratelimit.md) 的设置项）。示范的配置都不种这项设置：基线与 Fly 部署不运行 `mcp`，端到端装配取通用额度（见“端到端装配”）。按限定租户计数、派生请求不重复计数由 `ratelimit` 与 `mcp` 保证，示范只给出端。

**基线不运行 `mcp`。** 通知能力把收件箱的只读操作导出给约定的服务器名 `agent`，并在同一个服务器名下提供 MCP 事件 `notification.inbox.message_created`，其余平台模块不导出工具，也不提供 MCP 事件；基线配置不写 `mcp.servers`，`mcp` 因此仍按自己的配置自行关闭，启动诊断写一行原因。配置了服务器却没有工具时，`mcp` 每次启动都写一行 `Warn`（[mcp](design-mcp.md) 的工具的生成），而默认的 `serve` 不写警告：平台默认文档、`testdata/` 与 Fly 部署模板都不写 `mcp.servers`。端到端配置模板写出服务器 `agent`，`agent` 因而有收件箱列出与未读数工具，有 MCP 事件 `notification.inbox.message_created`，并在打开夹具开关时另有 `demo.context.get`。

**工具夹具 `demo.context` 导出一条租户作用域的 operation。** 模块在 `server/context_fixture.go`，它的 `Spec` 落在 `api` 端、`tenants` 作用域，声明 operation `demo.context.get`：`GET /api/v1/tenants/{tenant}/demo/context`，经 `http.ExportTool` 导出给服务器 `agent`，只读。应答是调用方在这次请求里的上下文：目标端点解析出的租户名称、身份的账户标识，以及身份属性里以 `authn.workload.` 起头的各项；同一身份经 HTTP 与经工具调用它，应答逐字相同。该 operation 要求租户域权限 `demo.context.read`。夹具以自己的 `authz.PermissionSpec` 声明它并列入 `TenantGoverned`，`DescriptionKeys` 给出它的说明键，zh-CN 与 en-US 的说明文本由夹具的消息目录（`i18n.Catalog` 资源）承载，与其他权限的做法相同（[authz](design-authz.md)）；业务租户的 `tenant-admin` 经 `seed` 种入的治理集持有它，个人租户的允许集不含它。每次成功的调用经 `audit.Audit` 写一行审计，动作 `demo.context.read`，对象是租户标识；这个动作名与它的中英标题由本模块以审计取值词汇声明。这条 operation 属应用所有，进合并文档与应用自己的第二级契约；夹具不运行时它的片段仍在合并文档里，与 `sms.admin` 同理（见“平台基线”）。

**工作负载由 `demo.workload` 承接。** 该模块排他交付 `authn.WorkloadResolver`，按配置 `demo.workload.bindings` 作答。`bindings` 是结构体列表，只取主配置源，每一项的字段如下：

| 字段 | 取值 |
|---|---|
| `issuer` | 签发方标识，与 `Workload.Issuer` 逐字比较，必填 |
| `claims` | 声明名到字符串取值的映射，必填且非空；令牌里每一项点名的声明都是字符串且与取值逐字相等，这一项才命中 |
| `account` | 承接的服务账户的账户标识，必填 |
| `attributes` | 属性键到声明名的映射，可选；键不带前缀 `authn.workload.` |

`Resolve` 按列表次序取第一条命中的项，交回 `authn.WorkloadGrant`：`account` 写进 `Account`，`attributes` 点名的每个声明取其字符串值写进 `Attributes`。没有一项命中、点名的声明缺失、不是字符串、长于属性值的上限，或值不是纯文本（带控制字符或不是合法 UTF-8），都返回 `authn.ErrWorkloadRejected`。承接的账户是不是启用的服务账户由 `authn.workload` 核对，访问的[限定租户](../../glossary.md)取该账户所属的租户，挂钩不选择租户（REQ-programmatic-access-023）；`demo.workload` 不重复核对。`claims` 必填且非空，也不能只点名 `iss`、`aud`、`exp`、`iat`、`nbf`、`jti` 这些注册声明，一项因此不会命中签发方签给本系统的全部令牌（[authn-workload](authn/design-authn-workload.md) 的非保证）。列表为空时每次交换都被拒绝。某一项缺 `issuer`、`claims` 或 `account`，`account` 不是账户标识的写法，或 `attributes` 的键不合 `authn.workload` 对属性键的写法、加上前缀后超长或项数超限，都在 `Prepare` 以启动失败报出，错误点名完整键路径。

**出站开关只在测试里打开。** `authn.authorize` 取客户端元数据文档、`authn.workload` 取签发方的发现文档与 JWKS 都经受限出站客户端。端到端的用例把自述客户端的文档与本地签发方放在回环地址上，以自签根证书签出的证书提供 https，因此按用例写出 `authn.authorize.allow-loopback`、`authn.authorize.root-ca-file`、`authn.workload.allow-loopback` 与 `authn.workload.root-ca-file`（[authn-config](authn/design-authn-config.md)）。平台默认文档、`testdata/` 与 Fly 部署模板都不写这几项，开关保持关闭。

### `main.go` 的保留内容

`main.go` 与 `host.go` 只保留“这个产品自己做主”的东西：

- **环境变量前缀与版本常量** 前缀经 `config.HostIdentity` 传给进程；版本常量写进 `version` 命令的应答与合并文档的 `info`。
- **端点集合** 见上。
- **命令树** `run()` 建命令树、执行、把结果转成退出码；命令树的纳入、栈表、命令组与深度是业务决定。
- **ready 与 stopped 记录** 长跑命令在全部模块启动之后写一条 ready 记录、在退出时写一条 stopped 记录，供监管者与用例等待。

`main.go` 不重写模块的接线规则：模块经 `init` 自行登记，命令树点名纳入，依赖闭包由注册表展开：`main` 只写下“这个产品由哪些模块、哪些命令组成”。

### 前端的页面表

前端应用的页面声明集中在 `starters/demo/web/src/routes.tsx` 的 `routes`，是 [route-kit](web/design-web-route-kit.md) 的一张声明表。一条声明所依赖的后端接口若随装配而变，它以 `requires` 列出对应的特性名，所列特性全部在场时该页面才存在；只依赖前端直接依赖的模块（见“平台基线”）的页面不带 `requires`。下表列出示范前端应用的全部声明：

| 页面 | `requires` | 声明者 |
|---|---|---|
| `/` | 无 | 示范 |
| `/account` | 无 | 示范 |
| `/transfer-requests/:request` | 无 | 示范 |
| `/notifications` | `notification.inbox` | notification-ui 的 `notificationRoutes`（[notification-ui](web/design-web-notification-ui.md)） |
| `/invitations/:token` | 无 | 示范 |
| `/oauth/consent` | 无 | 示范 |
| `/sign-in/callback`、`/account/callback` | 无 | 示范 |

`/transfer-requests/:request` 是账户级路由，不进任何外壳的租户作用域：请求指向登录的人，不指向组织，目标不需要组织权限，也不要求该组织是当前租户；没有列表页，入口是通知页收件箱之上的“待处理的所有权转移请求”一节（account-ui 的 `PendingOwnerTransferRequests`，经 notification-ui 的 `lead` 位放在页标题与收件箱卡片之间）。这一节读账户级的请求列表，有待处理请求才渲染，没有时不出现；它不依赖当前租户，也不依赖通知派发。通知页受收件箱特性（`notification.inbox`）门控，这一节随通知页一起出现；不装收件箱的宿主要把 account-ui 导出的这一节放到别的账户级位置，才满足 REQ-tenancy-067 与 REQ-tenancy-070。详情地址同时是通知链接的落点，详情页的面包屑回到通知页。`/sign-in/callback` 与 `/account/callback` 依赖的是登录前的事实（部署有没有重定向类与企业类登录方式），它不在特性文档里，部署没有这类登录方式时它们怎样呈现，见“租户框架与回调落点”。管理后台区的声明由 admin-ui 导出，示范把它们挂在 `/admin` 前缀下，`requires` 与权限码随声明自带（[admin-ui](web/design-web-admin-ui.md)）。

- **页面表里的每个 `requires` 都属于 `@speed/api-sdk/features` 的 `FEATURE_NAMES`**，含 admin-ui 与 notification-ui 的声明：示范的测试逐项断言，示范自己的声明以 `satisfies` 收紧到 `FeatureName`（[ADR-feature-vocabulary](../../adr/adr-feature-vocabulary.md)）。
- **邀请落点不带 `requires`。** 特性文档只对已认证调用者可读，匿名访客读不到 `authn.invitations`，带门控的声明会恰好把链接指向的匿名访问者挡在门外。页面自己读公开邀请；装配没有邀请面时，公开读取的 404 落成页面的链接无效状态。
- **同意页不带 `requires`，也不进租户框架。** 只有授权端点把浏览器送到这里，来访者可能尚未登录，读不到特性文档；页面自己读待批准请求。装配没有 `authn.authorize` 时没有地址指向它，直达访问的读取答 404，页面按读取失败呈现。
- **页面路径不落在 `backend-prefixes.json` 里任何前缀之下**，由测试守住，见“端点集合”（[ADR-http-dispatch](../../adr/adr-http-dispatch.md)）。

## 依赖

**Go 侧**取 `pkg` 模块：`go.mod` 以 `require github.com/vislake/speed/pkg <版本>` 取它。**前端侧**取 `@speed/*` 包：`package.json` 按 registry 版本范围声明（`^x.y.z`），不用 `workspace:*`。

**示范的 `go.mod` 在 `pkg` 有发布版本之前带一条 `replace` 指向兄弟检出**：仓库自己的两个检查环节（`build` 的 standalone 段与 `tidy-check`）以 `GOWORK=off` 运行，没有 `replace` 时它们解析不到一个尚未发布的模块。**拷贝出去的树删掉这一条**，`require` 的那一行成为 `pkg` 的唯一来源；这正是那行注释写明的事。

**“拷贝即用”的验收不得借助这条 `replace`。** 拷到仓库之外、把 module 路径与 `replace` 一并改掉、按发布版本构建，才算验到它：`replace` 留在验收里会把“本机恰好有这份仓库”当作前提，构建通过只证明本机检出可用，不证明一个真正的消费者能取到发布的版本。**这一步要等 `pkg` 有发布版本**，此前它跑不起来（[ADR-starters-skeleton](../../adr/adr-starters-skeleton.md)）。

**前端应用住在 `starters/demo/web/`，不住在包库 `web/` 里。** 它是一个住在 `web/` 之外、却能被 `web/` 的工作区工具链安装、检查与构建的前端包：作为外部成员加入 `web/` 的 pnpm workspace（`web/pnpm-workspace.yaml`）。**它对 `@speed/*` 按 registry 版本范围声明**，不用 `workspace:*`：示范是拷出去的产品起点，不是仓库内的成员。

**外部后端**由 `compose.yaml` 编排（数据库、键值存储、事件总线），供在本机起一整套外部服务。

## UML 图

构建一次产出两件制品，两条部署拓扑各取其一。图里看不出的是**构建顺序这一硬约束**：`go:embed` 要求产物在前端构建之后才存在。

```mermaid
graph TD
    src["starters/demo/web 源码"]
    build["一次构建"]
    bin["API 二进制（内嵌 server/dist）"]
    pack["前端静态包（server/dist）"]
    one["合一部署：同一二进制服务 API 与前端"]
    two["分离部署：二进制只做 API，前端另行交付"]
    edge["CDN 或反向代理"]

    src -->|"先前端后 Go"| build
    build --> bin
    build --> pack
    bin --> one
    bin --> two
    pack --> edge
```

前端对一条路径的判定分支多，活动图给出它的次序。图里看不出的约束由“前端的组合次序”承载：区域只看路径前缀；管理后台区先判特性态、再判平台权限集；权限码只取精确命中的那条声明。

```mermaid
flowchart TD
    path["当前路径"] --> cb{"是 /sign-in/callback？"}
    cb -->|是| cbpage["回调页，不经会话门"]
    cb -->|否| area{"在 /admin 前缀下？"}
    area -->|否| inv{"useMatch 命中邀请或同意页声明？"}
    inv -->|是| accept["接受邀请页或授权同意页"]
    inv -->|否| tframe["TenantFrame"]
    tframe --> tauth{"已认证？"}
    tauth -->|否| tanon["登录页（非主动结束时带会话已结束的说明）或带登录入口的 404 页"]
    tauth -->|是| exist{"RouteView：存在性"}
    area -->|是| cauth{"已认证？"}
    cauth -->|否| csign["登录页（非主动结束时带会话已结束的说明）"]
    cauth -->|是| fstate{"特性态"}
    fstate -->|pending| cwait["无框架的等待"]
    fstate -->|failed| cfail["无框架的失败视图，带重试"]
    fstate -->|ready| perms{"平台权限集"}
    perms -->|未知| pwait["无框架的等待"]
    perms -->|空| home["重定向到租户区首页"]
    perms -->|非空| narrowed{"收窄后的管理后台声明为空？"}
    narrowed -->|是| tframe
    narrowed -->|否| cframe["管理后台框架"]
    cframe --> exist
    exist -->|未命中或特性缺席| notfound["当前框架内的 NotFoundPage"]
    exist -->|pending 或 failed| gated["对应的等待或失败视图"]
    exist -->|特性全部在场| guard{"管理后台区内，精确命中的权限码未持有？"}
    guard -->|是| denied["无权限页"]
    guard -->|否| page["页面"]
```

## 核心数据结构

命令树的节点是 `pkg/config` 的命令对象，示范只写它的结构：一个词、一组纳入的模块名、一个深度、一个到达后要做的动作。部署栈是同一结构的一个层级，栈之间不同的只是那张“哪个能力取哪个模块名”的表。

前端的页面声明是 route-kit 的 `RouteDeclaration`：路径、视图、可选的导航标签、可选的权限码与可选的 `requires`。示范自己的声明与 admin-ui、notification-ui 导出的声明共处一张表，示范按路径前缀把它分成租户区与管理后台区。

## 核心算法与流程

### 走查

账户删除时[个人租户](../../glossary.md)的收尾。初始的持久状态是：名册里有一行由账户标识派生的个人租户（状态启用）；该租户里除已随账户事务删除的本人成员关系外，还有管理员加进来的其他成员；账户在租户内持有 `tenant-admin` 绑定，租户内有 `tenant-admin` 角色及其授予。

1. 账户删除的 `AccountDeleted` 钩子按派生标识读名册。读到一行且不是墓碑，进入收尾。
2. 逐页读 `Memberships.Members`，经 `MembershipCleanup.RemoveMembershipForDeletion` 逐条删除其余成员的成员关系。持久状态里这些成员关系行消失，每一行仍发布 `authn.membership.changed`。
3. 调 `Manager.ClearAccountBindings(ctx, tenant, account)` 清空被删除账户在该租户内的全部绑定；再调 `Manager.DeleteRole` 删掉 `tenant-admin` 角色，连带删掉它的授予与其余绑定。持久状态里该账户的绑定、该角色的授予与绑定都不在；角色被标成内建时 `DeleteRole` 报 `ErrBuiltinRole`，这一步容忍它。
4. 写一行删除审计。持久状态新增一行审计记录；审计写不进即返回 `ErrCleanupIncomplete`，租户仍在册。
5. `tenant.Catalog.Delete` 把名册那一行写成已删除。标识与名称留在名册里、不再复用，持久状态是墓碑。

任一步失败时租户仍在册，重试从头再做一遍：成员关系、绑定与角色的清理不再写任何东西，墓碑落定；删除审计可能因此留下两行，两行记的是同一次删除。

### 启动、构建与生成

**启动**：`run()` 先确保签名密钥就位、再建命令树，然后 `config.App` 解析命令行与环境变量、加载主配置源、把读取接口预置给 `config` 模块，选中的命令发起驱动，沿命令路径纳入的模块经依赖闭包展开进入参与集，生命周期逐阶段推进到该命令的深度，长跑命令等在 `ctx` 上，取消后入口先停、其余模块逆序释放。

**签名密钥**：`run()` 在驱动生命周期之前检查 `var/token-signing-key.pem`，缺则用 `pkg/authn/token` 的 `GenerateKey` 以 ES256（[REF-rfc7518](../../references.md)）生成一份、以独占创建写入并限定属主读写，已有文件则原样沿用；写入只落这条路径，密钥不进树。

**构建**：先前端后 Go。前端构建出 `server/dist`，Go 构建把它嵌进二进制；同一个 `server/dist` 另作为静态包交付。

**`gen`**：静态级纳入取全部声明，合并各模块的 `http.Spec` 片段，再写出文档；`--features` 点名路径时，另把可用集里的全部 `feature.Spec` 声明写到那里。不推进生命周期。文档的 `info.title` 与 `info.version` 由 `--title`、`--version` 点名，缺省取程序自己的名字与版本；`info.description` 与顶层 `servers` 由 `--description`、`--servers` 点名，缺省取宿主声明的默认值：宿主对自己的描述是宿主的声明，再生成命令与契约一致性用例因此都不必重复这段文字。

**示范前端的生成**：`starters/demo/web/orval.config.ts` 设 `urlEncodeParameters: true`；示范的 `api:gen` 由 `contracts/api.json` 生成 `src/app-api/index.ts` 时，每个操作把每个路径参数百分号编码为请求路径中的一个段，参数值里的斜杠、问号与片段符号因此不改变路径结构。

### 前端的组合次序

`starters/demo/web/src/app.tsx` 的 `AppFrame` 对每条路径按下列次序判定。`DemoApp` 给 `RouteProvider` 传 `presence`（auth-core 的 `featurePresence` 由特性态得出），以及 `pending`、`failed` 视图，route-kit 据此处理带 `requires` 的声明（[route-kit](web/design-web-route-kit.md)、[ADR-web-route-kit](../../adr/adr-web-route-kit.md)）。

1. **回调落点先于任何会话门。** 路径是 `/sign-in/callback` 时，不论会话状态，直接渲染回调页（`AuthCallbackPage`）：重定向类与企业类登录的回调到达时会话尚不存在，回调处理器自己完成在途流程、渲染宿主给的 `absent` 视图或显示横幅（见“租户框架与回调落点”）。开户步骤（社交首登取用户名与口令，短信首登取用户名、可选的显示名与口令，企业即时开通只取用户名）渲染在与登录页**同一张卡片**里：相同的品牌与页面标题版式，步骤只提供卡片内的内容，因此首次社交登录看到的不是一张自成一体、缺少设计的页面。**这张卡片在回调路由上不带登录页那句副标题**：开户步骤自带的两句就是这一屏的说明，再叠一句“使用你的账户继续”会把同一件事说两遍，而那两句正是为取代它写的。
2. **区域按路径前缀判定。** 路径在 `/admin` 前缀下的进管理后台区，其余进租户区。区域与哪些页面特性在场无关。
3. **租户区**：路径是邀请落点时，`useMatch()` 命中的邀请声明渲染接受邀请页；该声明不带特性门，匿名访客也命中，因为特性文档对匿名调用者不可读。路径是同意页时，`useMatch()` 命中的同意页声明渲染授权同意页，同样不带特性门，也不进租户框架（见“租户框架与回调落点”）。页面自己读公开邀请：匿名渲染邀请摘要与登录、注册两个入口；宿主报告已登录时另读资格，未证明受邀地址时直接渲染证明步骤，已接受且当前会话已是该组织成员时给出“进入组织”。已登录时宿主另把当前账户交给屏幕：显示名、用户名标识与已证明的邮箱标识，取自快照主体；“换一个账户”先结束当前会话，再在同一地址就地打开登录屏，代为操作期间不提供。失效链接上的“回到首页”落到租户区首页，未登录时的“登录”就地打开登录屏。接受应答带被接受租户的名称，宿主以它为目标，另读一次本人租户读取取得显示名并落定选择器：两者都对上时把该租户设为当前租户，并落到它的租户区首页（REQ-tenancy-021）；读失败或已落定的清单不含该名称时仍落到租户区首页，但不写当前租户：无法命名的租户会让每个租户域请求带着一个没有来源的名称发出。接受应答的 `mfa_setup_due` 为真（该组织要求多因素认证，而账户还没有已启用的验证方式）时，落点播报在确认成员身份之后再说一句：下次登录时需要先设置一种验证方式。其余情况进租户框架 `TenantFrame`：匿名者首访一条有声明的路径时看到登录页，首访一条整张路由表都没有声明的路径时看到带登录入口的 404 页（见“错误与失败语义”里匿名访问者一条）；会话中途结束后在原路径上看到登录页，非主动结束时登录页带会话已结束的说明；这台设备上曾有会话而整页加载时会话已经失效时，不论路径有没有声明，都看到带这句说明的登录页（见“租户框架与回调落点”）；已认证者进入存在性判定。`/account/callback` 在这里不拦截，它是租户区的一条普通声明。
4. **管理后台区**先确保当前租户已落定：未知时按**本人租户读取**落定：`GET /api/v1/auth/me/tenants` 对任何已认证者可读、且不需要租户名，先取本设备为该账户记住、且仍在应答里的组织（见“当前租户的落定”），其次取其中不是个人租户的第一项，没有这样的项时取其第一项；代为操作期间不取记住的组织，服务端把它的应答收窄到授予租户。这条读对所有身份都成立，因此**没有一次注定被拒的请求**，当前租户也不会因为某次读被拒而停在未知。当前租户落定后读两域权限集（该端点受租户解析守护，需要租户名）。**平台名册只在平台权限集持有 `tenant.read` 时读**，用于名称与租户切换器；平台权限集不含它时不发这条请求。随后依次判定，先成立的分支即结果：
   - 匿名则由 `SessionGate` 处理：一律进登录页，登录后留在原路径。在本区内曾经已认证、会话随后非主动结束的，以及这台设备上曾有会话而整页加载时会话已经失效的，登录页带与租户区相同的会话已结束说明（见“租户框架与回调落点”）；从账户菜单退出与由重新登录出口结束的不带。`/admin` 下的未知路径也按这一条处理，不给匿名者 404；
   - 特性态为 `pending` 则进无框架的等待；为 `failed` 则进无框架的失败视图，带重试；
   - 快照的 `impersonating` 为真则重定向到租户区首页：被代为操作的账户不持平台域权限是**身份事实**，先于权限读取成立，因此这一支不读平台名册、也不看权限集读到什么：代为操作期间一次权限读被拒不会把发起者带到可重试的失败视图；管理后台入口同样按这一事实隐藏；
   - 平台权限集未知、且**读到**的档案 `verification.state` 为 `pending` 则重定向到账户页的验证节 `/account?verify=1`：未验证账户读不到本人租户，当前租户落不出来，平台权限集永远读不出，等待不会有结果；档案读取失败时验证状态未知，不取这一分支，按等待或失败视图处理；
   - 平台权限集未知（其余情形）则进无框架的等待（`AdminAccessPending`）；
   - 平台权限集为空则重定向到租户区首页，任何 `/admin/*` 路径都一样；
   - 管理后台声明经 `presentDeclarations` 收窄后为空则按租户区处理，`/admin/x` 与 `/x` 同为租户区的 404；
   - 其余则进管理后台框架，进入存在性判定。
5. **存在性**（`RouteView`，在全表上匹配）：未命中，或命中的声明在特性态 `ready` 下有特性缺席，进 route-kit 的 `fallback`，即当前框架内的 `NotFoundPage`；特性态为 `pending` 或 `failed` 时，命中带 `requires` 的声明渲染对应视图；所列特性全部在场时进入权限判定。
6. **权限**，只在管理后台区：`AdminRouteGuard` 只取 `useMatch()` 精确命中的那条声明的权限码，交给 layout-kit 的 `RouteGuard`；没有精确命中时放行，由存在性判定的 `fallback` 作答。

这套次序保证下列性质：

- **先存在性、后权限。** 特性缺席的页面，对持有其权限码的员工同样是 404；特性在场而权限码未持有的页面渲染无权限页。
- **非员工看不出管理后台有哪些页面。** 区域只看路径前缀；平台权限集为空的已认证者于应用内访问任何 `/admin/*` 路径都被重定向回首页，结果与页面特性在场与否无关。整页加载同样先按本人租户读取落定当前租户，再读两域权限集，平台权限集为空即重定向回首页；成员在任何路径上都不会发出一次平台名册读。
- **代为操作期间管理后台同样不可达。** 判据是快照的 `impersonating`，先于权限读取成立：管理后台入口不出现，管理后台区直接重定向到租户区首页，重定向处不加说明；权限读取在代为操作期间是否被拒都不改变这一支，发起者因此不会被带到一处可重试的失败视图。发起者的解释由租户框架里的代为操作横幅与应用栏的身份指示承担（[ADR-web-impersonation-shell](../../adr/adr-web-impersonation-shell.md)、“代为操作期间的壳”）。
- **特性态未定时不误判为非员工。** 平台权限集的读取依赖特性态（见“宿主侧的特性读取”），特性态为 `pending` 或 `failed` 时权限集保持未知；管理后台区先判特性态、再判权限集，取回失败的员工看到失败视图，不被重定向。管理后台声明的收窄结果在 `pending`、`failed` 时恒为空，这一判同样排在特性态之后。
- **租户寻址的管理页由路径宣告租户。** 平台的邀请与成员、SSO、权限与角色页面持租户选择器，选的是请求实参而不是当前租户（[admin-ui](web/design-web-admin-ui.md)）。传输层的 fetch 包装（`src/tenant-addressed-fetch.ts`）对 `/api/v1/tenants/{tenant}/...` 的请求把路径里的名称接成租户头，其余请求仍发当前租户的名称；查看者因此不必是目标租户的成员，也不必先把当前租户切过去。服务端按该名称解析租户，租户路径守卫核对路径段与解析结果同一。路径段一律是名称，内部标识不出现在请求侧。
- **租户先由本人租户读取落定，权限读取因此总有租户名。** 两域权限集的读取走受租户解析守护的端点，没有租户名的请求在 handler 之前被答 404；当前租户未知时宿主先用本人租户读取（任何已认证者可读、不需要租户名）落定它，再发起权限读取，没有一次注定被拒的读。代为操作期间本人租户读取的应答收窄到授予租户，身份因此照样落得下来。**平台名册只在平台权限集持有 `tenant.read` 时读**：成员看不到这条请求，也没有一次以 403 收场的探测；平台的拒绝不承担判定职责，读失败只作为故障呈现。**权限读取失败不等于没有权限**：传输失败或服务端故障时两域权限集保持未知，管理后台区据此停在等待或失败视图并给出重试；只有读到的文档（哪怕两域都为空）才附着权限集。把一次失败读成空集，会让一次瞬时故障把员工当成成员重定向出去，与“拒绝不承担判定职责”相悖。
- **权限码不经前缀继承。** 未命中任何管理后台声明的路径渲染 `NotFoundPage`，与调用者持有哪些权限码无关；没有导航标签的管理后台详情声明因此各自带权限码（[admin-ui](web/design-web-admin-ui.md)）。

**组织管理面的面包屑有两层。** `AppFrame` 为组织管理面的页头构造“当前组织、页面”的轨迹：页面标签只在命中一条声明时追加，没有页面标签的声明只留组织一层。轨迹经 `OrganizationAdminBreadcrumbProvider` 交给页头，所以每个组织管理页拿到同一条第一层，新增页面不必各自记得加。

**账户分页占满内容区。** 四个账户分页的 `PageLayout` 与其他页型一样占满内容区，卡片里的表单字段仍停在 ui-kit 的 `FORM_MAX_WIDTH`（[account-ui](web/design-web-account-ui.md) 的“表单的动作行与字段宽度”）。

### 租户框架与回调落点

`TenantFrame` 是 `app.tsx` 里包住租户区内容的框架：`TenantProvider`、`NotificationStreamProvider`、`NotificationPresenceProvider`、`ProductShell` 及其各个槽。租户区的 `RouteView` 渲染在它里面，`/sign-in/callback` 的 `absent` 视图也由它包住 `NotFoundPage`；特性缺席的页面、渲染 `absent` 视图的回调落点与一条不存在的路径因而走同一个框架、同一个匿名分支。

- **`/sign-in/callback`**：回调页给 auth-ui 的 `SocialCallbackHandler` 传 `absent`，取值是 `TenantFrame` 包住的 `NotFoundPage`。何时渲染它由回调处理器判定（[auth-ui](web/design-web-auth-ui.md)）：匿名者看到 `ProductShell` 渲染的登录页，已认证者看到租户框架内的 404，都与一条不存在的路径相同。
- **`/account/callback`**：只有已认证者能到达，渲染在租户框架里。账户绑定回调页先读 URL 片段里的 `authn_error`（与登录回跳同一格式，读后清掉片段），把问题码交给 account-ui `BindingCallbackHandler` 的 `initialError`，并给它的 `onDismiss` 传返回账户设置的导航；没有片段时才由处理器读回流程。`absent` 取值是 `NotFoundPage`（[account-ui](web/design-web-account-ui.md)）。账户页给 `SocialBindingsSection` 传 `returnTo`，取值是 `/account/callback`，绑定流程据此回到这条声明。
- **授权同意页 `/oauth/consent`**：渲染在租户框架之外，与邀请落点同一层级。页面先读 URL 片段里的 `authn_error`：授权端点因客户端不成立或回跳地址不符把浏览器送来时带着它，页面按回跳片段的同一规则把码里的 `-` 换成 `_` 并加前缀 `authn.`，得到 `authn.client_unknown` 或 `authn.redirect_uri_mismatch`，交给 auth-ui `AuthorizeConsentScreen` 的 `initialError` 并清掉片段；租户框架不挂载，外壳的片段兜底不会先读走它。没有片段时，已认证者看到同意屏：`request` 取查询参数 `request`，`operations` 的 `readRequest` 与 `decide` 分别调用同意接口的 `authn.authorize.readRequest` 与 `authn.authorize.decide`，`onRedirect` 以整页导航把浏览器送往应答的 `redirect_to`（[auth-ui](web/design-web-auth-ui.md)）。匿名访问者在同一地址看到嵌入的登录屏：口令与短信登录不导航，会话翻转后同一地址渲染成同意屏，待批准请求仍在；重定向与企业方法出发前把同意页地址连同查询记进本标签页的会话存储，`AuthCallbackPage` 收到成功回调时清掉记录并回到该地址，与邀请落点的往返是同一机制。口令注册仍落在 `/account?verify=1`，不回到同意页：待批准请求 10 分钟到期，用户从程序重新发起。同意接口不登记 `Impersonable`，代为操作身份的读取由网关拒绝（[authn-authorize](authn/design-authn-authorize.md)），页面读不到请求，不给出批准与拒绝。
- **回跳片段的兜底**：外壳在每次落地时读一次 URL 片段里的 `authn_error`，落点页面（登录页、`/account/callback`、加强认证与登记对话框所在的页面）已经消费时它不再呈现；没有落点页面消费时（例如 `authn.login.callback-error-return-to` 被配到 `/`，而落地者是已认证访客），外壳在租户框架里以一次性提示呈现该码的文案并清掉片段，拒绝因此不会静默消失。发起重定向类流程的界面同样把 `return_to` 指向自己（账户页与管理后台的加强认证对话框、登记向导），使落点本来就是会读片段的那一页。
- **落点确认**：写入落地后把用户带到另一页的流程（自助创建组织、接受邀请、删除组织）在导航之前经 `AppNotice` 宣告一句确认，并指明落点路径。`TenantFrame` 在内容区顶部、页面标题之上渲染它：成功色的提示，带关闭控件，出现时取得焦点，路由的落点规则因此不再把焦点交给一级标题（[ADR-web-navigation-focus](../../adr/adr-web-navigation-focus.md)）。它只在落点路径上出现，关闭、离开落点或换账户之后不再出现；同一句话另由一直挂载的视觉隐藏 `role="status"` 区域播报。

**会话结束后两个区都回到登录页，非主动结束时登录页带一句会话已结束的说明。** 宿主没有单独的会话结束页。租户区把宿主的登录入口作为 `ProductShell` 的 `sessionEnded` 槽传入（[product-shell](web/design-web-product-shell.md)）；管理后台区由 `SessionGate` 在本区内曾经已认证、会话随后转为匿名时渲染同一个登录入口，并像 `ProductShell` 的结束分支一样包一层容器。这层容器本身即页面唯一的 `main` 地标，槽里的登录入口因此不再自带 `main`；容器里另有 `role="status"` 的结束播报，焦点按翻转的落点规则交给登录页的一级标题。结束播报在两个区相同：都取 product-shell 命名空间的 `announcements.sessionEnded`，主动退出与非主动结束都播，管理后台区复用这个键而不另设文案。地址不变，登录后留在原路径。账户菜单的两个表面（两个区都一样）在发起登出之前记下这次是用户自己退出，登录入口挂载时读一次这条记录：有记录时登录页不带说明；会话因别的原因结束（服务端撤销、静默刷新被拒、口令在别处重置、账户停用）时没有这条记录，登录卡片处于登录模式时在表单之上显示 demo 命名空间 `signIn.sessionEnded` 的说明，切到注册模式时不显示。说明不是实时区域，结束的播报只由容器里的播报区承担。记录不落存储，之后重渲染也不改说明。记录只在两种时候清掉：会话下一次成为已认证时；一次登出落定后快照仍是已认证时，不论这次登出成功还是被拒。后一种是登出请求被拒而会话没有结束，或登出期间另一次登录已经建立了新会话。之后的会话失效因此不会算作主动退出。登出请求被服务端拒绝时 auth-core 照样清本地，快照随即转为匿名，这时记录保留，登录页不带说明。

**重新登录出口的登录页不带会话已结束的说明。** 加强认证对话框给出的重新登录出口，以及邀请与成员、SSO、组织安全页和组织管理面的 SSO 要求说明页在企业单点登录要求下给出的“重新登录”，都以 auth-core 的 `logout({ signInAgain: true })` 结束会话：当事人选的是马上重新登录，不是离开。租户区的 `ProductShell` 与管理后台区的 `SessionGate` 看到快照带 `signInAgain`，都直接呈现登录页，不进结束分支，也就没有结束播报，地址不变；`SignInView` 挂载时读出快照里刚离开的账户的用户名，交给 auth-ui `SignInScreen` 的 `defaultUsername` 预填进口令渠道。登录成功即回到原页，account-ui 的加强认证恢复记录照常续做待办操作。两处都在翻转那一刻记下这个选择，之后匿名期间的快照不再带它，也仍停在登录页。组织管理区的路径同样不变：会话结束时宿主清空当前组织，这不算一次组织切换，宿主不因此把组织管理路径改回首页；只有已认证期间换了组织，才离开原来那个组织的管理页。未曾登录的访问者直接访问组织管理路径，在原路径上看到登录页，登录后按组织准入处理。

**设备记得曾有会话，整页加载与应用内导航后的登录页都带会话已结束的说明。** `ProductShell` 的 `reachedApp` 与 `SessionGate` 的本区记忆都不跨整页加载，所以宿主在本机存储里另记一个标记：会话每次成为已认证时写下，只表示这台设备上曾有会话，不含账户或任何能认出人的信息；存储不可用时按没有标记处理。整页加载时快照落定为匿名而标记在，说明会话在别处结束了（口令重置、停用、撤销或过期）：租户区的 `signIn` 槽不论路径有没有声明都渲染带说明的登录页，管理后台区的 `SessionGate` 在登录分支同样带上说明；说明不写原因。这时没有一次翻转，两个区都不播报，也不移焦点。用户从账户菜单退出、经重新登录出口结束会话时清掉标记，之后的整页加载给不带说明的登录页；从未登录过的设备没有标记，首访仍是登录页。标记在下一次登录成功之前一直保留，带说明的登录页刷新后仍带说明。已认证时每一次应用内导航，宿主经已配置的客户端读一次 `GET /api/v1/auth/session`：会话已死时这次读得到不带模块码的 401，刷新钩子 `session.restore` 把快照转为匿名，两个区随之落到带说明的登录页；会话有效时应答被丢弃，同一时刻至多一次在途，首次挂载不读。不发请求的页面因此不会在会话死后照常显示。

### 租户清单为空或读不到时

启用个人租户的装配里每个账户都持有自己的个人租户，清单不会为空；未启用个人租户时，任何还没被加进租户的账户清单为空。首登开户的账户在创建事务里即得到个人租户（[authn-account](authn/design-authn-account.md) 的事务内 seam）。宿主经本人租户读取（`GET /api/v1/auth/me/tenants`，[tenant.self](tenant/design-tenant.md)）拿到账户持有有效成员关系的租户；这份清单是账户菜单组织子菜单的列表，也是租户作用域请求要宣告的名称来源。租户是请求的路由事实，由宿主的路由得出；准入层对不可进入的租户一律答不区分原因的 404（[tenant 准入](tenant/design-tenant-admission.md)）。

- 清单为空就是没有可进入的租户，那是一个应答而不是一次失败。当前租户因此没有可显示的租户，租户区里取租户数据的页面（通知页）在路由点名了一个租户时把准入层的裸 404 渲染为“无法访问当前组织”，说明它可能不存在、或账户还不是该组织的成员，并指引联系管理员发送邀请；不渲染成服务没有应答，也不给重试（REQ-tenancy-025；[notification-ui](web/design-web-notification-ui.md)）。
- 清单读不到时当前租户保持未知，租户作用域的读保持禁用：读的失败（5xx、网络、超时，以及部署没有纳入 `tenant.self` 时这条读答的 404）一律不当作空清单，也不回退到占位清单；页面的失败与重试沿用该读自己的呈现，已落定的上一份清单留在原处。一次失败不是内容为空的清单，也不是补齐个人租户的判据。
- 账户级的页面（账户设置、验证邮箱页）不取租户数据，照常可用；补齐个人租户失败时，失败占位只替换取租户数据的页面，不替换它们。
- 进入租户的途径是邀请链接、管理员授予的成员关系与业务组织的自助创建；个人租户由账户创建事务写入（见“个人租户”），业务组织的自助创建由公共模块 `tenant.selfcreate` 提供，示范只装配它。前端自助创建页与表单由公共包 `org-create-ui` 交付，宿主装配 `/organizations/new` 路由、`org.create` 操作、账户菜单的组织子菜单与首页卡片的入口，以及创建成功后的切换租户与落点。
- **自助创建页的面包屑与成功确认。** 宿主给 `OrganizationCreatePage` 两层面包屑：账户的显示名（没有显示名时取用户名）与“创建组织”，都是纯文字，第一层与账户各页相同。创建落地、切换租户与本人租户重读都完成之后，宿主宣告一句落点确认，点名新组织的显示名并说明它已是当前组织，落点是组织资料页（见“租户框架与回调落点”的落点确认）。

### 个人租户

决策见 [ADR-starters-personal-tenant](../../adr/adr-starters-personal-tenant.md)。每个账户在创建时即拥有一个个人租户，账户本人是它的租户管理员；模块没有开关，装配里点名它即在力。个人租户是单人租户：不能邀请成员，不能停用、删除或退出。邮箱是否验证不影响这份空间是否存在；验证状态只限制账户在空间内可用的能力。

- **个人租户是平台公共模块 `pkg/tenant/personal`，宿主只装配它。** 模块实现 `authn.AccountLifecycle` 与事务内的 `provisioning.AccountProvisioning`：账户创建事务里写租户行、成员关系、`tenant-admin` 角色、授予与绑定，提交之后钩子补完；它声明静态特性 `org.personal`，并交付 `tenant.KindResolver`。宿主把 `tenantpersonal.ModuleName` 写进命令树，不写任何策略实现，也没有开关：模块在装配中即在力。`/api/v1/orgs` 作为 `account` 端的认领前缀写在每份配置与后端前缀清单里（[design-tenant-personal](tenant/design-tenant-personal.md)）。契约属于应用自己的第二级契约：应用所有的操作与特性在合并文档里带所有者标记；个人租户模块住在 `pkg/` 下，它的特性因此是平台所有的，平台包的生成产物包含它（[api-sdk](web/design-web-api-sdk.md)）。
- **租户标识由账户标识确定性派生。** 标识是由固定前缀加账户标识组成的字符串，名称是账户的用户名。用户账户总有用户名；SSO JIT 经 `usernameStrategy` 取得一个，空用户名由 seam 以 `ErrUsernameMissing` 拒绝，不设派生名称。标识不取手机号、显示名或任何个人信息；名称随请求出现在日志、审计与路径里，是请求侧标识，不翻译，也不含个人信息。确定性使并发的两次调用撞上同一个唯一约束，后到者读回既有租户。
- **个人租户与账户同一生命周期：模块实现 `AccountLifecycle`。** 模块在 `Provides` 里声明 `(*authn.AccountLifecycle)(nil)`，并立、不排他；`AccountCreated` 在账户创建之后补完事务内 seam 未完成的个人租户，`AccountDisabled`、`AccountEnabled` 与 `AccountDeleted` 是其余动作；服务账户没有个人租户，创建钩子对服务账户不建。钩子在账户事务提交之后同步调用，账户状态已经生效，失败返回 `ErrCleanupIncomplete`，重试同一次调用补完（[authn-account](authn/design-authn-account.md) 的钩子一节、[ADR-authn-account-restoration](../../adr/adr-authn-account-restoration.md)）。发件箱在场时，模块另订阅 `authn.account.status-changed` 与 `authn.account.deleted`，用同一组幂等钩子补完进程停在提交与同步钩子之间的窗口；状态变化的处理先读账户的当前状态（`authn.Accounts`），迟到或乱序的事件因此不会把账户已经离开的状态施加到租户上，存储已将账户视为不存在时按删除处理。特性与钩子随模块装配到场，没有关闭分支。**这条联动是装配的结果**：模块不在这一次运行里时，账户的状态迁移与删除没有这一份收尾，租户行与授权行留在原处，名册的终态没有任何一处替它写入。那个租户继续在册，而账户的成员关系已随账户删除，准入层对它的请求答 404；运营者从名册上看不出它已经没有人。
- **停用与恢复走名册的账户路径。** `AccountDisabled` 调 `tenant.Catalog.SetStatusByAccount` 把派生的租户停用，`AccountEnabled` 用同一个方法恢复。名册按停用来源约束状态迁移：运营者经 [tenant.admin](tenant/design-tenant-admin.md) 停用的租户不被账户恢复打开，账户造成的停用才随恢复撤销（REQ-tenancy-044、REQ-tenancy-030；[ADR-tenant-suspension](../../adr/adr-tenant-suspension.md)）。个人租户的标识由账户标识确定性派生，钩子不读账户行，也不需要另存账户与租户的对应。
- **两个状态钩子先读名册，读不到那一行或读到墓碑都返回 nil。** 名册上没有派生出来的标识，说明这个账户没有个人租户：发动这一轮联动的是一次普通的账户状态迁移，钩子没有要做的事；把它当成失败会让每一次这样的迁移都以 `ErrCleanupIncomplete` 结束，管理员得为一个不存在的租户重试。读到墓碑时同样返回 nil：删除是终态，账户的状态迁移不把它带回来，`SetStatusByAccount` 的 `ErrTenantDeleted` 在钩子里按无事可做处置。其余失败原样返回，账户调用以 `ErrCleanupIncomplete` 结束。
- **账户删除的收尾按固定次序做，每一步幂等。** `AccountDeleted` 先按派生的标识读名册：没有这一行（这个账户从未有过个人租户）即无事可做；已是已删除时只移除租户内其余账户的成员关系（第 1 步），账户自己的绑定与角色已在账户事务里收尾、墓碑已写成，删除审计行在提交之后写，重复的钩子因此幂等。其余情形按下列次序做：
  1. 删掉租户内的成员关系：`Memberships.Members` 逐页读，`MembershipCleanup.RemoveMembershipForDeletion` 逐条删。账户自己那一行已在账户事务里删除，这一步收掉的是被管理员加进来的其他账户的行。这条删除不经过显式删除的守卫：宿主自己的 `MembershipGuard` 拒绝个人租户里的每一次删除，删除的收尾不能因此被挡住。它删除的每一行仍发布 `authn.membership.changed`，订阅该事件的清理照常收到。
  2. 清掉被删除账户在该租户内的绑定，再删掉租户管理员角色：`Manager.ClearAccountBindings(ctx, tenant, account)` 一次清空该账户在域内的全部绑定：它是不受“最后一条租户管理员”规则约束的宿主账户删除路径，删除不因此依赖策略模块的 `AccountDeleted` 钩子先跑，一个租户因此可能在账户删除后没有管理员；`Manager.DeleteRole` 再删掉 `tenant-admin` 角色并连带删掉它的授予与其余绑定。运营者把该角色标成内建角色时 `DeleteRole` 报 `ErrBuiltinRole`，这一步容忍它：内建角色删不掉，租户已是墓碑，没有一条请求解析得到它。
  3. 写一行删除审计。
  4. `tenant.Catalog.Delete` 把租户写成已删除，标识与名称留在名册里、不再复用（[ADR-tenant-deletion](../../adr/adr-tenant-deletion.md)）。

  成员关系或绑定、角色的清理失败时，租户仍在册、审计行没写；审计写失败时前面清理的结果留着、租户仍在册；写墓碑失败时审计行已经落下、租户仍在册。重试从头做一遍，成员关系与绑定、角色的清理不再写任何东西，墓碑落定。代价是审计行可能重复一次：审计是只追加的，两行记的是同一次删除，事实不丢。
- **业务数据与审计行都不由这个模块删除。** 受约束表里那个租户的行归声明它们的模块，每个持有以账户为键的数据的模块在自己的 `AccountDeleted` 里清除；本模块只清成员关系与授权策略。审计行不随任何东西删除，删除之后仍可凭账户与租户查到创建与删除两行（REQ-tenancy-048）。残留的租户数据要清除或导出时，经 `EnterRegistered` 进入墓碑，那是删除之后仍进得去租户的唯一途径（[tenant](tenant/design-tenant.md) 的不经请求接口的路径）。
- **创建与删除各写审计行，审计是模块的必需依赖。** 模块的 `Requires` 加 `(*audit.Audit)(nil)`：装配里没有审计模块时本模块起不来，而不是在没有记录的情况下服务。动作名是 `org.personal.tenant.create` 与 `org.personal.tenant.delete`，对象是租户标识，结果取 `success` 或 `failed`，明细是一个闭集：`action_id` 把一次动作的允许行与失败行对上，`account` 与 `tenant` 记这条动作的两端（结构与 tenant.admin 的写路径相同）。删除行由事务内的删除在提交之后写，不区分发起方：账户清扫发起的删除同样写这一行，而清扫的上下文不携带身份，审计的 actor 因此为空，表示这是系统动作；后台改动或重复投递重跑删除钩子时，删除行的至少一次记录语义不变。
  - **创建分两条路径写审计。** 提交后的 `ensure`（生命周期钩子与事件补偿）在写租户行之前写一行强制档审计：派生的标识在名册上读不到、这次调用会去建时先写这一行，审计写不进即停止、租户不建；`Create` 或后续任一步失败时，另尽力写一行 `failed`，以 `action_id` 与允许行对应，它自己的失败只记日志。并发的两次建立都读不到那一条时各写一行允许行，后到的那次在 `Create` 上撞 `ErrTenantExists`、写一行失败行；先到的那一次建出租户（REQ-tenancy-047）。事务内的建立则在租户行真正建出之后，把创建审计行作为提交后闭包写入；幂等重放不再记一行。
  - **删除也分两条路径。** 事务内的删除在墓碑写成之后，把删除审计行作为提交后闭包尽力写，失败只记日志；删除钩子在租户尚未成为墓碑时，于写墓碑之前写一行强制档审计，审计写不进即返回 `ErrCleanupIncomplete`，租户仍在册，重试补完（REQ-tenancy-048）。
- **每次调用幂等地核对并补齐，但不覆盖运营者的决定。** 租户行（不存在时经 `Create` 建，已存在则读回，读回前先经 `EnterRegistered` 追平本副本的名册快照）；账户在该租户的成员关系（已有一行，不论状态，就不改写，没有才写）；租户内的租户管理员角色 `tenant-admin`（`Manager.PutRole`）；该角色的授予收敛到宿主声明的允许集（`Seeder.SeedGrants` 补入缺的，多出的撤销）；账户到该角色的绑定（`Manager.PutBinding`，缺才写）。账户创建时的建立与提交后的 `ensure` 走同一段幂等逻辑；某一步失败时前面各步留着，下次调用补完。
- **个人租户的 `tenant-admin` 权限集不含成员管理动作。** 允许集由宿主在代码里显式列出，内容是个人租户该有的业务资源集合；成员管理、邀请、身份提供方管理与服务账户管理不在其中：授予它们会让每个账户能邀请他人、管理 SSO、建立服务账户，而个人租户是单人空间（[ADR-authn-service-account-tenant](../../adr/adr-authn-service-account-tenant.md)）。允许集由宿主声明而不由目录推出，进程之后新声明的租户级权限因此不会自动进入个人租户。**允许集从业务允许集与治理集的交集派生**：`(personalBusinessPermissions ∩ authz.Catalog.TenantGoverned()) − personalExcludedPermissions`，不单独维护一份可能与治理集漂移的清单。补齐把该角色与它的授予收敛到允许集：允许集之外的授予撤销，角色名收敛为 `tenant-admin`。已按旧口径建出的个人租户还带着 `owner` 角色；补齐在写 `tenant-admin` 角色与绑定、把授予收敛到允许集之后，删除 `owner` 角色及其授予与绑定，删除失败只在角色被标为内建时容忍（[ADR-tenant-administration](../../adr/adr-tenant-administration.md)）。这个角色不置 `builtin`：宿主用 `authz.Seeder` 补授予、用 `authz.Manager` 撤销允许集之外的授予，内建标记会拒绝后一条；业务租户的 `tenant-admin` 则由 seed 与 `tenant.Provisioner` 置 `builtin`；`personal-` 前缀的标识在 `tenant.Provisioner` 这条路径上也按个人域处置，不置内建。个人租户域的策略写另由宿主的 `authz.WriteGuard` 拒绝：角色、授予与绑定的每条管理面写路由在 `personal-` 开头的域上都答 403。成员关系的增加由允许集（本人）与租户域授权判定（他人）挡住；删除由 `authn.MembershipGuard` 拒绝：个人租户是单成员空间，任何一次删除都不成立。宿主的接口（`tenant.WriteGuard`、`tenant.Provisioner`、`authn.MembershipGuard`、`authz.WriteGuard`）都以标识前缀 `personal-` 认定个人域；前缀是宿主与它自己的服务端之间的约定，平台只收到普通租户标识，不为个人租户定义种类。宿主的 `authz.TenantLock` 不按前缀认定：它是判底的那把按租户锁，`authz.Manager.DeleteBinding`、策略模块的守卫与宿主自己的守卫都取同一个对象，多个守卫接同一对象时账户模块只取一次；宿主装配数据库级锁（PostgreSQL 会话锁），SQLite 用进程内实现。
- **租户框架不再触发建户。** 个人租户在账户创建时已经存在，框架只读本人租户清单，不调用建户，也没有失败后的建户重试。平台员工、普通成员与未验证账户的清单都含自己的个人租户；注册验证状态不决定空间是否存在，只限制可用能力。
- **个人组织的展示取服务端 `kind` 与账户显示名。** 本人租户读取的每一项带 `kind`，取值 `business` 或 `personal`；个人租户由公共模块建立，平台名册不记它（[ADR-tenant-self](../../adr/adr-tenant-self.md)、[design-tenant-personal](tenant/design-tenant-personal.md)）。`tenant.personal` 交付 `tenant.KindResolver` 并把它交给 `tenant.self`：解析器把账户标识与固定前缀派生的个人租户标识同这一行的 `id` 逐字比较，相等即 `personal`，否则 `business`。**解析器缺席时每一项视为 `business`**；承载个人租户的装配点名 `tenant.personal`，解析器随之在场。模块把派生个人租户标识的判定收口到 `TenantID` 与 `IsPersonalTenantID`，解析器与宿主侧按前缀拒绝的写保护都调用它们，不各自裸用前缀；`authz.WriteGuard` 与 `authz.WriteSettings` 也走这同一个判定，个人租户的策略写与设置写都被拒绝。前端按 `kind` 决定个人组织那一行渲染什么：这一行取登录账户的显示名，账户没有显示名时显示宿主的“个人组织”文案（zh-CN 与 en-US 各一键）：个人组织是账户本人的空间，用这个人的名字称呼它，名字之后不加个人标记。其余行渲染名称，名称从不翻译。组织行与子菜单不渲染管理入口，组织管理面的入口另由宿主从收窄后的声明派生（见下一条）。**按相等判定，不按前缀**：另一个账户的个人租户也可以出现在调用方的成员关系里，前缀会把别人的组织标成本人的。
- **组织管理面的入口由收窄后的声明派生。** 账户菜单的“组织管理”与首页卡片共用同一个判定，准入的强度拒绝除外：会话不是代为操作身份；当前租户既不是 `system` 也不是个人租户（`kind` 为 `personal`）；宿主按特性在场收窄 `organizationAdminRoutes` 后非空；调用方的租户域权限集至少持有其中一条声明的权限码。全部成立时，账户菜单在“账户设置”之后给出“组织管理”，指向第一条可打开的声明；组织管理区（路径在 `/organization/admin` 下）的侧栏第一项是“返回应用”，其后按次序平铺这些可打开的声明，当前组织由面包屑第一段表明。首页卡片指向第一条可打开的声明，卡片说明按 `Intl.ListFormat` 以同一次序列出这些页面。任一条件不成立时入口与卡片都不出现，只有一种例外：组织的准入要求拒绝了调用方的会话（需加强认证或需企业单点登录）时，账户菜单的“组织管理”与首页卡片都保留，菜单入口外观与准入通过时相同，指向组织管理区的根路径，那里渲染说明拒绝的页面，区域侧栏只有“返回应用”与一项“组织管理”。**读失败时是未知的回答而不是否定**：判定依赖的本人租户读取、租户种类、特性文档与租户域权限集失败时，两个入口同样不出现，组织管理面的直达访问渲染带重试的失败页，不按否定结论重定向到租户首页；只有落定的回答才触发页面级回退。**准入的强度拒绝是回答，不是读失败**：租户域权限集的读取被准入层以 401 拒绝且问题码是 `insufficient_user_authentication` 或 `sso_required` 时，首页卡片保留并指向第一条在场的声明，区域侧栏只保留“返回应用”与“组织管理”一项（拒绝期间读不到可打开的声明）；组织管理面的任何路径渲染点名该组织与要求的说明页，不给重试。多因素要求的说明页给一个按钮打开 account-ui 的加强认证对话框，并声明被拒的是多因素要求（`requiresMultiFactor`）：账户没有因素时，对话框第一次打开就指向账户的安全页，不要求再证口令；加强认证成功后重读权限集，放行后渲染原路径。SSO 要求的说明页只给重新登录的出口，不打开对话框、不列本地两步验证方式（REQ-security-038）。入口只是示能，页面仍由权限守卫按精确命中的声明判定（[admin-ui](web/design-web-admin-ui.md) 的“入口的派生”）。**自助创建组织的入口另由 `org.create` 派生。** 账户菜单组织子菜单的底部与首页卡片各给出一个到 `/organizations/new` 的入口，只在 `org.create` 特性在场且会话未代为操作时出现；它不要求当前租户是业务组织，也不要求租户域权限。
- **账户菜单的第一行是当前组织，其他组织在它展开的子菜单里切换。** 组织行放在账户菜单的组织节里，组织在同一处切换（REQ-tenancy-022、[ADR-web-shell-areas](../../adr/adr-web-shell-areas.md)）。列表就是本人租户读取的应答，按标识升序原样渲染。第一行陈述当前组织：首字块与菜单项图标对齐，显示名放不下时截断；账户有其他组织时它是展开子菜单的菜单项，点击或 `ArrowRight` 在主菜单右侧打开子菜单，`ArrowLeft` 或 `Escape` 关闭子菜单。视口宽度低于主题的 `sm` 断点时，子菜单不向右弹出，改在组织行下方、主菜单纸面之内原位展开，组织行的箭头随展开状态朝下或朝上；展开后焦点落在子菜单第一项，方向键只在子菜单内移动，`Escape`、`ArrowLeft` 或再点一次组织行都收起子菜单、把焦点还给组织行，主菜单保持打开；账户行弹出的主菜单按展开后的高度重新定位，不越出视口。子菜单列出其余组织，每个组织一行、当前组织不在其中，同一件事只说一次，底部是自助创建组织的入口（见上一条）；选中一个组织或点创建入口后子菜单与主菜单一起关闭，窄视口的临时抽屉也随之关闭。账户只有一个组织时第一行是上下文而不是控件，不可点，也不画展开标记。账户没有任何组织时，宿主提供创建入口的，第一行照常带子菜单，子菜单里只有“创建组织”；没有创建入口的，不渲染这一行，不留写着“组织”的占位。个人组织只显示名字，不带标记；第一行的名字被截断时，以提示气泡给出全名。子菜单的组织行由公共包的 `TenantMenuItems` 渲染，示范用 `leading` 放组织首字块。当前租户尚未确定（身份未落定、代为操作的授予组织未落定，或组织列表与特性读取尚未落定而没有任何租户可指）时不渲染这一行，落定后才渲染。当前组织不出现在候选行里，候选行的选择守卫也会在任何回调之前返回（REQ-tenancy-035、REQ-tenancy-036）。当前组织落不出来时，第一行的标签是宿主的“组织”文案（REQ-tenancy-037）。平台员工经决策接口进入一个自己不是成员的租户时，清单里没有这个租户：宿主从平台名册读的名称缓存补一行当前组织，让第一行能命名它、也能离开它；缓存里没有那个名称、或平台名册读不在装配里时，第一行显示宿主的“组织”文案，这是既有的一条已知限制。**名册读失败时**，组织行下方给出这条读的非阻塞失败说明与重试：组织只有一个、第一行不可点时同样给出，否则这条故障就没有一处呈现；当前租户不因此改变；失败不改变“谁是谁的成员”，只让不在本人清单里的组织暂时无法命名。切换仍按“切换租户逐出离任租户的缓存”那一条逐出离任租户的查询子树。
- **当前租户的落定。** 路由点名了一个租户时以它为准，邀请接受成功时以被接受的租户为准，组织子菜单的选择不覆盖它们。没有这些时按次序取第一个能成立的：本设备为该账户记住的组织，条件是它在本人租户清单里或已在平台名册的名称缓存里；本人租户清单里第一个不是个人租户的行；没有这样的行时取清单第一行；清单为空时当前租户未知。**所选组织按账户记在设备上（REQ-tenancy-084）。** 当前租户经账户菜单的组织子菜单提交为某个组织、且会话不是代为操作身份时，宿主把它的名称写进本地存储的 `demo-web.current-organization:<账户标识>`；租户区框架与管理后台区的落定读同一个键，整页刷新或从管理后台返回应用都恢复到它。代为操作期间既不读也不写。会话结束不清除它：同一账户下次登录照样恢复，别的账户读不到它，因为键按账户区分。本地存储读写抛出或值不可用时按没有记录处理。整页刷新时名称缓存还是空的，记住的组织只在平台名册里时按其后的规则落定，不等名册读完。记录不写服务端（[ADR-web-shell-areas](../../adr/adr-web-shell-areas.md)）。平台名册读不参与落定：它是平台员工的名称来源，只在平台权限集持有 `tenant.read` 时读，读失败只是故障。落定的当前租户必须落在组织行能命名的那一份里：清单里的行由清单给出名字，平台名册的名称缓存只补当前租户不在清单里的那一行（平台员工进入自己不是成员的租户）；一个既不在清单里、名称缓存也没有的租户会让调用方落进既无法命名、也无法离开的租户，而它的每个租户域请求都被拒绝。
- **本人租户读取的时机与失败。** 已认证时读一次，代为操作期间也读：服务端把应答收窄到授予的租户，清单因此成为整页重载后命名当前租户的唯一来源（见“代为操作期间的壳”）。身份变更（`applyIdentityChange`）、补齐个人租户后与邀请受理成功后重读；会话结束时连同当前租户与名称缓存一起清空。切换租户不重读：清单只取决于身份，不取决于当前租户。读失败且已有落定的清单时保留它；没有落定的清单时当前租户保持未知、租户作用域的读保持禁用，组织行按它的属性渲染（见“租户清单为空或读不到时”）。
- **切换租户逐出离任租户的缓存。** 租户是请求的路由事实，不是会话操作：组织子菜单只把选中的租户标识报告一次，宿主随即改自己的路由与租户上下文。每个租户作用域的读都按租户标识分键（auth-core 的 `tenantQueryKey`），所以宿主在切换时用切换之前读到的离任租户标识调 `evictTenantQueries`，把该租户的整棵子树逐出；新租户的标识不逐出任何东西。当前租户未知（`null`）到某个租户的落定不是切换，不逐出。
- **账户菜单的两个表面是同一份菜单。** 页头的头像与侧栏底部的账户行是同一份菜单的两个表面，宿主按布局选用其一：两处从同一份条目清单渲染，内容因此一致。租户区的菜单自上而下分节：结束代为操作（进行中时才有，排在最前）、当前组织（组织行，见“账户菜单的第一行是当前组织”一条）、消息通知、账户设置连同组织管理与管理后台、退出登录。消息通知在特性 `notification.inbox` 在场时出现，并带未读数；账户设置进账户区的第一页；组织管理与管理后台的出现条件见“组织管理面的入口由收窄后的声明派生”与“宿主侧的特性读取”表，代为操作期间两者都不出现；转移请求不在菜单里单列。管理后台区的菜单依次是消息通知、账户设置与退出登录：返回应用是区域侧栏的第一项，不在菜单里。节与节之间恰好一条分隔线，菜单的开头与结尾没有分隔线。页头栏本身不放通知铃、管理后台入口或返回应用的链接。账户菜单项的键盘焦点框向内收 2px，免得被菜单纸面裁掉；这条规则写在宿主的 `accountMenuPaperSx`，不在 ui-kit 主题里。**侧栏形态只渲染账户行**：该形态把页头的用户槽放进抽屉纸的底部行、正落在账户行之下，两个触发器会在同一角叠成一对，因此这一形态不渲染用户槽（常量取 `both` 时也一样），代为操作期间该槽只为身份指示保留。**未读数只画在租户区的账户触发器与菜单的“消息通知”一行上**：触发器展开时以 `aria-controls` 指向菜单，端到端用例据此区分账户菜单与组织子菜单。触发器的徽标对无障碍树隐藏，可及名带上“N 条未读”；菜单行的数字画在标签之外、对无障碍树隐藏，这一行的可及名以可见标签开头并带“N 条未读”（[REF-wcag21](../../references.md) 的 Label in Name）。管理后台区的账户头像与菜单的消息通知行不显示未读数，也不画未读徽标。
- **三个区域各有自己的侧栏，应用侧栏只列业务路由。** 应用侧栏只列宿主的业务路由，从“首页”开始（[ADR-web-shell-areas](../../adr/adr-web-shell-areas.md)）。路径在 `/account` 下时，侧栏是“返回应用”加四个账户分页：个人资料、密码与安全、登录会话与偏好设置；四条声明在页面表里带标签与图标，导航项由 route-kit 的 `useNavItems` 派生，选中态按最长匹配落在当前分页上。`/account` 自身的声明仍带标签但不进导航，它重定向到 `?section=` 指名的分页，没有时到档案分页。路径在 `/organization/admin` 下时，侧栏是“返回应用”加组织管理各页的平铺（见“组织管理面的入口由收窄后的声明派生”）。管理后台区的侧栏第一项同样是“返回应用”，经 `AdminShell` 的 `leadingNavItems` 给出（[admin-ui](web/design-web-admin-ui.md)），其后是管理导航。“返回应用”都指向租户区首页。
- **通知、转移请求与管理后台不在侧栏里。** 消息通知取 notification-ui 的声明，特性 `notification.inbox` 在场才出现，是账户菜单的一行。转移请求没有菜单或侧栏条目，也没有列表页；入口是通知页收件箱之上的“待处理的所有权转移请求”一节，详情声明不带标签，详情页的面包屑回到通知页。管理后台入口是账户菜单的一行，出现条件见“宿主侧的特性读取”表，代为操作期间不出现。
- **页头的颜色模式与租户切换确认。** 两个页头都不提供颜色模式切换：租户区的 `headerActions` 为空，管理后台的同一槽只在账户菜单采用页头形态时放这份菜单，采用侧栏形态时同样为空。颜色模式在账户偏好页选：`ColorModeSection` 读写账户的 `color_mode`，写入成功后宿主把偏好交给 `AppThemeProvider` 并更新设备键 `demo-web.color-mode`；启动时该键是首屏值、缺省为 `system`，账户值非空时以账户值为准（[ADR-web-color-mode-preference](../../adr/adr-web-color-mode-preference.md)）。租户切换不画可见的确认文本：选中之后两层菜单都关闭，再打开账户菜单时第一行已是新组织；确认文本只播报（`TenantSwitchAnnouncement` 的缺省 `visually-hidden`），`role="status"` 区域由账户菜单的触发处挂在菜单之外、从首次渲染起存在，切换后仍播报。
- **账户的颜色模式在各区同样同步。** 读回账户值的一侧是 `ColorModeSync`，挂在 `DemoApp` 根部而不在租户框架里，直接在管理后台登录、组织管理面与框架之外的页面因此同样按账户的颜色模式呈现（REQ-presentation-016、REQ-presentation-039）。它在会话已认证且不在代为操作中时挂载；档案读回后，档案的 `account_id` 是快照主体、`color_mode` 非空且与当前偏好不同时，把它交给 `AppThemeProvider` 并写设备键 `demo-web.color-mode`，同一个值只应用一次，此后用户在偏好页的选择不会改回。代为操作期间不挂载：档案读到的是被代账户的值，界面与设备键都沿用运营者在本设备上的选择，代为操作中整页刷新时首屏也取这个设备键。代为操作结束后重新挂载，按运营者账户的值同步。账户标识的判定针对到期：到期之后一个 `authn.session.check-ttl` 内服务端仍可能按代为操作作答（见“代为操作期间的壳”的“到期”），这期间重读进缓存的是被代账户的档案，快照翻回运营者时这份档案标识不符，不予应用，等运营者的档案读回再判定。
- **登录后应用账户的界面语言。** i18n 实例在页面加载时创建（[i18n](web/design-web-i18n.md) 的“起始语言的协商”），那时多半还没有登录，协商链的档案语言一层由宿主在登录后补上（REQ-presentation-001、REQ-presentation-044）：`DemoApp` 根部的 `ProfileLanguageSync` 在会话快照已认证、不在代为操作中、且 `principal.locale` 匹配实例受支持的语言时，先看链上更高的两层，地址的 `lang` 参数与设备槽位 `speed.locale` 都没有给出受支持的语言，才以不持久化的 `switchLanguage(i18n, locale, null)` 应用账户语言。设备槽位只由偏好页的人工选择写入，账户语言因此从不落到设备上。同一账户的同一语言只应用一次，此后用户在偏好页的选择不会被改回。会话离开已认证时，若它应用过账户语言而设备上仍没有语言选择，就以同样不持久化的方式切回应用之前的语言，会话结束后回到的登录页因此按设备语言呈现。代为操作期间不应用，因为快照的主体是被代的账户。组件挂在根部而不在租户框架里，管理后台区与组织管理区同样生效；整页刷新时首帧按设备语言渲染，会话恢复之后才切到账户语言。
- **注册完成后的落点。** 口令注册成功并自动登录后落在账户页的验证节 `/account?verify=1`，与个人租户是否启用无关。注册模式下经短信渠道登录成功时，启用个人租户的部署落在租户区首页，未启用的落在账户页 `/account`；经社交或企业提供方开户的会话由回调路由落在租户区首页。开户一步已经取得用户名与口令（社交首登），或取得用户名、可选的显示名与口令（短信首登），或只取得用户名（企业即时开通）；账户的登录方式、口令与联系方式由账户页呈现和修改。

### 代为操作期间的壳

决策见 [ADR-web-impersonation-shell](../../adr/adr-web-impersonation-shell.md)。开始代为操作后会话的主体是被代为操作的账户，网关只把代为操作身份放进准入层所守的端与登记为可代为操作的路由；管理后台的入口与页面按生效账户的权限集决定，被代为操作的账户不持平台域权限，管理后台因此在代为操作期间不可达（[design-authn-impersonation](authn/design-authn-impersonation.md)）。示范在租户框架里给出下列几部分。

- **横幅。** `TenantFrame` 把 auth-ui 的 `ImpersonationBanner` 经 `ProductShell` 的 `banner` 槽挂在应用栏之下，始终挂载（[auth-ui](web/design-web-auth-ui.md)、[product-shell](web/design-web-product-shell.md)）。`impersonation` 非空当且仅当快照的 `impersonating` 为真。`subject` 取快照 `principal` 的显示名，没有显示名时取账户标识；`tenant` 与 `expiresAt` 取自代为操作状态读（`GET /api/v1/auth/impersonation`）应答里 `grant` 对象的 `tenant` 与 `ends_at`，`tenant` 就是租户标识，因为租户名册读属平台管理面、代为操作期间不可达。状态读只在 `impersonating` 为真时启用，没有代为操作的访问者不发这条读。`impersonating` 为真时该读答 200 而不带 `grant`，是已落定的“已无代为操作”，与 admin-ui 同一规则，宿主据此以结束方式调用 `applyIdentityChange('ended', { ending })`，结束方式按下面“结束后的落点与提示”判定；重读由查询客户端缺省的标签页重新可见重读承担（每项 `staleTime` 为 0；该重读只在标签页由隐藏变为可见时触发，窗口失焦再得焦不触发），本设计不另加轮询。其余失败读不到时，`tenant` 与 `expiresAt` 缺省，横幅与结束控件照常。横幅覆盖租户框架内的页面：邀请落点是公开落点页，渲染在租户框架之外，不挂横幅；管理后台框架不挂横幅：被代为操作的账户不持平台域权限，管理后台区按平台权限集为空重定向到租户区，管理后台框架不会在代为操作期间渲染。
- **横幅的收起、应用栏的身份指示与账户菜单的结束项。** `TenantFrame` 把 auth-ui 的 `ImpersonationNoticeProvider` 挂在 `ProductShell` 之外，三个部件从同一个提供者读：`banner` 槽里的横幅、`userMenu` 槽里账户菜单之前的 `ImpersonationIndicator`（代为操作期间账户菜单的组织行只陈述授予的组织，见下面“当前租户”）、账户菜单里的 `ImpersonationEndMenuItem`。收起状态由提供者持有，是内存状态，不落任何存储，整页重载复位为展开；复位的时刻与不复位的情形由 auth-ui 的“代为操作横幅”给出，宿主只负责给出它们的输入：`grantId` 取状态读 `grant.id`，`identityKey` 取快照主体的账户标识加宿主的身份变更代数。结束尝试是宿主持有的一个 `useWriteFeedback` 作用域（`useImpersonationNoticeState`）：横幅的结束控件与菜单项都只调它的 `onEnd`，`pending` 与 `failureCode` 由它派生后交给提供者；交给提供者的 `endedMessage` 是下面“结束后的落点与提示”里那句结束陈述。菜单项的文案取 auth-ui 的 `impersonation.end`，在途时取 `impersonation.ending`。**账户菜单触发器的可及名把可见的首字母一并念出**：触发器的可见文本是头像里的首字母，头像以装饰模式渲染只让它退出可及树，不改变无障碍检查量到的可见文本，可及名不含它即判 `label-content-name-mismatch`（[REF-axe-core](../../references.md)）；可及名因此取“首字母 + 显示名”，读屏把它读作“TU 张三”。触发器仍承担唯一播报（见 [layout-kit](web/design-web-layout-kit.md) 的头像）。
- **一个身份变更动作。** 宿主绑定 `applyIdentityChange(change, landing?)`，`change` 是 `started` 或 `ended`，`landing` 只在宿主自己的结束路径上给出，带结束方式。它依次：整体逐出查询缓存，与会话结束的缺省策略是同一个动作（[product-shell](web/design-web-product-shell.md)）；调用会话的 `restore()` 重读主体与 `impersonating`；重读依赖身份的宿主状态，即两域权限集（它的读取以主体、`impersonating` 与当前租户为键，键变化时在读取自己里先置回未知、再按“宿主侧的特性读取”的门控重读；置回未知不由本动作直接做，否则 `restore()` 挂起或被拒时权限集停在未知，管理后台区一直转圈）、当前租户（见下）与租户区的实时订阅（订阅按生效账户登记，身份变更后以变更代数重建 `NotificationStreamProvider`，使它重新按新的生效账户连接，[notification-ui](web/design-web-notification-ui.md)）。`started` 时先记下发起页，再把页面带到租户区首页；带 `landing` 的 `ended` 在重读读到不再代为操作后把页面带回发起页，admin-ui 代为操作页经 `onImpersonationChange` 报告的 `ended` 不带 `landing`，不导航（见下面“结束后的落点与提示”）。结束后停在原地会让被代为操作账户的页面原地换成发起者自己的内容，例如账户安全页上的口令卡，此时动手就改到了自己身上（[ADR-web-impersonation-shell](../../adr/adr-web-impersonation-shell.md)）。`restore()` 保留已附上的权限集，也不自行得知身份变了，所以两域权限集的读取以主体、`impersonating` 与当前租户为键，快照翻转即触发，不依赖特性态的变化；身份与当前租户都没有变化时权限集保持原样。调用方是横幅的 `onEnd`、admin-ui 代为操作页的发起与结束（经 `onImpersonationChange` 接入，[admin-ui](web/design-web-admin-ui.md)）与到期。本动作在写入落定之后、在该次尝试之外调用，它的失败被包住，不改判已落定的写入；横幅的 `onEnd` 在结束请求落定时兑现，结束请求答裸 404 也当成兑现，不等待本动作。本动作不逐出代为操作状态读自己的查询；状态读落定为不带 `grant` 而触发的身份变更每个代为操作区间只做一次，做过之后快照仍为代为操作，就走与“到期”相同的有界重读，不靠状态读自己重发，否则状态读新的一次不带 `grant` 的应答会再触发本动作而成为紧循环。该查询在读取停用、区间结束之后由它的读取钩子逐出，下一个区间从一次新的读开始；上一个区间已结束的 grant 不会留在缓存里，被管理后台代为操作页这类无守卫的读取当成当前代为操作。本动作的标识在租户框架的整个生命期内稳定，不随路由变化，否则换页会重新触发到期的定时与重读。
- **当前租户。** 代为操作期间租户名册读被网关拒绝（平台管理面不登记为可代为操作），当前租户取代为操作状态读的 `grant.tenant`（名称），直接作为租户域请求的路径名；本人租户读取照常发出，服务端把应答收窄到授予的那个租户，用于组织显示名与归属。状态读落定之前当前租户保持未知，租户作用域的读保持禁用。开始代为操作之后新挂载的租户框架从未知开始，不取模块级单元里运营者的租户，否则状态读落定之前会有一次读带着运营者的名称发出、一条订阅按运营者的租户登记。名称随授予一并给出，整页重载或新开标签页因此仍能进入它。结束代为操作后当前租户重新由本人租户读取决定。代为操作期间账户菜单的组织行只陈述授予的组织（REQ-tenancy-038）：代为操作限定在一个租户，本人租户读取的应答也只剩那一项；当前租户落定且在这份清单里时，组织行以这一项的显示名渲染成不可点的上下文行，没有子菜单，也不给创建组织的入口，与横幅陈述的是同一个组织；授予的租户不在清单里时，组织行显示授予的租户标识，与横幅一致。状态读落定之前当前租户未知，这一处不渲染：此时渲染只能落成宿主的“组织”文案，与横幅相矛盾（[tenancy-ui](web/design-web-tenancy-ui.md)）。身份未落定时同样不渲染：从代为操作结束到本人租户读取重新落定当前租户之间是这段窗口；落定之后恢复为可展开的组织行。不是由代为操作结束引起的未知（例如清单读失败）不在此列，组织行照常显示宿主的“组织”文案。
- **到期。** 横幅给出 `expiresAt` 时，宿主在该时刻以结束方式 `expired` 调用 `applyIdentityChange('ended', { ending: 'expired' })`。代为操作记录的有效性判定按 `authn.session.check-ttl` 缓存（缺省 5 秒、取值域 0 到 60 秒），到期没有可发的事件，所以到期之后最长一个 `check-ttl` 内服务端仍可能按代为操作处理，`restore()` 可能仍读到 `impersonating` 为真。读回仍为真时，宿主按固定的短间隔再读，总时长不超过 `check-ttl` 的上界；上限内仍为真则停止重试，横幅与结束控件保持可用，等下一次标签页重新可见的重读。定时取自浏览器时钟，与服务器时钟的偏差由这个有界重试吸收。
- **结束后的落点与提示。** `applyIdentityChange('started')` 在逐出缓存之前，把当时地址的路径与查询串记进会话存储键 `demo-web.impersonation-origin`：只存于当前标签页，整页重载仍在，只收以单个 `/` 开头的应用内路径；存储读写抛出时当作没有记录。代为操作期间宿主在内存里记下授予的租户（状态读 `grant.tenant`）与横幅的 `subject`。宿主自己的结束路径带结束方式：横幅与菜单的结束尝试兑现（含裸 404）为 `ended`；到期定时触发为 `expired`；状态读读到已无代为操作时，浏览器时钟已过 `expiresAt` 为 `expired`，否则为 `elsewhere`（别的标签页结束、被撤销、会话或成员关系失效）；有界重读沿用第一次的取值。重读读到 `impersonating` 为假之后，宿主一次做三件事：在根部的身份变更上下文里放一条结束提示（结束方式与 `subject`）；把页面带到记下的发起页，发起页在管理后台区而查询串里没有 `tenant` 时补上授予的租户名，admin-ui 的按租户寻址页面据此选中它（[admin-ui](web/design-web-admin-ui.md)）；删去会话存储里的记录。没有记录（例如在新开的标签页里结束）时落到租户区首页。读回仍为真时不导航，留给有界重读，否则管理后台区会按代为操作身份把页面重定向回首页；每个代为操作区间只落地一次。结束提示由 auth-ui 的 `ImpersonationEndedNotice` 渲染，租户框架放在 `banner` 槽里横幅之后，管理后台框架放在内容区顶部、与回调落点提示同一处；它留到操作者关闭它、落地之后路由的路径再变化、下一次开始代为操作或主体变化为止。交给提供者的 `endedMessage` 与这条提示同一句，代为操作消失时由横幅的常驻区域播报，提示本身不再播报。焦点按 route-kit 的导航落点落在新页面的标题上；发起页就是当前页面、没有发生导航时，提示以 `focusOnMount` 接住焦点。当前组织由本人租户读取与设备记住的组织决定，与落点无关。
- **身份变更窗口里的中间态。** 通则：由写入的结果直接得出的陈述跟随写入，依赖重读到的事实的陈述跟随重读。代为操作的结束落定（含裸 404）之后、快照翻转之前，宿主把横幅的 `impersonation` 置为 `null`，不等快照：用户点了结束并成功，横幅就不该再说“代为操作中”。组件不变，`null` 时它只留 live region，宿主给出的结束陈述在这里立即可闻，结束控件随横幅一起撤下，应用栏的身份指示与账户菜单里的结束项在同一时刻撤下，都不会再引发一次无谓的 404。置空持续到重读读到 `impersonating` 为假，或有界重读用尽而快照仍为真；重读与“到期”同一间隔与上界，因为各副本对记录有效性的缓存使显式结束之后的重读同样可能晚一个 `check-ttl`。后一种情形放开置空，横幅回到由快照驱动，它的结束控件把裸 404 当成兑现并再次触发身份变更，由此收敛。开始代为操作没有对应的置空：横幅需要重读之后的主体与状态读，开始落定到重读落定之间宿主保持原样。当前租户、平台权限集与主体这些依赖重读的事实在窗口内按未知渲染，不另造过渡态。
- **账户页在代为操作期间只读凭据。** 快照的 `impersonating` 为真时，档案分页与安全分页各在内容区顶部给一条说明：档案分页说显示名可以改、邮箱与手机号只能查看，安全分页说密码、登录方式、两步验证与社交账号只能查看。宿主自己的写入入口随之不渲染：安全分页口令行的展开按钮，档案分页邮箱块与手机块的“添加”和手机行的“删除”；`ContactVerificationSection` 在代为操作期间不挂载。account-ui 的凭据节自行收起写入控件（[account-ui](web/design-web-account-ui.md)），服务端的拒绝见 [authn-impersonation](authn/design-authn-impersonation.md)。
- **开始代为操作时覆盖轮换窗口：暂停宿主的读，并打开会话的身份过渡窗口。** 开始代为操作是唯一轮换会话令牌的身份变更，写入落定时仍在途的、带旧令牌的请求会被拒绝。宿主把这段处理的入口接在 admin-ui 的 `onImpersonationStarting` 接口上：代为操作页在发出开始写入之前同步调用它，写入被拒、被加强认证拦截或抛出时调用它返回的放行；写入落定的情形由身份变更动作落定后放行，宿主卸载时也放行，真实离线的客户端放行后仍保持离线：每条路径只放行一次。接到调用时宿主先调会话的 `beginIdentityTransition()`（[auth-core](web/design-web-auth-core.md) 的“外部接口契约”的“会话”），再取消全部在途查询，并把新查询的发出暂停（查询客户端的在线管理器）；放行时一并关闭该窗口。窗口保证即使某个读绕过了取消与暂停（effect 里的直接读、取消未及落地的 401、会话自己的读），它在旧 cookie 下读到的“无人登录”也不会把本地会话改为匿名：静默恢复丢弃那个应答，原请求保留自己的 401；放行之后的下一次读落定新身份。暂停落在调用之后的一个任务，因为页面在同一轮里紧接着发出开始写入，立即暂停会把这条写入本身停住（缺省网络模式下写入同样排队等待在线），而它正是要放行的那条：暂停要挡的是写入之后才会发出的读。范围只含经查询客户端发出的读，不含 effect 里的直接读、会话自己的读与实时订阅的重连。结束代为操作不轮换令牌，不暂停读，也不打开窗口。

### 注册与开户落点

决策见 [ADR-authn-signup](../../adr/adr-authn-signup.md)。登录页是 auth-ui 的 `SignInScreen`，注册入口由它按发现文档给出：`signup.enabled` 为真，且 `signup.password.enabled` 为真或至少一个可见方法带 `opens_account` 时显示（[auth-ui](web/design-web-auth-ui.md)）；示范不自造注册入口，也不在文案里断言注册可用。重定向类与企业类方法的授权地址由登录页在当前窗口导航，流程的 `return_to` 是 `/sign-in/callback`，提供方的一次往返因此落回示范自己的回调页。

- **口令注册成功后落在账户页的验证节（REQ-signup-028）。** 注册表单提交用户名、邮箱与口令（邮箱必填，确认口令只在客户端比较）；注册不建立会话，前端随后以同一凭据起一次口令登录。`SignInView` 的 `onSignedIn` 收到 `mode: 'register'`、`channel: 'password'` 时导航到 `/account?verify=1`；自动登录被拒时退回登录表单并预填用户名，账户已经建成。这个落点与登录屏所在的落点无关：嵌入邀请落点、管理后台会话门的登录屏同样把刚建成的账户带去账户页，因为地址尚未证明，验证节就是证明它的地方。注册屏由邀请落点就地打开时，`SignInView` 在导航前把该邀请路径记进本标签页的会话存储；账户页在 `?verify=1` 落地、档案为 `verified` 时清掉记录并回到该路径，邀请仍可受理。邀请令牌是链接的持有凭据，只存在会话存储里，不进 URL 查询、请求、日志或任何服务端记录。其它位置的口令注册没有可回的目标，验证完成后停在账户页。
- **账户页的验证节与持续验证提示。** `/account` 自身没有页面：它落地为重定向，带着来访者的查询跳到档案分页 `/account/profile`（`?section=` 指定其它分页时跳该分页），档案分页因此承载 account-ui 的 `ContactVerificationSection`，受会话门保护；`?verify=1` 落地时给它传 `autoSend`：未验证且有目标邮箱时自动发送一次验证码；`?change=email` 落地即展开更换表单，不自动发送；普通访问不传 `autoSend`，只在用户点击时发送。`verification.state` 是账户注册验证状态的读取接口，不是 `signup_state` 列的投影：`none` 是没有邮箱、`pending` 是有邮箱而没有一条已证明的、`verified` 是已有一条证明。判定与账户来源无关，所以管理员预置的 operator 带着未证明邮箱时同样读 `pending`。`TenantFrame` 与 `AdminArea` 在应用栏之下挂同一条持续验证提示（`role=region`，不是 live region；管理后台区经 `AdminShell` 的 `banner` 槽挂），读 `GET /api/v1/auth/me` 的 `verification.state`：`pending` 时显示目标邮箱、去验证与更换邮箱，验证完成后消失；`none` 时只对运营者显示添加邮箱的提醒，写明账户还没有邮箱地址，只给“添加邮箱地址”一个入口，不说账户受限，账户有了邮箱后消失。这里的运营者指快照的平台权限集非空且不在代为操作中的账户，平台权限集未知时按不是运营者处理，只有同一账户（以会话主体标识为准）重读权限而平台权限集暂为未知的期间沿用该账户上一次的判定，切换组织时提醒因此不会先消失再出现；提醒还要求特性 `authn.identifiers.email` 在场，缺席时没有添加邮箱的入口可去。提示不随会话内关闭而消失。“去验证”落在 `/account?verify=1`，从验证码一步开始；“更换邮箱”落在 `/account?change=email`，账户页据此让验证节直接展开更换邮箱表单；“添加邮箱地址”落在 `/account?add=email`，档案分页据此展开邮箱卡的添加表单：直接打开这个地址时焦点落在邮箱输入框，经横幅在应用内前往时焦点按导航落点规则落在页面标题。当前页已是某个动作的落点时，提示不渲染这个动作：横幅读当前地址，路径是档案分页且查询带该动作的落地参数即算在场，参数的先后与账户页相同（`change=email` 先于 `verify=1`，二者先于 `add=email`），其余动作与文案照旧。宿主用独立的 `contactVerificationPending` 判据（`verification.state === 'pending'`）决定是否显示验证提示，`none` 的提醒按上面的条件另行判定；验证状态与注册入口无关，管理员预置的账户也在其中。无邮箱的运营者不受管理面写入的限制（REQ-platform-admin-017），这条提醒不对应任何门控。
- **未验证账户与个人租户。** `verification.state` 为 `pending` 时账户创建之后同样建立个人租户（见“个人租户”），同时在应用栏之下显示持续验证提示；验证状态只限制账户在空间内可用的能力，不决定空间是否存在。验证通过后提示消失，租户与名称不变。未启用个人租户时不为账户建立个人租户：口令注册落在账户页的验证节 `/account?verify=1`，与个人租户特性是否启用无关；短信开户启用个人租户时落在租户区首页，未启用时落在账户页 `/account`。
- **邮箱解除限制，手机不解除（REQ-signup-026）。** 邮箱验证走标识节的自助回路（`POST /api/v1/auth/identifiers` 与 `/verify`）；手机验证走手机节的两步。手机是登录方式与额外安全因素，验证手机不解除注册限制：只有邮箱被证明才把注册验证状态转为已验证。
- **短信与社交开户的落点，以及邀请链接的例外。** 注册模式下经短信渠道登录成功时，启用个人租户的部署落在租户区首页，未启用的落在账户页 `/account`；这个落点只在登录屏是应用登录页本身时生效。登录屏由邀请落点就地打开时，短信注册与短信登录都不导航，留在原地址；会话翻转把落点页重新渲染成已登录的形态，邀请仍可受理。重定向与企业方法要替换整个文档去做一次往返：出发前把邀请路径记进本标签页的会话存储（令牌不进 URL 查询），`AuthCallbackPage` 收到成功回调时清掉记录并回到该路径，其它出发地的回调落租户区首页。这些渠道由 `authn.account.signup` 控制，与口令注册的开关相互独立。
- **注册建立账户，不建立业务租户的成员关系。** 开户不建任何业务租户的成员关系（[authn-account](authn/design-authn-account.md) 的“首登开户”），账户创建事务为它建好个人租户（见“个人租户”）；业务组织的自助创建由公共模块 `tenant.selfcreate` 提供，示范只装配它的配置与依赖，加入一个既有业务租户仍由管理员或邀请授予。
- **注册的可用性随装配。** 口令注册需要设置项 `authn.account.password-signup` 为 `open`，并装配邮箱验证通道（`authn.emailcode` 与一个 `pkg/mail.Sender`）；短信开户另需 `authn.account.signup` 为 `open` 与可用的短信载体。基线的装配与种子设置里这些都不具备，示范的登录页因此没有注册入口，装配了它们的部署才有。

### 宿主侧的特性读取

前端里只有宿主读特性态：示范经 auth-core 的 `useFeature`、`useFeatureState`、`featurePresence` 与 route-kit 的 `useHasRoute`、`presentDeclarations` 读取，再经属性或上下文组件交给能力 UI 包，能力 UI 包不调用 auth-core 的钩子（[ADR-web-feature-state](../../adr/adr-web-feature-state.md)）。特性缺席的控件隐藏；特性在场而调用者无权限的写入控件照常渲染，授权由服务端判定（[架构](../architecture.md#特性与前端定制)）。下表列出示范宿主按特性门控的全部位置：

| 位置 | 门控 |
|---|---|
| 账户页的 `PhoneSection` | 特性 `authn.phone` 在场才挂 |
| 账户页的 `MfaSection` | 特性 `authn.mfa` 在场才挂；可登记的因素种类由包内按 `mfa.factors` 过滤 |
| 账户页的 `IdentifiersSection` | `emailAvailable` 取特性 `authn.identifiers.email` 是否在场 |
| 租户区账户菜单的“消息通知”与它的未读数 | 特性 `notification.inbox` 在场才出现，缺席时不读未读数，菜单行、触发器徽标与计数都不出现 |
| `NotificationStreamProvider` | `enabled` 取“已认证且特性 `notification.stream` 在场” |
| `NotificationPresenceProvider` | `preferences` 取特性 `notification.preferences` 是否在场；`channels` 取 `notification.channel.email`、`notification.channel.sms` 中特性在场的那些所对应的 `email`、`sms` |
| 租户名册的读取（`TenantFrame` 与 `AdminAreaGate`） | 特性态为 `ready` 且特性 `tenant.admin` 在场才读；被 403 拒绝的普通成员没有平台名册可读，当前租户改由本人租户读取落定（管理后台区对非代为操作身份除外，见“管理后台区的当前租户落定”）；`ready` 而该特性缺席时当前租户只由本人租户读取落定；`pending`、`failed` 时当前租户保持未知，租户作用域的查询保持禁用 |
| 本人有效租户的读取（`TenantFrame`） | 已认证时读一次（代为操作期间也读，服务端收窄到授予租户），身份变更、补齐个人租户后与邀请受理成功后重读；不受特性门控；任何失败（含部署没有纳入 `tenant.self` 时答的 404）沿用该读自己的失败呈现，当前租户保持未知，不回退到占位清单 |
| 管理后台区的当前租户落定（`AdminAreaGate`） | 已认证且当前租户未定时读名册，落定其中第一个启用且不是个人租户的行，供两域权限集的读取带上租户名；读被拒、失败或名册没有这样的行时当前租户保持未知（代为操作身份例外：改取本人租户读取的第一项，即授予租户），区域照常按平台权限集判定 |
| 个人租户的展示（`TenantFrame`） | 本人租户清单里的 `kind` 与账户显示名决定个人组织那一行的文案；框架不触发建户，也没有失败后的建户重试；注册验证状态不是判据 |
| 注册模式下短信登录之后的落点（`SignInView`） | 启用个人租户的部署去租户区首页，未启用的去账户页 `/account`；登录屏由邀请落点就地打开时留在原地址，会话翻转把落点页重新渲染成已登录的形态 |
| 短信登录的落点（`SignInView`） | 不导航：会话翻转后当前地址自行渲染（租户区首页，或邀请声明命中的接受页） |
| 口令注册之后的落点（`SignInView`） | 一律去 `/account?verify=1` 的账户页验证节，与个人租户特性无关；注册屏在邀请链接上时该邀请路径记入本标签页的会话存储，验证完成后账户页回到它 |
| 重定向与企业方法的回调落点（`AuthCallbackPage`） | 从邀请链接或授权同意页出发的往返成功后回到出发的地址（记录在本标签页会话存储，读走即清）；其它出发地落租户区首页 |
| 平台权限集与租户权限集的读取（`platform-permissions.tsx`） | 特性态为 `ready` 且当前租户已落定时读调用方自身的权限读取路由（`GET /api/v1/authz/me/permissions`）；`pending`、`failed` 或当前租户未定时两域保持未知；读被拒或失败时两域挂空集 |
| 租户区账户菜单的管理后台入口与首页的管理后台卡片 | 持有平台权限、且管理后台声明经 `presentDeclarations` 收窄后非空时出现，与当前租户无关（[ADR-web-shell-areas](../../adr/adr-web-shell-areas.md)），代为操作期间两者都不出现；目标是第一条特性在场、且持有其权限码的管理后台导航项 |
| 首页的通知卡片 | `useHasRoute('/notifications')`：入口跟随目标页 |
| `AdminArea` | 给 admin-ui 的 `AdminShell` 传经 `presentDeclarations` 收窄的管理后台声明，以及取自 `featurePresence` 的 `hasFeature` |

账户页的验证节与验证提示不经特性门控：它们按本人档案的 `verification.state` 渲染，验证节在 `none` 时不出现。例外是 `none` 时给运营者的添加邮箱提醒，它要求特性 `authn.identifiers.email` 在场。

租户名册与两域权限集的读取以特性态为输入：特性态转为 `ready` 时各读一次；一次身份变更（`applyIdentityChange`）另是两域权限集、当前租户与本人有效租户的重读触发；当前租户落定或切换同样重读两域权限集：它的租户域集合是在请求解析到的租户里持有的那一份。特性态此时仍是 `ready`、没有发生转为 `ready` 的变化，重读仍受上表的门控约束。**本人有效租户的读取不以特性态为输入**：它是账户的事实，已认证即成立（代为操作期间照常读，服务端把应答收窄到授予租户），特性态 `pending` 或 `failed` 不改变它；它的任何失败（含部署没有纳入 `tenant.self` 时答的 404）让当前租户保持未知，不回退到占位清单。两域权限集的读取另以当前租户为门控：租户未落定时不发读，落定之后才读。账户页的 `PasswordSection` 不经特性门控，修改口令的路由由 `authn.login` 恒挂。

**示范的文案不断言装配。** 哪些登录方式可用由 `GET /api/v1/auth/methods` 决定，哪些功能存在由特性文档决定，文案不复述其中任何一项。登录页面向终端用户，不陈述部署运维的事实：第一个管理员账号怎样写入、仓库里有哪些开发文档，属于部署手册与示范的 README，登录页不提 `seed` 命令，也不指向仓库内的开发文档。

## 错误与失败语义

特性文档的取回、持有与失败分类归 [auth-core](web/design-web-auth-core.md)，带 `requires` 的声明在各特性态下怎样匹配归 [route-kit](web/design-web-route-kit.md)；本节只写示范宿主的呈现。

- **特性态为 `failed`。**
  - 租户区：带 `requires` 的页面渲染宿主交给 route-kit 的失败视图，带重试；门控的导航项与控件不渲染；不带 `requires` 的页面照常可用；租户框架的内容区顶部有一条带重试的提示，文案在示范自己的命名空间里，备 zh-CN 与 en-US。
  - 管理后台区：无框架的失败视图，带重试。
  - 两域权限集与当前租户保持未知，既不当作特性缺席，也不当作特性在场。
  - 重试成功、特性态转为 `ready` 后，两域权限集与租户名册各读一次，管理后台入口随之按“宿主侧的特性读取”出现。
- **特性态为 `pending`**，只在重试在途时出现：带 `requires` 的路径渲染等待视图，未登记的路径照常立即得到 404，门控的导航项不出现。
- **特性缺席的页面与不存在的路径走同一条代码路径。**
  - 租户区：`/notifications` 特性缺席与一条不存在的路径，都在租户框架内渲染 `NotFoundPage`。
  - 管理后台区：`/admin/sms` 特性缺席与 `/admin` 下一条不存在的路径，都在管理后台框架内渲染 `NotFoundPage`；当前地址没有命中在场的声明，侧栏不选中任何导航项，页面的返回链接指向管理后台概览 `/admin`，写作“返回管理后台概览”。管理后台声明全部特性缺席时，两者都落到租户区的 404，返回链接指向租户区首页。
  - 回调落点：见“租户框架与回调落点”。
  - 合一拓扑下，不落在 `/` 以外任何认领前缀之下、末段不带扩展名的深链接在 HTTP 层得到入口文档与 200（[webui](design-webui.md)），404 完全由前端渲染。
- **匿名访问者在两个区里看到什么只取决于区域、会话史与路径有没有声明，与特性无关**：租户区首访一条有声明的路径是登录页，首访一条整张路由表都没有声明的路径是带登录入口的 404 页（登录入口回到首页的登录页），会话中途结束后是原路径上的登录页，非主动结束时带会话已结束的说明；这台设备上曾有会话而整页加载时会话已经失效时，不论路径有没有声明，是带这句说明的登录页；管理后台区首访是登录页，这两种情形同样是登录页，按同一规则带说明；会话由重新登录出口结束时，两个区都是不带说明的登录页。有没有声明在整张路由表上判定，不经特性在场收窄（route-kit 的 `useHasDeclaration`）：匿名访问者读不到特性文档，一条可能因特性缺席而不在的页面仍按有声明处理、给登录页；路由表本就随前端交付，这个 404 不比登录页多透露什么。邀请落点是租户区之外的自有落点页，匿名访问者看到邀请摘要与登录、注册入口；授权同意页同样在租户区之外，匿名访问者看到嵌入的登录屏；渲染 `absent` 视图的回调落点仍在租户区里。
- **部署前提**：同一个源背后的全部 `serve` 副本跑同一条命令、同一份配置。`serve` 纳入日志功能，每个 `serve` 进程在 `Start` 写出一行特性集摘要，供运维逐副本比对；副本间不一致时的表现见 [feature](design-feature.md) 的非保证。

## 扩展点

- **业务模块**：使用者的模块落在 `server/modules/`，照 `pkg/` 的模块形态写（描述符加 `init` 登记），被 `main.go` 的命令树纳入。这是“加一个业务”在示范里的唯一动作。
- **命令组的叶子**：占位的组骨架供使用者按业务填一次性运维动作。
- **前端的业务页面**：经路由包的声明式注册接口接入（[web](web/README.md)）；页面依赖的后端接口随装配而变时，声明以 `requires` 列出对应的特性名（见“前端的页面表”）。
- **业务模块的特性**：业务模块以 `feature.Spec` 声明自己服务的特性，条件特性在 `Init` 中经 `feature.Board` 的 `Post` 报告；`gen` 写出的 `contracts/features.json` 随之含有它们，前端的特性名类型经登记接口增补（[feature](design-feature.md) 的扩展点、[api-sdk](web/design-web-api-sdk.md)）。示范自带的个人租户模块声明特性 `org.personal`；它在 `contracts/features.json` 里标为应用所有，平台包 `@speed/api-sdk/features` 的生成只取平台所有的项，应用所有的名字由应用内的模块增补并入前端的 `FeatureName`（[api-sdk](web/design-web-api-sdk.md)）。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 目录骨架与 `go.mod` | 已实现 | `starters/demo/server/go.mod`、`starters/demo/AGENTS.md` |
| 产品自带的构建入口 | 已实现 | `starters/demo/Makefile` |
| 无配置文件启动与默认值住在代码里 | 已实现 | `starters/demo/server/defaults.go` `platformDefaults`、`platformDefaultsDocument`、`seedDefaultsDocument`；`starters/demo/server/defaults_seed.go`；`starters/demo/server/host.go` `hostModule` |
| 编译期能力上限 | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/main.go` `serve` 的 `Include` |
| 本地开发回路（`make dev`、air、vite 与 `.env.example`） | 已实现 | `./Makefile` `dev`；`starters/demo/server/.air.toml`；`.env.example`；`.mise.toml` |
| Fly.io 部署（镜像、单机卷、容器入口与部署工作流） | 已实现 | `starters/demo/Dockerfile`；`starters/demo/fly.toml`；`starters/demo/deploy/entrypoint.sh`、`starters/demo/deploy/fly.yaml.tmpl`；`.github/workflows/deploy.yml`；`./Makefile` `fly` |
| 部署的人机验证配置：机制、Turnstile 凭据、主机名与 action | 已实现 | `starters/demo/deploy/fly.yaml.tmpl` 的 `humanverify` 节；`starters/demo/deploy/entrypoint.sh` 的 `DEMO_HUMANVERIFY_MODE`、`DEMO_HUMANVERIFY_PHONE_MODE`、`DEMO_TURNSTILE_SITE_KEY`、`DEMO_TURNSTILE_SECRET_KEY`、`DEMO_TURNSTILE_ACTION`；`starters/demo/server/deploy_template_test.go` `TestTheDeployTemplateCarriesTheHumanVerificationSection` |
| 命令树与部署栈 | 已实现 | `starters/demo/server/main.go` `commandTree`、`addStack`；`starters/demo/server/host.go` `hostModule` |
| 签名密钥的首次运行生成 | 已实现 | `starters/demo/server/signingkey.go` `ensureSigningKey`、`signingKeyPath`；`starters/demo/server/main.go` `run` |
| 平台基线（`serve`/`worker` 的点名集与配置样例） | 已实现 | `starters/demo/server/main.go` `baselineServe`、`baselineWorker`；`starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/testdata/` |
| 端到端装配（`e2e` 构建与端到端配置模板 `starters/demo/server/e2e/config.yaml`） | 已实现 | `starters/demo/server/web_bundle_e2e.go` `webBundle`、`webBundleRoot`；`starters/demo/server/e2e/config.yaml`；`starters/demo/web/e2e/global-setup.ts`；`starters/demo/web/e2e/fixtures/paths.ts` `E2E_CONFIG_TEMPLATE`、`BINARY_NAME` |
| 企业 SAML 方法由 `authn.sso.saml.enabled` 决定是否运行，默认运行的登录发现不含 `saml`；端到端装配打开它，走查以本地 SAML 身份提供方走 SP 发起登录 | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/capabilities_test.go` `TestTheDefaultRunOffersNoSAMLSignIn`；`starters/demo/server/e2e_sso_test.go` `TestE2ERunServesTheSAMLLoginMethod`；`starters/demo/server/e2e/samlsign`；`starters/demo/web/e2e/specs/journey-saml-sign-in.spec.ts` |
| 代为操作旅程的已满时长 TOTP 因素与 SMS 因素由端到端的种子命令写入 | 已实现 | `starters/demo/server/e2e/factorseed`；`starters/demo/web/e2e/global-setup.ts` |
| 端到端的窄装配在驱动前登记示范程序声明迁移的全部模块 | 已实现 | `starters/demo/server/internal/demomigrations` `Declare`；`starters/demo/server/e2e/factorseed`；`starters/demo/server/e2e_assembly_test.go` `withE2EDatabase` |
| 短信模板上线走查的审核结果取自日志载体的判定表，派发取通知夹具的周期派发 | 已实现 | `pkg/sms/log/log.go` `Approval`；`starters/demo/server/e2e/config.yaml`（`sms.log.approvals`、`sms.registry.poll-interval`、`demo.notification.enabled`）；`starters/demo/server/notification_fixture.go` `demoNotificationInterval`；`starters/demo/web/e2e/specs/journey-sms-template-rollout.spec.ts` |
| 通知接口的宿主侧授权与偏好收件人 | 已实现 | `starters/demo/server/notification.go` `notificationModule`、`notificationRoutes`、`wireDemoRecipient`；纳入见 `starters/demo/server/main.go` `baselineServe`；基线写入见 `starters/demo/server/demo_test.go` `TestTheNotificationSurfaceIsReachable` |
| `seed` 命令 | 已实现 | `starters/demo/server/seed.go` `seedModule`（`Init` 建立 system 租户）、`seedSchema`、`seedDatabase`、`seedTenant`、`seedMembers`、`seedAdministration`、`seedAdminMembership`、`seedBinding`、`seedSettings`；命令见 `starters/demo/server/main.go` `addStack` |
| `gen` 命令 | 已实现 | `starters/demo/server/main.go` `genModule`、`genDocument`、`featureVocabulary` |
| 已提交的 `contracts/api.json` 与本二进制合并文档的一致性测试 | 已实现 | `starters/demo/server/treecheck` `TestCommittedMergedDocument` |
| 已提交的 `contracts/features.json` 的新鲜度测试 | 已实现 | `starters/demo/server/treecheck` `TestCommittedFeatureVocabulary` |
| 基线 `serve` 的特性文档端到端（逐项等于基线集合、匿名 401） | 已实现 | `starters/demo/server/feature_test.go` `TestServePublishesTheFeatureDocument` |
| 前端产物的内嵌与托管（合一拓扑的 Go 侧） | 已实现 | `starters/demo/server/main.go` `webBundle`（`//go:embed dist`）、`webuiModuleName` |
| 前端应用本身（`web/` 的源码与构建） | 已实现 | `starters/demo/web/src/main.tsx` `bootstrapDemoApp`、`starters/demo/web/src/app.tsx` `DemoApp`、`starters/demo/web/src/routes.tsx` `routes`、`starters/demo/web/src/runtime-config.ts` `loadRuntimeConfig`；构建见 `starters/demo/web/vite.config.ts` |
| 应用自己的第二级契约生成 | 已实现 | `starters/demo/web/orval.config.ts` `appApi`、`starters/demo/web/package.json` `api:gen`、`starters/demo/web/scripts/orval-nodenext-fixup.mjs`；产物 `starters/demo/web/src/app-api/index.ts`、接口 `starters/demo/web/src/app-api/runtime.ts` |
| `api:gen` 一并写出 `contracts/features.json` 并调用骨架的特性名生成器 | 已实现 | `starters/demo/web/package.json` `api:gen`；`starters/demo/web/scripts/feature-names.mjs` |
| 前端页面声明的 `requires` 与名字成员断言 | 已实现 | `starters/demo/web/src/routes.tsx` `businessRoutes`、`invitationRoutes`（`satisfies` 收紧到 `FeatureName`）；`starters/demo/web/src/routes.test.ts` |
| 前端的组合次序：区域按路径前缀、先存在性后权限、权限码按精确命中 | 已实现 | `starters/demo/web/src/app.tsx` `AppFrame`、`AdminFeatureGate`、`AdminAreaGate`、`AdminRouteGuard` |
| 租户框架 `TenantFrame` 与回调落点的 `absent` 视图 | 已实现 | `starters/demo/web/src/app.tsx` `TenantFrame`；`web/packages/auth-ui/src/SocialCallbackHandler.tsx` `SocialCallbackHandler`；`web/packages/account-ui/src/BindingCallbackHandler.tsx` `BindingCallbackHandler` |
| 宿主侧的特性读取与特性态失败的呈现 | 已实现 | `starters/demo/web/src/app.tsx` `TenantFrame`、`AdminFeatureGate`、`RoutePresenceFailed`；`starters/demo/web/src/platform-permissions.tsx` `PlatformPermissions`；`starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage`；`starters/demo/web/src/pages/home-page.tsx` `HomePage` |
| 匿名口令重置的端到端与部署装配（设置开关、`authn.code.reset` 模板、宿主重置页与端到端旅程） | 已实现 | `starters/demo/server/e2e/config.yaml`（`authn.login.password-reset` 与 `authn.code.reset`）、`starters/demo/deploy/fly.yaml.tmpl`（`authn.login.password-reset`）；`starters/demo/web/src/pages/password-reset-page.tsx` `PasswordResetPage`、`starters/demo/web/src/pages/sign-in-view.tsx` `SignInView`、`starters/demo/web/src/routes.tsx` `passwordResetRoutes`、`starters/demo/web/src/app.tsx` `AppFrame`；`starters/demo/web/e2e/specs/journey-password-reset-email.spec.ts`、`journey-password-reset-sms.spec.ts`、`starters/demo/web/e2e/journeys.ts` |
| 两域权限集以当前租户为门控，管理后台区按本人租户读取落定当前租户 | 已实现 | `starters/demo/web/src/platform-permissions.tsx` `usePlatformPermissions`；`starters/demo/web/src/app.tsx` `AdminAreaGate`、`useAdminTenantSettle`、`defaultSelfTenantName` |
| 结束代为操作落定后横幅随即撤下，不等快照翻转 | 已实现 | `starters/demo/web/src/impersonation.tsx` `ImpersonationBannerSlot`；`starters/demo/web/src/impersonation.test.tsx` |
| 代为操作期间账户菜单的组织行只陈述授予的组织 | 已实现 | `starters/demo/web/src/chrome.tsx` `OrganizationMenuEntry`；`starters/demo/web/src/app.tsx` `TenantFrame` |
| 横幅在应用栏之下、横幅的收起与复位、应用栏的身份指示、账户菜单的结束项 | 已实现 | `starters/demo/web/src/impersonation.tsx` `useImpersonationNoticeState`、`ImpersonationBannerSlot`、`ImpersonationChip`；`starters/demo/web/src/app.tsx` `TenantFrame`；`starters/demo/web/src/chrome.tsx` `UserMenu` |
| 结束后回到发起页并给出可关闭的结束提示（结束方式、补 `tenant` 查询参数、没有记录时落到首页） | 已实现 | `starters/demo/web/src/impersonation.tsx` `IdentityChangeProvider`、`ImpersonationEndedNoticeSlot`；`starters/demo/web/src/app.tsx` `TenantFrame`；`starters/demo/web/src/admin/admin-area.tsx` `AdminArea` |
| 账户设置、组织管理与管理后台是各有侧栏的独立区域，应用侧栏只列业务路由 | 已实现 | `starters/demo/web/src/routes.tsx` `businessRoutes`；`starters/demo/web/src/app.tsx` `TenantFrame`；`starters/demo/web/src/admin/admin-area.tsx` `AdminArea` |
| 账户菜单的消息通知（带未读数）、账户设置、组织管理与管理后台入口，转移请求不单列 | 已实现 | `starters/demo/web/src/chrome.tsx` `UserMenu`；`starters/demo/web/src/app.tsx` `TenantFrame`；`starters/demo/web/src/routes.tsx` `businessRoutes` |
| 租户区账户菜单按节排列，分隔线只在节与节之间 | 已实现 | `starters/demo/web/src/chrome.tsx` `AccountMenuItems` |
| 通知页收件箱之上的待处理所有权转移请求一节（有则展示，无则不出现；详情页面包屑回到通知页） | 已实现 | `starters/demo/web/src/pages/notifications-page.tsx` `NotificationsPage`；`starters/demo/web/src/pages/transfer-request-page.tsx` `TransferRequestPage`；`web/packages/account-ui/src/PendingOwnerTransferRequests.tsx` `PendingOwnerTransferRequests` |
| 首页组织管理卡的说明列出可进入的页面，落点是第一项 | 已实现 | `starters/demo/web/src/pages/home-page.tsx` `OrganizationAdminStartCard` |
| 代为操作期间的壳（横幅挂载、身份变更动作、当前租户、实时订阅重建、到期的有界重读、开始代为操作时的读暂停） | 已实现 | `starters/demo/web/src/impersonation.tsx` `IdentityChangeProvider`、`useImpersonationStatus`、`ImpersonationBannerSlot`；`starters/demo/web/src/app.tsx` `TenantFrame`、`useAdminTenantSettle`；`starters/demo/web/src/admin-routes.ts` `useAdminTarget`；`starters/demo/web/src/platform-permissions.tsx` `usePlatformPermissions` |
| 代为操作期间账户页的凭据只读与页面说明 | 已实现 | `starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage`；`starters/demo/web/src/pages/account-page.test.tsx` |
| 端到端装配的日志邮件 `mail.log` 与开放口令注册的走查链 | 已实现 | `pkg/mail/log/log.go` `Module`、`Sender`、`VerificationCode`；`starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/e2e/config.yaml`（`authn.account.password-signup`、`authn.login.email-*` 与 `authn.sms.per-source-*` 的预算设置）；`starters/demo/server/e2e_budget_test.go` `TestE2EWidensTheSendBudgets`；`starters/demo/server/e2e_signup_test.go` `TestE2EPasswordSignupVerifiesItsEmailAndBuildsAPersonalTenant`、`TestE2EBaselineHasNoRegistrationEntry` |
| 口令注册成功落地 `/account?verify=1` 的档案分页验证节与持续验证提示 | 已实现 | `starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage`；`starters/demo/web/src/pages/sign-in-view.tsx` `SignInView`；`starters/demo/web/src/contact-verification-banner.tsx` `ContactVerificationBanner` |
| 首次进入 `/account?verify=1` 自动发送一次验证码，更换邮箱落地不发送 | 已实现 | `starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage`；`web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection` |
| 从邀请链接发起的口令注册在验证完成后回到该邀请链接，令牌只存在本标签页会话存储 | 已实现 | `starters/demo/web/src/sign-in-return.ts` `rememberInvitationReturn`、`pendingInvitationReturn`、`forgetSignInReturn`；`starters/demo/web/src/pages/sign-in-view.tsx` `SignInView`；`starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage` |
| 邀请链接上的短信注册与短信登录留在原地址，会话翻转把落点页重新渲染成已登录的形态 | 已实现 | `starters/demo/web/src/pages/sign-in-view.tsx` `SignInView`；`starters/demo/web/src/pages/accept-invitation-page.tsx` `AcceptInvitationPage`；`starters/demo/web/src/pages/accept-invitation-page.test.tsx` |
| 从邀请链接出发的重定向与企业方法往返，回调成功后回到该邀请 | 已实现 | `starters/demo/web/src/pages/sign-in-view.tsx` `SignInView`、`socialSignIn`；`starters/demo/web/src/pages/auth-callback-page.tsx` `AuthCallbackPage`；`starters/demo/web/src/sign-in-return.ts` `pendingSignInReturn`、`forgetSignInReturn` |
| 账户事务内为每个用户账户建立个人租户（单人、不可停用删除退出、不能邀请） | 已实现 | `pkg/tenant/personal/provisioning.go` `(*product).ProvisionAccount`；`pkg/tenant/personal/lifecycle.go` `(*product).AccountCreated`；`pkg/tenant/personal/ensure.go` `(*product).ensure`；`pkg/tenant/personal/lifecycle_test.go` `TestAccountCreatedBuildsThePersonalTenant`、`pkg/tenant/personal/ensure_test.go` `TestEnsureIsIdempotent` |
| 未验证账户同样在创建时得到个人租户；验证提示由账户页单独呈现 | 已实现 | `pkg/tenant/personal/lifecycle.go` `(*product).AccountCreated`（不读注册验证状态）；`starters/demo/web/src/contact-verification-banner.tsx` `ContactVerificationBanner` |
| 个人租户随账户停用而停用、随账户恢复而恢复，运营者的停用不被覆盖 | 已实现 | `pkg/tenant/personal/lifecycle.go` `(*product).AccountDisabled`、`AccountEnabled`、`setAccountStatus`；`pkg/tenant/personal/lifecycle_test.go` `TestAccountDisabledDisablesThePersonalTenant`、`TestTheEnableHookRestoresOnlyTheAccountsDisable` |
| 账户删除时清理个人租户的成员关系、租户管理员角色与绑定，租户行留作墓碑、标识退役 | 已实现 | `pkg/tenant/personal/lifecycle.go` `(*product).AccountDeleted`、`clearMemberships`、`clearPolicy`；`pkg/tenant/personal/lifecycle_test.go` `TestAccountDeletedRunsTheStepsInOrder`、`TestAccountDeletedIsIdempotentOnATombstone` |
| 个人租户创建与删除的审计行，审计成为模块的必需依赖 | 已实现 | `pkg/tenant/personal/provisioning.go` `(*product).ProvisionAccount`、`ProvisionAccountDeletion`；`pkg/tenant/personal/ensure.go` `(*product).ensure`；`pkg/tenant/personal/personal.go` `personalCreateAction`、`personalDeleteAction`；`pkg/tenant/personal/lifecycle.go` `(*product).AccountDeleted`；`pkg/tenant/personal/provisioning_test.go` `TestProvisionAccountWritesTheCreationAuditAfterTheCommit`、`pkg/tenant/personal/integration_test.go` `TestCreatingAnAccountWritesTheCreationAuditRow`、`pkg/tenant/personal/ensure_test.go` `TestEnsureClosesALostRaceWithAFailedAuditRow`、`pkg/tenant/personal/lifecycle_test.go` `TestAccountDeletedStopsWhenTheAuditRowFails`；`pkg/tenant/personal/personal.go` `Module` 描述符里的 `(*audit.Audit)(nil)` |
| 模块实现 `AccountLifecycle`：创建、停用、启用、删除 | 已实现 | `pkg/tenant/personal/lifecycle.go` `AccountCreated`、`AccountDisabled`、`AccountEnabled`、`AccountDeleted`；`pkg/tenant/personal/personal.go` `Module` 的 `(*authn.AccountLifecycle)(nil)` |
| Fly 部署的 `mail.smtp` 节、SMTP secret 与开放口令注册（`authn.emailcode`、`authn.account.password-signup`） | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/deploy/fly.yaml.tmpl` `mail` 节与 `seed.settings`；`starters/demo/deploy/entrypoint.sh` |
| Fly 部署的 Google（[REF-google-openid-connect](../../references.md)）与 GitHub（[REF-github-oauth-apps](../../references.md)）登录（两个方法的 Fly secret、`authn.login` 节与 `authn.account.signup`） | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/deploy/fly.yaml.tmpl` `authn.login` 节；`starters/demo/deploy/entrypoint.sh`；`starters/demo/server/deploy_template_test.go` `TestTheDeployTemplateCarriesTheSocialCredentials` |
| 档案分页承载验证节的 `?verify=1` 与 `?change=email` 落地 | 已实现 | `starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage`；`starters/demo/web/src/contact-verification-banner.tsx` `ContactVerificationBanner` |
| 两种外壳都在应用栏之下挂持续验证提示，无邮箱运营者看到添加邮箱的提醒，`?add=email` 落地展开添加表单，提示不给指向当前落点的动作 | 已实现 | `starters/demo/web/src/contact-verification-banner.tsx` `ContactVerificationBanner`；`starters/demo/web/src/admin/admin-area.tsx` `AdminArea`；`starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage` |
| 个人租户：账户事务内建立与墓碑、静态特性 `org.personal` 与 `/api/v1/orgs` 的认领 | 已实现 | `pkg/tenant/personal/personal.go` `Module`、`(*product).wire`；`starters/demo/server/main.go` `baselineServe`；`starters/demo/server/defaults.go` 的 `/api/v1/orgs` 认领；`starters/demo/web/backend-prefixes.json` |
| 宿主提供名册的写保护、首任管理员建立、平台管理员成员核对、成员删除守卫、管理面写守卫与判底的按租户锁（`tenant.WriteGuard`、`tenant.Provisioner`、`authz.MembershipChecker`、`authn.MembershipGuard`、`authz.WriteGuard`、`authz.TenantLock`）；`static.*` 主体在成员核对中答真 | 已实现 | `starters/demo/server/tenancy.go` `tenancyModule`、`tenancyProduct.Denied`、`Provision`、`IsMember`、`CheckMembershipRemoval`、`policyWriteGuardModule`、`policyWriteGuard.Denied`；`starters/demo/server/tenant_lock.go` `(*tenancyProduct).Lock`、`(*tenancyProduct).MembershipLock`；`starters/demo/server/main.go` `baselineServe`、`addStack`（`seed` 的纳入）；`starters/demo/server/tenancy_test.go` |
| `seed` 拒绝没有平台管理员的账户清单、拒绝 `seed.tenants` 列出 `system` 或 `personal-` 前缀的标识、每次运行对账管理员成员关系与绑定，并在写预置账户时运行个人租户创建钩子 | 已实现 | `starters/demo/server/seed.go` `validateSeedInput`、`checkPlatformAdministrator`、`checkTenants`、`seedAdminMembership`；`starters/demo/server/main.go` `addStack`（`seed` 纳入个人租户模块与审计）；`starters/demo/server/seed_test.go` `TestSeedRefusesAConfigurationWithNoPlatformAdministrator`、`TestSeedRefusesTheSystemTenantInTheTenantList`、`TestSeedRefusesAPersonalPrefixedTenantInTheTenantList`、`TestSeedRestoresARemovedTenantAdministratorsMembership`、`TestSeedWritesAMissingAdministratorsMembershipOnEveryRun` |
| 个人租户 `tenant-admin` 的权限取宿主声明的允许集（不含成员管理），补完把授予收敛到允许集；该角色不置 `builtin`，业务租户的则置 | 已实现 | `pkg/tenant/personal/personal.go` `personalBusinessPermissions`、`personalExcludedPermissions`、`personalTenantAdminPermissions`、`personalAllowlist`、`legacyPersonalOwnerRole`（不调 `MarkRoleBuiltin`）；`pkg/tenant/personal/ensure.go` `(*product).convergeTenantAdminGrants`；`starters/demo/server/seed.go` `seedAdministration` |
| 补完不覆盖运营者的决定，读回前追平名册快照，已有个人租户的账户读回它，用户名读不到时拒绝，名称冲突报错 | 已实现 | `pkg/tenant/personal/ensure.go` `(*product).ensure`、`(*product).registeredTenant`、`(*product).createTenant`、`(*product).usernameOf`；`pkg/tenant/personal/ensure_test.go` `TestEnsureIsIdempotent`、`TestEnsureReportsAHeldName`、`TestEnsureRefusesADisabledTenant`、`TestEnsureRefusesWhenTheUsernameCannotBeRead` |
| 本人租户读取 `GET /api/v1/auth/me/tenants` 进入 `serve` 的模块与配置，驱动账户菜单组织子菜单的列表、当前租户落定与租户作用域请求的名称来源；代为操作身份可读且应答收窄到授予租户，代为操作期间整页重载后当前租户仍可命名 | 已实现 | `pkg/tenant/self` `self.go`、`routes.go`、`handler.go`；`starters/demo/server/main.go` `baselineServe`；`starters/demo/server/defaults.go` `tenant.self`；`starters/demo/web/src/tenant-self.ts`、`starters/demo/web/src/app.tsx` `TenantFrame`；`web/packages/api-sdk/src/index.ts`、`starters/demo/web/src/app-api/index.ts` |
| 个人组织那一行按派生的标识逐字相等判定，名字取账户显示名 | 已实现 | `starters/demo/web/src/chrome.tsx` `OrganizationMenuEntry`、`tenantDisplayName`、`usePersonalOrganization` |
| 颜色模式入口在账户偏好页，账户值为权威、设备镜像只做首屏；两个页头不提供颜色模式按钮 | 已实现 | `starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage`；`starters/demo/web/src/app.tsx` `ColorModeSync`；`starters/demo/web/src/chrome.tsx` `readStoredColorModePreference`、`persistColorModePreference`、`initialColorModePreference`；`starters/demo/web/src/main.tsx` `demoThemeOptions` |
| 账户分页的页框占满内容区，卡片里的表单字段限在表单阅读宽度 | 已实现 | `starters/demo/web/src/pages/account-page.tsx` `AccountSettingsPage` |
| 账户的颜色模式在租户区、管理后台区、组织管理面与框架之外的页面同样应用，只应用属于快照主体的档案；代为操作期间不应用被代账户的颜色模式，也不写设备键 | 已实现 | `starters/demo/web/src/app.tsx` `DemoApp`、`ColorModeSync` |
| 登录后在设备没有语言选择、地址未带语言参数时应用账户的界面语言，不写设备；会话结束后切回设备语言；代为操作期间不应用 | 已实现 | `starters/demo/web/src/profile-language.tsx` `ProfileLanguageSync`；`starters/demo/web/src/app.tsx` `DemoApp` |
| 全部页面的显示时区取账户存下的时区，管理后台与租户区同按一个时区渲染，档案未落定或读取失败时按浏览器时区 | 已实现 | `starters/demo/web/src/app.tsx` `DemoApp`（`DisplayTimeZoneProvider`）；`web/packages/ui-kit/src/display-time-zone.tsx` `DisplayTimeZoneProvider`；`web/packages/i18n/src/time.ts` `resolveTimeZone` |
| 租户切换的确认文本只播报，不画可见确认文本 | 已实现 | `web/packages/tenancy-ui/src/TenantSwitchAnnouncement.tsx` `TenantSwitchAnnouncement`；`starters/demo/web/src/chrome.tsx` `UserMenu` |
| 当前组织是账户菜单的第一行，其他组织在它展开的子菜单里切换：宽屏在右侧打开，窄屏在菜单里原位展开 | 已实现 | `starters/demo/web/src/chrome.tsx` `OrganizationMenuEntry`；`starters/demo/web/src/app.tsx` `TenantFrame` |
| 所选组织按账户记在设备上，整页刷新与返回应用后恢复 | 已实现 | `starters/demo/web/src/organization-memory.ts` `readRememberedOrganization`、`rememberOrganization`；`starters/demo/web/src/chrome.tsx` `useTenantSelection`；`starters/demo/web/src/app.tsx` `TenantFrame`、`useAdminTenantSettle` |
| 种子为 `system` 租户写入显示名，已登记行的空显示名补写 | 已实现 | `starters/demo/server/seed.go` `seedTenant`、`seedSchema`；`starters/demo/server/defaults_seed.go` |
| 邀请受理成功后以应答的租户名称为当前租户，显示名经本人租户读取解析，解析不到时仍落到租户区首页但不写当前租户；已接受链接在会话已是成员时给出“进入组织”；已登录时交出当前账户与“换一个账户”，失效链接给出回到首页 | 已实现 | `starters/demo/web/src/pages/accept-invitation-page.tsx` `AcceptInvitationPage`；`starters/demo/web/src/tenant-self.ts` `loadSelfTenants`、`selfTenantName`、`useSelfTenantState` |
| 启用个人租户时注册完成后落在租户区首页 | 已实现 | `starters/demo/web/src/pages/sign-in-view.tsx` `SignInView` |
| 登录页文案不断言装配 | 已实现 | `starters/demo/web/src/pages/sign-in-view.tsx` `SignInView` |
| `backend` 监听上各端的认领前缀（平台默认文档给出的固定命名空间表） | 已实现 | `starters/demo/server/defaults.go` `http.endpoints`；`starters/demo/server/claims_test.go` `claimsFromFile`、`readEffective`（经 `config.Load` 读文件与默认文档合并后的生效配置） |
| 后端前缀清单 `backend-prefixes.json` 与由它生成的开发代理 | 已实现 | `starters/demo/web/backend-prefixes.json`；`starters/demo/web/src/backend-prefixes.ts` `backendProxyRules`；`starters/demo/web/vite.config.ts` |
| 回调页的路径 `/sign-in/callback` | 已实现 | `starters/demo/web/src/paths.ts` `AUTH_CALLBACK_PATH` |
| 认领覆盖平台命名空间的测试 | 已实现 | `starters/demo/server/claims_test.go` `checkPlatformClaims`、`checkClaimsCover`、`selectClaimedEndpoint` |
| 前缀清单、差分测试的前缀归属与配置认领的一致性测试 | 已实现 | `starters/demo/server/treecheck` `TestThePrefixManifestMatchesTheOwnershipTable`、`readPrefixManifest`（清单与归属表双向比对）；`starters/demo/server/claims_test.go` `TestTheConfigurationsClaimExactlyTheOwnershipTable`（每份配置与归属表双向比对）；`starters/demo/web/backend-prefixes.json`；归属表 `demotest.ExpectedOwners`（`starters/demo/server/internal/demotest`） |
| 页面路径不落在认领之下、代理键按段边界匹配的前端测试 | 已实现 | `starters/demo/web/src/routes.test.ts` |
| 去掉路由模块前后未认证应答的差分测试 | 已实现 | `starters/demo/server/differential_test.go` `TestAnonymousAnswersDoNotDependOnTheAssembly`、`runDifferential`、`serveWithout` |
| 租户区对准入层裸 404 的呈现（通知页） | 已实现 | `web/packages/notification-ui/src/internal/tenant-section.tsx` `TenantAsyncSection` |
| 组织管理面对准入强度拒绝的呈现：点名组织与要求的说明页，多因素要求就地加强认证，SSO 要求给重新登录，首页卡片保留 | 已实现 | `starters/demo/web/src/platform-permissions.tsx` `PlatformPermissions`；`starters/demo/web/src/organization-admin.ts` `useOrganizationAdminAdmission`；`starters/demo/web/src/app.tsx` `OrganizationAccessRefused`；`starters/demo/web/src/pages/home-page.tsx` `OrganizationAdminStartCard`；测试 `starters/demo/web/src/organization-admin.test.tsx` |
| 个人租户模块交付 `tenant.KindResolver`，本人租户读取的每一项带 `kind` | 已实现 | `pkg/tenant/kind.go` `Kind`、`KindBusiness`、`KindPersonal`、`KindResolver`；`pkg/tenant/self/self.go` `Module`；`pkg/tenant/self/handler.go` `handleTenants`；`pkg/tenant/self/operations.go` 的 `Kind` 字段；`pkg/tenant/personal/personal.go` `(*product).KindOf` |
| `platform-admin` 全量与 `tenant-admin` 治理集的种入分流，存量 builtin `tenant-admin` 经 `authz.Reconciler` 收敛 | 已实现 | `starters/demo/server/seed.go` `seedRosterAdministration`、`seedAdministration`、`reconcileTenantAdminGrants`；`starters/demo/server/tenancy.go` `declaredGrants`、`governedGrants`、`retiredTenantAdminGrants`；`pkg/authz/policy/reconciler.go` `(*product).ReconcileGrants` |
| 两个租户管理面模块的装配：`authz.tenantadmin`、`settings.tenantadmin` 的端点配置、`baselineServe` 点名、静态特性与契约再生成 | 已实现 | `starters/demo/server/defaults.go` `platformDefaultsDocument`；`starters/demo/server/main.go` `baselineServe`；`starters/demo/server/tenancy.go` `settingsWriteGuardModule`、`settingsWriteGuard.Denied`；`contracts/features.json`；`web/packages/api-sdk/src/features.ts` |
| 邀请通知的邮件渲染器编入每次构建，端到端与本地配置给出接受来源并选日志邮件载体 | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/e2e/config.yaml`（`authn.invitemail.accept-base-url`、`mail.carrier`）；`starters/demo/server/local.yaml.example`；`starters/demo/server/capabilities_test.go` `TestTheDefaultBuildCarriesTheInvitationNotifier` |
| 组织管理面页头的两层面包屑（组织 → 页面） | 已实现 | `starters/demo/web/src/app.tsx` `AppFrame`；`starters/demo/web/src/locales/zh-CN.json`、`en-US.json` `nav.organizationAdmin` |
| 自助创建页的两层面包屑（账户 → 创建组织）与创建成功后在组织资料页的落点确认 | 已实现 | `starters/demo/web/src/pages/organization-create-page.tsx` `OrganizationCreateRoute` |
| 落点确认在租户框架内容区顶部渲染，只在宣告时指明的落点出现 | 已实现 | `starters/demo/web/src/app-notice.tsx` `AppNoticeProvider`、`AppNoticeBanner`；`starters/demo/web/src/app.tsx` `TenantFrame` |
| 程序化访问的点名（工作负载）：`capabilityModules` 点名 `authn.workload` 与 `demo.workload` | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/assembly_deps_test.go` `TestTheDemoAssemblyProvidesWhatTheWorkloadModuleRequires`；`starters/demo/server/capabilities_test.go` `TestTheDefaultBuildCarriesTheWorkloadModules`、`TestTheWorkloadModulesStandDownWithoutAnIssuer` |
| `baselineServe` 点名 `authn.authorize` | 已实现 | `starters/demo/server/main.go` `baselineServe`；`starters/demo/server/authorize_assembly_test.go` |
| `capabilityModules` 点名 `mcp` | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/capabilities_test.go` `TestTheDefaultBuildCarriesTheProgrammaticAccessModules` |
| `account` 端认领两份元数据的前缀，后端前缀清单、前缀归属表与开发代理随之列出 | 已实现 | `starters/demo/server/defaults.go` `platformDefaultsDocument` 的 `http.endpoints`；`starters/demo/server/internal/demotest/owners.go` `ExpectedOwners`；`starters/demo/web/backend-prefixes.json`；`starters/demo/deploy/fly.yaml.tmpl` |
| `mcp` 端的声明与认领，该端列入 `authn.gate.endpoints` 与 `ratelimit.endpoints` | 已实现 | `starters/demo/server/defaults.go` `platformDefaultsDocument`；`starters/demo/deploy/fly.yaml.tmpl`；`starters/demo/server/internal/demotest/owners.go` `ExpectedOwners`；`starters/demo/web/backend-prefixes.json` |
| 工具夹具 `demo.context` 与它经 `http.ExportTool` 导出的 `demo.context.get`，服务器 `agent` | 已实现 | `starters/demo/server/capabilities.go` `capabilityModules`；`starters/demo/server/context_fixture.go` `demoContextModule`、`demoContextPermissionSpec`、`demoContextTranslationSpec`、`(*demoContextProduct).handleGet`、`workloadAttributes`、`demoContextGet` 的 `http.ExportTool`；`starters/demo/server/context_fixture_test.go`；`starters/demo/server/openapi/demo.context.json`；`starters/demo/server/e2e/config.yaml`（`demo.context.enabled`）；`contracts/api.json`；`starters/demo/web/src/app-api/index.ts` |
| 宿主的承接模块 `demo.workload` 与配置 `demo.workload.bindings` | 已实现 | `starters/demo/server/workload_resolver.go` `demoWorkloadModule`、`(*demoWorkloadResolver).Resolve`、`checkDemoWorkloadBindings`；`starters/demo/server/workload_resolver_test.go` |
| 授权同意页 `/oauth/consent`：片段错误码、嵌入登录与重定向方法往返后的回到 | 已实现 | `starters/demo/web/src/pages/oauth-consent-page.tsx` `OAuthConsentPage`；`starters/demo/web/src/routes.tsx` `consentRoutes`；`starters/demo/web/src/app.tsx` `AppFrame`；`starters/demo/web/src/sign-in-return.ts`；`starters/demo/web/src/pages/auth-callback-page.tsx` `AuthCallbackPage` |
| 端到端配置模板的工作负载出站一节：`authn.workload.allow-loopback`、`authn.workload.root-ca-file`、空的 `authn.workload.issuers` 与空的 `demo.workload.bindings` | 已实现 | `starters/demo/server/e2e/config.yaml`；`starters/demo/AGENTS.md` |
| 端到端配置模板的登记客户端与授权码的出站开关 | 已实现 | `starters/demo/server/e2e/config.yaml`（`authn.authorize.clients`、`allow-loopback`、`root-ca-file`）；`starters/demo/server/e2e_authorize_test.go` `TestE2ETheAuthorizeTemplateRegistersTheClient` |
| 端到端配置模板的服务器 `agent` 与工具夹具开关 | 已实现 | `starters/demo/server/e2e/config.yaml`（`mcp.servers.agent`、`demo.context.enabled`） |
| 授权码的浏览器走查与服务端用例（REQ-programmatic-access-001 至 005、007 的元数据） | 已实现 | `starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts`；`starters/demo/server/e2e_authorize_test.go` `TestE2EAnImpersonatedSessionCannotDecide`、`TestE2EACodeIsRedeemedOnceAndOnlyWithItsVerifier`、`TestE2ETheMetadataIsServedFromTheBackendListener` |
| 工作负载的服务端用例与本地签发方（REQ-programmatic-access-008、009） | 已实现 | `starters/demo/server/e2e_workload_test.go` `TestE2EWorkloadExchangeTrustsOnlyTheDeclaredIssuer`、`TestE2ERunWithoutIssuersRefusesTheExchange`、`TestE2EWorkloadTokenCarriesTheHostsDecision`；`starters/demo/server/e2e_workload_issuer_test.go` `newLocalWorkloadIssuer`、`(*localWorkloadIssuer).mint`；`starters/demo/AGENTS.md` "The end-to-end assembly's workload issuer" |
| MCP 的浏览器走查与服务端用例（REQ-programmatic-access-006、007） | 已实现 | `starters/demo/web/e2e/specs/journey-agent-calls-tools.spec.ts`；`starters/demo/server/e2e_mcp_test.go` `TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall`、`TestE2EToolCallsCountAgainstTheMCPEndpoint` |
| 服务器 `agent` 提供的 MCP 事件 `notification.inbox.message_created` 与它的服务端用例（REQ-programmatic-access-015 至 022） | 已实现 | `pkg/notification/inbox/events.go` `messageCreatedType`；`starters/demo/server/e2e/config.yaml`（`mcp.servers.agent`）；`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription`、`TestE2EInboxEventsStayWithTheirRecipient`、`TestE2EInboxEventsResumeAfterADisconnect`、`TestE2EInboxEventsResumeAfterARestart`、`TestE2EInboxEventsNeedAccessToTheInbox` |
| 通知能力导出给服务器 `agent` 的收件箱读取工具（REQ-programmatic-access-011） | 已实现 | `pkg/notification/inbox/operations.go` `listMessagesOperation`、`unreadCountOperation`；`pkg/notification/inbox/openapi/inbox.json`；`starters/demo/server/e2e_mcp_test.go` `TestE2EInboxToolsReadOnlyTheBoundTenantsInbox` |
| `baselineServe` 点名 `authn.serviceaccount` | 已实现 | `starters/demo/server/main.go` `baselineServe`、`authnserviceaccount.ModuleName`；`starters/demo/server/e2e_workload_test.go` `TestE2EWorkloadExchangeTrustsOnlyTheDeclaredIssuer` |
| `demo.workload.bindings` 的项没有租户字段，`account` 取服务账户的账户标识 | 已实现 | `starters/demo/server/workload_resolver.go`（`demoWorkloadBinding`、`checkDemoWorkloadBindings`、`(*demoWorkloadResolver).Resolve`）；`starters/demo/server/workload_resolver_test.go` |
| 工作负载的服务端用例经服务账户的管理路由建立承接账户 | 已实现 | `starters/demo/server/e2e_workload_test.go` `e2eCreatePlatformServiceAccount`、`e2eCreateTenantServiceAccount`、`TestE2EWorkloadExchangeTrustsOnlyTheDeclaredIssuer`、`TestE2EWorkloadTokenCarriesTheHostsDecision` |
| `management.access` 登记服务账户的租户管理路由组，路径租户核对覆盖它 | 已实现 | `starters/demo/server/management.go` `tenantManagementRoutes`、`managementModule`；`starters/demo/server/claims_test.go` `TestTheTenantManagementRoutesAreDeclaredOpenForTheAuthorizationGuard` |
| 示范宿主的 `AccountIdentityReader` 交出账户种类 | 已实现 | `starters/demo/server/tenancy.go` `(*tenancyProduct).Identities` |
| 两个区的会话结束都回到登录页，非主动结束时带会话已结束的说明，两区的结束播报相同；匿名访问未声明的路径给带登录入口的 404 | 已实现 | `starters/demo/web/src/app.tsx` `SessionGate`、`TenantFrame`、`SessionEndedSignIn`、`SignedOutEntry`；`starters/demo/web/src/pages/sign-in-view.tsx` `SignInView`；`starters/demo/web/src/pages/standalone-frame.tsx` `StandaloneFrame`；`starters/demo/web/src/signed-out-mark.ts` `markSignedOut`、`settleSignOut`、`isSignedOut`、`useClearSignedOutOnSignIn`；`starters/demo/web/src/chrome.tsx` 账户菜单的 `signOut`；`starters/demo/web/src/pages/signed-out-not-found-page.tsx` `SignedOutNotFoundPage` |
| 重新登录出口的登录页不带会话已结束的说明，预填刚离开的账户的用户名 | 已实现 | `starters/demo/web/src/app.tsx` `SessionGate`、`TenantFrame`；`starters/demo/web/src/pages/sign-in-view.tsx` `SignInView` |
| 宿主写入方的审计取值词汇声明（`seed` 的 `seed.authz.tenant-admin.reconcile` 与 `demo.context` 的 `demo.context.read`，各带中英标题） | 已实现 | `starters/demo/server/seed.go` `seedVocabulary` 与 `starters/demo/server/context_fixture.go` `demoContextVocabulary`；`starters/demo/server/seed_locales/`、`starters/demo/server/demo_context_locales/`；`starters/demo/server/host_audit_vocabulary_test.go`、`starters/demo/server/audit_vocabulary_test.go` |
| 曾有会话的设备在整页加载与应用内导航后的登录页带会话已结束的说明 | 已实现 | `starters/demo/web/src/device-session-history.ts` `DEVICE_SESSION_STORAGE_KEY`、`hasDeviceSession`、`rememberDeviceSession`、`forgetDeviceSession`、`useRememberDeviceSession`；`starters/demo/web/src/navigation-session-check.ts` `useNavigationSessionCheck`；`starters/demo/web/src/app.tsx` `SignedOutEntry`、`AdminSignedOutEntry`、`SessionGate`；`starters/demo/web/src/chrome.tsx` 账户菜单的两处退出 |
