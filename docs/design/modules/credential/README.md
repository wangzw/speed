# 凭据

凭据功能的文档索引。主文档给出第三方凭据的保管、使用者与取用的记账、取值的续期与用户授权的取得；把凭据送进执行环境的投放层与管理面为其子模块。

## 索引

| 文档 | 内容 |
|---|---|
| [credential](design-credential.md) | 凭据：保管与生命周期、使用者与取用、续期器与目录型凭据、用户授权、直接取用 |
| [credential-delivery](design-credential-delivery.md) | 凭据的投放：投放计划、收敛、助手程序与它的调用约定、载体接口，沙箱载体与本机载体 |
| [credential-admin](design-credential-admin.md) | 凭据管理面：租户级凭据与成员自己的凭据的管理路由、按归属判定、秘密只写不读与审计前置 |

## 实现状态

| 子模块 | 状态 |
|---|---|
| [credential-delivery](design-credential-delivery.md) | 部分实现 |
| [credential-admin](design-credential-admin.md) | 未实现 |
