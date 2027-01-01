# 设计文档

speed 是一个配置驱动的模块化应用程序框架，以 Go 库的形式交付。它为 Go 应用程序提供模块化的骨架与一批通用模块。

本目录只记录设计结论。决策的理由、考虑过的选项与付出的代价记录在[架构决策记录](../adr/README.md)中；术语见[术语表](../glossary.md)，引用的外部来源见[外部来源](../references.md)。

## 索引

| 文档 | 内容 |
|---|---|
| [架构](architecture.md) | 系统结构、模块依赖方向、跨切面设计、架构不变量 |
| [core](modules/design-core.md) | 模块化基础设施：描述符、注册、预置、查询、生命周期驱动 |
| [config](modules/design-config.md) | 启动期的值的加载：输入项收集、传输与格式扩展点、各来源的覆盖 |
| [log](modules/design-log.md) | 结构化日志：处理链、内置的格式与目的地、上下文传递、脱敏、文件滚动与清理 |
| [clock](modules/design-clock.md) | 时间源：当前时刻、定时器与周期触发、按时钟到期的 context 期限，测试用的手动时钟 |
| [quiesce](modules/design-quiesce.md) | 后台工作静止的报告：模块可选提供的静止接口，测试中等注册表上的后台工作全部静止 |
| [loop](modules/design-loop.md) | 每副本后台循环的共享原语：间隔与可合并的唤醒、出错退避、panic 隔离、有界停止与静止报告；进程内可等待的变化序号 |
| [db](modules/design-db.md) | 数据库访问：连接的建立与关闭、迁移的收齐与应用、插件扩展点 |
| [http](modules/http/README.md) | HTTP 入口：监听与端点、路由与中间件的登记、监听级分派与进程内分派、中间件排序、请求上下文、panic 兜底、停机排空；跨源层为其子模块 |
| [authn](modules/authn/README.md) | 认证：身份系统的职责边界、模块清单与依赖、身份与判决的结构、状态放置、链上次序；网关、账户、登录、会话、令牌、授权码、工作负载身份、多因素、短信、企业 SSO、代为操作、管理面、配置、事件、失败语义、威胁模型为其子模块 |
| [tenant](modules/tenant/README.md) | 租户：请求侧的租户解析、名册与生命周期、共享表加租户列的语句过滤；租户准入层为其子模块 |
| [authz](modules/design-authz.md) | 授权：职责边界、模块清单与依赖、判定引擎与策略存储、中间件与路由声明、管理面、承接的权限点 |
| [kv](modules/design-kv.md) | 键值原语：不透明字节的存取与过期、原子自增与比较并交换、按最弱后端设计的接口 |
| [sms](modules/design-sms.md) | 短信发送与模板：发送接口、模板注册表、运行期管理面与厂商适配 |
| [mail](modules/design-mail.md) | 邮件发送：发出一条已渲染的邮件、载体接口、SMTP 载体、附件与去重 |
| [event](modules/event/README.md) | 事件总线：按类型发布与订阅、载荷的结构化读取、投递承诺的下界；事务发件箱为其子模块 |
| [changelog](modules/changelog/README.md) | 变更日志：在写入方的事务里向具名日志流追加事实，按日志位置与提交顺序读取，读者位置随读者的写入提交，保留期与提交之后的唤醒；数据库实现 `changelog.db` 为其子模块 |
| [audit](modules/audit/README.md) | 审计：语句、事件、请求与记录接口的捕获通路、审计表、明细的脱敏；检索接口为其子模块 |
| [settings](modules/settings/README.md) | 设置：模块声明的运行期参数、三级回退、以快照读取、变更事件的发布与订阅；管理面为其子模块 |
| [ratelimit](modules/design-ratelimit.md) | 限流：按接入端点与租户分开、以责任键计数的请求速率限制、从设置读取额度与窗口并可按端点单设、经键值原语按窗口计数 |
| [observability](modules/design-observability.md) | 运行期遥测：上游 SDK 的 provider、请求路径的采集、出站注入、导出后端 |
| [i18n](modules/design-i18n.md) | 面向用户文本的渲染机制：消息目录的收集与装载、语言与时区的解析链、Accept-Language 协商、账户偏好的存取 |
| [jobs](modules/jobs/README.md) | 作业队列：必须跨副本收敛的定时、周期与异步执行，作业生命周期与多副本认领；数据库后端与周期调度器为其子模块 |
| [notification](modules/notification/README.md) | 通知：站内信收件箱、按类型的渠道偏好、经作业队列的出站投递与实时推送；收件箱、偏好、投递与推送为其子模块 |
| [objectstore](modules/design-objectstore.md) | 对象存储：对象的声明与生命周期、上传窗口与过期清扫，字节经可插拔接口存取；本地目录与 S3（[REF-amazon-s3](../references.md)）各为一个后端 |
| [sandbox](modules/design-sandbox.md) | agent 沙箱：沙箱的创建、挂起、恢复与销毁，沙箱内命令的执行、输出读取与取消，并发上限与对账；计算实例经可插拔的后端接口建立，Docker（[REF-docker-engine-api](../references.md)）为一个后端 |
| [credential](modules/credential/README.md) | 凭据：第三方凭据的保管、使用者与取用的记账、取值的续期与用户授权的取得；原件在数据库或由工具读写的目录里；把凭据送进执行环境的投放层与管理面为其子模块 |
| [feature](modules/design-feature.md) | 特性：模块以资源声明的特性、条件特性在运行期的报告、按启用集算出并只对已认证者发布的特性文档 |
| [ops](modules/design-ops.md) | 运维模块：探针路由与合并后的 API 规格，读取各模块声明的 OpenAPI（[REF-openapi](../references.md)）片段 |
| [mcp](modules/design-mcp.md) | MCP 服务器：从导出的 operation 的契约片段生成工具，工具调用在进程内经目标端点的链重放；模块声明的 MCP 事件经 events 扩展供 agent 订阅 |
| [web](modules/web/README.md) | 前端：包的分层与判据、契约边界、装配与内容分离、装配入口与对外接口；设计令牌、i18n、组件族、传输运行时、生成的契约接口、路由、会话与各能力 UI 包为其子模块 |
| [webui](modules/design-webui.md) | 前端产物交付：静态应答、客户端路由回退、缓存口径 |
| [hostrun](modules/design-hostrun.md) | 宿主进程的信号运行器：退出信号转成 `ctx` 取消，第二次信号交还系统默认处理 |
| [starters](modules/design-starters.md) | 脚手架 starters/demo：可运行的示范骨架，命令树、部署栈、前端应用与打包约定 |
