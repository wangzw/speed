# 租户

租户功能的文档索引。主文档给出请求侧的租户解析、名册与生命周期、共享表加租户列的语句过滤；租户准入层、管理面、个人租户与自助创建为其子模块。

## 索引

| 文档 | 内容 |
|---|---|
| [tenant](design-tenant.md) | 租户：请求侧的租户解析、名册与生命周期、共享表加租户列的语句过滤 |
| [tenant-admission](design-tenant-admission.md) | 租户准入层：身份是否获准进入已解析的租户、租户级认证强度要求、冒充的租户范围 |
| [tenant-admin](design-tenant-admin.md) | 租户管理面：名册的平台域读写路由、组织所有者自己的转移请求与取消路由，以及账户级的目标路由；请求侧共用 `OrganizationWriter`，目标侧用 `OwnershipTarget`，判定与审计分开 |
| [tenant-profile](design-tenant-profile.md) | 租户资料：组织资料的读取与写入路由、视图与所有者暴露边界 |
| [tenant-ownership](design-tenant-ownership.md) | 所有者转移请求、确认与组织删除：确认与删除是跨名册、策略与成员关系的一条事务 |
| [tenant-personal](design-tenant-personal.md) | 个人租户：账户事务内的建立与墓碑、生命周期钩子、提交后的幂等补完与种类解析 |
| [tenant-selfcreate](design-tenant-selfcreate.md) | 业务组织自助创建：创建路由、开关与特性、上界、创建锁、审计与命名空间 |

## 实现状态

| 子模块 | 状态 |
|---|---|
| [tenant-admission](design-tenant-admission.md) | 已实现 |
| [tenant-admin](design-tenant-admin.md) | 部分实现 |
| [tenant-profile](design-tenant-profile.md) | 已实现 |
| [tenant-ownership](design-tenant-ownership.md) | 部分实现 |
| [tenant-personal](design-tenant-personal.md) | 部分实现 |
| [tenant-selfcreate](design-tenant-selfcreate.md) | 已实现 |
