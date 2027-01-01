# 凭据的投放

## 问题陈述

执行环境里的命令是现成的命令行工具，各自以环境变量、配置文件、外部程序或自己的配置目录取得凭据。[第三方凭据](prd-credential.md)保管着凭据并知道它此刻的取值，本能力把取值按工具的要求送进执行环境，并在取值变化之后使环境里的内容跟上。

## 范围

本能力覆盖凭据以环境变量、文件、[助手程序](#术语表)与目录进入执行环境的各种形态，由多份凭据拼成一个文件，投放随取值的续期、原件的替换、凭据的停用与删除而变化，环境恢复之后的重新投放，投放情况的查询与失败的通知，以及以沙箱与主机上直接运行的工具作执行环境。

### 不在范围内

- 让执行环境里的代码读不到送进去的凭据。
- 重启环境里正在运行的命令，使它用上新的凭据。
- 恢复环境里的工具对已投放文件的改动。
- 远程主机与容器编排平台上的执行环境。
- 启动与停止沙箱里提供签名入口的那个常驻程序：由业务模块在投放送达之后启动，在挂起沙箱之前停止，在沙箱恢复之后重新启动。
- 执行环境的创建与销毁。
- 业务进程运行在 macOS 上时以沙箱作执行环境的验收：见 REQ-credential-delivery-022。

## 参与者

- **业务模块**：使用者在骨架上编写的领域模块，与本能力在同一个进程里。它决定哪个执行环境用哪份凭据、凭据以什么形态出现在环境里的什么位置。
- **部署者**：不登录。提供各种处理器架构的助手程序，并为主机上直接运行的工具指定助手程序所用的目录。

## 术语表

本文档沿用[第三方凭据](prd-credential.md)的术语。

| 术语 | 英文 | 适用范围 | 定义 |
|---|---|---|---|
| 投放 | delivery | 本文档与凭据旅程 | 使一份凭据以业务模块指定的形态出现在一个执行环境里。 |
| 助手程序 | helper | 本文档与凭据旅程 | 系统放进执行环境的一个程序，工具在需要凭据时运行它，从它的输出取得凭据。 |

## 功能需求

### REQ-credential-delivery-001

业务模块必须能让一份凭据以它指定名字的环境变量出现在执行环境里此后启动的命令的环境里。

- **验收**：声明以环境变量 V 投放凭据的一个字段之后，在环境里启动的命令读到 V 的取值是该字段。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`

### REQ-credential-delivery-002

业务模块必须能让一份凭据以文件出现在执行环境里它指定的路径上，并指定文件的权限；文件必须归环境的运行身份，路径上缺少的目录由系统建出。

- **验收**：声明以权限 `0600` 把凭据的一个字段写到 `/home/app/.config/tool/token`，环境里原先没有 `/home/app/.config`；此后环境里的命令读到这个文件，内容是该字段，权限是 `0600`，属主是运行身份。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/local/local_run_integration_test.go` `TestLocalRunClone`；`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`（沙箱里写进原先没有的目录的令牌文件权限是 `0600`，属主是运行身份）

### REQ-credential-delivery-003

一个文件或一个环境变量的内容必须可以由业务模块给出的文本与多份凭据的字段拼成。

- **验收**：声明一个文件，内容是两行文本，各含一份不同凭据的口令；环境里读到的文件含这两份凭据的口令，各在它的那一行。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-credential-delivery-004

拼成内容时，业务模块必须能要求对其中的一段做 Base64 编码、JSON 字符串转义或 URL 编码。

- **验收**：声明把“用户名、冒号、口令”做 Base64 编码后写入文件，环境里读到的内容解码后是用户名、冒号与口令；口令里带引号与反斜线时，声明做 JSON 字符串转义后写进一个 JSON 文件，环境里的命令解析该文件得到原来的口令；口令里带 `@` 时，声明做 URL 编码后写入，得到的是百分号编码。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-credential-delivery-005

业务模块必须能让一份凭据经[助手程序](#术语表)交给执行环境里的工具；系统必须支持 git 的 credential helper（[REF-git-credentials](../../references.md)）、AWS 的 `credential_process` 与 docker 的 credential helper 各自的调用约定，以及把助手程序的标准输出当作凭据的工具。

- **验收**：以 git 的约定声明一个助手程序并让 git 使用它，环境里的 git 访问一个需要认证的仓库成功，环境里没有含该口令的文件；其余各种约定各以对应的工具或一条读取助手程序输出的命令验证，得到的是声明的字段。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`（git 的约定：沙箱里的 git 经助手程序克隆并推送成功）；`pkg/credential/internal/e2e/local/local_run_integration_test.go` `TestLocalRunClone`（git 的约定：git 经助手程序克隆成功，环境的根之下没有含访问令牌的文件）

### REQ-credential-delivery-006

一个助手程序必须能按工具问到的主机交出不同的凭据。

- **验收**：声明一个 git 的助手程序，主机甲对应凭据一、主机乙对应凭据二；环境里的 git 访问主机甲用的是凭据一，访问主机乙用的是凭据二，访问主机丙得不到凭据。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/helper_retry_integration_test.go` `TestHelperAnswersAreAudited`（git 访问声明了路由的主机取到凭据，访问没有声明的主机得不到凭据）

### REQ-credential-delivery-007

业务模块必须能改变一个运行中的执行环境里环境变量、文件与助手程序的投放，改变之后环境里的内容与新的声明一致。

- **验收**：对一个运行中的环境先声明文件甲，再改为只声明文件乙；此后环境里有文件乙而没有文件甲。给出空的声明之后，系统投放的文件与助手程序都不在。声明里的一项此刻写不进环境时，声明答出失败而已经生效，其余各项照常送达。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/local/alternatives_integration_test.go` `TestUnwritableItemReported`（声明里的一项写不进环境时声明答出失败而已经生效，另一项照常送达）

### REQ-credential-delivery-008

执行环境恢复之后，包括它被重建的情形，系统必须使环境里的投放重新与声明一致，不需要业务模块重新声明。

- **验收**：一份凭据以文件投放在沙箱里；在系统之外移除沙箱的计算实例，待沙箱被记为挂起后恢复它；此后沙箱里的命令读到这个文件，内容是凭据当前的取值。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestRepositoryWorkAlternatives`（经接口挂起再恢复，业务模块调 `Sync` 之后推送成功，没有重新声明投放；在系统之外移除计算实例的情形与恢复事件触发的自动重写都没有断言）

### REQ-credential-delivery-009

业务模块必须能查询一个执行环境里各项投放的情况：是否已送达、送达的是凭据的哪个版本、取值何时到期、没有送达的原因。

- **验收**：一项文件投放因路径不可写而失败，查询得到该项未送达与失败的原因，其余各项已送达并带版本。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/local/alternatives_integration_test.go` `TestUnwritableItemReported`

### REQ-credential-delivery-010

以文件投放的取值被换新之后，系统必须把环境里的那个文件更新为新的取值。

- **验收**：寿命一小时的令牌以文件投放，不指定续期比例；四十分钟之后、到期之前，环境里的文件已是一枚新的令牌。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`（访问令牌续期之后沙箱里的文件换成一枚没有过期的新令牌，令牌的寿命取几十秒而不是一小时）

### REQ-credential-delivery-011

工具每一次经助手程序取凭据，得到的必须是没有过期的取值；续期失败期间的情形见 REQ-credential-027。

- **验收**：寿命一小时的令牌以助手程序投放；环境里一条持续运行的命令每十分钟经助手程序取一次凭据，持续三小时，每一次取到的令牌都没有过期。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`（两次续期之后助手程序交出的令牌没有过期，沙箱里的 git 推送成功）；`pkg/credential/internal/e2e/local/local_run_integration_test.go` `TestLocalRunClone`（两小时之后 git 经助手程序取到一枚没有过期的新令牌）

### REQ-credential-delivery-012

执行环境里新启动的命令经环境变量得到的取值，剩余寿命不得低于续期比例；续期失败期间的情形见 REQ-credential-027。

- **验收**：寿命一小时的令牌以环境变量投放；环境建立五十分钟之后启动的命令，读到的令牌离到期不少于二十分钟。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-credential-delivery-013

凭据的原件被替换之后，系统必须更新各个运行中的执行环境里用到它的文件。

- **验收**：一份凭据以文件投放在两个运行中的环境里；替换原件之后两个环境里的文件都是新的内容。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-credential-delivery-014

一份授权得到的凭据投放到多个执行环境时，系统刷新之后必须随即更新所有运行中的环境里用到它的文件，至多不晚于部署者设置的检查间隔。

- **验收**：一份授权得到的凭据以文件投放在三个运行中的环境里；系统刷新之后，在部署者设置的检查间隔之内，三个环境里的文件都是新的访问令牌。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-credential-delivery-015

业务模块必须能把一份工具登录以目录的形态交到执行环境里它指定的位置上，工具可以读写它；同一份工具登录必须能同时交给同一台主机上任意多个环境。

- **验收**：把一份工具登录挂到三个沙箱里工具的配置目录；三个沙箱里的工具都以这份登录访问第三方服务成功。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/tool_login_integration_test.go` `TestSharedToolLogin`（工具是测试构建的假工具）

### REQ-credential-delivery-016

一项投放写不进运行中的执行环境时，系统必须通知业务模块并继续重试，直到送达或声明被撤回。

- **验收**：使环境里一个文件的路径暂时不可写；业务模块收到带环境标识的投放失败的通知，只有一次；路径恢复可写之后，不经业务模块的任何调用，文件出现在环境里。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/local/alternatives_integration_test.go` `TestUnwritableItemReported`（路径写不进时业务模块只收到一次带环境标识的投放失败通知）

### REQ-credential-delivery-017

凭据被停用期间，系统必须撤回它在各个执行环境里的文件与助手程序，不再把它交给新启动的命令；重新启用之后必须按已有的声明恢复，不需要业务模块重新声明。

- **验收**：一份凭据以文件与环境变量投放在一个运行中的环境里；停用之后环境里那个文件不在，新启动的命令的环境里没有那个环境变量；启用之后文件重新出现，内容是凭据当前的取值，新启动的命令读到那个环境变量。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/signing_integration_test.go` `TestSigningEntryClone`（签名入口的部分：停用期间签不了名，启用之后不重启 `serve` 即恢复）

### REQ-credential-delivery-018

凭据被删除之后，系统必须删除它在各个执行环境里的文件。

- **验收**：一份凭据以文件投放在一个运行中的环境里，以强制的方式删除凭据之后环境里那个文件不在。
- **状态**：已实现
- **端到端测试**：未实现

### REQ-credential-delivery-019

执行环境不再存在之后，系统必须释放它对各份凭据的取用。

- **验收**：一份由根凭据签发令牌的凭据投放在沙箱里；销毁沙箱之后，查询凭据的使用者得不到这个沙箱，以此前在沙箱里读到的令牌访问第三方服务被拒。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`（销毁沙箱之后查询凭据的使用者得不到这个沙箱）；`pkg/credential/internal/e2e/local/perholder_integration_test.go` `TestPerHolderLocalCloseRevokes`（本机环境关闭之后凭据的使用者里没有它，为它签发的令牌被撤销）

### REQ-credential-delivery-020

沙箱必须能作执行环境：环境变量、文件、助手程序与目录各种形态在沙箱里都可用。

- **验收**：以沙箱为执行环境通过[授权代码托管服务之后的沙箱工作](../journeys/journey-credential-authorized-repository-work.md)与[共用工具登录](../journeys/journey-credential-shared-tool-login.md)的旅程，并且一份凭据以环境变量投放时沙箱里新启动的命令读得到它。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`；`pkg/credential/internal/e2e/sandboxed/tool_login_integration_test.go` `TestSharedToolLogin`

### REQ-credential-delivery-021

平台所在主机上直接运行的工具必须能作执行环境：业务模块为一次运行给出一个根目录，文件写在它之下，助手程序与目录同样可用，不需要沙箱。

- **验收**：在没有装配沙箱的部署上，业务模块给出一个根目录并声明一个文件项与一个 git 的助手程序，再以这个根目录之下的目录为家目录启动 git；git 访问一个需要认证的仓库成功，主机上根目录与部署者为助手程序指定的目录之外的文件没有改动；这次运行结束并关闭环境之后，根目录之下系统写的文件都不在。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/local/local_run_integration_test.go` `TestLocalRunClone`

### REQ-credential-delivery-022

业务进程运行在 macOS 与 Linux 上时，本文档的其余各条功能需求都必须成立。

- **验收**：业务进程运行在 Linux 上的部署，通过 REQ-credential-delivery-020 与 REQ-credential-delivery-021 的验收；运行在 macOS 上的部署，通过 REQ-credential-delivery-021 的验收。REQ-credential-delivery-020 只在 Linux 上验收，原因是 GitHub 托管的 macOS 运行器没有 Docker；沙箱里的通路沿平台与沙箱之间已有的连接，不要求沙箱连回宿主网络，在 macOS 与 Linux 上行为相同（[adr-credential-helper-channel](../../adr/adr-credential-helper-channel.md)）。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/repository_integration_test.go` `TestAuthorizedRepositoryWork`；`pkg/credential/internal/e2e/sandboxed/tool_login_integration_test.go` `TestSharedToolLogin`；`pkg/credential/internal/e2e/local/local_run_integration_test.go` `TestLocalRunClone`（local 包的用例每日在 macos-26 上由 integration.yml 的 integration-local-macos 运行；sandboxed 包的用例只在 Linux 上验证）

### REQ-credential-delivery-023

业务模块必须能把一份只用来签名的 SSH 密钥以签名入口的形态交给执行环境：环境里的 ssh 与 git 经它完成认证，环境里读不到私钥。

- **验收**：一份只用来签名的 SSH 密钥以签名入口投放在沙箱里；沙箱里的 git 经 SSH 克隆一个需要认证的仓库成功；在沙箱的文件系统与各进程的环境变量里找不到私钥；停用凭据之后同样的克隆失败。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/signing_integration_test.go` `TestSigningEntryClone`

### REQ-credential-delivery-024

系统必须为助手程序每一次取凭据的应答留下记录，带执行环境、请求里的主机、结果与用到的凭据别名，不含取值；签名的记录见 REQ-credential-077。

- **验收**：沙箱里的 git 经助手程序取了两次凭据，一次取到，一次访问的是没有为它声明凭据的主机而没有取到；审计里有两条记录，各带沙箱的标识、主机与各自的结果，取到的那一条另带别名，其中没有令牌。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/helper_retry_integration_test.go` `TestHelperAnswersAreAudited`

### REQ-credential-delivery-025

助手程序暂时连不上系统时必须在部署者设置的时限之内重试；超过时限时，工具必须分得清连不上系统与没有凭据。

- **验收**：沙箱里一条命令经助手程序取凭据时业务进程正在重启，重启并重新接上沙箱的通道在时限之内完成，这次取凭据成功；业务进程停止超过时限时，助手程序以不同于没有凭据的退出码结束，并在标准错误里说明连不上系统。
- **状态**：已实现
- **端到端测试**：`pkg/credential/internal/e2e/sandboxed/helper_retry_integration_test.go` `TestHelperRetriesAcrossRestart`、`TestHelperGivesUpWithExit75`

### REQ-credential-delivery-026

凭据被停用或宿主的 SSH agent 连不上、签名入口因此列不出密钥或签不了名时，系统必须留下分得清这两种原因的记录，记录带执行环境与凭据别名，不含宿主上的路径，且数量不随环境里的进程连接签名入口的次数增长。

- **验收**：一个执行环境的签名入口用到两个别名，一个所指的凭据已停用，另一个所指宿主的 SSH agent 连不上；环境里的进程反复列出密钥并请求签名之后，审计里签名请求的记录带这两种原因与两个别名，日志里两个别名的记录各带自己的原因与环境标识，这些记录都不含宿主 SSH agent 的套接字路径；紧接着再反复连接，日志的条数不增加。
- **状态**：已实现
- **端到端测试**：未实现

## 约束

- 送进执行环境的凭据是明文，环境里的任何进程都读得到；泄露之后的损失由凭据自己的权限与寿命决定。
- 环境变量形态要求业务模块在每次启动命令之前向系统取一次环境变量；REQ-credential-delivery-001、REQ-credential-delivery-012 与 REQ-credential-delivery-017 以此为前提。
- 以环境变量拿到凭据的命令在运行期间拿不到新的取值；以文件拿到凭据的命令只在它重读文件时拿到新的取值。
- 系统写进环境的文件整份归系统：环境里的工具对它的改动在下一次更新时丢失。
- 一个文件由多份凭据拼成时，其中一份给不出取值，整个文件不存在。
- 签名入口在凭据停用期间仍在环境里，指向它的环境变量照常给出，只是签不了名；REQ-credential-delivery-017 里撤回的文件、助手程序与环境变量不含它。助手程序应答与签名的记录数量由环境里的进程决定。
- 撤回投放与删除凭据都收不回环境里的进程已经读到的取值；停用收不回已经交给环境的工具登录目录。
- 取值变化之后环境里的更新随即进行；做出这次变更的不是持有该环境的业务进程、或更新中途失败时，至多晚一个部署者设置的检查间隔。部署者设置的续期间隔与检查间隔须小于令牌的续期窗口，否则 REQ-credential-delivery-010 与 REQ-credential-delivery-011 不成立。
- 执行环境恢复之后到文件重新写好之间，先启动的命令读到的是恢复之前的内容或读不到；业务模块在恢复之后、执行命令之前自己触发一次重新投放即没有这段间隔。
- 配置内容里写到环境里的路径时以环境的根开头；主机上直接运行的工具看到的路径在根目录之下。
- 主机上直接运行的工具作执行环境时，业务进程重启之后要业务模块重新打开这个环境；在那之前它的文件不更新，助手程序不可用。
- macOS 主机上把登录写进系统钥匙串的工具不读交给它的目录：对这样的工具，主机上直接运行时目录形态不可用。
- 一个环境的投放声明落下之后，为这个环境取环境变量的任何调用都拿得到其中的取值，不论是谁发起的。
- 工具登录的目录与助手程序的使用只能在建立沙箱时定下，沙箱建成之后不能增减：建成之后才声明目录的请求被拒。
- 保存工具登录的目录丢失期间，挂着它的沙箱恢复不了，直到系统把目录建回。

## 假设与依赖

- 部署装配了第三方凭据能力。
- 部署装配了事件总线与事务发件箱；没有时业务模块收不到 REQ-credential-delivery-016 的通知。
- 部署装配了审计能力；没有时 REQ-credential-delivery-024 不成立。
- 以沙箱为执行环境时，部署装配了沙箱能力；写入文件时指定权限与代建目录、删除文件、沙箱向业务模块发请求、沙箱状态变化的通知、沙箱的处理器架构、归运行身份的私有目录（REQ-sandbox-081 至 REQ-sandbox-087）可用。没有它们时 REQ-credential-delivery-020 不成立。
- 以沙箱为执行环境时，部署装配了事件总线与事务发件箱；没有时沙箱恢复之后的投放要业务模块自己触发，沙箱销毁之后的释放要等系统的定期检查。
- 部署者为主机上直接运行的工具指定了助手程序所用的目录；没有时 REQ-credential-delivery-021 里的助手程序不可用。
- 部署者为要用的各种处理器架构提供助手程序；没有时 REQ-credential-delivery-005、REQ-credential-delivery-006 与 REQ-credential-delivery-011 不成立。
- 业务进程与读写工具登录的工具以同一个用户编号运行。
- 以 OpenSSH 的 ssh 经签名入口认证时，环境的镜像里有运行身份用户编号的用户条目；没有时 REQ-credential-delivery-023 不成立。
