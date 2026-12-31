# 业务模块在服务端代成员调用第三方接口，并在主机上直接运行工具

## 参与者

组织成员甲，在组织 T 里登录。业务模块，在组织 T 的请求上下文里调用凭据能力。另有部署者，已完成下列前置条件里的声明。

## 前置条件

- 部署装配了凭据能力、它的投放与管理接口，没有装配沙箱。
- 部署者声明了代码托管服务为授权提供方，它签发的访问令牌寿命为一小时。
- 业务进程所在的主机上装有 git，部署者指定了助手程序所用的目录。
- 成员甲在代码托管服务上有一个可以推送的私有仓库。

## 步骤

1. 成员甲经接口对代码托管服务授权，得到一份归自己的有效凭据。
2. 成员甲在界面上请求列出自己的仓库。业务模块以甲为发起者登记为这份凭据的使用者，取得访问令牌，在服务端调用代码托管服务的接口；甲看到仓库的清单。
3. 两小时之后成员甲再次请求；业务模块再取一次，得到的是一枚没有过期的访问令牌，调用成功，其间业务模块没有做任何续期的调用。
4. 成员甲查看这份凭据的使用者，其中有业务模块登记的那一个。
5. 成员甲发起一项在主机上直接运行的工作。业务模块为这次运行给出一个根目录，以甲为发起者声明投放：一个 git 的助手程序与一个写着 git 配置的文件，配置里助手程序的路径以环境的根开头；再以根目录之下的目录为家目录启动 git 克隆私有仓库，克隆成功。
6. 主机上根目录与部署者为助手程序指定的目录之外的文件没有任何改动。
7. 这次运行结束，业务模块关闭这个执行环境；根目录之下系统写的文件都不在，凭据的使用者里不再有这次运行。
8. 一个定时任务以没有发起者的调用登记为这份凭据的使用者；被拒，原因是不被允许。
9. 成员甲停用这份凭据；第 2 步登记的使用者再取值得到不可用。甲重新启用之后，同一个使用者不必重新登记即取值成功。

## 结果

- 业务模块在服务端直接用上成员授权的凭据，不经过任何执行环境，令牌由系统续期。
- 主机上直接运行的工具以与沙箱里相同的声明取得凭据，不需要沙箱。
- 凭据被谁使用对它的主人可见，停用对各种使用者同样生效。

## 备选路径

- 第 2 步的凭据归组织：任何成员发起的请求与定时任务都可以取用它。
- 第 3 步之前成员甲在提供方那里撤销授权：到下一次续期之后凭据失效，已有的访问令牌到期之后业务模块取值得到不可用，甲收到凭据失效的通知。
- 第 5 步声明的文件路径在根目录之下不可写：声明答出失败而已经生效，查询投放的情况得到该项未送达与原因。
- 第 2 步之后业务模块以成员乙为发起者对同一个使用者登记：被拒，原因是不被允许；业务模块为乙另用一个使用者。

## 覆盖的需求

- `REQ-credential-008`
- `REQ-credential-024`
- `REQ-credential-028`
- `REQ-credential-030`
- `REQ-credential-033`
- `REQ-credential-043`
- `REQ-credential-051`
- `REQ-credential-054`
- `REQ-credential-055`
- `REQ-credential-063`
- `REQ-credential-071`
- `REQ-credential-073`
- `REQ-credential-delivery-002`
- `REQ-credential-delivery-005`
- `REQ-credential-delivery-009`
- `REQ-credential-delivery-019`
- `REQ-credential-delivery-021`

## 端到端测试

`pkg/credential/internal/e2e/local/direct_use_integration_test.go` `TestBackendDirectUse`（步骤 1 至 4、8、9）、`TestDirectUseWithoutDelivery`（没有装配凭据投放的部署里第 2 步的直接取用）；`pkg/credential/internal/e2e/local/local_run_integration_test.go` `TestLocalRunClone`（步骤 5 至 7）；`pkg/credential/internal/e2e/local/alternatives_integration_test.go` `TestTenantCredentialAnyone`（第 2 步的凭据归组织）、`TestRevokedBecomesInvalid`（第 3 步之前成员甲在提供方那里撤销授权；以同一账号重新授权之后凭据恢复有效）、`TestUnwritableItemReported`（第 5 步声明的文件路径在根目录之下不可写）、`TestSecondMemberRefused`（第 2 步之后以成员乙为发起者对同一个使用者登记）；`pkg/credential/internal/e2e/local/perholder_integration_test.go` `TestPerHolderLocalCloseRevokes`（第 7 步的凭据由根凭据为每个使用者各签发一枚令牌时，关闭环境之后系统撤销为这个环境签发的令牌）。用例直接调用凭据能力，不经 HTTP。每个用例在 SQLite 与 PostgreSQL 两种数据库上各跑一遍；步骤之间经过的时间以推进替换后的时钟模拟。

第 1 步与第 4 步经管理接口的部分由 `pkg/credential/admin` 的路由用例覆盖；在提供方那里撤销授权之后甲收到的凭据失效通知由 `pkg/credential/admin` 的用例覆盖。
