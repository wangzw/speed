# 设置

设置功能的文档索引。主文档给出模块声明的运行期参数、三级回退、以快照读取、变更事件的发布与订阅；管理面为其子模块。

## 索引

| 文档 | 内容 |
|---|---|
| [settings](design-settings.md) | 设置：模块声明的运行期参数、三级回退、以快照读取、变更事件的发布与订阅 |
| [settings-admin](design-settings-admin.md) | 设置管理面：按层的读写路由、按层判定、敏感遮蔽与审计前置 |
| [settings-tenantadmin](design-settings-tenantadmin.md) | 租户设置管理面：租户层的读写路由、声明归属、有效值 OR 与平台下限、`WriteSettings` 与审计前置 |

## 实现状态

| 子模块 | 状态 |
|---|---|
| [settings-admin](design-settings-admin.md) | 部分实现 |
| [settings-tenantadmin](design-settings-tenantadmin.md) | 已实现 |
