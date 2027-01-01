# admin-ui

admin-ui 是平台侧与租户侧的管理面在浏览器里的页面家族，处在能力 UI 包这一层，由宿主接到自己的路由层与外壳上。它拥有平台资产的页面、按租户寻址的页面、组织管理面的包装页与平台侧、租户侧各自的声明，以及页面共用的操作束、反馈与刷新约定。它不拥有当前租户、不做导航与路径匹配、不判定权限，也不读[特性](../../../glossary.md)态。进入职责清单前的心智模型只有一句：平台侧与租户侧的管理面共用一套页面组件与操作束约定，成员与角色两页是组织管理面自己的页面，差别主要在壳与数据来源。

第一遍为“职责”与“外部接口契约”，先给出平台侧与租户侧的分工与页面声明；“依赖”“UML 图”“核心数据结构”随读随查，“核心算法与流程”按页面查阅，其中“一次管理请求”与“入口的派生”在前，“错误与失败语义”作查表用。竞态与边界情形（刷新与写入的交错、代为操作期间记录区收起、面板在途时的关闭）是最后的自检项。

## 职责

`@speed/admin-ui` 交付两个管理面，共用同一套页面组件、声明结构与操作束接口。

**平台管理面**是平台员工的管理后台组件族：把后端的平台管理面渲染成一组由平台员工操作的页面。它对应后端的下列管理面：

- **管理租户名册**：读写名册，经 `/api/v1/system/tenants`（[tenant.admin](../tenant/design-tenant-admin.md)、[ADR-admin-tenant](../../../adr/adr-admin-tenant.md)）。
- **管理账户**：列出账户、查看详情并写入，经 `/api/v1/system/auth/accounts`。
- **管理服务账户**：列出、建立并管理归属 `system` 组织的[服务账户](../../../glossary.md)，签发与撤销它的[服务密钥](../../../glossary.md)，经 `/api/v1/system/auth/service-accounts`（[authn.serviceaccount](../authn/design-authn-serviceaccount.md)）。
- **管理会话**：按账户列出会话并撤销，经 `/api/v1/system/auth/accounts/:id/sessions` 与 `/api/v1/system/auth/sessions/:id`。
- **管理代为操作**：列出与终止代为操作记录，经 `/api/v1/system/tenants/{tenant}/impersonations`；运营者自身会话上的代为操作状态读取、发起与结束，经 `/api/v1/auth/impersonation`。
- **管理权限**：读写角色、授权与账户绑定，读取权限目录，经 `/api/v1/system`。
- **管理邀请与成员**：按租户读写邀请与成员，经 `/api/v1/tenants/{tenant}/invitations` 与 `/api/v1/tenants/{tenant}/members`。
- **管理 SSO 提供方**：按租户读写提供方与域名，经 `/api/v1/tenants/{tenant}/sso/providers`。
- **读写设置**：读写运行期设置，经 `/api/v1/system/settings`（[settings.admin](../settings/design-settings-admin.md)、[ADR-admin-settings](../../../adr/adr-admin-settings.md)）。
- **读写短信模板**：读写运行期短信模板，经 `/api/v1/system/sms`。
- **查询审计**：检索与导出审计记录，经 `/api/v1/system/audit`（[audit.admin](../audit/design-audit-admin.md)、[ADR-audit-admin](../../../adr/adr-audit-admin.md)）。

**组织管理面**是租户侧的管理面：挂在 `/organization/admin`，渲染在 [product-shell](design-web-product-shell.md) 之内，作用于宿主给出的当前租户。它经 `/api/v1/tenants/{tenant}/...` 寻址该租户的邀请与成员、SSO 提供方、服务账户、运行期设置、角色权限与组织资料，不读 `/api/v1/system` 下的任何接口。它复用平台管理面的页面组件，但成员与邀请是组织管理面自己的页面（`OrganizationMembersPage`）：租户是请求的路径段，页面不持租户选择器，不读平台账户检索。平台管理面的邀请与成员页是 `InvitationsPage`。两页的成员卡、成员面板、邀请的“发出邀请”与“邀请记录”两个小节与一次性链接面板是同一套包内组件，顺序同为成员在前、邀请在后；两页只在数据来源上不同：组织页按当前租户与当前租户的权限集接线，平台页按所选组织与平台操作束的读结果接线，另有组织选择器与直接添加成员的表单。组织管理面的入口（账户菜单里的“组织管理”与首页卡片）由宿主从收窄后的声明与排除条件派生，见“入口的派生”与 [design-web](design-web.md) 的“管理面”；进入后侧栏是宿主给的区域侧栏，第一项“返回应用”，其后平铺各页。平台管理面的侧栏第一项同样是“返回应用”，由宿主经 `AdminShell` 的 `leadingNavItems` 给出，账户菜单里没有它。

**平台管理面的根（`/`）渲染仪表盘**，其指标与最近活动由名册读与审计读拼出；各管理面的列表页可链入其详情页。

**每个页面以本包的 `AdminPageHeader` 开篇**（它绑定 ui-kit 的 `PageHeader`）：页标题即该页的一级标题，一条到该页的面包屑，以及页头操作。平台管理面的面包屑从管理后台起；组织管理面的面包屑从组织名称直接到该页，起点是当前组织的名称，不可点：组织管理面没有自己的根页面，起点只回答“这是哪个组织”，既不重复租户导航里的“首页”，也不把组织名做成回到首页的链接，也不设中间的分组层。页的刷新动作的位置与范围见“页的刷新动作”；组织管理面的页面不设刷新动作，数据随自动重读与写入成功后的失效重读更新。标题层级因此不跳级：`AsyncSection` 的占位与各节的次级标题都渲染在它之下。

**为平台管理面交付平台侧的外壳。** 平台资产（名册、账户、服务账户、会话、代为操作记录、权限、设置、短信、审计）在 `/api/v1/system` 下，在平台域判定：名册是平台资产，审计表持有全部租户的行，设置的全局层是平台操作。邀请与成员页、SSO 提供方页按租户寻址，在 `/api/v1/tenants/{tenant}` 下，在那个租户的域判定；持 `platform-admin` 本身不放行，调用方须在该租户另有绑定。平台管理面因此没有**当前租户**切换器，也没有租户作用域的查询键：它不认识“当前租户”这个概念；按租户寻址的邀请与成员页、SSO 提供方页与设置页的组织层持的是请求的实参（租户选择器），不是当前租户。组织管理面反之：当前租户由宿主给出、作为每条请求的路径段，租户作用域的查询键随之按租户分段；平台域权限在它上面同样不放行；它仍不持切换器，也不自己推导当前租户。

**用 [layout-kit](design-web-layout-kit.md) 的 `AppShell` 作平台管理面的外壳骨架。** 管理后台壳把带标签的声明派生出的平台导航交给 `AppShell` 渲染：固定顶栏、随视口变化的导航抽屉（`md` 及以上常驻、以下为临时覆盖式）与内容区都由它提供（[layout](design-web-layout.md)），本包不为平台管理面另造一套帧。宿主可经 `leadingNavItems` 在派生导航之前放自己的条目（如返回应用），它们按给定顺序排在派生条目之前。组织管理面不渲染自己的帧：它挂在租户侧 `ProductShell` 的 `AppShell` 内容区，`OrganizationAdminProvider` 只安装上下文、不渲染 DOM。外壳形态由宿主经 `shellLayout` 选定，缺省顶栏形态；侧栏形态把品牌、头部动作、用户菜单移进侧栏，本包同样不重新解释。外壳的主导航标签取本包的 `shell.title`（“管理后台”），导航地标默认以本包的 `shell.navLabel`（“管理后台导航”）命名，宿主可经 `navLabel` 另给名字（经 `AppShell` 的 `navLabel`），与其它外壳的导航地标可区分。两处外壳因此形态一致：侧栏不随内容滚走，窄视口是汉堡抽屉而非把导航堆在内容上方，桌面侧栏由宿主显式选择收起，内容区是页面内容的唯一滚动层。

**在平台管理面的按租户寻址页面上提供租户选择器。** 权限页、邀请与成员页、SSO 提供方页与代为操作页都把租户当作**路径段参数**，但落点与判定域不同：权限页在 `/api/v1/system/tenants/:tenant/roles` 与 `/bindings` 下，邀请与成员页在 `/api/v1/tenants/{tenant}/invitations` 与 `/members` 下，SSO 提供方页在 `/api/v1/tenants/{tenant}/sso/providers` 下，代为操作记录页在 `/api/v1/system/tenants/{tenant}/impersonations` 下。这些页面仍是平台员工的页面，但每条请求指名它作用到的租户；租户是请求的一个实参，不是会话的当前租户。**判定域随能力而定。** 邀请与成员页、SSO 提供方页按那个租户域判定：调用方要在该租户持有 `tenant-admin` 或相应权限，`platform-admin` 本身不放行：平台管理员要管理某个业务租户，得由该租户的管理员授予。权限页按平台域判定：调用方要在平台域持有 `authz.role.read` 或 `authz.role.manage`。代为操作是平台能力，记录页与发起按平台域判定：路径或正文里的租户是被代为操作记录限定的数据，不是策略域，平台管理员不必是目标租户的成员，只在目标租户持有 `tenant-admin` 的调用方不通过；被代为操作的账户必须是该租户的有效成员这条限制不变。页面因此持一个租户选择器（数据来自平台名册读 `GET /api/v1/system/tenants`），在其取值为空前禁用该页的租户作用域读。选择器的选项不含状态为已删除的租户：它的成员关系、角色与绑定已随删除清除，邀请与成员页、SSO 提供方页的租户路径对它答 404，权限页的写对它答 409；`tenant` 查询参数点名一个已删除的租户时视同未选。选项先列业务租户、后列个人租户（按名册视图的 `kind`），各组内保持名册读的次序。这些页面各接受可选 prop：`tenant` 受控给出作用域（给出即锁定该值并隐藏选择器）、`defaultTenant` 作为初值（优先于 URL）与 `onTenantChange`（每次改选上报宿主）。`tenant` 与 `defaultTenant` 都缺席时初值取自页面 URL 的 `tenant` 查询参数（缺省为空），故一条链接能把租户上下文带过页界；选择器仍是此后改变它的途径。这些页面因此都读 `tenant` 查询参数，README 写明这条。租户实参一律是名称：选择器以名称作值，`?tenant=` 携带的也是名称，内部标识不出现在地址栏。代为操作页的发起表单与被代为操作记录共用这一个选择：目标租户是请求的必填字段，被代为操作的账户必须是该租户的成员（REQ-platform-admin-024），故发起表单不另设租户输入，未选租户时提交不可用；选择器放在页头之下、两者之上，并写明它同时决定发起与记录。

**两个面都复用声明式注册接口。** 每个页面导出的一份声明即 [route-kit](design-web-route-kit.md) 的 `RouteDeclaration`：路径 pattern、视图回调、可选导航标签、可选权限码、该页依赖的特性名（`requires`）（[ADR-web-route-seam](../../../adr/adr-web-route-seam.md)）。`permission` 是数据，本包不据它判定；`label` 缺席即该页不进导航。`requires` 同样是数据，本包不据它判定：宿主经 route-kit 按特性在场收窄注册接口，特性缺席的页面与未登记路径走同一个未命中回退，导航里也不出现（[ADR-web-route-kit](../../../adr/adr-web-route-kit.md)）。声明由应用的组合层收齐后交给路由层渲染；本包不 import `route-kit`，也不自己做路径匹配或导航。两个面的上下文都交出一个 `onNavigate` 回调接口：宿主给了它，帧内点一条导航项即把该项的路径交回调（由宿主的路由器就地跳转，不整页重载），不给则该项是整页链接。租户侧的 [product-shell](design-web-product-shell.md) 用同一份声明结构，两者只是壳不同。

### 非职责

- **不拥有、不切换当前租户。** 切换当前租户是租户侧的动作，归 [tenancy-ui](design-web-tenancy-ui.md)；管理名册（开租户、发起所有者转移请求、删除与停用）是平台管理面的动作。切换改的是宿主的路由，管理改的是名册，两者不共用控件、不共用查询键。平台管理面的按租户寻址页面持的租户选择器选的是**请求的实参**，不是当前租户；组织管理面把宿主给出的当前租户写进请求路径，仍不持切换器。两个面的租户都不由本包推导。
- **不做导航、不解析 URL。** 页面的路径匹配、链接构造、深链接解析与未命中回退归 `route-kit` 的收集方，特性缺席的页面落到未命中回退同样在那里发生；本包只提供页面与它们的声明，不做路径匹配。
- **不读特性态。** 本包不取回特性文档，也不调用 auth-core 读特性态的钩子；页内控件所依赖的特性是否在场，由宿主经 `AdminShell` 的 `hasFeature` 给出（[ADR-web-feature-state](../../../adr/adr-web-feature-state.md)）。
- **不做判定。** 名册、账户、服务账户、会话、代为操作、权限、邀请与成员、SSO、设置、组织资料与审计的授权判定都在服务端做出（判定域按能力：代为操作与权限在平台域，服务账户随模式在平台域或那个租户的域，邀请与成员、SSO 与组织资料在那个租户的域，设置的全局层在平台域、租户层在那个租户的域），本包只渲染应答；路由级的授权是宿主的组合（经 [layout-kit](design-web-layout-kit.md) 的路由守卫与 [auth-core](design-web-auth-core.md) 的权限读数），不在本包内。
- **不遮蔽敏感值。** 敏感设置项的值由 [settings.admin](../settings/design-settings-admin.md) 在应答里遮蔽；本包照渲染应答，不做第二处遮蔽。
- **不持规则、不持数据。** 每条路的动作是一次生成的调用；名册的写入语义、账户的状态机、权限的取值、审计的列都在各自的模块里定义。
- **不拥有查询客户端。** 读经 `@speed/api-sdk` 的生成 react-query（[REF-tanstack-query](../../../references.md)）钩子跑在宿主拥有的 QueryClient 上，写经同一 `bindRequestFn` 绑定的生成 mutation；本包从不自造 QueryClient。查询键由生成钩子自带（`get<operation>QueryKey`），本包不自写键，只在应答随请求语言变化的读（权限目录、平台设置）的生成键之后追加当前界面语言一段；平台管理面按租户寻址的读的键由生成工厂按租户分段。组织操作束在生成键之外再经 [auth-core](design-web-auth-core.md) 的 `tenantQueryKey` 把当前租户写成键的最外层段（[ADR-web-tenant-query-key](../../../adr/adr-web-tenant-query-key.md)），写经同一工厂失效，故切租户即换键。

## 外部接口契约

本包的公开接口由 `web/packages/admin-ui/src/index.ts` 导出：平台管理面各页的页面声明集与页面组件、平台管理后台壳、导航分组表（`adminNavGroups` 与 `AdminNavGroup`）以及页面读写的操作束。组织管理面的公开接口是声明集 `organizationAdminRoutes`、无壳的 `OrganizationAdminProvider`、面包屑提供者 `OrganizationAdminBreadcrumbProvider`、轻量包装页、组织操作束及其发布上下文。页面声明的结构与壳的入参以及组织管理面各自的导出如下。

```tsx
// 一份页面声明：结构即 route-kit 的 `RouteDeclaration`——路径 pattern、视图回调、
// 可选导航标签、可选权限码、可选特性名列表。本包不 import `route-kit`，导出满足
// 该结构的值。`requires` 的元素类型是 `@speed/api-sdk/features` 的 `FeatureName`，
// 比 route-kit 的字符串更窄，故声明仍可赋值给 `RouteDeclaration`。
// `id`、`group` 与 `icon` 是本包自加的额外可选字段：`id` 是每个管理面的稳定
// 身份（兄弟链接按它解析），`group` 指定该页归属的导航分组（见下），`icon` 是
// 导航项的装饰性前导图标；三者都只是数据，不在 route-kit 的结构里，故带它们的
// 声明仍可赋值给 `RouteDeclaration`。
interface AdminRoute {
  readonly id?: string
  readonly path: string
  readonly view: (context: AdminRouteContext) => ReactNode
  readonly label?: ReactNode
  readonly permission?: string
  readonly requires?: readonly FeatureName[]
  readonly group?: string
  readonly icon?: ReactNode
}

// 一个导航分组：稳定 id、已翻译标题、可选装饰图标与可选初始折叠态。图标在
// 侧栏收起的窄栏里代替被裁剪的标题。本包导出 `adminNavGroups`
// 作为缺省分组表；宿主也可传入自己的（改顺序或改标题）。
interface AdminNavGroup {
  readonly id: string
  readonly label: ReactNode
  readonly icon?: ReactNode
  readonly defaultCollapsed?: boolean
}

// 管理后台壳：由带标签的声明派生平台导航，渲染宿主的路由内容。
interface AdminShellProps {
  readonly routes: readonly AdminRoute[]
  // 特性判定：答一个特性名在本进程是否在场。必填；壳经包内上下文把它交给
  // 页面，页内依赖特性的控件据它渲染与否（见「特性在场的接收」）。
  readonly hasFeature: (name: FeatureName) => boolean
  // 导航分组表：给了它即按分组渲染（组按表内顺序、组内按声明顺序，
  // 无分组的声明排在组之前）；不给即渲染扁平单列。
  readonly navGroups?: readonly AdminNavGroup[]
  // 宿主在派生导航之前放的条目（如返回应用），按给定顺序排在派生条目之前，
  // 条目的 `onClick` 由宿主提供、壳不包装；不给即只有派生导航。
  readonly leadingNavItems?: readonly AppShellNavEntry[]
  readonly children: ReactNode
  readonly title?: ReactNode
  readonly headerActions?: AppShellNavSlot   // 横幅标题之后的宿主内容；同外壳的槽形态，可给渲染函数取窄栏状态
  // 导航地标的可及名；不给时取本包的 `shell.navLabel`。
  readonly navLabel?: string
  // 帧内导航的点击回调：给了它即把被激活条目的路径交回调（宿主的路由器
  // 就地跳转）；不给即该项是整页链接。只有纯主键点击交回调，带修饰键、
  // 非主键或已由其它处理器声明的激活交给浏览器（layout-kit 的
  // `isPlainPrimaryClick`）。
  readonly onNavigate?: (href: string) => void
  // 某条路径是否是当前页，由宿主判定（本包不做路径匹配）；每个导航项的
  // `selected` 取自它。不给即无选中项。
  readonly isSelected?: (path: string) => boolean
  // 接受链接的构造器：给一条已签发邀请的令牌，返回接受链接（宿主相对的
  // 路径或绝对 URL）。邀请与成员页在签发成功后据此展示链接；不给则展示
  // 裸令牌。落点是宿主的公开路由，只有宿主知道，故路径由宿主给出。
  readonly invitationLink?: (token: string) => string
  // 宿主的账户设置页的位置（宿主相对的路径或绝对 URL），运营者在那里登记
  // 两步验证。加强认证对话框在本人账户没有启用的因素时据此渲染前往入口；不给
  // 则只渲染文案、不渲染入口。账户设置页是宿主的路由，只有宿主知道其路径。
  readonly accountHref?: string
  // 开始或结束代为操作落定之后的宿主动作：宿主在其中逐出以旧身份取得的缓存、
  // 重读会话与依赖身份的宿主状态、把页面带到合适的位置。代为操作页的发起与
  // 结束成功后、在该次尝试之外调用一次；它的拒绝被页面包住，不渲染失败，
  // 也不改判已落定的写入。给出它即由宿主让操作者持续得知代为操作已开始（示范
  // 宿主由代为操作横幅与顶部栏的身份指示承担）；不给则页面只失效自己的状态读与记录读。身份变更
  // 之后每个读所属的身份都变了，这件事只有持有缓存与会话的宿主做得了。
  readonly onImpersonationChange?: (change: 'started' | 'ended') => void | Promise<void>
  // 代为操作写入发出之前的宿主动作：宿主的自有壳据此在请求落地前进入「正在开始」
  // 状态。返回的函数在该次尝试未落地（被拒、被加强认证门控接管或抛错）时调用；
  // 落地的那次由宿主在 `onImpersonationChange('started')` 落定后自行释放。
  readonly onImpersonationStarting?: () => void | (() => void)
  // AppShell 的帧槽与受控 prop，原样透传：桌面侧边栏收起对、抽屉宽度、
  // 整体菜单、横幅、受控的窄视口抽屉开合、抽屉纸内的首尾内容。
  readonly sidebarCollapsed?: boolean
  readonly onSidebarCollapsedChange?: (collapsed: boolean) => void
  readonly sidebarWidth?: number
  readonly shellLayout?: AppShellShellLayout
  readonly userMenu?: ReactNode
  readonly banner?: ReactNode
  readonly mobileOpen?: boolean
  readonly onMobileOpenChange?: (open: boolean) => void
  readonly navHeader?: AppShellNavSlot
  readonly navFooter?: AppShellNavSlot
  readonly sx?: SxProps<Theme>
}

// 无帧的包级上下文：AdminShell 安装的同一组上下文，不带 AppShell 与内容
// 内边距。给渲染自有平台壳（自有 chrome、对话框、侧边面板）的宿主使用。
interface AdminProviderProps {
  readonly hasFeature: (name: FeatureName) => boolean
  readonly onNavigate?: (href: string) => void
  readonly session?: AuthSession
  readonly invitationLink?: (token: string) => string
  readonly accountHref?: string
  readonly onImpersonationChange?: (change: 'started' | 'ended') => void | Promise<void>
  readonly onImpersonationStarting?: () => void | (() => void)
  // 宿主交来的（已按特性在场收窄的）路由表；页面按声明的稳定 `id` 解析兄弟页。
  readonly routes?: readonly AdminRoute[]
  readonly children: ReactNode
}
```

- **框架 prop 原样透传。** `shellLayout` 是外壳形态，`sidebarCollapsed` / `onSidebarCollapsedChange` 是 `AppShell` 的桌面侧边栏收起对，`sidebarWidth`、`userMenu`、`banner`、`mobileOpen` / `onMobileOpenChange` 与 `navHeader` / `navFooter` 是帧的宽度、顶栏槽、横幅槽、受控的窄视口抽屉与抽屉纸内的首尾槽。这些 prop 被拾起后逐字转给 `AppShell`，本包不重新解释、不加自己的 chrome。给出收起回调即在帧的顶栏（侧栏形态下为抽屉纸顶部行）渲染收起／展开按钮并回报每次翻转，不给即维持一直展开的常驻抽屉；收起态是宿主持有的普通值。租户侧的 [product-shell](design-web-product-shell.md) 用同一组 prop，两处外壳在这条上一致。`leadingNavItems` 不属于透传：它的条目是 `AppShellNavEntry`，壳把它们排在派生条目之前合成一份导航再交给 `AppShell`，条目本身逐字保留。

- **无帧的 `AdminProvider`。** `AdminShell` 是“`AppShell` ＋ 本 provider ＋ 内容”的一种组合；provider 本身只安装包级上下文、不渲染任何 DOM，供渲染自有平台外壳的宿主使用（自有 chrome、对话框、侧边面板）。它安装与壳相同的上下文：导航回调、路由表、会话、账户设置页、接受链接构造器、代为操作变更与代为操作开始、特性判定。`hasFeature` 与壳一样必填；其余 prop 缺席时上下文缺席或为空，页面维持各自的回退。它仍是平台员工的接口，不能承载租户侧页面，也不带任何当前租户设施。

- **导航选中由宿主判定。** 本包不做路径匹配，故哪条导航项是当前页由宿主的 `isSelected(path)` 给出，壳把每条带标签声明的路径交给它，取其答案作为该项的 `selected`。不给该判定即没有选中项。

- **只有纯主键点击就地路由。** 导航项与页内链接都是真链接，`href` 恒在；`onNavigate` 在场的普通左键点击被 `preventDefault` 并交回调，带 Ctrl／Command／Shift／Alt 的点击、非主键点击、自身带 `target="_blank"` 或 `download` 的链接以及已被其它处理器声明过的激活都交给浏览器，判定用 layout-kit 的 `isPlainPrimaryClick`。

- **稳定 id 与兄弟链接。** 每条声明可带一个按管理面取名的稳定 `id`（本包自己的声明都带）。壳与 provider 把宿主交来的（已按特性在场收窄的）路由表经包内上下文原样发布，页面按 `id` 找到兄弟声明再取它的路径，故管理后台挂在任何前缀下都能构造兄弟链接；找不到声明时不渲染该链接。链接同样叠加目标声明的 `requires`：目标页依赖的特性缺席时，链接不出现。

- **开始代为操作前的宿主钩子。** `onImpersonationStarting` 在开始代为操作的写入发出之前同步调用，返回的函数在该次尝试未落地时调用：被服务端拒绝、被加强认证门控接管、或抛出。落地的那次不在此释放：宿主持有身份相关的帧，它在 `onImpersonationChange('started')` 的落定之后自行释放，因为新身份如何接管外壳由宿主决定。

- **角色描述由服务端给出。** 角色行携带 `description`：内建角色的描述是服务端按请求语言渲染的文本，管理面创建的角色是运营者写入的自由文本；页面不经宿主解析 `description_key`，也不渲染裸键。

- **导航按分组表聚合。** 页面声明可带 `group`，指向本包分组表里的一个组；壳把带标签的声明按其 `group` 聚成 [layout-kit](design-web-layout-kit.md) 的 `AppShellNavGroup`（组内是导航项、标题即折叠控件），组的顺序与标题来自宿主传入的分组表，组内顺序即声明顺序。分组表经 `navGroups` prop 传入，本包另导出 `adminNavGroups` 作为缺省：概览（仪表盘）／身份与访问（账户、服务账户、会话、代为操作、权限、邀请与成员、SSO）／租户（租户名册）／平台配置（设置、短信）／审计（审计）。未传分组表即渲染扁平单列：全部带标签的声明按声明顺序排成一组；`group` 此时是数据、不起作用。无 `group` 或指向表外组的声明作为导航项排在组之前，空组（无声明指向）不渲染标题；只有一个可见条目的组同样不渲染标题，该条目作为无分组的导航项排在该组本应占据的位置：某个组此时剩几个可见条目，取决于该部署服务哪些特性。组标题经 admin-ui 命名空间解析（`nav.groups.*`），与页面标签同一套翻译路径；组标题可带装饰图标，收起的窄栏以它代替被裁剪的标题。

### 组织管理面的导出与上下文

组织管理面不渲染外壳：它挂在 [product-shell](design-web-product-shell.md) 的 `AppShell` 内容区里，由宿主把当前租户与页面需要的上下文交给它。

```tsx
// 组织管理面的页面声明表。结构同 AdminRoute：路径 pattern、视图、可选标签、
// 可选权限码、特性名列表与稳定 id；路径相对组织管理面根。
export const organizationAdminRoutes: readonly AdminRoute[]

// 组织管理面的上下文。只安装上下文，不渲染 DOM，也不带 AppShell。
interface OrganizationAdminProviderProps {
  readonly tenant: string                       // 宿主解析出的当前租户标识
  readonly operations: OrganizationAdminOperations // 组织操作束（见下）
  readonly hasFeature: (name: FeatureName) => boolean
  readonly session?: AuthSession
  readonly routes?: readonly AdminRoute[]        // 已按特性在场收窄的组织声明
  readonly onNavigate?: (href: string) => void
  readonly breadcrumbs?: readonly PageHeaderBreadcrumb[]
  // 接受链接的构造器：给一条已签发邀请的令牌，返回接受链接（宿主相对的
  // 路径或绝对 URL），形态同 `AdminShell` 的 `invitationLink`。邀请与成员页
  // 在签发成功后据此展示链接；不给则展示裸令牌。
  readonly invitationLink?: (token: string) => string
  // 宿主的账户设置页里登记第二因素的位置（宿主相对的路径或绝对 URL），
  // 形态同 `AdminShell` 的 `accountHref`。安全与访问页的缺第二因素提醒、
  // 加强认证对话框与写入失败区在本人没有已启用的因素时据此渲染前往入口；
  // 不给则只渲染文案。
  readonly accountHref?: string
  // 该租户里不可改动、不可删除的角色名（宿主种入的 `tenant-admin` 等）；
  // 包装页把它交给角色与权限页，页面把那些行渲染为只读。缺席时没有行被
  // 视为受保护。
  readonly protectedRoles?: readonly string[]
  // 组织资料保存落地后宿主的动作：重读账户菜单与面包屑所读的调用方租户表。
  // 缺席时资料页只重读自己的读。
  readonly onTenantUpdated?: () => void | Promise<unknown>
  // 删除组织使调用方不再属于这个组织后宿主的动作：离开组织、重读调用方
  // 租户表，并在落点展示传入的成功文案。目标确认的转移只改变所有权，调用方
  // 仍是成员，不触发它。缺席时资料页退回 `onTenantUpdated`，把文案留在
  // 所有权卡内，不自行导航。
  readonly onOrganizationLeft?: (message: string) => void | Promise<unknown>
  readonly children: ReactNode
}

function OrganizationAdminProvider(props: OrganizationAdminProviderProps): ReactElement

// 面包屑上下文：页头优先渲染它给出的面包屑，缺席时回退到页面自己的平台面包屑。
interface OrganizationAdminBreadcrumbProviderProps {
  readonly breadcrumbs: readonly PageHeaderBreadcrumb[]
  readonly children: ReactNode
}

function OrganizationAdminBreadcrumbProvider(
  props: OrganizationAdminBreadcrumbProviderProps,
): ReactElement

// 组织操作束：租户作用域的读钩子与写 mutation。邀请与成员、SSO 的成员
// 取自平台操作束的同一批生成绑定；服务账户的成员取自 authn.serviceaccount
// 租户组的生成操作；设置与角色权限的成员取自
// settings.tenantadmin 与 authz.tenantadmin 的生成操作；组织资料的成员
// 取自 tenant.profile 的生成操作。租户作用域的读键
// 以租户标识为最外层段。成员读交出整页（行与 next_cursor），不是只有行。
interface OrganizationAdminOperations {
  // 邀请与成员、SSO：/api/v1/tenants/{tenant}/...
  // 服务账户与服务密钥：/api/v1/tenants/{tenant}/service-accounts[/{id}[/status|/secrets[/{secret}]]]
  // 设置：/api/v1/tenants/{tenant}/settings[/{namespace}[/{key}]]
  // 角色、权限、授予与使用情况：/api/v1/tenants/{tenant}/roles、/permissions、
  // /roles/{role}/grants 与 /roles/{role}/bindings
  // 组织资料：/api/v1/tenants/{tenant}/profile
}

export const organizationAdminOperations: OrganizationAdminOperations

// 操作束的发布上下文：OrganizationAdminProvider 挂载它，页面经只读钩子取用；
// 没有挂载时取出厂绑定 organizationAdminOperations。
interface OrganizationAdminOperationsProviderProps {
  readonly operations: OrganizationAdminOperations
  readonly children: ReactNode
}

function OrganizationAdminOperationsProvider(
  props: OrganizationAdminOperationsProviderProps,
): ReactElement

function useOrganizationAdminOperations(): OrganizationAdminOperations

// 轻量包装页：作为 organizationAdminRoutes 的视图。成员与邀请的包装页挂载
// 组织管理面自己的 OrganizationMembersPage；资料包装页把当前租户与
// onTenantUpdated 交给共享的资料页；SSO 包装页把当前租户按租户模式交给共享页；
// 服务账户包装页把当前租户按租户模式交给共享的 ServiceAccountsPage；
// 角色与权限、设置包装页各自挂载组织管理面自己的页面。
export function OrganizationInvitationsPage(): ReactElement
export function OrganizationSsoPage(): ReactElement
export function OrganizationServiceAccountsPage(): ReactElement
export function OrganizationPermissionsPage(): ReactElement
export function OrganizationSettingsPage(): ReactElement
export function OrganizationProfilePage(): ReactElement
```

- **`OrganizationAdminProvider` 只安装上下文，不渲染外壳。** 宿主已用 `ProductShell` 渲染了租户侧的壳，组织管理面因此不另造一帧：provider 把当前租户、操作束、会话、特性判定、导航回调、路由表、面包屑、邀请链接构造器、账户设置页的位置、受保护角色、租户更新回调与离任回调交给包装页，本身不渲染 DOM；操作束经 `OrganizationAdminOperationsProvider` 一并发布给页面。它不 import `product-shell` 与 `tenancy-ui`；当前租户是一个属性，不是它从会话或路由推导的值。
- **面包屑上下文优先，且只在一个地方判断。** 包装页经 `OrganizationAdminBreadcrumbProvider` 发布组织管理面的面包屑（当前组织名称到该页，起点不可点）；管理面各页面统一经 `AdminPageHeader` 渲染页头，由它优先取这个上下文，没有它时渲染页面自己的平台管理面面包屑。页面只声明自己的平台面包屑，不需要感知上下文，新增页面也不会漏掉这条规则。两个面的面包屑因此不会互相泄漏。`OrganizationAdminProvider` 在给出 `breadcrumbs` 时挂载同一个提供者；渲染自有外壳、只用页面组件的宿主单独挂载它，形态同 `AdminSessionProvider`。
- **包装页是薄组合。** 包装页读 provider 的上下文。成员与邀请包装页把当前租户交给 `OrganizationMembersPage`；资料包装页把当前租户、`onTenantUpdated` 与 `onOrganizationLeft` 交给共享的 `TenantProfilePage`；SSO 包装页把当前租户作为受控租户交给共享页；服务账户包装页把当前租户按租户模式交给共享的 `ServiceAccountsPage`；设置包装页挂载组织管理面自己的 `OrganizationSecurityPage`；角色权限包装页挂载组织管理面自己的 `OrganizationRolesPage`，把当前租户与 provider 的 `protectedRoles` 交给它。它们不复制页面逻辑：成员与邀请的读写都在 `OrganizationMembersPage` 及共享的 `internal/member-section.tsx`、`internal/invitation-sections.tsx`、`internal/member-panel.tsx` 里，资料的读写都在 `TenantProfilePage` 里，SSO 与服务账户的读写都在共享页里，设置与角色的读写分别在 `OrganizationSecurityPage` 与 `OrganizationRolesPage` 里。
- **组织操作束是租户作用域的。** `OrganizationAdminOperations` 以 `/api/v1/tenants/{tenant}/...` 的生成操作为底，成员按能力分组：邀请指向 `authn.invitations`，成员与 SSO 指向 `authn.admin` 的租户作用域端点，服务账户与服务密钥指向 [authn.serviceaccount](../authn/design-authn-serviceaccount.md) 的租户组，设置指向 [settings.tenantadmin](../settings/design-settings-tenantadmin.md)，角色、授予与绑定指向 [authz.tenantadmin](../design-authz.md)，组织资料指向 [tenant.profile](../tenant/design-tenant-profile.md) 的生成操作。它不持有平台操作，也不接受 `/api/v1/system` 的路径。租户作用域的读键以租户标识为最外层段：`tenantQueryKey` 套在生成的裸键之外，写经同一工厂失效；所有者转移请求另失效待处理读与成员读，取消另失效待处理读与资料读，组织删除把墓碑写回资料读并移除待处理读（调用方已经离开，重读只会被拒，见“组织资料”），切租户即换键、离任租户的缓存由宿主逐出。`organizationAdminOperations` 是出厂绑定；宿主可改挂自己的，页面经 `useOrganizationAdminOperations` 取用。

### 组织管理面的页面声明

`organizationAdminRoutes` 是组织管理面的声明表，路径相对组织管理面根（宿主挂到 `/organization/admin`）。每条声明带稳定 `id`、导航标签、权限码与特性列表；宿主收窄后同时用它派生账户菜单里的“组织管理”、区域侧栏与首页卡片。

| 声明 | `id` | 路径 | 导航标签键 | 权限码 | 依赖的特性（`requires`） |
|---|---|---|---|---|---|
| 成员与邀请 | `organization-invitations` | `/invitations` | `organization.nav.invitations` | `authn.membership.manage` | `authn.admin`、`authn.invitations` |
| SSO 提供方 | `organization-sso` | `/sso` | `organization.nav.sso` | `authn.idp.manage` | `authn.admin`、`authn.admin.sso` |
| 角色与权限 | `organization-roles` | `/roles` | `organization.nav.roles` | `authz.tenant.role.read` | `authz.tenantadmin`、`authn.admin` |
| 设置 | `organization-settings` | `/settings` | `organization.nav.settings` | `settings.tenant.read` | `settings.tenantadmin` |
| 组织资料 | `organization-profile` | `/profile` | `organization.nav.profile` | `tenant.profile.read` | `tenant.profile` |
| 服务账户 | `organization-service-accounts` | `/service-accounts` | `organization.nav.serviceAccounts` | `authn.tenant.client.manage` | `authn.serviceaccount` |

**组织声明用租户域的那一套权限码。** 邀请与 SSO 用 `authn.membership.manage` 与 `authn.idp.manage`；服务账户用 `authn.tenant.client.manage`，读写同码；设置用 `settings.tenant.read`，角色与权限用 `authz.tenant.role.read`，组织资料用 `tenant.profile.read`。写码不进声明：`settings.tenant.write`、`authz.tenant.role.manage` 与 `tenant.profile.write` 由服务端在每次写上判定，页面照常渲染写控件（平台管理面同样只把读码列进声明）。两套码分属平台域与租户域，不互相替代。

**`requires` 只列该页依赖的租户作用域特性。** 邀请与成员、SSO 的读写由 `authn.admin` 与 `authn.invitations`、`authn.admin.sso` 服务；设置由 `settings.tenantadmin` 服务，角色与权限由 `authz.tenantadmin` 与 `authn.admin` 服务，组织资料由 `tenant.profile` 服务，服务账户由 `authn.serviceaccount` 服务。组织声明不列 `tenant.admin`：那是平台名册的特性，组织管理面不读名册、也不持租户选择器。

### 租户模式的页面行为

组织管理面的包装页把页面按租户模式渲染。租户模式改变数据的来源与选择器，不改变页面布局与写入反馈。SSO 与服务账户的共享页面组件接受租户模式选项；权限页没有租户模式：组织角色与权限包装页直接挂载 `OrganizationRolesPage`，平台 `PermissionsPage` 只服务平台管理面（见“组织管理面的角色与权限页”）。设置页不是平台设置页的租户分支：组织侧的设置包装页渲染独立的“安全与访问”页，平台设置页只保留平台管理面。成员与邀请同样不走共享页的租户模式：包装页直接挂载组织管理面自己的 `OrganizationMembersPage`（见“组织管理面的成员与邀请页”），它与平台的 `InvitationsPage` 共用成员与邀请的包内组件，见上文“组织管理面”一段。

- **服务账户。** 当前租户受控给出，页面不渲染租户选择器；页面的读写全部落在该租户的服务账户与服务密钥上，读写 `/api/v1/tenants/{tenant}/service-accounts`，不发出任何 `/api/v1/system` 读。平台模式的差别与页面构成见“服务账户页”。
- **成员与邀请。** 当前租户由上下文给出，页面不渲染租户选择器，不发出任何 `/api/v1/system` 读。成员读逐行携带 `display_name` 与 `roles`；邀请行自带邀请人的 `invited_by_name` 与 `invited_by_username`，邀请人列因此不依赖成员读，也不经平台账户读。成员表的姓名列取成员记录的 `display_name`，第二列显示成员记录的 `username`；账户标识不出现在表格、面板或复制目标里。邀请行缺邀请人键时（宿主命令签发、账户不存在或显示名为空）单元格写空值占位，不渲染账户标识。签发、重发、撤销邀请与成员的停用、恢复、移除、角色绑定都在这个页面上完成。
- **SSO 提供方。** 当前租户受控给出，选择器不渲染；页面的读写全部落在该租户的提供方上。
- **设置（安全与访问）。** 当前租户受控给出，页面只读写 `/api/v1/tenants/{tenant}/settings`，从不读写 `/api/v1/system/settings`。组织侧页面是 `OrganizationSecurityPage`，不是平台设置页的租户分支：它只渲染服务端返回的两项准入策略，每项是一个开关：标题、状态徽标与开关在第一行依次排列，开关紧跟徽标，其下是说明、生效范围与关闭影响；没有键值表、命名空间导航、搜索、分页或批量保存。平台强制一项策略时开关只读为开并显示原因；关闭策略的确认由声明的 `danger` 驱动：声明为空时直接保存，声明非空时经一次确认（服务端当前的封闭集只有空值与 `critical`），对话框写明关闭影响，确认按钮写“关闭”，用默认色调：关闭一项策略不收回任何人的访问或数据；开启即时保存。每项策略是一个反馈作用域，结果区在这项策略之下：开启或关闭落定后写明开启或关闭了哪项策略与它的生效范围，失败回滚开关并在同一处显示解析后的拒绝；结果不按定时器消失，这一项再次切换、页面刷新或换租户时清掉。“要求多因素认证”一项可写、不是平台强制，且调用方本人没有已启用的第二因素时，这一项下另写一句：这项策略开启期间，他下次登录要先登记一个，现在登记不影响这次登录；宿主给了 `accountHref` 时附上去登记的链接。这句由一个只在特性 `authn.mfa` 在场时挂载的子组件给出，它读调用方自己的因素（`GET /api/v1/auth/factors`），特性缺席时既不渲染也不发这条读。`writable` 为假时整体只读：顶部按 `read_only_reason` 说明原因，不渲染开关。两种原因分开说明：`protected` 表示宿主写守卫拒绝该租户，部署方保护它是持久事实，提示按信息级呈现；`unavailable` 表示宿主写 seam 一时读不出答案，写限制只是暂时未知，提示按警告级呈现，并在原地给出“重试”按钮重新读取。查询键以当前租户为最外层段，与平台管理面的设置读不共用键，切租户即换键，离任租户的缓存由宿主逐出。
- **角色与权限。** 组织角色与权限页是组织管理面自己的页面（`OrganizationRolesPage`），不是共享权限页的租户模式；它的分区、控件来源与只读规则见“组织管理面的角色与权限页”。平台 `PermissionsPage` 只服务平台域：角色、授权、目录、绑定与按账户查询都读 `/api/v1/system`，绑定与账户查询保留。页面在租户选择器之下由上到下是角色、授权、绑定、按账户查询与底部的权限目录参考区；参考区与组织角色页是同一个组件（`PermissionCatalogReference`），默认折叠、可按权限码或可读名称搜索，展开后按分组列出、每组一个标题，不重复表头。角色、授权、绑定与按账户查询四张卡各带一个图标，与权限目录参考区的图标互不相同，卡内容取满宽、不与标题对齐。
- **组织资料。** 当前租户由上下文给出，资料页读写 `/api/v1/tenants/{tenant}/profile`，不读 `/api/v1/system` 下的租户资料。页面由一张只读的身份卡、一张可编辑的资料卡与（仅所有者可见的）一张组织所有权卡组成，各卡之间等距，各用自己的图标，不借用组织管理导航里其他页面的图标：身份卡陈列名称、所有者、状态与注册时间，不陈列内部标识，说明只写一句名称创建后固定、用于在链接中指代这个组织；所有者按“显示名（用户名）”指认，两者相同或只有一个有值时只写一次，都没有时写中性的“组织所有者”，任何分支都不渲染账户标识；资料卡编辑显示名、描述、联系邮箱与网站，显示名可清空、清空后各处以名称代替。这张表单（`TenantProfileForm`）与租户详情页的资料卡共用，提交键在操作行（`ActionRow`）里，操作行与字段同宽，提交键落在字段的右缘。保存落地后页面调用 provider 的 `onTenantUpdated`，账户菜单与面包屑随即重读调用方的租户表；宿主不给回调时只重读资料页自己的读。读被拒与其他失败按“读的失败情形”分开呈现，写拒绝按白名单渲染。

  **组织所有权卡的控件只在调用方正是该组织所有者、组织不是个人组织、且不是墓碑时渲染。** 一次拒绝把资料改写成另一种状态时，已落定的拒绝文案仍留在卡内。卡内是发起转移请求与删除组织。转移对话框与平台名册共用一个包内组件（`internal/transfer-owner-dialog.tsx`），目标是一个可搜索的组合框，以服务端的成员前缀搜索列出该组织的已启用成员（不含当前所有者），每次取前 100 条匹配，成员更多时以收窄搜索代替翻页；发起只写一条待处理请求，所有权不变，目标在账户级转移请求页确认后才改变，目标未持有 tenant-admin 时由确认授予。待处理期间卡内以一行状态陈列这条请求（目标、发起时刻、截止时刻），行末是取消控件，不另套边框；转移控件保持不可用，并说明已有待确认的请求、取消后才能再发起。“成员确认后所有权才会改变”只写在卡片说明里，状态行与成功文案不再重复；发起落地后的成功文案点名目标并留在卡内，取消后状态行消失，所有权不变。删除对话框要求输入组织名称，删除事务同时结算待处理请求。转移请求与删除都只确认一次：转移对话框本身就是那一次确认，发送按钮写“发送请求”、用默认色调，发起被拒时对话框保持打开并在目标之下写出拒绝，不落在卡内；删除用与平台名册共用的删除对话框，以输入组织名称作为前置，提示写明要输入的是名称而不是显示名。两者的拒绝只按写自身的应答解析（转移的拒绝写在对话框里，删除的写在卡内）：403 落“你不是所有者”，404 落“组织已不存在”，409 落“与组织当前状态冲突”（服务端对所有者已变、目标不再是成员、已有待处理请求与墓碑都只回同一种冲突类型，应答无法再细分；发起遇 409 时页面重读待处理请求，观察到已有请求就改述为该情形），其余状态落回本地的未知文案；这些文案由资料页在本地的失败码集合解析，不进平台错误白名单。目标确认后所有权改变：失效的资料读重读后显示新所有者，控件因调用方不再是所有者而收掉；原所有者仍是成员，页面留在原处。删除落地后调用方已不属于该组织，资料读与成员读只会被拒，因此不再重读：墓碑状态写回缓存的资料读，页面据它收掉控件，待处理读被移除，离任租户的缓存由宿主逐出，并调用 `onOrganizationLeft`，宿主离开组织、重读调用方租户表并在落点展示成功文案；宿主不给这个回调时退回 `onTenantUpdated`，文案留在卡内。非所有者、个人组织、墓碑与已经离开的调用方都不渲染这两个控件；服务端仍然是每一笔写的权威。取消待处理请求的确认里，取消按钮写“保留请求”，与确认按钮“取消请求”区分开；平台名册与详情页的同一确认相同。

### 平台管理面的页面声明

一个管理面导出一份页面声明表，全部汇总为 `adminRoutes`（扁平导航顺序即下表顺序；按分组渲染时组的顺序由分组表给出）。路径是相对管理后台根的 pattern，`id` 是该管理面的稳定身份（兄弟链接按它解析），导航标签是一个在渲染时经 admin-ui 命名空间解析的 `AdminNavLabel`，权限码是该页数据所持的平台权限（数据；本包不据它判定），`requires` 是该页依赖的特性名（数据；全部特性在场时该页才可渲染视图、可导航，本包不据它判定），`group` 是该页归属的导航分组（数据；见“导航按分组表聚合”），`icon` 是导航项的装饰性前导图标（数据；本包自己的管理面各带一个手绘 SVG 图标，见 `src/internal/icons.tsx`，随标签一起交给帧的 `AppShellNavItem.icon`，故收起态是[布局](design-web-layout.md)所说的图标窄栏，而不是把标签截半的文字栏；图标本身 `aria-hidden`，可及名仍是标签）。**一个管理面可含多于一条声明**：列表页携带标签与图标（进导航），详情页两者都不带（可达但不列出），由列表行链入；下表列出带标签的各页，与导航一一对应。

| 声明 | `id` | 路径 | 导航标签键 | 权限码 | 依赖的特性（`requires`） | 分组 | 导航图标 |
|---|---|---|---|---|---|---|---|
| `dashboardAdminRoutes` | `dashboard` | `/` | `dashboard.title` | `tenant.read` | `tenant.admin` | 概览 | `DashboardIcon`（四格仪表盘） |
| `tenantAdminRoutes` | `tenants` | `/tenants` | `tenants.title` | `tenant.read` | `tenant.admin` | 租户 | `TenantsIcon`（楼宇） |
| `accountsAdminRoutes` | `accounts` | `/accounts` | `accounts.title` | `authn.account.read` | `authn.admin` | 身份与访问 | `AccountsIcon`（人像） |
| `serviceAccountsAdminRoutes` | `service-accounts` | `/service-accounts` | `serviceAccounts.title` | `authn.account.read` | `authn.serviceaccount` | 身份与访问 | `ServiceAccountsIcon`（带齿轮的人像） |
| `sessionsAdminRoutes` | `sessions` | `/sessions` | `sessions.title` | `authn.session.read` | `authn.admin.sessions` | 身份与访问 | `SessionsIcon`（屏幕） |
| `impersonationsAdminRoutes` | `impersonations` | `/impersonations` | `impersonations.title` | `authn.impersonation.read` | `authn.impersonation`、`authn.admin.impersonations`、`tenant.admin` | 身份与访问 | `ImpersonationsIcon`（两个人像） |
| `permissionsAdminRoutes` | `permissions` | `/permissions` | `permissions.title` | `authz.role.read` | `authz.admin`、`tenant.admin` | 身份与访问 | `PermissionsIcon`（盾牌） |
| `invitationsAdminRoutes` | `invitations` | `/invitations` | `invitations.title` | `authn.membership.manage` | `authn.invitations`、`authn.admin`、`tenant.admin` | 身份与访问 | `InvitationsIcon`（信封） |
| `ssoAdminRoutes` | `sso` | `/sso` | `sso.title` | `authn.idp.manage` | `authn.admin.sso`、`tenant.admin` | 身份与访问 | `SsoIcon`（钥匙） |
| `settingsAdminRoutes` | `settings` | `/settings` | `settings.title` | `settings.read` | `settings.admin` | 平台配置 | `SettingsIcon`（齿轮） |
| `smsAdminRoutes` | `sms` | `/sms` | `sms.title` | `sms.template.read` | `sms.admin` | 平台配置 | `SmsIcon`（消息气泡） |
| `auditAdminRoutes` | `audit` | `/audit` | `audit.title` | `audit.read` | `audit.admin` | 审计 | `AuditIcon`（记录单） |

不进导航的声明是 `tenant-create`（`/tenants/new`）、`tenant-detail`（`/tenants/:name`）与 `audit-detail`（`/audit/:id`）。`tenant-create` 必须排在同深度的 `/tenants/:name` 之前：route-kit 按声明顺序匹配，更具体的字面 pattern 在前时由顺序消解重叠（[route-kit](design-web-route-kit.md) 的“装配期的校验”）。租户详情以名称寻址，不以内部标识寻址。

**本包导出的每条声明都带非空的 `requires`，含不进导航的声明。** 各声明带与其列表页相同的特性与权限码：`/tenants/new` 与 `/tenants/:name` 带 `tenant.admin` 与 `tenant.read`，`/audit/:id` 带 `audit.admin` 与 `audit.read`。宿主的路由守卫只取精确命中的那条声明的权限码，不经路径前缀继承（[starters](../design-starters.md)），不进导航的声明因而各自带码。

**带租户选择器的页面把 `tenant.admin` 列进 `requires`。** 代为操作、权限、邀请与成员、SSO 页的租户选择器取自平台名册读，名册由 `tenant.admin` 服务，该特性缺席时这些页面选不出作用域。设置页不在其内：它的全局层不读名册，`settingsAdminRoutes` 的 `requires` 只有 `settings.admin`，组织层的选择按特性门控，见“特性在场的接收”。

**代为操作页的权限码在平台域判定。** `impersonationsAdminRoutes` 的 `permission` 是 `authn.impersonation.read`，服务端在平台域判定它，所选租户是被代为操作记录限定的数据，不是判定域；`tenant.admin` 在 `requires` 里只为租户选择器的名册读，不是记录页或发起的判定条件。

**导出带 `requires` 的声明，对宿主的路由层提出要求。** route-kit 拒绝一张含门控声明、却没给出特性在场判定与读取中、读取失败视图的路由表（[route-kit](design-web-route-kit.md)），故装配本包页面声明的宿主必须读取特性态（[auth-core](design-web-auth-core.md) 的 `featurePresence`），并作为 `presence` 交给路由层。

### 页型的骨架

平台管理面的页面按 [layout](design-web-layout.md) 的页型组装；组织管理面复用同一组页型（列表页与设置页），只是租户来自上下文而非选择器：

- **仪表盘**（`DashboardPage`）：管理后台根的路由（`/`）。一组等宽的租户指标块与一组“近 24 小时活动”指标块（成功登录与审计记录两个计数），其下是最近活动列表。指标块按自身容器取档：容器窄于 `sm` 时一列，`sm` 起两列，`md` 起租户指标四列、近 24 小时活动两列；768px 的概览上四张租户指标因而排成 2x2。租户指标由名册读拼出：名册读返回完整的租户集，租户总数即其长度，启用、停用与已删除各自的计数即其状态分布，它们相加等于总数。近 24 小时活动由审计查询读拼出，它是唯一跨租户的读，两个读都以 `since` 为窗口起点：一读数出窗口内的全部记录，另一读以 `action=authn.login` 只数其中的成功登录。`since` 取发起读取的时刻往前 24 小时，挂载、刷新动作、标签页重新可见与重新联网各取一次新的起点，使“近 24 小时”始终成立；起点是查询键的一部分，读以新键发出。页面持有最近一次两个读都落定的那一对数值及其落定时刻：新键的读进行中继续渲染这一对、不渲染加载占位，两个新键读都落定后才一起换成新值，使同屏两个计数取自同一个窗口；新键的读失败时继续渲染旧的一对并给出陈旧提示，失败是 403 时按“读的失败情形”以权限拒绝占位替换；首次尚无落定的数值时渲染加载占位。这一条不交给查询库的占位数据承担。两个计数取自窗口化读的最新一页，故应答带下一页游标时该计数按**下界**渲染（数值后带 `+`）。最近活动取审计查询读的最新一页（`useAuditRecords` 带 `limit`），其列与优先级与审计查询页同一套。平台不声明统计端点，也不声明失败登录的读，故页面不发明契约不携带的聚合值，也不把审计表不持有的失败登录计入。近 24 小时活动与最近活动只在特性 `audit.admin` 在场时渲染，见“特性在场的接收”。
- **列表页**（`TenantRosterPage`、`AccountsPage`、`ServiceAccountsPage`、`SessionsPage`、`ImpersonationsPage`、`PermissionsPage`、`InvitationsPage`、`SsoPage`、`SmsPage`、`AuditPage`）：页头、工具栏或写入区、数据表、分页；分页放在数据表所在的卡内、表格之下，不单列在卡外。一行有几个动作时收进一个行菜单：触发按钮的可见文字 zh-CN 是“更多操作”、en-US 是“More”，可及名以同一句话点名该行的对象并包含可见文字（例如“角色‘支持’的更多操作”）；en-US 的可及名（`permissions.roles.actionsAria`、`invitations.actionsAria`、`sso.actionsAria`、`sso.domains.actionsAria`）都写作“More actions for …”。英文按钮只用一个词，是因为“More actions”会让待接受邀请的行超出邀请表在 600px 容器档位内保留的宽度余量。带 `tone: 'danger'` 的菜单项整项取错误色，标签之后跟一枚同色的警示图标：浅色模式取 `error.main`，深色模式取深色主题的 `error.dark`（比 `error.main` 更亮的一档）；组织名册的“删除组织”、组织角色页的删除，邀请两页的“撤销”，以及 SSO 提供方的“删除”与 SSO 域名的“移除”用这一色调。危险项的悬停底与键盘聚焦底改由 `error.main` 分别按 `action.hoverOpacity` 与 `action.focusOpacity` 叠加，不用中性的悬停层与聚焦层：MUI 深色模式经 `backgroundImage` 给 elevation Paper 叠一层提亮，中性聚焦层再叠一层后，default 预设的深色菜单上，ascii 预设的浅色菜单上，调色板里都没有一档红色对聚焦底达到正文 4.5:1（WCAG 1.4.3，[REF-wcag21](../../../references.md)）。键盘焦点由主题的焦点环指示，底色不承担焦点指示。标签按正文 4.5:1、图标作为非文字内容按 3:1 计（WCAG 1.4.11），三个主题预设的浅色与深色在静止与键盘聚焦两态下都满足。行详情与创建表单在操作者需要参照列表时由侧边面板承载（`AccountsPage`），见“账户页的详情与创建面板”。会话页、权限页、邀请与成员页、SSO 提供方页和设置页的组织层在寻址对象（账户或租户）未选定时，选择提示放在一张无标题的卡片里，落在选择卡之下，不直接画在画布上；提示说明文字的标识不变，页面刷新按钮的不可用说明仍指向它。**租户名册的列是显示名、名称、状态与停用来源；行以名称定位，详情链接按名称构造，不设内部标识列。** **状态列按名册的每一个状态取值渲染**，`active`、`disabled` 与 `deleted` 各一条文案，集合之外的值渲染同一条通用文案；文案写在共享状态标签里，启用取 `success`，停用与集合之外的值取中性 `default`，已删除取 `error` 并带图标；可写的行在状态标签旁放启停开关；已删除的行不渲染生命周期与启停控件：名册拒绝写它，摆出来的控件只能空转。停用的行在状态列里另带停用来源的文案（运营者或账户），取自视图的 `disabled_by` 字段，运营者据它判断这个租户会不会随账户恢复。租户名册不承载内联注册表单：页头给出到 `/tenants/new` 的“登记组织”链接，注册表单是独立的创建页。
组织管理面的 `OrganizationMembersPage` 由两个列表页型分区组成：成员分区与邀请分区各自有工具栏、数据表与游标分页，页头只负责标题与面包屑。组织管理面的 `OrganizationRolesPage` 由带标题的分区组成：角色表、选中角色的授权表、使用情况表与底部折叠的权限目录参考区，授权表与使用情况表只在选中角色时出现，页头同样只负责标题与面包屑。

**筛选行与行内表单的标签常驻边框上。** 管理后台各页的筛选行与行内表单里，文本框、选择框与账户选择器的标签一律常驻边框上，不随框内有无值落进框内，同一行各控件的标签因此位置一致。列表页工具栏的筛选、SSO 页与短信页的写入表单、服务账户详情里的名称表单与签发密钥表单都属于这一类。值可能为空的选择框照样显示空值：有空值选项的在框内写该选项的文字，例如“全部”“新建”；没有空值选项的框内留空。

**组织生命周期入口（名册行与详情页）。** 名册的每一行与租户详情页各提供发起转移请求与删除组织入口，分别写 `POST /api/v1/system/tenants/:name/owner/requests` 与 `DELETE /api/v1/system/tenants/:name`。这些入口只在调用方的平台权限集持有 `tenant.manage` 时渲染：服务端仍是判定者，这一可见性只是不摆出对当前调用方必然失败、而删除又不可逆的控件。入口组读出待处理请求时渲染请求面板（目标、截止时刻）与取消控件，转移入口在有待处理请求期间不可用；发起只记请求，所有权不变，目标在自己的账户级转移请求页确认后才改变。个人组织（租户视图的 `kind` 为 `personal`）、`system` 租户（租户视图的 `system` 为真）与墓碑不渲染这两个入口，也不发待处理请求读：个人域不属于平台名册的管理范围，`system` 租户由服务端拒绝停用、删除与转移，删除是终态。是否为 `system` 租户只看 `system`，不按名称判断。各入口以带名称的可及名区分同表的多行。

**转移目标的选择路径。** 平台名册、详情页与组织资料页用同一个包内转移对话框，文案是同一组键（`ownershipTransfer.*`），目标控件都是一个可搜索的组合框，都不列当前所有者。平台侧按调用方在该租户的权限选择组合框的来源：租户权限集持有 `authn.membership.manage` 时搜该组织的成员（`GET /api/v1/tenants/{tenant}/members`，只列出活跃成员，停用的成员关系不进入选项）；否则搜平台账户，只列用户账户：服务账户不能成为所有者（REQ-service-account-031）。账户路径不声称所选账户已是成员，也不把成员校验从请求里拿掉：端点仍要求目标是活跃成员，非成员答 409，对话框就地把成员要求说明在所选目标旁。无论用哪个选择器，对话框本身就是这次确认：选定目标后点“发送请求”即发出，不再叠第二个确认对话框，发送按钮用默认色调；对话框的说明写明请求在目标确认后才改变所有权、原所有者确认后保留成员关系与全部角色；发起落地后失效待处理读，名册读与详情读在目标确认前不变，失败时对话框保持打开并渲染可读文案（404 表示组织已不在，409 表示成员、状态或已有待处理请求，其余经错误码白名单解析）。

**删除经一次确认，以输入名称加重。** 删除入口打开与组织资料页共用的删除对话框：输入组织名称之后确认按钮才可用，点一次即发出，提示在显示名与名称不同时写明要输入的是名称而不是显示名；正文写明实际后果：组织立即停止服务，成员关系、角色、角色绑定与授权一并清除，待接受的邀请作废，待确认的转移请求取消，成员的账户本身不受影响，名称与内部标识都不复用，没有恢复入口。删除落地后失效名册读与详情读，名册行消失，详情读返回墓碑。失败落在页面级的写入反馈区域，句子点名组织：409 是墓碑（组织已经删除），渲染删除自己的文案而不是登记冲突文案；404 与 403 同样渲染各自的文案。成功确认落在页面级的写入反馈区域，因为承载控件的行会在删除后离开表格或详情页转为墓碑。

- **创建页**（`TenantCreatePage`、`OrganizationCreatePage`）：平台侧的独立路由 `/tenants/new`，由名册页头的链接进入；自助创建是公共前端包 `org-create-ui` 的独立路由 `/organizations/new`，入口由宿主从 `org.create` 特性与当前会话派生，不属于任何管理面（[design-web](design-web.md) 的“管理面”）。两页共用 `org-create-ui` 的表单与客户端校验：平台表单持有名称、显示名、描述、联系邮箱与网站，自助表单只有名称、显示名与描述。两页都不收内部标识，它由服务端生成。显示名必填且不超过 100 个字符，网站不超过 2048 字节，描述不超过 500 个字符，名称按服务端的 slug 格式与保留名集校验；服务端仍是权威。平台提交成功后按应答的名称跳到该租户的详情页，并在详情页的页面级区域给出“已登记组织‘显示名’”；自助创建成功后经宿主的切换与落点进入新组织；拒绝保留全部草稿，并按各页的同一套错误码白名单渲染。平台登记被 409 拒绝时，页面按输入的名称再读一次名册：名称属于已删除的组织时，名称字段写明它属于已删除组织、不能再次使用，否则写已被占用；两种都标在名称字段上并把焦点送回，不落在底部结果区。共享表单的提交键在操作行（`ActionRow`）里，操作行与字段同宽，提交键因此落在字段的右缘。自助创建页以 `PageLayout` 为页框，面包屑由宿主给出；服务端答名称已被占用（409 `org.identifier_unavailable`）时，错误写在名称字段上，不进页面底部的错误区。客户端校验未过或名称已被占用时，焦点落到第一个出错字段的输入框，其余拒绝不移动焦点。名称占用的错误在名称改动时清除；每次提交先清掉上一次的拒绝再做客户端校验，上一次的拒绝不会与这次的校验错误同时出现。
- **详情页**（`TenantDetailPage`、`AuditDetailPage`）：标题区加主栏与固定宽侧栏；窄于 `md` 时两栏上下排列，主栏与侧栏同宽。主栏各卡之间只由容器间隙隔开，卡片不带自己的外边距。读答未找到或读失败时，主栏的占位放进一张无标题卡片。主栏承载主体与其写入，侧栏承载回链；租户详情页的侧栏另放兄弟页面链接与宿主内容，不重复名称；有兄弟链接、没有宿主内容时，回链写在兄弟链接卡的列表之后，否则回链放在另一张卡里，有宿主内容时排在宿主内容之下。租户详情的概要含类别与所有者，状态一行带启停开关；墓碑在主栏最上方给出点名删除时刻的提示，不渲染兄弟链接与资料表单。审计详情的侧栏写结果、时间与操作者，标识留在主栏，不在两处重复，窄于 `md` 时这一栏排在主栏之前。审计详情的标题写这条记录本身：动作的可读名称，后接对象（对象经账户身份单元解析）；动作不在取值词汇里或可读名称为空时写动作原值；主栏的动作一行与侧栏的结果一行在可读名称之后写记录原值；记录读落定之前、动作为空时，以及读被拒或答未找到之后写通用标题。明细单列一节，与“记录”同级。路径是列表页路径加一段（`/tenants/:name`、`/audit/:id`）：租户详情按名称寻址，审计详情仍按记录标识。声明不带标签，故不进导航。列表页接收声明传入的该列表页匹配路径（`basePath`），据此为每行构造详情链接：租户行用 `${basePath}/${name}`，审计行用记录标识；详情页接收 `parentHref`（匹配路径去掉最后一段），据此回链列表页；审计详情把自身地址里的查询串原样接在回链与面包屑的列表链接之后，那是列表行链入时带过来的已应用筛选与游标；详情声明另把匹配路径去掉最后两段得到的管理后台根交给页面。租户详情页的兄弟链接按稳定 `id`（`permissions`、`invitations`、`sso`、`impersonations`）在壳发布的路由表里解析目标路径，不以字面 `/tenants` 匹配拼路径：管理后台挂在任何前缀下都成立；声明缺席或目标页依赖的特性缺席时该链接不渲染，`relatedHref` 可逐条覆写目标链接。每条链接把租户放进 `tenant` 查询参数：目标页从该参数取得选择器初值。审计详情页对记录携带的空字段渲染占位符而不是只留标签：字段为空本身是记录的一部分（平台级事件没有租户，动作可以没有用途），省掉这一行会掩盖记录携带空值。
- **平台设置页**（`SettingsPage`）：页头之下是层的选择，其下是一条二级导航（按 namespace 分组，取出自全量设置读；`md` 及以上是列表，`md` 以下改为一个带标签的下拉选择，选项与列表相同，命名空间多时不占满窄屏的第一屏）、一张占满内容区的分页表（设置项／当前值／状态／操作）、底部一条粘性保存条。保存条是一张无标题的分区卡片，取容器表面与圆角，与上方的表格卡隔开一个间距步长，吸附在视口底部。平台设置页没有租户模式；组织侧的设置页是独立的“安全与访问”页（见“租户模式的页面行为”）。**层的选择**是页头之下的一行工具条，不放进卡片：带标签的“层”下拉，取值为全局与组织，缺省全局；全局层的页面行为即下文所述，组织层满足 REQ-platform-config-045、REQ-platform-config-046 与 REQ-platform-config-047。特性 `tenant.admin` 缺席时这一行不渲染，见“特性在场的接收”。选组织层时同一行出现组织选择器，与邀请与成员页是同一个选择器，取自平台名册读，名册为空、无权读取或读取失败时由它在框下写明原因；层下拉宽 10rem，一行放不下两个选择器时（390 宽的屏幕即是）组织选择器换到下一行。工具条下是一句说明：组织层的值只作用于所选组织，没有覆盖的项取全局值，全局层也没有时取声明默认值；组织选择器经 `aria-describedby` 关联这句说明。未选组织时两个设置读声明为禁用，导航与设置表的位置换成选择提示（见“按租户寻址的请求”）；页头与层的选择留在原位，两个选择器保有焦点。选定组织后两个设置读带 `layer=tenant` 与组织名称，查询键随组织改变。切换层或组织是上下文变化：在切换的同一次更新里清空草稿、回到第一页，并按“页的刷新动作”清除反馈作用域与行标记；切回全局层再切回组织层时所选组织保留。批量保存或移除进行中，层的下拉与组织选择器原生禁用。组织层的行与全局层同一套列与控件，状态取组织层视图的 `has_row`：组织层没有行时标“默认”，当前值是回退后的全局值或声明默认值。持有行的行渲染“移除覆盖”而不是“恢复默认”，确认与结果写明移除的是该组织的覆盖、该项回退到全局值或声明默认值，不写回退后的取值，因为组织层的视图不区分这两个来源。组织层的读被拒（403）时按“读的失败情形”渲染权限拒绝占位，不渲染设置值与保存条。全局层的写入失效所有层的设置读，因为全局行是每个组织层的回退；组织层的写入只失效该组织的读。第一列（列头“设置项”，下称键格）的第一行是该项的标题，即视图的 `title`，由服务端按请求语言渲染；标题为空时以键作第一行。有标题时键写在标题之下，降为次要文字（小一号、次要色、等宽字体 `fontFamilyMono`），复制控件仍跟在键后，复制的仍是键。再往下叠该行的声明：先是它的说明（视图的 `description`，同样按请求语言渲染，缺文案时是声明的英文说明），再是带标签的声明默认值，与相邻的当前值分开；没有声明默认值时这一行不渲染，也不以标签配空值。下拉项的声明默认值写成该取值对应选项的标签，开关项写成“已启用”或“未启用”。每行只取自己的声明，不借用别行的说明或默认值。键行本身取主辨识列的共用上限（`primaryColumnMaxWidthSx`），在上限内只在点号之后折行，一段比上限还宽时才在连字符处再断，不截断：同一命名空间的键前缀相同，截断会让相邻几行读成同一个键。有标题时标题行取同一上限，按词换行，不截断。浏览器不会在点号后自行断行，页面在每个点号之后给出断行机会；带连字符的段整段换到下一行，只有一段本身比可用宽度还宽时才在段内的连字符处断开。复制控件由页面放在键行末尾，不经数据表的 `cellFullValue`：它与键的最后一段连成不断行的一体，紧跟键的最后一行；末段本身放得进上限时控件可越出上限，不为它在连字符处断行。说明与声明默认值是正文，不套这个上限，按单元格可用宽度换行。整行按顶部对齐（`rowVerticalAlign: 'top'`），当前值控件因此贴住键格的第一行，而不是落在多行键格的垂直中点。当前值格按视图的 `control` 渲染控件：`select` 渲染下拉，菜单列出 `options` 并显示各项的 `label`，选中后草稿取该项的 `value`；当前值不在选项里时照样作为第一项列出，显示取值本身，因为选项只是呈现，写入由取值域判定（[ADR-settings-options](../../../adr/adr-settings-options.md)）。`switch` 渲染开关，开关旁写出“已启用”或“未启用”，不只靠滑块的位置与颜色区分。其余项是文本输入；敏感项、值不是 `true` 或 `false` 的开关项、没有选项的下拉项也按文本输入渲染。下拉与开关和文本输入一样只改该行的草稿，由保存条一并写入，不即时保存。三种控件的可及名由该行键格里的可见文字组成：有标题时是“标题 键”，没有标题时只是键，可见的标题与键都在名称里，说出标题即可定位到控件。当前值一列取固定宽度，常见取值（`argon2id`、`600000`、`pbkdf2-sha256`）在框内完整显示；文本输入的框下一行小字写出该项的类型，按 `type` 译出（文本、整数、非负整数、小数、开关、时长），认不出的类型名原样显示；声明了取值域（`domain`）时同一行接着写出规则原文。下拉与开关不写这一行：控件本身已表明取值形态，规则原文也会与按界面语言渲染的选项标签并列成两种说法。规则原文是声明给出的英文短语，不随界面语言变化，zh-CN 下文本输入的框下因此是“整数 允许的取值：whole numbers from 0 to 10000”这样中英并列。类型不另设一列。设置读的查询键带着当前界面语言：标题、说明与选项标签由服务端按请求语言渲染，语言是应答的一部分，语言切换后两个设置读以新键重取；写入后的失效照旧按生成工厂给出的键前缀匹配，带语言段的键一并失效。改过而未保存的行在键格左缘带一条主色细条，状态格另写“待保存”，不只靠颜色区分。**窄宽度逐行堆叠**：形态按设置表自身的容器切换，数据表根节点是 `inline-size` 容器，它窄于 `md`（900px，`theme.containerQueries.down('md')`）时每行上下堆叠，从 `md` 起是表格。demo 的管理外壳里侧栏展开占 280px，内容区左右各留 24px，命名空间导航占 13rem 并隔 24px，表格容器因此比视口内容区窄 562px：视口内容区宽 1462px 起是表格（窗口带 15px 竖向滚动条时约为 1477px），1512 宽的屏幕上是表格，1440 宽及以下堆叠；侧栏收起时切换点随侧栏宽度左移。堆叠后的次序：键格占一整行，内容次序同表格形态，键行不再取上限，按整行宽度折行；当前值控件单独占一整行，文本输入与下拉占满可用宽度、开关保持自身宽度，文本输入的类型与取值规则写在框下；状态与操作同在最后一行，状态居左、操作居右。DOM 次序与键盘次序同表格形态。列标签：表头行只做视觉隐藏（ui-kit 的 `visuallyHiddenSx`），留在可及性树里继续为各列命名；四格各以 `::before` 写出所属列头作为可见标签，替代文本为空（`content: attr(data-label) / ""`），读屏不会把标签与表头各读一遍；操作格只在有“恢复默认”控件时带标签。当前值一列定宽 12rem，状态列定宽 8rem，操作列定宽 10rem，保存后出现“恢复默认”或状态文字变化时当前值一列的左缘不动。行的状态取自该层视图的 `has_row`：该层没有行时值走回退（标“默认”），持有行时标“已覆盖”。`written` 只用于显示，不参与判定：显式写入的空串与无行在文本上不可区分，行是否存在由 `has_row` 单独给出。只有持有行的行渲染“恢复默认”控件，默认行不渲染它：默认值没有可撤的覆盖行，摆一个只能空转的开关只会误导读屏用户与操作者；204 的幂等删除语义不变。恢复默认的确认与色调见“破坏性动作的确认”。**敏感项**：[settings.admin](../settings/design-settings-admin.md) 在应答里把敏感项的 `written` 与 `value` 换成遮蔽串，`has_row` 照常报出行是否存在，故页面按同一判据统计状态，并只对持有行的敏感项渲染恢复默认控件；键格的“敏感”标记说明该行的值是遮蔽串。批量保存进行中，设置表的翻页方向键呈不可用但保持可聚焦，行数下拉原生禁用；保存期间激活翻页不改动表格的分页。各行的值控件同样不可改：文本输入与下拉只读，开关保持可聚焦并带 `aria-disabled`，切换被忽略。二级导航同样不可操作：列表项保持可聚焦并带 `aria-disabled`，窄屏的命名空间下拉原生禁用。

**代为操作页承载两部分。** 记录区是一个按租户寻址的列表页：它列出租户的代为操作记录并终止一条。记录按开始先后倒序列出（新的在前，次序由服务端给出），经 `TablePager` 游标分页（`count` 取 -1，每页 25 条，页脚按本页行数写范围）；游标栈按租户分段，切换租户后的首帧从空游标开始，同一租户内翻页时上一页留在屏上，刷新保留当前页，本页结束代为操作成功后回到第一页。记录表的结束时间列取 `ended_at`：为 `null` 时读作进行中（en-US 为 `In progress`），已结束的记录显示这个时刻；计划到期的 `ends_at` 不进这一列。运营者自身会话区读调用方自己会话上的代为操作（`GET /api/v1/auth/impersonation`，无代为操作时答 200 而不带 `grant`，两种情形都带发起限制 `limits`）、以 `POST /api/v1/auth/impersonation` 发起一条、以 `DELETE /api/v1/auth/impersonation` 结束它。自身会话区作用到调用方自己的会话，不按租户寻址，故它不随租户选择器启用，其读取的键也不分租户；发起控件只在当前会话没有生效中的代为操作时呈现：模块对同一会话上的第二次发起答 409。状态读落定为未代为操作之后再次重读（窗口重新获得焦点、重新联网、刷新、宿主释放读暂停），重读落定之前页面沿用这个答复，发起控件不卸载，运营者已填的目标账户、理由与有效期保留；本页的发起落地之后不沿用，按读取中呈现，直到重读落定。`useAuthnImpersonationStatus`、`useAuthnImpersonationStart`、`useAuthnImpersonationEnd` 与 `useAuthnSessionGet` 是生成的调用方会话操作，页面直接调用它们并经生成键工厂（`getAuthnImpersonationStatusQueryKey`）失效状态读，与记录区的操作束不是同一组。**状态读落定为有代为操作时，记录区不渲染、其读不发出。** 记录区包括租户选择器、记录列表与终止控件，换成一条说明（代为操作期间无法查看或终止代为操作记录；结束代为操作后可在此查看），页面只剩“当前代为操作”节与结束控件。记录区的判定在平台域，被代为操作的账户不持平台域权限（REQ-platform-admin-108），读与终止在代为操作期间必被拒，渲染成空列表加陈旧提示会被读成“没有记录”。状态读未落定或失败时记录区照常渲染；结束成功后记录区恢复并重读，不需要刷新页面。宿主给了 `onImpersonationChange` 时，发起与结束成功后页面各调用它一次，页面不等待它，它的拒绝被页面包住；发起之后宿主重读会话并把页面带离管理后台（[design-starters](../design-starters.md) 的“代为操作期间的壳”），记录区的收起因此只在宿主不做这些的装配里、或重读尚未落定的短暂窗口里被看到；结束之后宿主重读会话，页面留在原处，记录区恢复并重读。宿主给了 `onImpersonationStarting` 时，发起写入之前先同步调用它；这次尝试未落地（被拒、被加强认证门控接管或抛错）时页面调用其返回的释放函数，落地的尝试由宿主在 `onImpersonationChange('started')` 落定后自行释放。决策见 [ADR-web-impersonation-shell](../../../adr/adr-web-impersonation-shell.md)。

**代为操作页的版式与发起表单。** 页头之下依次是租户选择、“当前代为操作”节、发起节与记录节，后三者都是带二级标题的卡；租户选择单独占第一张卡，组织受控时不渲染，状态读落定为有代为操作时与记录节一起收起。“当前代为操作”节只陈述状态：未代为操作时一句说明，有代为操作时是授予与结束控件。发起节只在状态读落定为未代为操作时渲染，依次给出前置条件、状态读 `limits` 写出的验证时限、理由会写入审计记录的说明、目标账户、理由与有效期。页面另读调用方的会话（`GET /api/v1/auth/session`）：会话的保障等级不是多因素、方式集里没有验证器应用或通行密钥、没有认证时刻，或认证时刻加 `max_auth_age_seconds` 不晚于当下时，发起控件上方先写一句发起时会先要求重新验证；控件仍可用，提交照旧经加强认证门控。时限在页面停留期间到点，这句随之出现；加强认证成功后会话读重取，这句撤下；会话读失败时不写这句。未选组织时目标选择器禁用，不发出账户读，发起控件上方写明先选组织，这句与重新验证那句都在有效期之后左对齐竖排，这句在前；选定组织后，目标账户的候选只列所选租户中已启用的用户账户（账户列表读带 `kind=user`、`status=active` 与 `member_of`，见 [design-authn-admin](../authn/design-authn-admin.md) 的账户列表）；组织改变时已选的目标清空。理由按 [authn-impersonation](../authn/design-authn-impersonation.md) 的同一条规则在提交前就地检查：去掉首尾空白后为空、超过状态读 `limits.max_reason_chars` 给出的码点数（500）或含控制字符时，该栏说明原因并取得焦点，不发请求；下方常显按码点计的字数与上限。服务端把换行与制表符算作控制字符，所以输入时它们换成一个空格。有效期从 15 分钟、30 分钟与部署缺省三个预设中选，长于 `limits.max_ttl_seconds` 的预设不提供，部署缺省一项与旁注都写出这个上限；缺省选中部署缺省，请求不带 `ttl_seconds`。选了 15 或 30 分钟而应答的 `ends_at` 早于收到应答的时刻加所选时长一分钟以上时，发起确认写明时长已按上限缩短并给出结束时刻；宿主在发起之后把页面带离管理后台时，这条确认随页面卸载。记录节的未选租户提示与无记录空态都在卡内，空态的标题与正文不重复同一句话；已结束的记录不渲染终止控件，进行中的记录照旧可终止。需求见 REQ-platform-admin-022。

**页内导航复用壳的接口。** 管理后台壳把它的 `onNavigate` 经内部上下文交给它渲染的页内容；页内的详情链接经该回调就地路由（不做整页重载，壳与查询缓存因此保持挂载），壳未给回调时是普通链接。这个接口与壳自身的导航项同一来源，重载与否的行为因此一致：只有纯主键点击交回调，带修饰键、非主键与已由其它处理器声明的激活保持浏览器的行为，链接的 `href` 恒在。

### 特性在场的接收

**页内依赖特性的控件经 `hasFeature` 判定。** `AdminShell` 的必填属性 `hasFeature` 是宿主给出的同步判定，壳经包内上下文把它交给页面，形态同壳交会话的 `AdminSessionProvider`；组织管理面的 `OrganizationAdminProvider` 发布同一份判定上下文。本包不认识特性态的读取中与读取失败：宿主在特性态就绪之后才渲染管理后台壳（[starters](../design-starters.md)），两个面拿到的判定都恒有确定的答案。

**两个面都不按 `requires` 过滤导航。** 宿主交给 `routes` 的是已按特性在场收窄的声明（route-kit 的 `presentDeclarations` 的结果），壳与组织上下文照常由其中带标签的声明派生导航。

下表列出页内按特性门控的控件，是穷举的；表外的控件不受特性门控。

**门控的实现形态是按特性挂载子组件。** 一个受控区由页面在特性在场时挂载、缺席时不挂载：子组件携带的读随组件一并不存在，故特性缺席的控件既不渲染，也不发出本应属于它的请求。门控因此不改变公开接口：不新增“是否启用”选项，也不改变既有 prop 的含义。身份解析受 `authn.admin` 门控时，记录值照常渲染并标注身份未解析，不落入 404 的“已删除”分支；组织管理面的邀请人身份取邀请行自带的显示名，成员管理区的绑定账户身份由成员读携带的 `display_name` 解析，角色页的使用情况行由服务端身份接口给出，都不受这条门控；成员表的第二列显示成员记录里的用户名，账户标识不出现。

| 页面与控件 | 特性 | 特性缺席时 |
|---|---|---|
| 仪表盘的近 24 小时活动指标与最近活动 | `audit.admin` | 不渲染，不发审计查询读 |
| 审计查询页与仪表盘最近活动的操作者列身份解析 | `authn.admin` | 不发账户读，该格渲染记录值并标注身份未解析 |
| 审计详情页的操作者身份解析 | `authn.admin` | 不发账户读，该字段渲染记录值并标注身份未解析 |
| 代为操作记录页与当前代为操作面板的账户身份解析 | `authn.admin` | 不发账户读，该处渲染记录值并标注身份未解析 |
| 权限页绑定表的账户身份解析（平台管理面） | `authn.admin` | 不发账户读，该格渲染记录值并标注身份未解析 |
| 服务账户详情的角色一节（列出、绑定、解绑） | 租户模式 `authz.tenantadmin`，平台模式 `authz.admin` | 不渲染，不发绑定读 |
| 账户详情的因素列表、重置 MFA 与 MFA 要求控件、口令重置 | `authn.admin.factors` | 不渲染，不发因素读 |
| 账户详情的会话（列出、撤销全部会话） | `authn.admin.sessions` | 不渲染，不发会话读 |
| SSO 页的元数据刷新控件 | `authn.admin.sso.metadata` | 不渲染 |
| 平台管理面的邀请与成员页成员面板的企业单点登录小节 | `authn.admin.sso` | 不渲染 |
| 平台管理面的邀请与成员页直接添加成员表单的 SSO 豁免复选框 | `authn.admin.sso` | 不渲染，写入请求不带 `sso_exempt` |
| 组织管理面安全与访问页的“要求企业单点登录”策略与它的提供方检查 | `authn.admin.sso` | 不渲染，不发 SSO 提供方读 |
| 安全与访问页“要求多因素认证”下的缺第二因素提醒 | `authn.mfa` | 不渲染，不发本人因素读 |
| 平台设置页的层选择与组织层 | `tenant.admin` | 不渲染层的选择，页面只读写全局层，不发名册读 |

口令重置随因素组门控：它的路由挂在因素组的挂载分支之内（[authn-admin](../authn/design-authn-admin.md)）。组织管理面的邀请人身份不在上表：邀请行自带 `invited_by_name` 与 `invited_by_username`，页面直接渲染。成员管理区的绑定账户身份也不在上表：成员读逐行携带 `display_name`，页面据它解析；只有该读无法解析的账户显示中性的“账户不可用”并标注身份未解析，不渲染账户标识。角色页的使用情况行也不在上表：显示名、用户名与活动状态由服务端身份接口给出。成员表的姓名列取记录的 `display_name`，第二列不解析：它直接显示成员记录里的用户名。组织管理面的成员与邀请页不渲染 SSO 豁免列、切换控件或复选框，因此不受 `authn.admin.sso` 门控。服务账户页整页由路由声明的 `requires` 门控；页内另受特性门控的只有角色一节，见上表。

**特性缺席与无权限的处置不对称。** 特性缺席的控件不渲染，那个功能在本进程不存在；特性在场而调用者无权限的写入控件照常渲染，授权由服务端判定（[architecture](../../architecture.md#特性与前端定制)）。

### 写入的请求参数由平台的 OpenAPI 片段声明

本包的写请求经生成的客户端发出，请求体来自平台 OpenAPI（[REF-openapi](../../../references.md)）片段里该端点的 `requestBody`。片段为每个变更端点声明了请求体，故生成的客户端为每次写发送请求体，本包为每个写渲染控件。请求体的字段与后端处理器 `mount.Decode` 解码的目标结构一致，且片段里声明的 `requestBody` 与处理器是否解码请求体一致（`pkg/authn/admin/requestbody_test.go` 把这条当成契约守住：处理器解码请求体而片段未声明 `requestBody`，即该写从生成客户端不可达，测试即失败）。

**对外接口。** 公开接口是 `src/index.ts` 的导出集；每条路的请求经绑定的客户端，写经生成的 mutation。变更按 TypeScript 的源码语义分类：新增导出、新增可选字段是源码兼容的；删除导出或字段、改既有导出或字段的含义或名、改签名（参数或返回类型），是不兼容变更。把必选与可选互转按位置判：输入位（宿主提供的 prop 或参数）放宽兼容、收紧不兼容；输出位（宿主读取的返回类型或结果字段）相反：放宽为可选使读出的值成为 `T | undefined`，strictNullChecks 下只有在要求 `T` 处使用它的消费者无法编译（对可能为 undefined 的值做成员访问报 TS18048，赋给 `T` 或传入要求 `T` 的形参报 TS2322/TS2345），仅转发或在宽松处使用（模板串、比较、`??`、可选链）的消费者仍编译，故可能破坏消费者、是不兼容变更。平台管理面不提供当前租户；组织管理面从宿主属性取当前租户，不自己推导或切换它。本包不 import `route-kit`、`tenancy-ui` 与 `product-shell`。

## 依赖

| 依赖 | 用途 |
|---|---|
| `@speed/api-sdk` | 各管理面端点的生成读钩子与写 mutation；子路径 `@speed/api-sdk/features` 的特性名类型 `FeatureName`，用作 `requires` 的元素类型与 `hasFeature` 的参数类型 |
| `@speed/auth-core` | 会话：宿主把会话交给壳，页面在特权写被答 401 要求加强认证时打开加强认证对话框、重放该写；门控用 auth-core 的 `useStepUpGate`，管理后台显式传入 `session.isStepUpShortfall` 作为判别。`./otpauth` 子路径解析 `otpauth://` 登记 URI 并格式化 base32 密钥供手工输入，通行密钥仪式（[REF-webauthn](../../../references.md)）经子路径 `@speed/auth-core/webauthn`。平台管理面不读当前租户；组织管理面从宿主属性取当前租户，不调 auth-core 的当前租户钩子 |
| `@speed/ui-kit` | 主题、表单、对话框、数据表与空态原语；页的刷新控件与机制（`RefreshButton`、`usePageRefresh`、`pageRefreshRead`）、按状态读失败（`httpStatusOf`）、复制控件与一次性值面板（`CopyButton`、`OneTimeValuePanel`）、认证器应用的登记面板 `TotpEnrollmentPanel`、取出显示时区的 `useResolvedTimeZone` 也由它提供 |
| `@speed/layout-kit` | 外壳骨架：`AppShell` 的两种外壳形态（顶栏 / 侧栏）、响应式导航抽屉与内容区，以及就地导航的纯点击判定 `isPlainPrimaryClick` |
| `@speed/i18n` | 命名空间注册与文案的翻译钩子；时间渲染经 ui-kit 的 `useFormatInstant`（分段的时间单元经 `useFormatInstantSegments`）按显示时区，审计筛选的[本地日期时间](design-web-i18n.md#术语表)读数经 `wallClockToInstant` 换算成时刻，已应用的时刻经 `instantToWallClock` 换回本地日期时间。本包不直接调用 `formatInstant`，也不固定时区。宿主仍在读账户档案或档案读失败时，显示时区上下文没有值，时间按浏览器时区渲染；档案落定后若其存值与浏览器时区不同，首屏会跳一次，这是接受的代价 |
| `@tanstack/react-query` | peer（必需）：宿主供给的 QueryClient |
| `react`、`react-dom`、`@mui/material`（[REF-mui](../../../references.md)）、`@emotion/*`（[REF-emotion](../../../references.md)） | peer（必需）：宿主拥有的 React／MUI 树 |

**本包不 import `route-kit`、`tenancy-ui` 与 `product-shell`。** 页面声明即 route-kit 的 `RouteDeclaration`，收集方在应用的组合层；平台管理面没有当前租户切换器，组织管理面也不持切换器，故租户侧的切换控件不在这里出现。平台管理面的按租户寻址页面持的租户选择器由本包自造，取自平台名册读，与 tenancy-ui 的切换控件无关；组织管理面的当前租户由宿主经 `OrganizationAdminProvider` 属性给出。两个面交出的 `onNavigate` 都是回调，由宿主接上它自己的路由器，本包与 `route-kit` 之间仍无 import 边。

**共享件在下层包里只有一份。** 本包不自带刷新控件与刷新机制、HTTP 状态的结构判定、复制控件与一次性值面板、通行密钥仪式、加强认证门控与时间格式化的副本：这些由 ui-kit、auth-core 与 i18n 提供，本包按上表接线。本包只在包内保留管理面专用的管道（错误文案白名单、反馈区域绑定、租户选择器、账户身份单元、空值时刻判定等）；`src/internal/` 只转出为宿主注解自己的回调而转出的纯类型导出，与壳用来把会话交给页面的 `AdminSessionProvider`（壳从其 `session` 属性挂载，不经壳组装页面的宿主自行挂载）。

## UML 图

两个面共用一份声明结构，打向三类后端端点；页面声明由应用的组合层收齐，特性判定、当前租户、路由表与会话由宿主交给壳或组织 provider、经包级上下文交给页面。图里画不到的约束：平台资产在 `/api/v1/system` 下、按平台域判定，平台管理面的邀请与成员、SSO 两页按租户寻址、在那个租户的域判定，壳里没有当前租户切换器；组织管理面挂在 `ProductShell` 之内，当前租户由宿主属性给出、写进每条请求的路径，组织的包装页是邀请与成员、SSO、服务账户、角色与权限、设置与组织资料；两个面的判定都在服务端做出，本包只渲染应答；声明结构即 route-kit 的 `RouteDeclaration`，但本包不 import `route-kit`；`requires` 由收集方据特性在场收窄，本包不据它判定。

```mermaid
graph TD
    host["宿主\n特性判定 · 当前租户 · 会话 · 导航"]
    collect["应用的组合层\nroute-kit 的收集方"]
    decl["页面声明\n路径 · 视图 · 标签 · 权限 · 特性 · 稳定 id"]
    pframe["AdminShell / AdminProvider\n平台管理面上下文（无当前租户）"]
    ppages["平台页面\n概览 · 名册 · 账户 · 服务账户 · 会话 · 代为操作 · 权限\n邀请与成员 · SSO · 设置 · 短信 · 审计"]
    wframe["OrganizationAdminProvider\n组织管理面上下文（当前租户 · 面包屑）"]
    wpages["组织包装页\n邀请与成员 · SSO · 服务账户 · 角色与权限 · 设置 · 组织资料"]
    papi["平台资产\n/api/v1/system/..."]
    tapi["按租户寻址端点\n/api/v1/tenants/{tenant}/..."]
    ppages --> decl
    wpages --> decl
    decl --> collect
    host --> pframe
    host --> wframe
    host --> collect
    pframe --> ppages
    wframe --> wpages
    ppages --> papi
    ppages --> tapi
    wpages --> tapi
```

## 核心数据结构

| 概念 | 结构 | 说明 |
|---|---|---|
| 页面声明 | `AdminRoute` | 即 route-kit 的 `RouteDeclaration`：路径 pattern、视图回调、可选导航标签、可选权限码、特性名列表，外加本包自加的可选导航分组与装饰性图标 |
| 特性判定 | `(name: FeatureName) => boolean` | 宿主经 `AdminShell` 的 `hasFeature` 给出，经包内上下文交给页面 |
| 租户作用域选择 | 页面自身状态 | 按租户寻址的页面持有的租户 id，作为请求实参，缺省为空即禁用该页的租户作用域读 |
| 账户选择 | `AccountSelector` 的 `value` | 页面持有的已选账户（不是 id 文本），选择器交出账户对象，页面从中取 id 作为请求实参 |
| 组织上下文 | `OrganizationAdminProviderProps` | 当前租户、组织操作束、会话、特性判定、路由表、面包屑、邀请链接构造器、受保护角色、租户更新回调（`onTenantUpdated`）与离任回调（`onOrganizationLeft`）；只安装上下文，不渲染 DOM |
| 组织操作束 | `OrganizationAdminOperations` | 租户作用域的读钩子与写 mutation：邀请与成员、SSO、服务账户与服务密钥、设置、角色、权限、授予与绑定，组织资料的读写（`useTenantProfile`、`useTenantProfileWrite`），以及所有者转移请求、待处理读取、取消与组织删除（`useTenantOwnerPending`、`useTenantOwnerRequest`、`useTenantOwnerCancel`、`useTenantOwnerDelete`），全部落在 `/api/v1/tenants/{tenant}/...`；读键以租户标识为最外层段 |
| 组织操作束的发布 | `OrganizationAdminOperationsProvider` | `OrganizationAdminProvider` 挂载它把操作束交给页面；页面经 `useOrganizationAdminOperations` 取用，没有挂载时取出厂绑定 |
| 游标翻页 | `CursorPager` | 成员表、邀请表与角色使用情况表共用的上一页／下一页控件；页码从 1 起显示，单页时不渲染；写入在途时两个方向都呈不可用，下一页读在途时被激活的方向带 `aria-busy`、另一方向呈不可用，两个方向都保持可聚焦（见 ui-kit“写入的反馈”）。它与 ui-kit 的 `TablePager` 遵循同一套状态规则；用它的是无总数、无行数下拉的游标列表，两者不合并。两者都只在一次移动的读进行期间记住被激活的方向：移动不发起读（缓存页）或被调用方拒绝时记录随即清空，之后由筛选或刷新发起的读按别处发起处理，两个方向都不可用。控件看不到读属于哪个作用域；调用方以游标栈据以重置的作用域（租户、筛选、搜索词、所选角色）为 key 渲染它，作用域一变即重挂载，旧作用域里记下的方向不会套到新作用域的读上 |
| 邀请观察态 | `invitationStatusOf` | 由存量状态与期限推出 `pending／expired／accepted／revoked`；期限解析不出时保留 `pending` |
| 邀请投递结果 | `email_delivery` | 签发应答里的 `sent／failed／not_configured`，与一次性链接并列渲染；失败不改变邀请已成立 |
| 面包屑 | `PageHeaderBreadcrumb` | 组织管理面的面包屑上下文值；页头优先渲染它，缺席时回退到页面自己的平台面包屑 |
| 受保护角色 | `protectedRoles` | 宿主经 `OrganizationAdminProvider` 给出的、租户模式下不可改动、不可删除的角色名；页面据此把那些行渲染为只读 |
| 命名空间 | `adminUiResources` | 双语文案目录，叶子键集跨语言相同 |

## 核心算法与流程

### 一次管理请求

1. 页面从生成钩子或 mutation 发出请求，经宿主绑定的客户端。平台管理面的请求打在 `/api/v1/system/...` 与平台域的按租户寻址路由；组织管理面的请求打在 `/api/v1/tenants/{tenant}/...`，`tenant` 是宿主给出的当前租户。
2. 服务端判定调用方的权限：平台管理面在平台域（设置的全局层与租户层按层选分别判定），组织管理面在那个租户的域；无身份 401，权限不足 403。
3. 应答落地：读渲染列表或详情的视图，写渲染结果并失效相关查询；被拒渲染错误码文本。
4. 写路由的强制档审计落在服务端动作之前；本包不写审计行。

### 入口的派生

组织管理面的入口（账户菜单里的“组织管理”与首页卡片）由宿主从一个判定派生，两个入口共用它，因此不会一处出现一处不出现。判据按次序，全部成立才出现：

1. 会话不是代为操作身份。
2. 当前租户既不是系统租户（名称 `system`）也不是个人租户（`tenant.self` 应答的 `kind` 为 `personal`）。系统租户是平台的策略域，个人租户是单人空间，两者都不提供组织管理面。
3. 宿主按特性在场收窄 `organizationAdminRoutes`（route-kit 的 `presentDeclarations`），收窄结果非空。
4. 调用方的租户域权限集持有至少一条收窄后声明的权限码。

账户菜单给一项“组织管理”，指向第一条可打开的声明，头像账户菜单与侧栏账户菜单给同一项；进入后区域侧栏在“返回应用”之后按次序平铺这些可打开的声明；首页卡片指向第一条可打开的声明。任一条件不成立时菜单项与卡片都不出现，只有一种例外：组织的准入要求拒绝了调用方的会话（需加强认证或需企业单点登录）时，菜单项与卡片都保留，进去是说明拒绝的页面。入口只是示能：页面本身仍由宿主的权限守卫按精确命中的声明判定，服务端判定每一条请求。

**读失败是未知的回答，不是否定。** 判定所依赖的读（当前租户、租户种类、特性文档与租户域权限集）尚未落定时两个入口不出现、页面渲染等待；读失败时两个入口同样不出现，页面渲染带重试的失败页，而不是按条件不成立处理：失败说明答案未知，故不回退、也不重定向到当前租户首页，重试成功后按新的答案重新判定。只有落定的回答才能判出否定并走下面的页面级回退。

**页面级回退。** 一条声明所需的权限码未持有，或收窄后没有任何可进入页面时，宿主把请求转到当前可进入的第一条组织管理页；一条也没有时转到当前租户首页。代为操作中、个人租户与系统租户的直达访问同样转到当前租户首页。回退只决定落点，不改变守卫按精确声明判定的规则。

### 组织管理面随当前租户重挂载

宿主持有当前租户；切换租户之后，组织管理面按新的租户重新挂载：页面的本地状态随卸载丢弃，租户作用域的查询键换到新租户，离任租户的缓存由宿主的 `evictTenantQueries` 逐出。本包不监听租户变化、不逐出缓存：它只读 provider 给出的 `tenant`，把它当请求的实参。切换本身与缓存的逐出见 [tenancy-ui](design-web-tenancy-ui.md)。

### 租户作用域的设置与权限

组织设置页（`OrganizationSecurityPage`）只读写当前租户的层：端点是 [settings.tenantadmin](../settings/design-settings-tenantadmin.md) 的 `/api/v1/tenants/{tenant}/settings`，作用层由路径里的租户固定，没有层选。页面只渲染服务端返回的两项准入策略，按有效值 OR 显示平台强制状态；不渲染键值表、命名空间导航或来源列（见“租户模式的页面行为”）。读写的查询键以当前租户为最外层段，与平台管理面的设置读不共用键。组织角色与权限页的目录读是 `GET /api/v1/tenants/{tenant}/permissions`，只交出 `Catalog.TenantGoverned()` 报出的治理集，授予只在集合内进行；角色与授权读 `/api/v1/tenants/{tenant}/roles` 与 `/roles/{role}/grants`，使用情况读 `/roles/{role}/bindings`。页面不读绑定列表或按账户查询。目录、授权表与授予选择器都以服务端给出的可读名称与权限码呈现，页面不自己翻译。治理集是 `authz.tenant.role.read`、`authz.tenant.role.manage`、`settings.tenant.read`、`settings.tenant.write`、`tenant.profile.read`、`tenant.profile.write`、`authn.membership.manage`、`authn.idp.manage` 与 `authn.tenant.client.manage`。

### 组织管理面的成员与邀请页

组织管理面的 `/invitations` 是单路由、单页上下分区的页面（`OrganizationMembersPage`），不做标签页，也不拆成两个路由。分区顺序按操作者的主任务：成员在前，邀请在后；标题行是“成员与邀请”。两个分区各是一张 `SectionCard`，间距 `mb: 3`；页头之下没有第三块空卡片。邀请分区里再分“发出邀请”与“邀请记录”两个小节，各带一个三级标题。页面的面包屑由宿主给出“当前组织”和“页面”两段，组织那段不可点，页面直接跟在它之后，没有中间的分组层（[starters](../design-starters.md)）。

**成员分区。** 工具栏（搜索框与角色筛选）在 `AdminAsyncSection` 之外，所以加载、空与失败都不会吞掉改变这次读的控件。两者的清除是框内的图标按钮，只在有值时出现，出现与消失都不挪动相邻控件，激活后焦点回到该输入框；角色筛选未选时框里写“全部角色”。搜索按 300ms 防抖后才作为服务端 `query` 发出，输入一变即回到第一页；角色筛选作为服务端 `role` 参数发出，并与 `query` 同时生效。角色选项取自该租户的角色读；读失败时保留当前选择、给出可重试的说明，不把空列表当作“该租户没有角色”。筛选值写进页面 URL 的 `role` 查询参数（按值 percent-encode），刷新后仍是同一个筛选；URL 里的值不在当前角色列表里时仍作为一项可清除的选项显示，不静默丢掉一个地址带来的筛选。

表格列：显示名（主辨识列，不设优先级）、用户名（`high`）、角色（`high`，小芯片，空值是“无角色”的占位文本）、状态（`high`，文本芯片，写“启用”或“停用”，见术语表“成员状态”）、来源（`medium`，可换行，取长文本上限）、加入时间（`high`）、管理（始终显示，`pinLastColumn`）。角色、状态与加入时间取 `high`：它们是操作者开这张表要看的事实，从 `sm` 容器档（600px）起保留，包括 1024px 桌面视口扣掉 280px 侧栏后的内容区。加入时间在该档内按空格换行，不把表格撑出横向滚动；两张表的单元格横向内边距同时从 ui-kit 缺省收窄到主题间距的一档，使这组列在 600px 容器下限内放得下。显示名、用户名与角色列都设内容宽度上限（角色取长文本上限；显示名与用户名取主辨识上限）：成员表在 `md` 以下把这一共享上限收紧到 96px，`md` 起沿用共享的 200px。上限作用于任意长度的值：显示名与用户名都在上限内单行截断，角色芯片在上限内换行。显示名与用户名是逐行辨识成员的标识，折行会把一个词拆开，故这两列不折行；单行截断使上限同时成为该列的最小宽度，两列取共享的 160px 时与其余 `high` 列合计超出 `sm` 档下限。状态列不设内容宽度上限，其芯片宽度随文案增长，停用的标签比启用的宽（英文 Suspended 比 Active 宽），故核算按最宽的标签取；收紧到 96px 后，最宽的可达状态是把显示名与用户名都取满上限、状态为停用的行，该行在 600px 档内需要 576.8px，距该档下限留出 23.2px。超长值不把表格撑破，也不以横向滚动规避；复制控件只出现在用户名与邮箱两列，显示名的完整值经单元格的悬停标题取得，角色列只读。成员列表只列用户账户，服务账户不在其中，也不计入成员（REQ-service-account-004）；成员按游标分页，页大小 100，`next_cursor` 由服务端给出；翻页控件在两页以上才渲染，写入在途或下一页在途时两个方向都呈不可用（仍可聚焦）。

每行的“管理”打开一个侧边面板（`SidePanel`）。面板标题是成员的显示名，没有显示名时写用户名，不另写副标题；面板有成员概况（用户名、状态、加入时间，三行都写成“标签：值”）、角色绑定、停用／恢复与移除四部分；面板标题与概况都不渲染账户标识。角色部分按调用方在本租户的权限分三档：没有 `authz.tenant.role.read` 时不读绑定、也不渲染任何角色控件，只说明没有查看权限；有读没有 `authz.tenant.role.manage` 时绑定只读，绑定与解绑控件都不渲染；有管理权限时完整控件出现。绑定前的防提权检查读目标角色的授予，逐条把授予的 `permission` 与调用方自己的租户权限集比较；任一条为空码（本进程翻译不回权限）或调用方未持有即阻止绑定，并说明原因。授予读失败或仍在途时绑定呈不可用（可聚焦，以 `aria-describedby` 关联原因）并可重试；解绑不受这条预检约束。角色下拉只列出该成员尚未持有的角色；全部角色都已持有时，不渲染角色下拉与绑定按钮，只写一句说明，调用方能进入角色与权限页时附上去该页的链接。解绑经一次确认，文案写明角色权限立即失效、不能解绑当前账户自己的 tenant-admin 绑定，以及会移除本组织最后一名 tenant-admin 的解绑由服务端拒绝。当前账户自己的受保护角色（宿主经 `protectedRoles` 给出的名字，demo 中是 tenant-admin）的绑定在发起前即呈不可用（仍可聚焦），并按当前账户与该绑定说明原因；面板不自行断言最后一名管理员，只有服务端能计数。服务端仍按角色授予子集与调用方实际持有的权限判定，前端预检只是少发一次必然被拒的写。

停用与恢复都经确认；停用自己的成员关系在确认之前就呈不可用（仍可聚焦）并说明原因，服务端另以 409 `cannot-suspend-self` 兜底。停用保留角色绑定，恢复后原样生效。移除经一次确认，对话框带一个必须勾选的“我了解上述后果，这项操作不能撤销”：移除会清掉该成员在本租户的全部角色绑定，不可恢复；确认文案写明这一点，并提示只想暂停访问时应改用停用，确认按钮写“移除成员”。面板内全部写入共用一个反馈作用域，失败同时标记对应的控件或绑定行；移除成功不写在面板里，页面在面板 `onExited` 之后把成功文案写进成员列表的作用域：面板退出前背后的列表对辅助技术不可见。

搜索空态、筛选空态与无成员空态各自成文：搜索空态带查询词，筛选空态带角色名，并都提示清除条件。工具栏在三种状态下都仍在。

**邀请分区。** “发出邀请”小节依次是签发表单、角色核验的说明、本节的结果区与一次性链接面板，签发有自己的反馈作用域，结果紧跟在表单之下。签发表单是邮箱输入、有效期选择（1 天、7 天、30 天，缺省 7 天）与角色选择，控件顶对齐、允许换行，窄于 `sm` 时每个控件占满一行，“发出邀请”另起一行靠右；角色选择缺省为“不带角色”，选中时框里照写这几个字；签发因邮箱地址已有待接受的邀请、已是成员或不能邀请而被拒时，拒绝标在邮箱字段上并把焦点送回该字段，不落在结果区；提交按钮在邮箱去掉首尾空白后为空时呈不可用（仍可聚焦）并说明原因。签发成功后的应答同时带令牌、链接构造器的输入与 `email_delivery`。角色下拉的选项来自该租户的角色列表，只在调用方持有 `authz.tenant.role.manage` 时渲染；选中角色后沿用成员面板的越权预检：读取该角色的授予，逐条把服务端给出的 `permission` 与调用方自己的租户权限集比较，任一授予为空码或调用方未持有即阻止发出并说明原因，授予读在途或失败时同样不发出。

一次性链接面板（`OneTimeValuePanel`）是页面状态，不在任何反馈作用域的槽里：作用域 `reset`、后续失败或上下文变化都不清掉它。面板首行加粗写明接受链接（或令牌）只显示这一次，随后是交给谁、接受链接（宿主给了 `invitationLink` 时）或裸令牌、有效期至某个按查看者显示时区渲染的时刻、单独成行并带警示图标的“任何获得链接的人都能加入本组织”，以及邮件投递三态；邮件已送达、没有可复制的值时没有首行：`sent` 说已发送，`failed` 说邮件未发出但邀请已成立、请复制链接另行转交，`not_configured` 说本部署未配置邀请邮件。投递失败以错误色渲染，仍不改变邀请已成立的事实。关闭面板只在面板真的持有链接或令牌时经一个独立 `ConfirmDialog` 确认丢弃；`sent` 的面板没有可丢的值，关闭直接清空。

“邀请记录”小节的工具栏放状态筛选，它是服务端 `status` 参数，取值“全部／待接受／已过期／已接受／已撤销”，缺省为待接受，切换即回到第一页。页面渲染服务端判定的 `state`（`pending`、`expired`、`accepted`、`revoked`），不用浏览器时钟推算过期。选“全部”时服务端按待接受、已过期、已接受、已撤销四组返回，组内按发出时间倒序；页面照服务端顺序渲染，不自行重排，翻页之间跨过到期时刻的行可能换组。筛选的空态按当前筛选成文。当前筛选不是“全部”、第一页为空时，页面另发一次不带状态、`limit` 为 1 的读，判断本组织是否发出过邀请：一封都没有时空态说“还没有发出过邀请”，不归咎于筛选，这次读在途时显示加载占位，失败时按筛选成文；选“全部”而为空时直接这样说，不发这次读。

邀请表列：邮箱（主辨识列，复制控件）、状态（`high`）、角色（`medium`）、邀请人（`high`）、有效期至（`high`）、发出时间（`high`）、操作（始终显示，`pinLastColumn`）。状态列用与成员表同一个共享状态标签，色调是：待接受 `info`、已接受 `success`、已过期与已撤销都用中性的 `default`，没有哪一态用 warning 或 error；状态列在列内换行，终态在标签下写“接受于”“过期于”“撤销于”加时刻，分别取 `accepted_at`、`expires_at` 与 `revoked_at`，说明行在列内折行而不撑宽表格，字段为 null 时只显示标签。角色列显示邀请授予的角色名，无角色写空值占位。邀请人列只显示 `invited_by_name`；名字被截断时悬停标题给出“显示名 (用户名)”，用户名只用于这层完整写法，不单独显示。宿主命令签发或邀请人的账户不存在时两个键都不出现，账户没有用户名时只有用户名缺；单元格只看显示名，显示名缺失时写空值占位，不渲染账户标识。有效期至只对待接受的行显示时刻，一天以内另标出剩余时间，其余行写空值占位。发出时间显示 `created_at`，重发过的行在其下写“已重发 N 次，最近某时”，N 为 `send_count` 减 1，时刻取 `last_sent_at`。操作只对待接受的行渲染重发与撤销；三个终态行没有操作。重发按邀请 id 调用重发接口：同一行换令牌，id、有效期与角色不变，旧链接立即失效，应答带新令牌并进入一次性面板，列表不因此多一行。撤销与重发各经一次确认；重发确认说明旧链接失效、有效期不变与到期时刻。重发与撤销共用“邀请记录”小节的反馈作用域，结果区在表格之下。撤销成功后焦点移到邀请区标题（标题以 `tabIndex=-1` 接受可编程聚焦），成功提示经记录小节的结果区宣读，不落回页面主体；撤销答 409 且该行因此离开当前筛选时，重读后同样移到该标题。邀请同样按游标分页，页大小 50。

邮箱与邀请人列设内容宽度上限（邮箱取主辨识上限，邀请人取长文本上限）：邀请表在 `md` 以下把这两个共享上限都收紧到 120px，`md` 起分别沿用共享的 200px 与 160px。上限作用于任意长度的值：邮箱与邀请人都在上限内单行截断。邀请人是逐行辨识邀请的标识，折行会把一个词拆开，故该列与邮箱一样不折行；单行截断使上限同时成为该列的最小宽度。状态列不设内容宽度上限，其宽度随文案增长。角色列取 `medium`，在 `sm` 档下限让出位置，`md` 起显示。浏览器层按两张表各自的实际列宽实测 `sm` 档下限的余量，超长邮箱不把表格撑破，也不以横向滚动规避。

**600px 视口是移动端的已知限制。** 视口宽 600px 时，内容区约 504px，低于 `sm` 容器档的下限，两张表只剩主辨识列（显示名或邮箱）与操作列：成员的角色、状态、加入时间，以及邀请的状态、角色、邀请人、有效期至与发出时间都不显示。这是窄屏的已知限制：成员的其余事实在管理面板里查看，邀请的其余事实由状态筛选与操作承担；1024px 桌面视口扣掉 280px 侧栏后内容区仍在 `sm` 档之上，除 `medium` 档的邀请角色列外全部可见。

**平台管理面的成员与邀请页。** `InvitationsPage` 用同一套成员卡、成员面板、邀请小节与一次性面板，只是数据来源不同。成员面板的角色一节按所选组织的角色读定：读到一条 `can_manage` 为真的角色时可以绑定与解绑，读成功而没有可管理的角色时只读，只有读被拒（403）时落到无读权限档，这时只说明没有查看权限，也不读绑定；角色读在途时角色一节显示加载，非 403 失败时显示读失败说明与重试。`tenantMode` 为真时角色一节固定为无读权限档。平台页拿不到调用方在所选组织的权限集，不做客户端的防提权预检，绑定被服务端以 403 `protected` 拒绝时渲染拒绝文案；受保护角色为 `tenant-admin`，调用方自己那一行的 `tenant-admin` 绑定预先不可解绑。特性 `authn.admin.sso` 在场时面板多一个企业单点登录小节，设置或清除该成员的豁免；组织页目前不提供这一项。成员卡里另有“直接添加成员”的小表单：账户选择、企业单点登录豁免（特性在场时）与“添加成员”，请求不带来源，服务端记为管理员添加，新成员是启用的；表单放在成员表之后。`tenantMode` 为真时不渲染这个表单，页面不发 `/api/v1/system` 请求。

### 组织管理面的角色与权限页

组织管理面的 `/roles` 是组织管理面自己的页面（`OrganizationRolesPage`），不是共享权限页的租户模式。页面由上到下是角色区、授权区、使用情况与底部的权限目录参考区，各是一张 `SectionCard`，间距 `mb: 3`，四张卡各用自己的图标、互不相同。授权区与使用情况只在选中了一个角色、且它在已落定的角色列表里时渲染；未选角色时两张卡都不渲染，角色表正下方一句引导说明选中角色后下方会列出它的授权与使用情况，角色列表为空、加载中或读失败时没有这句。页头标题与菜单同用 `organization.nav.roles`（“角色与权限”）。

**角色区。** 创建表单只有在调用者可以管理角色时渲染：角色名加描述；角色名去掉首尾空白后为空，或与列表中已有角色同名时提交呈不可用（仍可聚焦），同名时提示改用编辑描述。角色表列为角色（主辨识列，复制控件紧跟角色名，不排在其下的说明之后）、描述（`medium`，可换行，不带复制控件）、权限数（`medium`）、成员数（`medium`，`null` 显示占位）、内建标记（`low`）、操作（始终显示，`pinLastColumn`）。选中的角色经 `DataTable` 的 `currentRowKey` 整行高亮并带 `aria-current`，主辨识格在角色名之下另写“已选中”，标记不只靠颜色。每一行的操作列都是同一个行菜单：可管理的行列出管理授权、编辑描述与删除，删除带危险标记（错误色标签加同色警示图标，见“页型的骨架”）；内建角色、宿主 `protectedRoles` 里的角色与 `can_manage=false` 的行都只读，菜单只有“查看授权”一项，不列描述改写与删除，主辨识格里一句说明原因。描述改写用侧边面板：只读角色名、多行描述（500 字符上限与计数）、保存与取消；保存走同一个角色写入。删除经二次确认，文案说明级联撤销授权与绑定且不可恢复。

**授权区。** 选中角色后列出它持有的权限。每行以目录里的可读名称为主文本、权限码为次要等宽小字；目录标为高危的权限带可见“高风险”徽标。授予选择器只列 `grantable=true` 的项并按目录分组；授予高危权限前经二次确认。撤销以服务端给出的 `permission` 为输入；`permission` 为空的历史授予保留 `resource/action` 的拼写，撤销控件呈不可用（仍可聚焦），行内说明该授权无法映射到当前权限目录。内建、受保护或 `can_manage=false` 的角色只列出授权与只读说明，不渲染授予与撤销。

**使用情况。** 摘要显示角色的启用成员数，只计用户账户；`member_count` 为 `null` 时显示成员状态不可用，不以绑定数代替。表列为显示名（空则账户）、账户、状态（启用／停用／不可用，`medium`）与授予时间（`medium`），按服务端账户游标分页，页大小 50。表里的行带服务端给出的账户种类，种类为服务账户的行在显示名旁带“服务账户”标记（REQ-service-account-025）。它是只读的：页面不渲染绑定、解绑或按账户查询的控件。调用者同时持有 `authn.membership.manage` 时，摘要旁提供“在成员页查看”入口，链接到成员与邀请页并带 URL 编码的角色名参数；只持 `authz.tenant.role.read` 的调用者看不到入口，只读列表仍渲染。

**权限目录参考区。** 底部默认折叠，`SectionCard` 的标题与内容区始终挂载，展开与收起按钮带 `aria-expanded` 与 `aria-controls`。展开后按授权、成员、身份、设置、组织资料、其它分组，可按权限码或可读名称搜索；每项以可读名称为主、权限码为次，高危带可见标记，不可授予的项标出“你无权授予”。

**计数口径。** 角色区的成员数只计启用的用户账户；成员页按角色筛选列出全部持有该角色的成员（含停用）。两处数量可以不同，页面不互相校准，测试也不做跨页数量一致性断言。

**页面状态。** 本页移除所选角色时，写入自身清空选择，授权区与使用情况随之收起、角色表下方回到那句引导，成功确认由角色区的反馈作用域给出；角色列表读失败时保留选择，由陈旧提示承担。切租户时清空选择、描述面板与使用情况游标。

### 邀请的交付

签发一张邀请的应答里带一枚只交出一次的接受令牌与这次邮件的投递结果（回投给签发者，见 [authn-invite](../authn/design-authn-invite.md)）。两个邀请页面都不丢弃它：签发成功后，以宿主经平台管理面的 `AdminShell` 或组织管理面的 `OrganizationAdminProvider` 的 `invitationLink` 交出的构造器把令牌变成接受链接并展示，供签发者经自己的渠道交给被邀请人；宿主未给构造器时展示裸令牌。链接指向的落点（形如 `/invitations/:token`）是宿主的公开路由，本包不知道它，故路径由宿主给出；构造器返回宿主相对的路径时，页面按当前 origin 解析成绝对链接供复制。

**投递结果与链接并列展示。** 应答的 `email_delivery` 是 `sent`、`failed` 或 `not_configured`：`sent` 说明邀请邮件已交给载体，`failed` 说明邮件没有发出但邀请已经成立、操作者应复制链接另行转交，`not_configured` 说明本部署没有配置邀请邮件。三态各有一条文案，`failed` 以错误色呈现；它们都不改变链接仍然可用的结论。平台管理面的邀请页与组织管理面的成员与邀请页都这样展示。

**只有刚签发或刚重发的那一条能取得链接。** 令牌只在签发或重发的应答里出现一次，落表的是摘要；页面因此只为当前这次签发或重发的那一行渲染“复制链接”，历史行没有值可复制，也不提供该操作。重发在原行换令牌：邀请的 id、有效期与角色不变，旧链接立即失效，新链接进入一次性面板，列表不新增行。一次性面板保留到操作者显式关闭；面板持有链接或令牌时，关闭前经确认，因为这次关闭会丢掉唯一一份链接；邮件已送达的面板没有可丢的值，关闭直接清空。

**平台邀请页的列表行为。** 平台管理面的邀请页与组织管理面共用同一组租户邀请接口，能力因此一致：待接受的行可以重发（按邀请标识调用重发接口，在原行上换令牌，有效期不变，旧链接立即失效，终态行不提供重发），列表默认只显示待接受，可按四态筛选，并按游标翻页；页大小 50，翻页控件在服务端给出下一页游标时才渲染。列是邮箱（主辨识列）、状态（`high`，共享状态标签，色调与组织页一致：待接受 `info`、已接受 `success`、已过期与已撤销中性 `default`，状态列在列内换行，终态在标签下写接受、过期或撤销的时刻，说明行折行而不撑宽表格）、角色（`medium`）、邀请人（`high`，取邀请视图自带的显示名与用户名）、有效期至（`high`，只对待接受显示，临近到期标出剩余时间）、发出时间（`high`，发出时刻不变，重发过的在下方写“已重发 N 次，最近某时”）与操作（只对待接受显示，`pinLastColumn`）。角色下拉只在目标租户的角色读为调用方报告 `authz.tenant.role.manage`（每个角色的 `can_manage`）时渲染，判定落在所选租户而不是平台域；角色是否在调用方权限子集内由服务端在签发时判定。角色读不再报告该项时，已选的角色一并清空，不让它随下一次签发发出。撤销成功后焦点移到邀请区标题（标题以 `tabIndex=-1` 接受可编程聚焦），成功提示经该区实时播报区宣读，与组织管理面的邀请区一致；撤销答 409 且该行因此离开当前筛选时，重读后同样移到该标题。有效期是 1 天、7 天、30 天三个固定选项，缺省 7 天。

展示值旁是 [ui-kit](design-web-ui-kit.md) 的复制控件（`CopyButton`）：它把完整的展示值（构造器在场的绝对链接，构造器缺席的裸令牌）写入剪贴板，故交出去的是完整值而不是被折行折断的可视片段；复制成功后控件旁的状态区播报“已复制”，两秒后清空。运行环境不提供 Clipboard API 时点击不写入、不播报，页面不为此失败。

### SSO 页的提供方域名与认领令牌

**提供方读携带已声明的邮箱域。** 租户的提供方读（`GET /api/v1/tenants/{tenant}/sso/providers`，单条读与创建、更新、元数据刷新应答一致）为每个提供方带出 `domains`：该提供方声明过的每一个邮箱域及其 `verified` 状态。页面因此把域名列在提供方之下，不让操作者凭记忆键入：域名节先选一个提供方，随后逐行列出它的声明：域名取等宽字体，状态在旁标为“已验证”或“未验证”，未验证的行带“验证”控件，每一行带“移除”控件。列表之上说明列出的是已声明的域及其验证状态，且只有已验证的域参与按邮箱域的登录发现。运营者必须看清哪些已声明的域还在等 DNS 记录，哪些已经验证：只有已验证的域参与发现，未验证的声明若不出现在读与列表里，运营者就无从知道还差哪一步。认领、验证与移除各自重读提供方列表，行因此出现、转为已验证或消失。

**认领令牌与它要发布的记录一并交出。** 认领成功时页面给出一枚一次性的验证令牌，以及要发布的 DNS 记录名 `_speed-authn.<域>` 与完整记录值 `speed-authn=<令牌>`。令牌、记录名与记录值经 [ui-kit](design-web-ui-kit.md) 的 `OneTimeValuePanel` 呈现：令牌是面板的主值，记录名与记录值是带标签的明细，各带自己的复制控件，操作者仅凭面板就能发布 TXT 记录。面板的关闭控件可及名点名租户、提供方与域；它由页面自持，不属于任何反馈作用域的槽，故 `reset`、后续失败或上下文变化都不清掉它，保留到操作者显式关闭。

### 按租户寻址的请求

按租户寻址的读以租户选择器的取值为查询键的一段，故切租户即换键、旧租户的数据自行失效。取值为空时该读声明为禁用（不发出请求）；页面渲染一段说明，提示先选择租户。读被禁用的作用域里，页的刷新动作同样呈不可用（仍可聚焦），条件与理由见“页的刷新动作”。

### 读的失败情形：权限拒绝与其它失败

每个读经 `AdminAsyncSection`（ui-kit 的 `AsyncSection` 在本包内的绑定）渲染。一个 403 是权限拒绝而非加载失败（服务端应答了，是拒绝），故渲染权限拒绝文案（admin-ui 命名空间的 `forbidden.title` 与 `forbidden.description`），且不给重试动作；任何其它失败（429、5xx、传输错误）落回可重试的失败占位，带重试；占位文案说这次请求没有完成，不说服务端没有应答，因为 429 与 5xx 是应答。判定按应答本身做出（HTTP 状态 403，或无可读信封的裸 403 经 `client.http.403`），不按路由级权限读数：服务端写出 403，页面渲染应答。

### 页的刷新动作

**页面不轮询、不推送，刷新动作是对账手段。** 页面的数据在自动重读时更新：页面重新挂载、标签页由隐藏变为可见（查询客户端的聚焦重读只监听可见性变化，标签页始终可见时窗口失焦再得焦不触发）、重新联网与写入成功后的失效重读（[ui-kit](design-web-ui-kit.md) 的“异步读的状态分支”）。刷新动作服务于标签页一直停在前台、数据在别处被改动的场景：它立即重读，不等任一自动重读。

**刷新动作紧挨它所重读的对象。** 页面主体由选择器寻址的页（会话页的账户选择器，平台管理面的权限页与邀请页的租户选择器），刷新动作在选择器所在的行内、紧贴选择器右侧：选择器收窄，刷新动作保持尺寸，窄视口下仍在同一行。其余带刷新动作的平台管理面页面把刷新动作放在页头操作里，页头是它最近的页级控件。代为操作页的刷新动作也在页头：该页有状态区与记录区，记录区在代为操作期间收起，选择器行不是稳定的落点。设置页的刷新动作同样在页头：组织选择器只在组织层出现，选择器行不是稳定的落点；组织层未选组织时它呈不可用，`aria-describedby` 指向选择提示。组织管理面的页面不设刷新动作：成员与邀请、服务账户、角色与权限、设置、SSO 与组织资料各页都没有页级刷新控件。各页的刷新动作是 [ui-kit](design-web-ui-kit.md) 的同一个控件（`RefreshButton`），各页传入本包自己的“刷新”文案（`common.refresh`），可见文字、尺寸与状态规则因此不变，只有位置不同。这个页面清单是示例；判据是页面主体是否由一个选择器寻址。

**刷新重读该页描述页面主体的每一个读。** 机制是 [ui-kit](design-web-ui-kit.md) 的 `usePageRefresh`：页面以 `pageRefreshRead` 把每个体读的句柄与去重键配成一条，机制按结构读句柄，只依赖 React，从不发请求。判据：页面上不在模态面板内、描述页面主体的读，只要此刻启用，都由刷新动作重读；解析到同一查询键的读只重读一次。行内的账户身份解析、审计的取值词汇读、账户选择器的检索读与租户选择器的名册读不描述页面主体，不在其内；模态面板内的读在面板关闭后重新打开时重读。刷新动作只重读此刻启用的读：重读不看读的启用条件，重读一个被禁用的读会发出缺实参的请求，所以因所选角色为空而被禁用的授权读、因没有已应用的查询账户而被禁用的账户绑定读、因特性缺席而不发出的审计读都被跳过。审计查询页重读当前筛选下当前游标指向的那一页，不回到首页。示例：仪表盘的名册读、近 24 小时活动的两个计数读与最近活动读；平台权限页的角色读、权限目录读、绑定列表读，以及仅在已选角色时存在的授权读、仅在已应用查询账户时存在的账户绑定查询；设置页所选命名空间的设置读与命名空间导航所用的全量设置读，选中全部命名空间时这两个读同键、只重读一次；平台邀请与成员页的邀请读与成员读；代为操作页的状态读，以及记录区渲染且租户已选时的记录读。这个列表是示例；判据是上述不在模态面板内、描述页面主体的读。

**忙态只看读，不可用只看写入与寻址取值。** 本页被刷新重读的读有任一在进行中时，刷新动作带 `aria-busy` 与自带的忙态指示，保持原生可聚焦，再次激活不发第二次请求；它不置原生 `disabled`，因为原生禁用使控件变为不可聚焦、按 HTML 规范它不再持有焦点，键盘用户按下 Enter 后可能要从页首重新 Tab。本页任一反馈作用域有写入在途时，刷新动作呈不可用而不标忙（可聚焦、`aria-disabled`）：刷新之后不会有先前上下文发起的尝试落定（[ui-kit](design-web-ui-kit.md) 的“写入的反馈”）。页面的寻址取值为空、页面因此只剩选择提示而没有可重读的读时（会话页未选账户，平台管理面的权限页与邀请页未选租户），刷新动作呈不可用，并带 `aria-describedby` 指向页面上的选择提示，使不可用的原因可被感知；页面只有这一份可见文本，启用后该关联撤除，写入在途的不可用不带它。这个页面清单是示例；判据是页面此刻没有可重读的读。代为操作页不在其内：状态读不按租户寻址，租户未选时仍在屏，刷新动作照常可用、只重读状态读，记录读不发出。

**刷新是上下文变化，先 `reset` 本页描述页面主体的每个反馈作用域与页面标记，再发出重读。** 重读之后，旧的写入结果会被读成描述另一个上下文，例如一条“已移除”的确认停在重读后的表格旁（[ui-kit](design-web-ui-kit.md) 的“写入的反馈”）。同页的各作用域一并 `reset`，因为刷新重读的是整页。`reset` 清的是槽；与槽里那次结果同生命周期的页面状态，即指出失败落在哪一行、哪个控件的行标记（设置页的 `failedKey`，权限页、邀请页、SSO 页与短信页各自的 `failed*`，租户名册行的 `failedAction`），随槽一并清除：槽空了而标记仍在，控件会残留 `aria-invalid` 与指向已不渲染的说明的 `aria-describedby`。凡 `reset` 作用域的上下文变化（租户或选择器改变、刷新动作）共用同一个函数清槽与标记。一次性值的展示面板不属于槽，不受影响；模态面板内的作用域不在其内，面板打开期间刷新动作不可操作。租户名册每行的重命名与启停各是一个落在行组件里的作用域：页面持有一个每次刷新自增的刷新世代值，经属性交给各行，行在世代变化时 `reset` 自己的作用域并清行标记；行把写入在途态上报给页面，刷新动作按写入在途呈不可用，判定取页面自己的作用域与全部行在途态之并；刷新不重挂载行，行内尚未提交的重命名草稿保留。设置页的刷新只 `reset` 作用域与标记并重读，不动未保存的草稿，也不回到第一页。自动重读不 `reset`；失效重读尤其不能，它重读的正是刚落定的那次写入的结果。

**平台权限页刷新后所选角色已不存在时清空选择并提示。** 刷新动作重读的角色列表成功落定、且读回的列表不再含所选角色时，选择被清空，授权区回到未选角色的状态（授权作用域随所选角色，按“上下文变化时作用域 `reset`”处理），并在页内一个随页面挂载的视觉隐藏 `role="status"` 区域里播报一条说明：所选角色已不存在，选择已清除。角色列表读失败时保持选择，由陈旧提示承担。这条提示在操作者下一次选择角色或切换租户时清除。本页自己移除所选角色时，写入自身清空选择并落成功确认，不触发这条提示。文案在 zh-CN 与 en-US 语言包里各一键。

**SSO 页的行内元数据刷新取自己的文字。** 行内元数据刷新是对 IdP 的一次写入，可见文字是“刷新元数据”，可及名是“刷新元数据（{{name}}）”。两种语言下可及名都以可见文字起头。

**更新时间与完成播报只设在审计查询页与仪表盘。** 刷新动作所在的动作组里，刷新动作之前显示静态文字“更新于 {{time}}”：取页面渲染着、且落定过数据的各个读最近一次成功的落定时刻，有多个读时取其中最旧的一个；换键后以旧数值留在屏上的读沿用换键前最后一次落定的时刻，直到新值落定；特性缺席而未发出的读、从未落定过的读（含始终被权限拒绝的读）不计；没有任何读落定过时不渲染。`time` 带日期、时分秒与显示时区的时区名，经 [ui-kit](design-web-ui-kit.md) 的 `useFormatInstant` 以 `long` 档按活动语言与显示时区格式化，时区名排在时间之后（[i18n](design-web-i18n.md) 的 `long` 档）；本包其余时间同样经 `useFormatInstant` 按显示时区渲染，不由本包自带格式化器。带秒使连续两次刷新可分辨，带日期使前台静止过夜的页面仍能看出数据是哪一天的；不做相对时间，不逐秒变化。刷新失败时落定时刻不变，所示仍是最近一次成功的时间。用户点击刷新动作时，页面记下点击时刻并清空页内一个随页面挂载的视觉隐藏 `role="status"` 区域，该区域先空后填，与“更新于”是否渲染无关；被刷新重读的每一个读都成功落定、且落定时刻不早于点击时刻，向该区域写入一次“数据已刷新”，连续两次点击得到相同文本时先清空再填入，使第二次同样播报；任一读失败时不播报，失败由陈旧提示承担。判定取各读的落定时刻，不取重读调用的返回值：换键发出的读没有可等待的重读结果。自动重读不播报。“更新于 {{time}}”与“数据已刷新”在 zh-CN 与 en-US 语言包里各一键。

### 审计查询的筛选与分页

审计页把工具栏的 `since`、`until`、`action` 集合、`outcome` 集合与 `actor` 集合作为读的查询参数，在提交时应用（一次键入不触发请求）。`since` 与 `until` 是本地日期时间读数，按显示时区换算成时刻后送出：`since` 送出所填那一分钟的起点；`until` 包含所填的那一分钟，送出的是下一分钟的起点，因为读接口的结束边界不含端点，而“截至 11:44”通常理解为包含这一分钟；读数落在该时区的夏令时空档里时换算不出时刻，输入被拒绝并标为无效，提示该时间在当前时区不存在；日历或字段范围拒绝的读数同样被拒绝，但提示的是超出可接受范围，两类原因不共用文案。被拒时焦点移到第一个出错的字段，筛选保持上一次应用的值。回拨重叠的重复一小时里，`since` 取较早的瞬间，`until` 取较晚的瞬间，筛选区间因此覆盖重复的两个小时。显示时区变化时，已应用的时刻经 `instantToWallClock` 在新时区重新读成本地日期时间并回填到输入框，两个时间字段的无效标记同时按新时区重算；已应用的时刻本身不变。`actor` 按逗号或空白切成集合送出；`action` 与 `outcome` 从取值词汇里选，也可以直接输入，选中的项连同旧拼写一起送出（见下文“动作与结果按取值词汇呈现与筛选”）；每项与行上的同名列相等即命中。审计读按游标分页：应答带出下一页的游标，页脚经 ui-kit 的 `TablePager` 前进与后退（`count` 取 -1，下一页是否存在由 `hasNext` 给出），与账户页同一套写法，写出当前页的起止条数；游标式读不数总数，故页脚不显示总数。“重置”清空全部筛选并回到第一页。筛选栏之下以界面语言写出已应用的时间窗：起点、终点，以及终点包含的那一分钟；原生日期时间控件的显示格式随浏览器语言，这一行使已应用的范围总能以界面语言读出；没有应用时间边界时不渲染。

**已应用的筛选与页码写在地址里。** 每次应用、重置与翻页之后，页面以 `history.replaceState`（保留原有的历史状态对象）把已应用的筛选与游标栈写进查询参数：`since`、`until` 是已应用的时刻（ISO 8601，`until` 记所填那一分钟的起点），`action` 与 `outcome` 是已应用各项的名字（词汇之外的项记原值），以逗号连接，不含旧拼写，`actor` 是已应用的原文，`cursor` 按页序重复，每页一个游标，第一页不写；其余参数原样保留。页面挂载时从地址读回这些参数作为已应用的筛选与当前页：`since`、`until`、`actor` 回填输入框，`action` 与 `outcome` 以小块显示；解析不了的时刻按未填处理。列表行的详情链接带上同一份查询串，详情页的回链与面包屑把它原样带回，故经回链或浏览器后退回到列表时，筛选与页码都还在。应用与翻页不新增历史条目，后退离开的是审计页本身。

**空态分两种。** 没有应用任何筛选而读回空页时，空态说还没有审计记录；应用了筛选而读回空页时，空态标题写没有符合筛选条件的记录，并给出“清除筛选”，作用同“重置”。两种空态下都不渲染页脚的翻页控件，导出控件呈不可用（仍可聚焦），以常显文字说明没有可导出的记录。“清除筛选”随无匹配空态一同卸载，故激活它时焦点移到筛选字段组（`tabIndex={-1}`，可由程序聚焦，不进 Tab 序列），不留在 `body` 上。

**动作与结果按取值词汇呈现与筛选。** 审计查询页、仪表盘的最近活动与审计详情页经操作束读一次 [audit.admin](../audit/design-audit-admin.md) 的词汇路由 `GET /api/v1/system/audit/vocabulary`，取得已知动作与结果的名字、可读名称、结果类别与旧拼写。可读名称由服务端按请求语言渲染，读的查询键带着当前界面语言，语言切换后重取，新应答到达之前沿用上一份；词汇在服务端进程里不变，这个读不在页的刷新动作之内，也不计入“更新于”。行上的动作或结果与词汇里某一项的名字或旧拼写相同，就按那一项呈现：动作格先写可读名称，后以次要的等宽文字写记录原值；结果标签写可读名称，按结果类别取色调，`success` 取成功，`failure` 取失败并带失败图标，`other` 取中性。可读名称为空或取值不在词汇里时写记录原值，结果的色调此时只认审计模块定的两个通用拼写：`success` 取成功，`failed` 取失败，其余中性（[audit](../audit/design-audit.md) 的取值词汇）。表格与详情在词汇读首次应答之前按加载中呈现，名称不会先写原值再换掉。

动作与结果两个筛选框从词汇里选：下拉按名字的次序列出各项的可读名称与名字，输入的文字按可读名称、名字与旧拼写检索，选中的项以可读名称显示在框内，可逐项删除。词汇不是一道闸，词汇之外的值仍可直接输入，按逗号或空白切开，与某一项的名字或旧拼写相同的归到那一项，其余按原值作为一项；输入框里尚未确认的文字在应用时一并生效。应用时每个选中项展开成它的名字与全部旧拼写，作为 `action` 或 `outcome` 的重复参数送给列表读与导出，原值项照原样送出；地址只记各项的名字。词汇读失败时，表格与详情按记录原值呈现，筛选框没有下拉选项、仍可输入原值，审计查询页在筛选栏下写一行说明并给出“重新读取”。

两张审计记录表（审计查询页与仪表盘的最近活动）共用同一套列与优先级。结果列必须在所有仍显示优先级列的宽度下保留：窄到 768px 的概览上，失败的记录与成功的记录仍要能分辨，而排查恰恰先看失败，故结果取最高优先级（容器 ≥600px 起显示，`sm` 档）；时间与动作不带优先级、永不隐藏。对象（记录所作用的路径）不设独立的列，写在动作格的第二行：按一个动作过滤之后，各行往往只有对象不同，对象一隐藏，相邻的行就无从区分。第二行按单元格可用宽度换行，不套主辨识上限，任何宽度下都在；对象以 `account:` 开头时同样经账户身份单元解析。操作者 `md`（≥900px）起显示。行按顶部对齐，时间、操作者与结果贴住动作行。动作行先写可读名称、后写记录原值；结果格是带图标与文字的状态标签，写可读名称，按结果类别取色调，取法见下文“动作与结果按取值词汇呈现与筛选”；同一动作或结果早先的拼写显示为同一项。容器窄于 `sm`、结果列隐藏时，失败色调的记录在动作格里再写同一个标签，使手机宽度下也能一眼找出失败。这一裁定对两张表同时生效，出自两张表共用的列声明。判定宽度取自表格自身的容器（`container-type: inline-size`），不取自视口。

**各列表页的列优先级与宽度上限**服从 [layout](design-web-layout.md) 的数据表规则。标识符列（会话的 `id`）只显示前 8 个字符、设 `low`，完整值经 `cellFullValue` 给出（悬停标题与复制控件）；账户不再有标识列，账户页以显示名为主辨识列、用户名作次行；主辨识列不设优先级，取主辨识列的宽度上限；状态列设 `high`。逐页：账户页以显示名为主辨识列、用户名为次行，服务账户在主辨识列里带“服务账户”标记，任何宽度都认得出，因此不另设类型列；主辨识列的复制控件只复制用户名；状态 `high`，渲染为带文字的状态标签，已停用与已删除的行连同主辨识列降为次要文字色；所属组织与 MFA `medium`；会话页以设备为主辨识列，来源地址与最近活动作次行，状态与创建时间 `high`，状态渲染为共享状态标签，有效取 `success`、已撤销取中性 `default`，保障等级 `medium`，种类、到期与标识 `low`；代为操作页的记录表以被代为操作的账户为主辨识列，操作者与状态 `medium`，租户与结束时间 `low`，开始时间与操作不设优先级；这两张表里需求点名的列（会话的种类与到期，REQ-platform-admin-074；代为操作记录的租户与结束时间，REQ-platform-admin-027）设 `low`，在支持的笔记本视口下可见（[layout](design-web-layout.md) 的数据表一条），`low` 档放不下时只收紧宽度上限，不移出列表；两张表的时间列（会话的到期，代为操作记录的开始与结束时间）以日期段与时刻段两段渲染，两段各自不折行，中间一个可断的空格，列宽不够时最多折成两行，表头不折行，使它们在 1152px 下限内放得下；平台邀请与成员页以邮箱为主辨识列，状态 `high`，角色 `medium`，邀请人 `high`，有效期与发出时间 `high`，与组织管理面的邀请表同一档；成员表以显示名为主辨识列；成员表的账户列显示成员记录里的用户名（`member.username`），不显示账户标识，也不经账户身份单元；状态 `high`，来源 `medium`，SSO 豁免 `low`；显示名列与账户列都不随宽度隐藏；组织管理面的成员与邀请页按“组织管理面的成员与邀请页”一节的列定义：成员的角色、状态与加入时间，以及邀请的状态、邀请人、有效期至与发出时间都是 `high`，不得降为 `medium` 或 `low`；邀请的角色列是 `medium`；SSO 页以名称为主辨识列，协议与启用 `medium`，版本 `low`，行操作的可见文案取短形式（刷新元数据、重新验证、删除），完整含义与提供方名称由可及名给出；元数据刷新的可见文字取“刷新元数据”，不取单字“刷新”；三个操作与主辨识列仍须在 `sm` 档同屏，行内文字加长后须在浏览器层实测该档不换行、不撑破容器，放不下时调整列宽或操作形态，不退回单字“刷新”；审计表的优先级见上，动作为主辨识列，动作行取主辨识列的宽度上限，可读名称在前、记录原值在后，放不下时先截断原值，完整的两者在悬停标题里；复制控件紧跟动作行，复制的是记录原值；对象行在其下按单元格可用宽度换行；操作者为长文本列，取 160px，完整值经详情页取得。会话页的“当前会话”标记显示在主辨识列（设备）的首行，不放在会随优先级隐藏的标识列里，使撤销自己当前会话的提示在任一档都可见。账户详情面板里的表（会话、因素）与服务账户详情面板里的服务密钥表按面板内容自身的容器宽度适用同一规则。凡表示状态的单元格与状态文字（会话、因素、代为操作记录、组织与服务账户、服务密钥、SSO 与 SMS 的启用、域名验证）都用共享状态标签，色调取进行中 `info`、好的终态 `success`、其余中性 `default`、失败 `error`；状态旁有启停控件的，标签放在控件之前，控件不变。SSO 与 SMS 的启用列写“已启用”“已停用”。

**会话页的设备、来源地址与保障等级。** 设备列首行是设备名，由会话的 `user_agent` 经 ui-kit 的 `summarizeUserAgent` 摘出，与账户页会话列表同一份规则，认不出或为空时写“未知设备”，原串不显示；次行写来源地址与最近活动，格式为“地址 · 最近活动 时间”，与账户页会话列表的条目同一写法：缺地址时只写最近活动，缺最近活动时只写地址，两者都没有时不渲染这一行。设备名与来源地址取自建会话时记下的客户端（[authn-session](../authn/design-authn-session.md) 的 `ClientInfo`）；最近活动取会话记录的最后使用时刻（`SessionInfo` 的 `LastSeenAt`）；三项都只供展示。种类按取值写“浏览器”“令牌”，集合之外的写“其他”。保障等级一列的表头写“验证强度”，取值 2 写“两步验证”，1 写“未经两步验证”，0 写“未声明”，不出现“因子”一类内部说法。

**成员与邀请表按游标分页。** 成员读与邀请读都接受 `limit` 与 `after`，应答带 `next_cursor`，最后一页为空串；页面据此渲染上一页／下一页。游标栈按租户分段，切换租户后的首帧即从空游标开始，刷新保留当前页。翻页控件在两页以上才渲染，写入在途或下一页在途时两个方向都呈不可用（仍可聚焦）；同一租户内翻页或换筛选时上一页留在屏上，切换租户后不沿用、按首次加载处理，但它的 `next_cursor` 仍指向同一页，因此控件要等这次读落定才允许再次前进。组织模式的邀请行自带邀请人的显示名与用户名，邀请人列不依赖成员读，也不随翻页改变。

**账户身份单元**把一处记录的账户标识解析成可读身份，页面展示另一条记录所携带的账户标识处都经它渲染：审计查询页与仪表盘最近活动的操作者列、审计详情页的操作者、代为操作记录页与当前代为操作面板的操作者与被代为操作的账户、平台管理面权限页绑定表及其账户查询结果的账户列。审计记录的操作者（审计查询页、仪表盘最近活动与审计详情页）带不带“服务账户”类型标记，只看记录视图的 `actor_kind`：取 `service` 时带，与账户读是否发出、是否成功、账户是否已删除无关，只持 `audit.read` 的查看者同样看到它（REQ-service-account-036，[audit.admin](../audit/design-audit-admin.md)）；其余各处在解析到的账户是服务账户时带这个标记，其余账户不带。平台管理面的邀请与成员页都不经这个单元：邀请人由邀请视图自带的显示名与用户名渲染，成员身份由成员读渲染。审计的“对象”以 `account:` 开头时，取后半段经同一单元解析成“显示名（用户名）”；`detail.account`、`on_behalf_of` 与代为操作结束/撤销的 `detail.by` 同样解析。其余对象按原值渲染：对象也可能是租户名称、角色名、会话或邀请标识，页面不按形式猜测。审计详情页的来源与明细键按已知取值译出：来源的 `statement`、`event`、`request`、`seam` 各有一条文案，明细键按本包语言资源里的已知键表译出（审计模块与各写入方使用的键）；表外的来源、表外的键与全部明细取值按原值渲染。特性 `authn.admin` 在场时，它经 `GET /api/v1/system/auth/accounts/:id` 读账户的显示名；特性缺席时不发这条读，见“特性在场的接收”。该读受 `authn.account.read` 把守，页面自身的权限（`audit.read`、`authz.role.read` 等）不含它，因此只持页面权限的查看者的解析会被拒；该格此时渲染中性的“账户不可用”并标注身份未解析，不渲染账户标识，也不把它当作已解析（或系统）的账户。读按账户标识缓存：同一账户的多行与重渲染共用一次读。读尚未落定时该格渲染一段宽度固定的文字骨架，并给辅助技术一句“正在读取账户”，不渲染“账户不可用”：那个说法只用于读被拒、回答 404 与特性缺席这几种读不到的情形。绑定表的解绑控件以同一个解析结果命名账户：解析到显示名时用显示名，账户视图携带用户名时并在其后插入用户名；否则用中性文案，不用记录标识。会点名账户的成功文案按同一套四种形式命名：解析到显示名时用显示名，账户视图携带登录标识时并在其后插入首个登录标识；解析不到显示名但携带登录标识时只以该标识点名；两者皆无（解析未完成、被拒、回答 404 或特性缺席）时改用不点名的中性句式，任何路径都不插入记录标识。文案是 `succeed` 时刻的译文快照，所以解析在调用 `succeed` 之前完成，不阻塞确认；成员移除、成员写入、SSO 豁免的切换、账户的各项写入、权限绑定与解绑、代为操作的发起、结束与终止这类点名账户或成员的文案都属此列；邀请的签发与撤销点名的是被邀请人的邮箱，不是账户，不经此单元。组织管理面的身份解析不经这个单元：邀请人取邀请行自带的 `invited_by_name` 与 `invited_by_username`，成员管理区的绑定账户与解绑控件由成员读携带的 `display_name` 与 `username` 解析，只有该读无法解析的账户显示中性的“账户不可用”并标注身份未解析；成员表的姓名列取记录的 `display_name`，第二列直接渲染成员记录里的 `username`，不解析、也不渲染账户标识。角色页的使用情况行不由页面解析账户：显示名与活动状态由服务端经宿主的身份接口给出，页面照渲染。会点名账户的确认对话框插入解析到的显示名，账户视图携带登录标识时并在其后插入首个登录标识；解析不到显示名但携带登录标识时，只以该标识点名；解析未完成、被拒、回答 404 或特性缺席时不插入记录标识，改用不点名的中性句式（账户视图携带登录标识，见 [design-authn-admin](../authn/design-authn-admin.md)；记录标识是操作者无法与名册对应的机器标识）。

### 审计记录的导出

审计查询页在表格之上靠右带一个导出控件，它是列表的次级动作，不在筛选栏里。它把**已应用**的筛选（`since`、`until`、`action`、`outcome` 与 `actor`，即当前列表读正在用的那一份）交给导出的操作，不带游标与页大小：导出的范围是筛选匹配的全部记录，不是当前页。输入框里的草稿与已应用的筛选不同时，控件呈不可用（仍可聚焦）并在旁边提示先应用，使可见的筛选与导出实际送出的始终是同一份状态；一次应用、重置或导出尝试清除上一次尝试留下的导出错误文案，被拒后不残留旧的失败横幅。

导出是契约里的二进制操作。200 的正文声明为 `application/x-ndjson`（[REF-ndjson](../../../references.md)），生成的调用因此带 `responseType: 'blob'`（[api-sdk](design-web-api-sdk.md) 的二进制路径），传输把正文读成 `Blob`。导出是操作束里的一个发起函数（不是查询钩子，挂成钩子会在渲染时发出一次导出），页面在点击时调用它一次。拿到 `Blob` 后页面经一个对象 URL 与带 `download` 的链接把它存成文件，文件名按发起导出的时刻给出（`audit-records-<UTC 时刻>.ndjson`），不读应答头；直接打开导出路由的调用方看到的文件名来自服务端的 `Content-Disposition`（[audit.admin](../audit/design-audit-admin.md)）。

导出发起后在途期间控件标忙、不发第二次；取值词汇读还没有应答时控件同样标忙，使导出送出的动作与结果集合（含旧拼写）与列表读相同。成功即交出文件，并在导出控件旁以一行状态文字（`role="status"`）写出文件名与记录条数，条数取导出文件的非空行数。导出不写审计行，这行文字不是写入反馈，不经反馈作用域；下一次应用、重置或导出尝试清除它，与导出的错误文案同一处理。被拒绝（403）或被依赖故障（503）时控件恢复，页面渲染一条错误文案；这不走各读的占位处理，因为导出是一次点击的动作，不是描述页面主体的读。时间字段里的草稿换算不出时刻（不可解析、不可能的日期，或该时区里不存在的读数）时，导出不发请求：该字段标为无效并给出提示，导出停在这道校验上，与提交筛选的拒绝一致。

**契约再生成是这条控件的来源。** 导出是 `audit.admin` 片段里的一条 operation：宿主的 `gen` 把它并进 `contracts/api.json`，`@speed/api-sdk` 的生成产物随之带出这个调用，本包的操作束引用它。后端改动这条 operation 时，片段、契约与生成产物一起再生成；新鲜度测试比对已提交的契约与二进制的声明。

### 账户查询的筛选

账户页把工具栏的筛选作为读的查询参数，在提交时应用（一次键入不触发请求）：登录标识前缀与它的类型成对送出（模块的索引按两者寻址，前缀缺类型即被拒），显示名前缀、状态与账户类型各自单独送出，未选的筛选不出现在请求里。登录标识前缀至少 3 个字符，与服务端的下限相同：输入框的说明写明这一点，去掉首尾空白后非空且不足 3 个字符时提交不发出请求，字段标为无效并说明原因，焦点移到该字段。工具栏的状态与类型两个选择框就叫“状态”“类型”。工具栏各控件的标签常驻边框上，状态与类型未选时框内写“全部”。已应用的筛选下第一页为空时，空态说没有匹配的账户并给“清除筛选”，清除后回到不带筛选的第一页，焦点回到登录标识输入框；没有任何筛选而无账户时不给这个入口；改状态后留在视野的行让列表非空时，查询按钮之后仍给“清除筛选”。在面板里改了一个账户的状态之后，这一行留在当前页并显示新状态，即使它已不符合当前的状态筛选，直到下一次查询、翻页、清除筛选或刷新。显示名前缀是存储值的字节前缀、大小写敏感，页面的搜索框按用户所写原样送出。列表读按游标分页（应答带出下一页游标），页面只渲染读到的一页。翻页经 ui-kit 的 `TablePager`：`count` 取 -1（游标读不数总数），下一页是否存在由 `hasNext` 给出，本页实有的行数由 `rowsOnPage` 给出，读未落定时不给，页脚这时不写范围。页读进行中被激活的方向带 `aria-busy`、另一方向不可用；写入进行中与到达边界的方向不可用；这些情形都保持可聚焦。`reading` 取列表读的取数状态，后台重读同样计入；读由筛选或刷新动作发起时两个方向都不可用。账户详情与创建表单都在侧边面板内打开，见“账户页的详情与创建面板”。创建表单只建用户账户，没有账户类型选择，要求一个显示名与一个用户名（REQ-platform-admin-013、REQ-account-060）：用户名是登录名，邮箱与手机是除此之外可填写的标识；缺显示名或用户名时“新建”保持不可用（仍可聚焦）并说明原因，提交路径也不发出请求：管理面建户在账户存在之前取得合法用户名，界面上不产出必然被服务端拒绝的请求；用户名的规范化与保留字校验由服务端判定，页面把三种用户名拒绝（占用、保留、格式）渲染在用户名字段上（`aria-invalid`、焦点移到该字段），其余 400 走写入失败的文案。列表里的服务账户行在所属组织列显示它的所属组织，取账户视图的 `tenant`，用户账户行该列为空（REQ-service-account-013）；服务账户经服务账户页建立。

### 账户选择器

会话页的账户、权限页的绑定账户与绑定查询账户、平台邀请与成员页的成员写入账户都是账户实参，这些账户实参共用本包的账户选择器（`src/internal/account-selector.tsx` 的 `AccountSelector`）：一个可键盘操作的组合框，操作者键入显示名或登录标识，选中一行即交出该账户的 id，页面发出的请求带这个 id 而不是键入的文本。选择器以账户列表读（`useAccounts`）按显示名前缀与用户名／邮箱／手机号标识前缀各读一页，标识读只发与键入文本格式相符的种类（短于三字符或格式不符的种类不发），某个种类仍被服务端以请求格式拒绝（HTTP 400）时按该种类不适用处理，按账户 id 合并去重；未键入时不发账户读，故打开页面不会拉取账户表。每页读有上限、按输入检索，账户很多时也不会整表载入。选项与已选项的标签用“显示名（用户名）”，只有一个时写有值的那个，都没有时写中性文案，不拼账户标识。可及名取自选择器旁的标签；搜索失败在弹层里说明，不呈现成“无匹配”。权限页的绑定账户与绑定查询账户、平台邀请与成员页的成员写入账户都在筛选行里，调用方让这几处的标签常驻边框上，与同一行的其他控件一致；其余用处与同一表单的其他文本框一样，标签静置在空框内。权限页绑定栏的角色仍是自由文本的文本框：它命名的是一条要绑定的角色，不是账户，不由这个选择器承担。调用方可以给选择器一个组织名（`memberOf`），每一读都带 `member_of`，候选只剩该组织的有效成员（[design-authn-admin](../authn/design-authn-admin.md) 的账户列表）；代为操作页的目标候选这样收窄，未选组织时选择器禁用，不发出账户读。

### 授权表与权限目录同一套写法

平台权限页与组织角色页的授权表都以服务端给出的可读名称为主文本、权限码为次要等宽小字，与同一页的权限目录同一套写法：同一页的两块内容因此可以直接对照，两个命名空间各自声明同名资源时也不会被读成同一行。授权行的权限码是服务端按 `(resource, action)` 对反查出来的，与撤销请求用的是同一个码；目录没有命名该对时，行退化为一对 `resource/action` 的拼写，且撤销控件呈不可用（仍可聚焦），因为撤销路由只按码命名权限，页面在行内说明原因。

**权限目录与授予选择器显示服务端给出的名称与元数据。** 目录读的每一行带 `permission`、`description`、`group`、`dangerous` 与 `grantable`。`description` 是服务端按请求语言把说明键渲染成的文本，不从宿主资源里另做解析；目录读的查询键带着当前界面语言，语言切换后目录重取。页面以可读名称为主、权限码为次；可读名称为空时以权限码为主。分组取服务端给出的 `group`，落在授权、成员、身份、设置、组织资料与“其它”之间；高危权限带可见文本徽标；`grantable=false` 的项仍列出并标出“你无权授予”，授予选择器只列 `grantable=true` 的项。说明不改变授权表的一致口径：两块内容都以同一份目录的名字与码呈现。

### 破坏性动作的确认

会移除或作废既有数据的写入在发出前经 ui-kit 的确认对话框确认：控件的点击只打开对话框，写入在确认点击时发出，未确认即不发出请求。对话框的色调按 ui-kit 设计的“保护等级”定：收回权限、访问或数据的动作用 `variant="danger"`，授予、发起或接受所有权转移、关闭策略，以及恢复成员、重发邀请与给服务账户绑定角色这类不收回任何人的访问或数据的动作用默认变体；确认按钮写动作本身（“撤销会话”“解绑角色”“恢复成员”“撤销密钥”），不写“确认”；确认的**轻重**随动作是否可逆而分，一律只确认一次（见 ui-kit 设计的“保护等级”）：一个连同其从属记录一并销毁、界面上无从恢复的删除（删除账户、删除服务账户、删除角色、移除成员）在对话框里另带一个必须勾选的“我了解上述后果，这项操作不能撤销”，勾选之前确认按钮不可用，确认按钮写动作本身（“删除账户”“删除服务账户”“删除角色”“移除成员”）。移除成员属于这一档：它清除该成员在本租户的全部角色绑定，重新加入不会带回旧角色。其余的可恢复的移除与作废（移除短信模板、撤销会话、撤销账户全部会话、撤销服务密钥、移除登录标识、重置 MFA、撤销邀请、重发邀请、移除 SSO 域名、删除 SSO 提供方、解绑角色）用单次确认点击：可恢复或可由重新签发补回的动作不该比不可逆的更重。停用账户与停用服务账户也经单次确认，确认文案写明后果：停用账户时它的全部会话立即结束，重新启用之前不能登录；停用服务账户时使用它的工具立即失去访问，它的服务密钥不能再换取访问令牌或直接调用接口，此前换得的访问令牌同样失效，在账户页停用的服务账户只能在所属组织的服务账户页重新启用。启用账户与启用服务账户不经确认；恢复成员经单次确认，用默认变体。解绑角色属于这一档：角色绑定可以再次授予，故解绑可恢复；确认文案写明角色权限立即失效、不能解绑当前账户自己的 tenant-admin 绑定，以及会移除本组织最后一名 tenant-admin 的解绑由服务端拒绝。重发邀请的单次确认要说明它立即作废旧链接、有效期不变与邀请的到期时刻。移除登录标识在账户详情的登录标识一节逐项发起：每项按该标识在视图里的 `id` 发起移除，确认文案与成功文案按标识的值点名，失败按错误码的文案说明、不点名标识值；用户名一项不提供移除，绕过界面按用户名标识的 `id` 发起移除仍会被服务端以 409 `authn.username_immutable` 拒绝。撤销会话与撤销账户全部会话的目标含调用方自己的当前会话时（会话行带 `current` 标记，或所选账户的列表里有 `current` 为真的行），该行显示“当前会话”标记，确认文案说明撤销之后调用方自己也退出登录；标记取自会话读返回的 `current`，不取自前端对会话标识的比对，因为会话快照不携带会话标识。撤销落定之后调用方的下一次读被拒，由会话结束的既有处理接管，页面不另做处理。不改变既有数据的写入直接发出，不经确认；这些是名册登记与资料写、设置写值、普通权限的授予与撤销、绑定、模板登记与提交审核、开关与代为操作终止。授予目录标为高危的权限是这一条的例外：它在发出前经一次确认，对话框用默认色调（授予不收回任何权限），正文以目录的可读名点名该权限并括注权限码，说明持有该角色的成员都将能做这件事、它扩大持有者对其他账户或本租户策略的权力，确认按钮写“授予权限”；目录没有可读名时只写权限码；撤销高危权限仍是直接发出。给服务账户绑定一个授权里含目录标为高危权限的角色同样是例外：绑定在发出前经一次确认，对话框用默认变体，以目录的可读名逐项列出这些权限并括注权限码（没有可读名时只写权限码），写明使用该服务账户的工具将能做这些事，确认按钮写“绑定角色”；是否含高危权限按所选角色的授权与权限目录判定，不按角色名；授权或目录还没读到时绑定不可用，读取失败时不可用并可重试。给成员绑定角色仍直接发出。设置项的恢复默认撤去该层的覆盖行，让该项回到声明默认值，随时可以重新写入，不是作废数据：它经单次确认，对话框用普通色调（`ConfirmDialog` 的默认 `variant`），正文写明恢复后的默认值（没有声明默认值或是敏感项时不写取值），确认键写“恢复默认”，成功文案同样点名键与默认值。

### 内建角色只读

服务端在角色行上持有内建标记（`builtin`），并对内建角色的改写、删除与授权写入答 409（`authz.ErrBuiltinRole`）：其权限集固定（REQ-platform-config-025），删除还会连同其授权与绑定一并撤销；读不受限。平台权限页与组织角色页都据角色列表里的该标记，去掉内建行的描述改写、删除与“管理授权”写控件，改留一个只读的“查看授权”入口，旁边是一句可读说明（`permissions.roles.builtinLocked`）：平台权限页是一个按钮（`permissions.roles.viewGrants`，可及名为 `permissions.roles.viewGrantsAria`），组织角色页是行菜单里唯一的一项（`permissions.roles.viewGrants`）。选中内建角色后，授权区照常列出它持有的权限，但授予表单与撤销列都不渲染，另以一句只读说明（`permissions.grants.builtinReadOnly`）表明原因。组织角色页另把宿主 `protectedRoles` 里的角色与 `can_manage=false` 的行按同一方式处理，各自的说明见“组织管理面的角色与权限页”。写控件换掉而不是禁用，是因为禁用的按钮不可聚焦、不进 Tab 顺序，依赖焦点或悬停的 tooltip 与 `aria-describedby` 对只用键盘的使用者不可达（它仍留在无障碍树里，读屏的浏览模式仍会读到它）；换成正文文字后，原因进入每个人的阅读顺序，也不向任何人呈现一个必然失败的控件。非内建角色不受影响。内建标记不由管理后台设置：角色表单只写角色名与自由文本描述，标记由宿主的种入步骤置上。

### 与租户侧的分工

租户这个概念在三处是三类动作：**切换当前租户**（改变宿主路由解析出的租户）在租户侧，归 [tenancy-ui](design-web-tenancy-ui.md)；**管理租户名册**（开租户、发起所有者转移请求、删除与停用）是平台管理面的动作；**管理当前租户自身**（邀请与成员、SSO、服务账户、设置、角色权限、组织资料）是组织管理面的动作。平台管理面的按租户寻址页面持的租户选择器既不是当前租户、也不是名册管理：它是平台请求的一个实参。组织管理面的租户是宿主给出的当前租户，不是页面选择器。三者不共用控件、不共用查询键。

### 账户页的详情与创建面板

账户页的账户详情与账户创建各由一个侧边面板承载；容器取舍的判据见 [layout](design-web-layout.md)，决策见 [ADR-web-side-panel](../../../adr/adr-web-side-panel.md)。账户详情没有独立路由，管理后台里也没有页面链向它。

**打开。** 列表行的“管理”按钮打开该行的详情面板，按钮带 `aria-haspopup="dialog"`，只负责打开：面板是模态的，打开期间行不可点击，关闭走面板自己的出口。页头操作里，刷新动作之后是“新建账户”按钮，它打开创建面板。两个面板都取 `wide` 档。创建表单不常驻页面；面板打开与关闭期间，列表的数据、已应用的筛选与滚动位置保持不变。

**详情面板的内容。** 标题是账户身份的 `h2`：显示名与用户名都在时写“显示名（用户名）”，只有一个时写有值的那个，都没有时写中性文案；标题不含账户 id。内容最上面是只读的摘要（显示名、用户名、状态、类型，服务账户另有所属组织），其下按任务分成五节：状态与安全（状态、MFA 要求、临时口令、重置 MFA）、资料（显示名、属性与受保护标记，共用一个保存）、登录标识（逐项列出种类、值、是否已证明与是否用于登录，除用户名外每项带移除，其下是新增）、已登记的因素（种类、名称与状态，名称为空时写种类的可读名）与会话（建立时间、种类、最近使用与状态，其下是撤销全部会话）；面板最后是删除账户。节标题是 `h3`，字重取主题的 `fontWeightBold`，比正文重（与服务账户页一致），节与节之间以分隔线隔开；按钮外形与服务账户详情面板相同：提交一次写入的键是实心，状态与安全一节的状态、MFA 要求与临时口令各是一次写入，各带一个，资料与新增标识各一个；“添加属性”与“以 JSON 编辑”是文字；重置 MFA、撤销会话、撤销全部会话、移除标识与删除账户是红色描边；各读仍各自挂在 `AdminAsyncSection` 之后，保持各自的加载、空与可重试的错误占位。宿主没有给 `attributeFields` 时，属性逐项以“属性名加值”的字段编辑，可以添加与移除，原始 JSON 收在“以 JSON 编辑”的展开入口里，两种编辑互相同步，JSON 不合法时不能收起也不能保存；给了时照旧只渲染声明的字段。状态保存的结果写出新状态，停用时写明该账户的全部登录已结束。所选账户就是调用者自己时，不渲染状态控件与删除账户，改写一句不能在这里停用或删除自己的账户；服务端另以 409 拒绝（见“错误与失败语义”）。服务账户的详情在只读字段里另显示所属组织，取账户视图的 `tenant`（REQ-service-account-013）；状态控件对服务账户只提供停用（REQ-service-account-045）；账户详情没有服务密钥一节，服务密钥归服务账户页。服务账户的详情不渲染登录标识与已登记的因素两节，也不发因素读，口令重置、MFA 要求与重置 MFA 的控件同样不渲染；资料、会话、停用与删除照常渲染。

**所选账户的存续。** 关闭面板时页面不立刻清掉所选账户，而在面板的 `onExited` 里清；退出过渡期间面板渲染的仍是该账户的详情。面板内的各反馈作用域在面板关闭时 `reset`，下一次打开（无论哪个账户）不带上一次的反馈。

**反馈随发起处。** 面板打开期间，背后的页面对辅助技术不可见，背后区域的内容读不到。因此：

- 面板内发起的写入各按节划分作用域，区域在面板内，位置贴近发起它的控件所在的节。
- 删除账户在面板最后发起，结果属于账户列表的作用域：成功后面板关闭，成功文案在面板 `onExited` 之后落在列表之下，焦点移到下一行的“管理”，没有下一行时移到上一行，都没有时移到列表区域；失败落在面板内删除一节的结果区。列表行只有“管理”。

**面板内的写入进行中，面板 `busy`。** 详情面板内任一作用域 `pending`（含经 `ConfirmDialog` 确认的写入与经加强认证门控重放的写入，以及不经确认的写入，如口令重置）时，面板 `busy`，关闭请求不上报；写入落定后恢复可关。面板内写入的结果因此总落在仍然挂载的区域里。

**确认与加强认证叠在面板之上。** 面板内触发的破坏性确认（`ConfirmDialog`）与加强认证（`StepUpChallenge`）以对话框叠在面板之上，层级见 [layout](design-web-layout.md)；它们关闭后焦点回到面板内触发它们的控件。确认的轻重规则不变，见“破坏性动作的确认”。

**创建面板。**

- 表单是一个 `FormLayout`，`columns={2}`、`maxWidth={false}`：`wide` 档内保持两列，视口低于 `sm` 时面板占满视口、表单收为一列。宿主没有给 `attributeFields` 时，多行的“属性（JSON）”字段单独占满一排，不与单行字段同排。提交按钮在 `FormLayout` 的动作行，随内容区滚动。
- 每次打开面板，表单都是初始值。
- 创建写入横跨面板的作用域与账户列表的作用域，服务账户页的创建面板也是这种写法，因为面板内容随关闭卸载：失败属于创建面板的作用域，区域在表单之下、面板内，字段内容保留以便更正；成功属于账户列表的作用域，区域在列表之下，在面板的 `onExited` 之后才写入：背后的页面在面板关闭后才对辅助技术可见，成功文案若在面板打开期间写入就读不到。
- 提交进行中面板 `busy`，关闭请求不上报。
- 未保存守卫：表单有改动且不在提交中时，关闭请求不直接关闭，而是经 `ConfirmDialog`（危险变体）确认丢弃：确认按钮写“放弃”，取消按钮写“继续编辑”，打开时焦点落在“继续编辑”上；确认则关闭并丢弃改动，取消则面板保持。

**其它页面的内联写入区不在此列。** 一个页面的写入区是否改由侧边面板承载，按 [layout](design-web-layout.md) 的判据逐页判定；租户详情与审计详情是带地址的整页，保持原样。

### 服务账户页

`ServiceAccountsPage` 管理服务账户与它的服务密钥，平台管理面与组织管理面共用同一个组件（REQ-service-account-002、REQ-service-account-010，[ADR-authn-service-account-tenant](../../../adr/adr-authn-service-account-tenant.md)）。两种模式只在归属的来源与读写路径上不同，页面的构成、写入反馈与加强认证门控相同。

| | 平台模式 | 租户模式 |
|---|---|---|
| 挂载 | 声明 `service-accounts` 的视图直接挂载 | 包装页 `OrganizationServiceAccountsPage` 把当前租户按租户模式交给它 |
| 归属 | 恒为 `system` 组织；不渲染租户选择器；调用方持有平台的名册读权限时读 `system` 的名册记录取显示名，用于页头说明、创建面板与详情的所属组织 | 宿主给出的当前租户 |
| 读写路径 | `/api/v1/system/auth/service-accounts` | `/api/v1/tenants/{tenant}/service-accounts` |
| 权限码（数据） | `authn.account.read` | `authn.tenant.client.manage` |
| 角色绑定 | 平台侧的绑定读写（平台权限页所用的同一批） | 租户侧的绑定读写（成员管理面板所用的同一批） |
| 查询键 | 不带租户段 | 以当前租户为最外层段 |

**列表。** 页型是列表页：页头以 `AdminPageHeader` 开篇，页头操作有“新建服务账户”，数据表列为显示名（主辨识列，不设优先级）、标识（只显示前 8 个字符，完整值经 `cellFullValue` 给出悬停标题与复制控件；设 `medium`，是“标识符列设 `low`”的例外，因为工具要用的正是它）、状态（`high`）与建立时间，经 `TablePager` 游标分页（`count` 取 -1，规则同账户页的列表）。没有服务账户时，空态用一句话说明服务账户的用途，并给出“新建服务账户”，与页头按钮打开同一个创建面板；空态里的这个入口取次档（文字），页头按钮是实心，页面上只有一个主操作。空态说明的写法是：租户模式说它给脚本、CI 这类工具调用本组织的接口，平台模式说它给运维脚本这类工具调用平台管理接口。平台模式的页头另有一句说明：这些服务账户属于平台组织（写 `system` 的显示名，取法同详情里的所属组织），可以绑定平台角色、取得平台权限，业务组织的服务账户不在这里列出；租户模式不设这句，当前组织已写在面包屑第一段。列表写入的结果区在页头之下、表格之上。列表只列归属租户的服务账户：平台模式只列 `system` 组织的，业务组织的服务账户由平台管理面的账户页按类型筛选查看。平台模式的页头带刷新动作，位置与范围照“页的刷新动作”；租户模式不设。“新建服务账户”只收显示名，去掉首尾空白后为空时提交呈不可用（仍可聚焦）并说明原因；它打开 `medium` 档的创建面板，面板里说明建立之后可以绑定角色、签发服务密钥，平台模式另写明它将属于平台组织，未保存守卫同账户创建面板。创建成功后创建面板关闭，在它的 `onExited` 之后打开新账户的详情面板，成功文案写在详情面板顶部的结果区，不写进列表；之后关闭详情时焦点回到这一行的“管理”。

**详情面板。** 行的“管理”打开侧边面板，面板的打开、所选账户的存续、反馈随发起处与 `busy` 的规则同账户详情面板（见“账户页的详情与创建面板”）。标题是服务账户的显示名，不含标识。面板按节划分作用域，各节如下。节标题是 `h3`，加粗，字号比面板标题小，节与节之间以分隔线隔开；按钮只有三种外形：实心（每节至多一个主操作）、文字（普通操作）与描边（复制控件，以及红色描边的危险操作：停用、解绑、撤销、删除）。

- **只读字段。** 标识、所属组织与建立时间，三行都用 `DefinitionRow` 呈现，标签是 `dt`、值是 `dd`。标识用等宽字体并带复制控件：工具以它作客户端标识换取访问令牌（[authn-serviceaccount](../authn/design-authn-serviceaccount.md#两种用法)）。所属组织在两种模式下都显示，写组织的显示名：租户模式在调用方持有 `tenant.profile.read` 时读组织资料，平台模式在调用方持有名册读权限时读 `system` 的名册记录；读在途、失败、无权或显示名为空时写名称。
- **显示名。** 可改，保存只改显示名。
- **状态。** 启用与停用的切换。停用是危险样式，旁边写明停用后它的服务密钥立即不能再用来换取访问令牌或直接调用接口；结果句写出新状态。
- **角色。** 列出服务账户持有的角色，可绑定与解绑。控件的三档权限规则、角色下拉与解绑确认同成员管理面板的角色部分；三档所看的权限码，租户模式是 `authz.tenant.role.read` 与 `authz.tenant.role.manage`，平台模式是 `authz.role.read` 与 `authz.role.manage`。绑定与解绑的判定由服务端按该作用域对用户账户的同一套规则做出。租户模式的规则含子集规则，绑定前的防提权预检同成员管理面板的角色部分，比较当前租户的权限集（REQ-service-account-024、REQ-service-account-025）；平台模式按平台绑定路由的规则判定，那里没有子集规则，页面也不做这条预检，服务密钥能做什么仍由签发时的防提权判定约束（REQ-service-account-026）。角色下拉的每一项以角色名为首行，次行是角色的说明与权限数，内建角色另带标记；选中的角色没有任何权限时，下拉之下提示绑定后工具什么也做不了，绑定仍可进行。
- **服务密钥。** 表列为标签、签发者与状态（REQ-service-account-028）。标签是主辨识列，不设优先级；标签之下逐行写建立时间、到期时间与最近使用时间，每行以名称起头（“到期时间：永不到期”），三项因此在详情面板的任何宽度都可见：面板最宽 52rem，内容区到不了 `low` 列显示所需的 1152px。签发者设 `high`，面板内容区窄于 `sm`（窄屏下面板占满视口）时先让出；状态与操作不设优先级。签发者列渲染 `issued_by_name`，视图带 `issued_by_username` 时其后插入用户名，`issued_by_name` 缺席时渲染空值占位，不渲染账户标识；`expires_at` 为 `null` 读作“永不到期”，`last_used_at` 为 `null` 读作“从未使用”，不把空值渲染成时刻；状态渲染服务端判定的 `status`（`active`、`expired`、`revoked`），不用浏览器时钟推算到期。本节依次是签发表单、签发的结果区、一次性密钥面板、表格与撤销的结果区；没有密钥时表格的位置只写一行“还没有服务密钥”。已撤销与已过期的行，除状态格外都降为次要文字色。签发表单收标签与可选的到期时间；到期时间是本地日期时间读数，按显示时区经 `wallClockToInstant` 换算成时刻送出，换算不出时刻时不发请求，规则同审计筛选的时间字段。页面不读密钥最长有效期的设置，不预判到期时间是否合规，由服务端拒绝。撤销经单次确认，确认按钮写“撤销密钥”，确认文案说明该密钥与它此前换得的访问令牌立即失效；已撤销的行不渲染撤销控件。
- **删除。** 经一次确认，对话框带一个必须勾选的“我了解上述后果，这项操作不能撤销”，确认文案说明一并移除服务账户的服务密钥与角色绑定，且不可撤销（REQ-service-account-008）。删除落地后面板关闭，成功文案作为页面级作用域的写入，在面板 `onExited` 之后落在页头之下的列表结果区。

**加强认证。** 签发密钥、撤销密钥、停用与删除经加强认证门控：写被答 401 要求加强认证时打开加强认证对话框，挑战成功后重放该写恰好一次（REQ-service-account-029）。启用与停用共用一条状态写入，同经门控；改显示名不经门控。

**新签发的服务密钥值由页面自持。** 签发成功的应答带一次性的密钥值，用 [ui-kit](design-web-ui-kit.md) 的 `OneTimeValuePanel` 展示，面板的状态由 `ServiceAccountsPage` 持有，不在 `useWriteFeedback` 的槽里，也不放在随关闭卸载的面板内容里；它紧跟在签发表单与签发的结果区之下、表格之前，首行（`OneTimeValuePanel` 的 `title`）写明这把密钥只显示这一次（REQ-service-account-014）。面板保留到操作者显式关闭或离开页面，再次签发时新值替换旧值。详情面板内展示着未关闭的密钥值时，关闭请求（按钮、Escape、遮罩点击）与密钥面板自己的“关闭”都先经同一个 `ConfirmDialog`（默认变体）确认：确认框写明关闭后无法再次查看这把密钥，而密钥本身仍然有效；确认则丢弃密钥值，由关闭详情发起的那一次同时关闭面板；取消则一切保持，密钥值仍在（REQ-service-account-015）。确认框的取消按钮写“继续查看”，打开时焦点落在它上面；确认框用默认变体，因为密钥本身仍然有效，关闭不收回任何访问。

**写入失败的呈现。** 服务密钥与服务账户写入被拒的问题码，其呈现见“写入的反馈与读的刷新”的写入失败文案与“错误与失败语义”。

### 加强认证对话框

特权写被答 401 要求加强认证（会话仍成立、强度不足）时，页面打开加强认证对话框并记住被拒的写（[auth-core](design-web-auth-core.md) 的 `useStepUpGate`；管理后台显式传入 `session.isStepUpShortfall` 作为判别，故“会话已结束的 401”不被当成加强认证要求），挑战成功后重放该写恰好一次，取消不重放。对话框在发起流程之前读一次本人已登记的因素（`GET /api/v1/auth/factors`），按读的结果分阶段：

- **读未落定**：渲染起手中的占位，不发起流程。
- **读已落定且没有启用的因素**（读回的行里没有处于启用状态的）：管理后台里被加强认证门控的写，其要求是多因素，与账户有没有因素无关（例如账户的停用与删除、因素的管理、服务账户页的签发密钥、撤销密钥、停用与删除、代为操作的发起）；没有因素的账户既不能经加强认证提升会话强度，重新登录与重新证明第一因素也只能得到单因素会话，都满足不了这个要求，对话框因此不区分会话是否新鲜，提示先在账户设置里添加验证方式，不发起流程。账户自助写则按账户有没有因素选要求，没有因素时要的是新鲜的第一因素，见 [account-ui](design-web-account-ui.md)。`accountHref` 给出时附一个前往账户设置的链接，缺省不渲染链接，只留文案。
- **有启用的因素，或读失败**：发起流程。读失败不判定为没有因素，由流程自己的拒绝决定。起手被 401 `authn.insufficient_user_authentication` 拒绝（有因素，但没有口令可再次证明，或部署不收口令方法或账户的因素种类）时，对话框判定本部署无法完成升级，给出重新登录的出口，不渲染步骤。说明按本人资料（`GET /api/v1/auth/me`，只在这时读）的 `password_set` 只陈述适用的一种成因：为假时说这个账户没有密码可在这里再次验证，其余情形说本站目前无法在这里再次验证身份。管理后台不写续做记录，因此这条说明只陈述成因与重新登录，不承诺重新登录后回到原处并重做被拒的写；续做承诺只在 account-ui 的出口（[account-ui](design-web-account-ui.md)）。

被拒的码是 401 `authn.sso_required` 时，本地因素满足不了它：对话框不读因素、不起流程，点名企业单点登录并只给重新登录出口（以 `session.logout({ signInAgain: true })` 结束会话，宿主会话门直接收敛到登录页，不经会话结束屏）。门控仍记住那次被拒的写，取消不重放它。本包的每个重新登录出口都这样结束会话：对话框在无法完成升级时给的出口，以及邀请与成员、SSO、组织安全页在企业单点登录要求下给的出口（[auth-core](design-web-auth-core.md)、[starters](../design-starters.md)）。

**就绪的确认步自动提交。** 流程落到就绪状态、下一步是 `complete` 时，这一步没有输入：`useStepUp` 自动以 `{step: 'complete'}` 提交它（同一 `seq` 只一次），对话框在此期间显示起手文案（`stepUp.starting`）；自动提交被拒时退回该步自带的确认按钮并渲染拒绝码，由用户手动重试。

**步骤表单的字段与操作。** 步骤里的字段按名称取本包自己的文案：`identifier` 读作“邮箱或用户名”，`password` 读作“密码”，`phone` 读作“手机号”，`code` 读作“6 位验证码”；名称不在这张表里的字段照原名渲染，不猜译文。口令字段的 `autocomplete` 是 `current-password`，其余带 `secret` 的字段仍是 `one-time-code`。步骤要求 `identifier` 时，对话框用会话快照里本人的用户名标识预填，并设为只读（只读而不是禁用，值仍可读、可聚焦、在 Tab 顺序里），字段下附“这是你当前登录的账户。”；本人没有用户名标识，或会话处于代为操作中时，该字段不预填，保持可编辑。步骤显示时，取消与验证（或该步自己的主要动作）排在同一个操作行里，主要动作在最右，对话框底部不再另设取消；没有步骤可显示的状态（起手中、自动提交中、无法升级、起手失败）仍由对话框底部的操作行给出取消。这与 account-ui 的加强认证对话框一致，字段标签的词汇各包自有。

**前往账户设置的目的地由宿主给出。** 对话框不持有任何宿主路径：`AdminShell` 的 `accountHref` 经包内上下文交给对话框，形态同 `invitationLink`；链接经壳的页内导航接口就地路由，壳未给回调时是普通链接。

**本人因素的读不经操作束。** 操作束收的是管理面的读写；本人账户的因素读是运营者对自己会话的调用，与代为操作页的自身会话区同类：对话框直接调用生成的 `useAuthnMfaFactors`，跑在宿主的查询客户端上，不进操作束，宿主因此无法经操作束替换它。

**会发送验证码的答复先取其证明。** 部署要求人机验证时，选中短信第二因素或按短信方式复证第一因素（提交手机号）的答复会发送验证码；这条答复在证明到手之前被扣住（`StepUpState.pending`），对话框在这期间于步骤上方渲染 ui-kit 的 `HumanVerification` 块，该步自己的动作保持挂载，发起答复的控件标忙、其余呈不可用，证明到手后答复自行带 `human_proof` 发出。门槛、当前步骤所属的面与证明由 `useStepUp` 经 `StepUpState.human` 与 `StepUpState.humanScope` 提供，短信发送取手机号面，证明出示后消耗，答复不发验证码时不取证明。

**加强认证对话框的失败情形。** 回答的错误码按本包白名单解析，白名单含加强认证回答路径会收到的认证码（`authn.login_failed`、`authn.flow_invalid`、`authn.throttled`、`authn.unavailable`、`authn.human_verification_required`）与限流层答 429 时的问题码 `ratelimit.throttled`，验证码输错渲染该码的文本而不是通用兜底。429 带 `Retry-After` 时，失败横幅（`role="alert"`）只渲染该码无秒数的静态句，播报一次；剩余秒数渲染在横幅之外的一条非 live 行（`aria-live="off"`），随 `retryAfterSeconds` 每秒更新，读屏不会整句重念。对话框在该时长内让这一步的提交呈不可用（仍可聚焦）（取消仍可用），倒计时到点后恢复可提交，非 live 行随之消失，横幅仍是该码的静态句。起手失败（既不是 401 加强认证强度不足，也不是会话仍成立时的 400）与回答被 `authn.flow_invalid` 拒绝（流程已过期、已被消费、已无可答复）同样处理：对话框不渲染描述正文（`stepUp.description`）与步骤表单，渲染该码的失败横幅、重新起手的动作与取消；重新起手是对话框本地的，由它重新驱动 `useStepUp`，不改 auth-core。通行密钥仪式的失败与服务端的失败横幅互斥，同一时刻只渲染一条（[ui-kit](design-web-ui-kit.md) 的“写入的反馈”）。加强认证对话框自带区域，失败横幅在模态之内。

**通行密钥仪式步的等待、取消与重试。** 断言仪式步到达即进入等待态，没有第二次点击：选择通行密钥因素的那次点击就是全部交互，界面直接显示等待文案与一个取消控件。登记仪式步（选项带 `user`）仍需一次点击开始，因为创建仪式在部分浏览器要求用户激活。到达按步号与挑战共同辨认：服务端在下一步重发同一挑战时仪式重新开始，普通重渲染不重开。仪式可能在浏览器上停留很久（没有可用认证器时一直等到用户放弃），等待通知因此挂成空的 `role="status"` 区域（`stepUp.passkeyWaiting`）、下一提交再填文本，焦点移到取消控件（`stepUp.passkeyCancel`，等待态取代了继续/入口控件）。取消不等仪式落定，立即渲染取消文案（`stepUp.passkeyCancelled`）并给出重试（`stepUp.passkeyRetry`），只尽力经 `AbortController` 让浏览器放弃仪式（凭据 API 不保证响应中止）；被放弃仪式的迟到应答按尝试序号丢弃，步在仪式途中卸载时同样放弃仪式。浏览器不支持 WebAuthn、用户放弃提示、设备已登记本账户的通行密钥与其余失败各渲染自己的文案：浏览器不支持 WebAuthn 取 `stepUp.passkeyUnsupported`，用户放弃提示取 `stepUp.passkeyCancelled`，设备已登记取 `stepUp.passkeyAlreadyRegistered`，其余失败按仪式取 `stepUp.passkeyFailedRegister` 或 `stepUp.passkeyFailedSignIn`，登记失败不视为登录失败。这一步与 auth-ui、account-ui 的两个副本保持同步：三处行为一致，一次改动同时落到三处。

**TOTP 登记步的二维码与手动密钥。** `webauthn` 步的选项带 `otpauth_uri` 时是认证器应用的登记步：`@speed/auth-core/otpauth` 解析该 URI，ui-kit 的 `TotpEnrollmentPanel` 渲染可扫描的二维码、可展开的 base32 密钥（配复制控件与算法、位数、周期说明）以及六位验证码字段；URI 本身不作文本展示，步骤的 JSON 也不作整块展示。URI 缺席或不解析时不出示二维码、手动入口与“扫描二维码”的引导，只保留验证码字段。验证码不在输入时提交，由确认控件触发，被拒时保留已输入内容。这一步与 auth-ui、account-ui 的两个副本保持同步：三处行为一致，一次改动同时落到三处。

### 写入的反馈与读的刷新

本包每个有写入的页面按 [ui-kit](design-web-ui-kit.md) 的“写入的反馈”组织反馈（[ADR-web-write-feedback](../../../adr/adr-web-write-feedback.md)）。应用于管理后台页面的条款如下。

**作用域按控件组划分，页面不聚合。** 控件组的判据见 ui-kit。权限页的角色、授权、绑定、账户绑定查询各是一组，账户绑定查询表的解绑动作用它自己的作用域，区域在查询表之下，不用绑定组的作用域；其余页面同样按带标题的节划分。页面不聚合多个 mutation 的错误，也不各持错误选取函数。表格行内的动作按行是否带自己的草稿输入区分：单击型的行动作（撤销、移除）共用该表的作用域，区域在表之下，成功文案点名被操作的行；带各自草稿输入的行每行一个作用域，区域在该行内；租户名册例外：启停、转移与删除的结果都落在表格之上的页面级区域并点名组织，出错的那一行只带失败标记与一句指向上方的说明，行高因此不随反馈变化。写入自身的效果会卸载它所在节的控件时（代为操作的发起使发起表单卸载），区域放在写入之后仍存活的最近祖先里：代为操作的发起与结束的区域在“当前代为操作”状态节内，不在发起表单内。面板打开期间的落点见“账户页的详情与创建面板”。

**上下文变化时作用域 `reset`，写入在途时改变上下文的控件不可操作。** 一个作用域在它的写入所带的某个请求实参改变时 `reset`。租户是按租户寻址的页面上每次写入的实参，租户改变时该页全部作用域 `reset`，租户选择器在该页任一作用域 `pending` 时禁用。其余选择器按各自牵动的作用域：SSO 页的创建与编辑表单随编辑目标所选的提供方，域名节的认领、验证与移除随域名节所选的提供方，它们互不牵动；权限页的授权作用域随所选角色，绑定作用域随绑定账户，账户绑定查询的作用域随查询账户（应用另一个账户即 `reset`）；设置页的命名空间选择牵动设置表的作用域。这些选择器在它们牵动的作用域 `pending` 时禁用。页的刷新动作同样是上下文变化，见“页的刷新动作”。

**成功确认覆盖本包每个由操作者发起、落定且无一失败的动作**，包括只带表单清空或列表重读这类隐含变化的动作，例如账户创建与服务密钥创建、代为操作的发起、结束与终止、邀请的撤销、成员的移除与写入、SSO 豁免的切换、SSO 提供方与域名的各写入、短信模板的各写入、租户详情的重命名与启停。这个列表是示例；判据是动作整体成功。代为操作的发起同样落成功文案；宿主给了 `onImpersonationChange` 时页面随即被带离，持续的提示由租户框架里的代为操作横幅承担。

**写入成功后失效它改变的每一个屏上可见的读。** 判据：这次写入成功后，屏上哪个读的结果不再成立，哪个读就失效重读，包括不在发起写入的那一节里的读。示例：移除角色连带撤销它的授权与绑定，故失效角色读、绑定列表读、该角色的授权读，以及该租户下任一账户的绑定查询（移除角色不知道页面正在查哪个账户，故按租户整体失效）；移除账户的登录标识改变按登录标识前缀与类别检索时账户列表的命中集合，且账户行与账户视图本身都携带登录标识，故同时失效账户列表与该账户自身的读（行与详情面板都读它），与添加登录标识对称；停用账户同步清理它的会话（[design-authn-admin](../authn/design-authn-admin.md)），故同时失效该账户的会话读。这个列表是示例；判据是这次写入成功后屏上结果不再成立的读。

**一次性值的展示面板与区域并列，不属于槽。** 邀请的接受链接、SSO 域名认领令牌、新建的服务密钥是只交出一次的值；服务密钥的展示归服务账户页（见“服务账户页”）。呈现用 [ui-kit](design-web-ui-kit.md) 的 `OneTimeValuePanel`（带复制控件与显式关闭按钮；SSO 认领令牌另带记录名与完整记录值，各带自己的复制控件）；面板的状态由页面组件持有，不在 `useWriteFeedback` 的槽里，也不在随关闭卸载的面板内容里；它渲染在同一控件组之下、区域之侧，是单个 `role="status"` 的 live region，关闭按钮的可及名含所属的对象：邀请含租户与受邀人，SSO 认领令牌含租户、提供方与域名，服务密钥含服务账户。面板保留到操作者显式关闭或离开页面，不被 `reset`、下一次失败或上下文变化清掉；同一控件组再次发放时新值替换旧值，同一提供方与域名再次认领换发新令牌、旧令牌作废。

**批量保存是一次尝试。** 设置页的保存以一次 `run` 结算：逐项以 `mutateAsync` 发出并以 `Promise.allSettled` 等待，保存控件在整批落定之前保持忙态，忙态取自作用域的 `pending`，不取 mutation 观察者的 `isPending`。全部成功才落成功文案，文案点名保存的设置项：一项时写出键，两项或三项时逐一列出，多于三项时写项数与前三项；有失败时以提交顺序中第一个失败项的码落失败，失败项的草稿、行标记与待保存计数保留，成功项的草稿清掉，表格翻到第一个失败项所在的页，并把失败项的行滚入视野（用户偏好减少动效时不做平滑滚动）。部分落地的批量只报失败。

**反馈区域在粘性保存条里。** 区域位于待保存计数与保存控件之左，成功与失败都不用滚动就能看到。失败码是 `settings.invalid_value` 时，失败项的键格在键、说明与默认值之下写出该码的文案，再写一行类型与取值规则，值框标为无效并指向这段文字；保存条里的区域只写一句点名该键、指向该行的话，不重复码的原文。其余失败码（权限不足、联系方式未证明、会话结束等）与这一行的取值无关，文案只在保存条的区域里出现，行只保留失败标记。失败项的值一经改动，行内错误、行标记与区域里的失败一起清除（作用域 `reset`）：取值规则只是文字，页面无从判断新值是否合法，改动即视为新的草稿。保存控件不可用时，原因“没有需要保存的改动”以常显文字写在保存条里，控件以 `unavailableDescribedBy` 指向它。

**创建成功后表单复位，必填为空时提交呈不可用（仍可聚焦）。** 创建类动作落地后表单回到初始值：SSO 提供方创建成功后回到创建模式并清空全部输入，包括只写的客户端密钥；角色创建清空名称与描述。提交按钮在必填字段去掉首尾空白后为空时呈不可用（仍可聚焦）并说明原因，角色名与短信模板名同账户创建、授权、绑定一致。

**确认对话框在确认点击时关闭。** 破坏性动作的确认一律经 `usePendingConfirm`：写入在确认点击时发出，对话框在同一次点击里关闭、不等写入落定，失败在写入落定后落在区域里；权限页的角色删除同此，不以 `confirmLoading` 把对话框保持到落定。发起控件在写入进行中保持可聚焦、呈不可用并标忙，对话框关闭后焦点回到它，定义见 ui-kit。对话框退场过渡期间保留最后一次的标题、正文、确认按钮、变体与勾选项，不在关闭的过程中回落成通用文案或危险变体。

**写入失败的文案。** 写入失败经本包白名单渲染：裸 HTTP 403 渲染权限不足文案；未被加强认证拦截的裸 401（会话已不再成立，或该写入不经加强认证门控）渲染会话已结束文案；经加强认证门控的写入先由 `intercept` 判定，会话仍成立的 401 打开加强认证对话框，不进入文案层。403 与该类 401 都不并入裸 HTTP 状态通用的 `errors.client.http` 叶子（`client.http.<status>` 经它渲染带状态码的“请稍后重试”文本）。开始代为操作与管理员重置因素、重置口令被 403 `authn.factor_not_seasoned` 拒绝时，写入失败渲染一条说明：需要一个已启用满规定时长的非短信因素（认证器应用或通行密钥），刚登记的因素要等；应答不带时长，文案不写具体数字。加强认证对话框不拦截它，加强认证解不了这一条。本包在开始代为操作的路径以及服务账户页服务密钥一节的签发、撤销路径收到 403 `authn.impersonation_restricted`：开始代为操作失败时，服务端对发起者、目标、参数三组的违反不区分是哪一条（[design-authn-impersonation](../authn/design-authn-impersonation.md)），文案因此不指向单一原因，也不写“代为操作期间”，而是逐类陈述对目标与当前会话的要求：目标是该租户中已启用、未受保护的成员账户，当前会话没有进行中的代为操作。这条码不拆出“目标不是成员”之类的子码：拆出任何一类，应答就多告诉发起者一条关于目标账户的事实，取舍见 [ADR-authn-impersonation](../../../adr/adr-authn-impersonation.md)。服务密钥一节对同一码改用该节自己的文案：签发与撤销各自说明不能以代为操作身份签发或撤销服务密钥，须先结束代为操作再回到该服务账户操作；反馈区域渲染该文案，不渲染为权限不足，也不开加强认证对话框。写入被 403 `urn:speed:authn:contact-required`（客户端码 `authn.contact_required`）拒绝不是权限不足：发起者持有邮箱而没有一条已证明的邮箱，管理面的人工写操作按未验证账户拦下（REQ-platform-admin-017，见 [design-authn-admin](../authn/design-authn-admin.md)）。这条码的文案说明先到账户页的邮箱验证节证明邮箱，宿主的持续验证横幅提供前往该节的入口；加强认证对话框不拦截它，加强认证解不了这一条。判据与账户来源无关，管理员预置的账户在证明自己的邮箱之前同样会撞上它。租户准入层因租户要求企业 SSO 而拒绝一次写（401 `authn.sso_required`）时，邀请与成员页与 SSO 页在写入反馈区渲染已解析的文案并给出“重新登录”出口：出口结束会话，宿主的会话门收敛到登录页，运营者在那里经该租户的提供方重新登录。页面不打开加强认证对话框、不列出因素，因为没有本地因素能解这条拒绝；没有会话时不给该出口，因为没有可结束的会话。服务账户相关的问题码各渲染自己的文案，不并入通用的状态码文案：400 `secret-expiry-required`（部署设置了服务密钥的最长有效期，签发须给出到期时间）与 400 `secret-expiry-too-long`（到期时间晚于最长有效期）落在服务账户页服务密钥一节的反馈区域，输入保留，改后可重试；403 `secret-escalation`（签发者的权限没有覆盖该服务账户的权限）落在同一区域，不渲染为权限不足，加强认证解不了这一条，对话框不拦截它；409 `service-account-membership`（服务账户的成员关系不可更改）渲染该码自己的文案，不渲染为通用冲突，平台管理面的邀请与成员页成员写入表单可以选中服务账户，这条拒绝在那里出现；409 `service-account-no-login`（管理面的登录标识、密码或多因素写入作用在服务账户上）渲染该码自己的文案，说明服务账户不能登录，应改为管理它的服务密钥，不渲染为通用冲突；409 `owner-not-user`（组织所有权转移的目标是服务账户）在平台管理面的转移对话框里渲染该码自己的文案，说明组织不能转交给服务账户、请选择用户账户，其余 409 仍渲染目标须为活跃成员的冲突文案。这些码在 `ERROR_TEXT_CODES` 收录，zh-CN 与 en-US 各一键。

**代为操作的状态与记录。** 代为操作状态读（`GET /api/v1/auth/impersonation`）答 200 而不带 `grant` 是已落定的“未代为操作”：它不是错误，既不渲染失败占位也不渲染陈旧提示，缓存里的旧授予随这次应答替换；代为操作经本页的结束、到期、另一个标签页或另一位管理员的终止而结束，重读都落到这条规则。结束请求答裸 404（已在别处结束）同样是已落定的“已结束”，按结束成功收尾：对状态读做 `resetQueries`、落成功确认、宿主给了回调时调用 `onImpersonationChange('ended')`；这条判定只用于结束，不用于其他写入。结束成功时对状态读做 `resetQueries` 并重取；发起与终止使状态读与记录列表失效重取。状态读经 `AdminAsyncSection` 渲染，其余失败走本包通用的占位与陈旧提示。

**读的失败情形。**

- 已有数据时的刷新失败：页面在最近一次刷新失败、数据在屏且读不在进行中时，经 `AdminAsyncSection` 以专门的陈旧文案（zh-CN 与 en-US 各一键，说明所示内容可能已过期）给出 ui-kit 的 `staleState`，重试发出后撤回它；页的刷新动作与各节的刷新控件在读进行中带 `aria-busy`、保持可聚焦而不置原生 `disabled`，重复激活不发出第二次读、也不排队（见“页的刷新动作”）；页面任一写入在途时该控件呈不可用，且不携带“先选择作用域”的说明。失败是权限拒绝（403）时，权限拒绝占位优先：替换缓存内容，不给 `staleState`、不给重试，`AdminAsyncSection` 的 403 判定不要求 `payload` 缺席。
- 邀请与成员页的邀请列表读被租户准入层以 401 `authn.sso_required` 拒绝时，页面渲染已解析的文案并给出“重新登录”出口，取代可重试的占位；本地会话下重试只会得到同一个拒绝。
- 按 id 读的详情页：404 渲染措辞为“记录不存在或暂不可用”的占位，仍带重试：服务端的“无此记录”是无类型的裸 404，与缺席副本的 404 在客户端无法区分，措辞因此不断言记录已被删除；刷新答 404 时同样以这个占位替换内容。403 渲染无权限占位且不给重试，其余失败渲染可重试占位。
- 租户选择器读平台名册：加载中以辅助文字标明并禁用；403 时辅助文字渲染权限不足、不给重试；其余失败时辅助文字渲染失败并给重试；名册为空时辅助文字说明没有已登记租户；URL 播种的租户在加载、失败与空态下都保持显示。判定 403 与本包其余的读同一个 `isForbidden`。
- 权限页的账户绑定查询经 `AdminAsyncSection` 渲染，加载、失败与空各有自己的占位。

## 错误与失败语义

本包的失败情形如下。

| 情形 | 表现 |
|---|---|
| 无身份 | 401，由服务端写出，宿主转入登录页 |
| 权限不足 | 403，由服务端写出；页面渲染权限拒绝文案且不给重试（重试只会再被拒一次）；路由级守卫由宿主组合 |
| 组织管理面的写被 403 `authz.protected` 拒绝（受保护的域，或调用方删除自己的租户管理员绑定） | 渲染受保护文案 `errors.authz.protected`，不渲染为权限不足；文案不区分原因：受保护的域与调用方删除自己的租户管理员绑定这两类拒绝共用同一条文案，界面不指明是哪一种 |
| 组织管理面的设置写被 403 `settings.protected` 拒绝（宿主拒绝该租户的设置写） | 渲染受保护文案 `errors.settings.protected`，不渲染为权限不足；该拒绝说明租户的设置写受宿主保护，不是调用方少一个权限 |
| 成员写要停用调用者自己的成员关系 | 页面在确认前就让停用控件呈不可用（仍可聚焦）并说明原因；服务端兜底的 409 `cannot-suspend-self` 渲染 `errors.authn.cannot_suspend_self`，成员状态不变 |
| 账户写要删除或停用调用者自己的账户 | 服务端答 409 `cannot-delete-self`、`cannot-disable-self`，页面在发起处的结果区渲染 `errors.authn.cannot_delete_self`、`errors.authn.cannot_disable_self`，不渲染为通用失败，账户不变 |
| 移除成员被 409 `authn.conflict` 拒绝（会让租户不再有租户管理员） | 面板渲染“本组织至少保留一名管理员”的文案（`members.lastAdminConflict`），不渲染成权限不足；成员与绑定不变 |
| 签发邀请的邮件投递为 `failed` 或 `not_configured` | 不是写入失败：一次性面板仍显示链接与令牌，投递三态说明邮件未发出或未配置，邀请已成立 |
| 撤销或重发邀请答 409 `authn.invitation_terminal`（邀请已离开待接受） | 写入未生效；页面重读邀请列表，用服务端判定的状态替换这条陈旧的行；撤销时若该行因此离开当前筛选，重读后焦点移到邀请区标题 |
| 组织管理面的设置写被 403 `settings.read_only` 拒绝（该项声明为只读） | 渲染 `errors.settings.read_only`；该拒绝说明项本身不可写，不是调用方少一个权限 |
| 组织管理面的设置写被 409 `settings.tenant_admission_enforced` 拒绝（平台强制该项） | 渲染 `errors.settings.tenant_admission_enforced`；开关回滚为开并保持只读 |
| 组织管理面的设置写把遮蔽串写回敏感项，422 `settings.masked_value` | 渲染 `errors.settings.masked_value`；开关回滚到原值 |
| 组织管理面无当前租户（宿主未给出 `tenant`） | 包装页不发出缺租户的请求；宿主在租户落定之后才渲染它 |
| 组织管理面的页面缺少该页权限码，或收窄后没有可进入页面 | 转到第一条可进入的组织管理页；一条也没有时转到当前租户首页 |
| 代为操作中、个人租户或系统租户，而组织管理面被直接访问 | 转到当前租户首页 |
| 其它读失败（5xx、网络、404，以及缺席副本的配置没有认领该路径、请求落到前端时被传输层以 `client.html` 拒答的入口文档） | 可重试的未应答占位，带重试动作；页面的写入控件照常渲染 |
| 请求格式不可读 | 服务端写出 400，页面渲染错误码文本 |
| 名册的登记冲突 | 409（`urn:speed:tenant:conflict`），页面渲染冲突文本 |
| 敏感设置项 | 值由服务端遮蔽，页面渲染遮蔽串 |
| 账户身份解析被拒（无 `authn.account.read`），或特性 `authn.admin` 缺席 | 该处渲染记录值并标注身份未解析，页面本身仍可读 |
| 代为操作页的结束请求被答裸 404 | 按已结束处理，走与结束成功相同的收尾，不渲染失败 |
| 自身会话无代为操作（`GET /api/v1/auth/impersonation` 答 200 而不带 `grant`） | 渲染“当前未代任何账户操作”的说明，按未代为操作处理，不落入失败占位也不渲染陈旧提示；缓存里的旧授予随这次应答替换 |
| 开始代为操作被 403 `authn.impersonation_restricted` 拒绝 | 渲染不指向单一原因的说明，逐类陈述对目标与当前会话的要求，不写“代为操作期间” |
| 开始代为操作的理由为空、超过上限（状态读 `limits.max_reason_chars`，500 个码点）或含控制字符 | 理由一栏就地说明（为空、过长、含控制字符各一句），焦点移到该栏，不发请求；同样的理由若由别的客户端送到服务端，仍答 403 `authn.impersonation_restricted`，按上一行渲染 |
| 服务账户页签发或撤销服务密钥被 403 `authn.impersonation_restricted` 拒绝 | 服务密钥一节的反馈区域渲染该节自己的文案，说明不能以代为操作身份签发或撤销服务密钥、须先结束代为操作，不渲染为权限不足，不开加强认证对话框 |
| 自身会话有代为操作（状态读落定为有授予） | 记录区不渲染、其读不发出，渲染一条说明；“当前代为操作”节与结束控件照常 |
| 白名单外的码 | 渲染通用失败文本，不渲染裸键 |
| 加强认证对话框读本人因素已落定且没有启用的因素 | 渲染先添加验证方式的提示，不发起流程；`accountHref` 缺省时不渲染前往入口 |
| 加强认证对话框读本人因素失败 | 不判定为没有因素，照常发起流程，由服务端的拒绝决定 |
| 加强认证步骤要求 `identifier`，而本人没有用户名标识或会话处于代为操作中 | 标识字段不预填、保持可编辑，由服务端对答复的判定决定 |
| 加强认证对话框起手失败（既非 401 加强认证强度不足，也非会话仍成立时的 400），或回答被 `authn.flow_invalid` 拒绝 | 该码的失败横幅、重新起手与取消，不渲染描述正文与步骤表单 |
| 已有数据的读刷新失败（非 403） | 内容保留，其上渲染陈旧提示与重试；重试发出后提示卸载，再次失败时重新挂载 |
| 已有数据的读刷新答 403 | 权限拒绝占位替换内容，不给 `staleState`、不给重试 |
| 按 id 读的详情页答 404（含刷新） | “记录不存在或暂不可用”占位，带重试 |
| 租户选择器读名册答 403 | 辅助文字渲染权限不足，不给重试，URL 播种的租户仍显示 |
| 租户选择器读名册的其它失败 | 辅助文字渲染失败并给重试，URL 播种的租户仍显示 |
| 账户身份单元读账户答 404（已删除的账户，或不指向账户的行动者） | 该处渲染中性的“账户不可用”并标注非账户行动者或已删除，不渲染账户标识，不提示缺权限；审计记录的 `actor_kind` 为 `service` 时仍带服务账户标记 |
| 设置页批量保存中有项失败 | 以提交顺序中第一个失败项的码落失败，失败项的草稿、行标记与待保存计数保留，不落成功文案；`settings.invalid_value` 的文案与取值规则写在失败项的键格里，保存条只写指向该行的一句 |
| 写入被拒，裸 HTTP 403 | 渲染权限不足文案，不渲染状态码叶子 |
| 写入被拒，未被加强认证拦截的裸 401 | 渲染会话已结束文案，不渲染状态码叶子 |
| 开始代为操作或管理员重置因素、口令被 403 `authn.factor_not_seasoned` 拒绝 | 渲染需要已启用满规定时长的非短信因素的说明，不开加强认证对话框 |
| 管理员重置口令或删除账户的最后一个被选作登录方式的邮箱登录名被 409 `authn.login_identifier_required` 拒绝 | 一条横幅渲染该码文本，说明账号需要至少一个登录名；账户状态不变 |
| 绕过界面按标识 `id` 移除用户名被 409 `authn.username_immutable` 拒绝（界面逐项移除标识且用户名一项不提供移除） | 白名单含该码；一条横幅渲染该码文本，说明用户名不可移除；账户状态不变 |
| 账户创建或标识添加被 409 `authn.email_taken` 拒绝 | 一条横幅渲染该码文本，点明邮箱地址已被另一个账户注册；输入保留，操作者改地址后可重试 |
| 创建用户账户被拒绝为用户名相关的问题码（409 `authn.username_taken`、400 `authn.username_reserved`、400 `authn.username_invalid`） | 用户名字段渲染 `accounts.create.usernameTaken` / `usernameReserved` / `usernameInvalid`（`aria-invalid`），焦点移到该字段，输入保留 |
| SSO 页验证域名被 409 `authn.domain_verification_failed` 拒绝（`_speed-authn.<域>` 上没有持有验证令牌的 TXT 记录） | 白名单含该码；一条横幅渲染该码文本，说明没有找到与验证令牌相符的 DNS TXT 记录，记录发布并生效后可重新验证；该域在域名列表里仍标为“未验证” |
| 详情面板内有写入在途时收到关闭请求 | 面板 `busy`，不上报 `onClose` |
| 服务账户详情面板展示着未关闭的服务密钥值时收到关闭请求 | 先经 `ConfirmDialog` 确认放弃，取消则面板保持 |
| 签发服务密钥被 400 `secret-expiry-required` 或 `secret-expiry-too-long` 拒绝 | 服务密钥一节的反馈区域渲染该码文本，说明须给出到期时间或到期时间晚于最长有效期；输入保留，不渲染为通用请求错误 |
| 签发服务密钥被 403 `secret-escalation` 拒绝 | 服务密钥一节的反馈区域渲染该码文本，说明签发者的权限没有覆盖该服务账户的权限；不渲染为权限不足，不开加强认证对话框，密钥列表不变 |
| 成员写入被 409 `service-account-membership` 拒绝 | 渲染该码文本，说明服务账户的成员关系不可更改；不渲染为通用冲突，成员与服务账户都不变 |
| 管理面的登录标识、密码或多因素写入作用在服务账户上，被 409 `service-account-no-login` 拒绝 | 渲染该码文本，说明服务账户不能登录，应改为管理它的服务密钥；不渲染为通用冲突，服务账户不变 |
| 组织所有权转移的目标是服务账户，被 409 `owner-not-user` 拒绝 | 平台管理面的转移对话框渲染该码文本，说明组织不能转交给服务账户，请选择用户账户作为新所有者；其余 409 保持原有的成员冲突文案；所有权不变 |
| 写入在途时操作租户选择器或其它改变上下文的选择器 | 选择器在它牵动的作用域 `pending` 时禁用 |
| 组织角色页的角色成员数不可用（装配没有身份接口） | 角色表的成员数单元显示空值占位（破折号）；使用情况摘要显示“成员状态不可用”，不以绑定数或零代替；使用情况的显示名为空、状态显示不可用 |
| 组织角色页的使用情况读失败 | 使用情况区渲染可重试的失败占位；角色与授权仍可按各自的读渲染 |
| 授权行的服务端权限码为空（本进程翻译不回权限） | 行显示 `resource/action` 的拼写，撤销控件呈不可用（仍可聚焦），行内说明该授权无法映射到当前权限目录 |
| 角色描述超过 500 个字符 | 服务端答 400；描述面板保留输入并渲染该失败，列表中的原描述不变 |
| 授予高危权限时取消二次确认 | 不发写入，角色授权不变 |

平台错误命名空间的 zh-CN 与 en-US 语言包各有一条 `errors.authz.protected` 文案，也各有 `errors.settings.protected`、`errors.settings.read_only`、`errors.settings.tenant_admission_enforced` 与 `errors.settings.masked_value` 文案；本包的 `ERROR_TEXT_CODES` 全部收录，组织设置页的对应拒绝渲染各自的文案。

页面的特性缺席不经本包的失败处理：那样的页面命中后由宿主的路由层渲染回退视图，与未登记路径的 404 相同。特性在场的页面读取仍答 404 或入口文档，都出自同一个源背后的副本装配不一致，后者发生在缺席副本的配置没有认领该路径时，见 [feature](../design-feature.md) 的非保证；两者都落到上表的可重试占位。

### 非保证

- **设置页照列读回的每一项，含本进程未运行模块的键。** 键表取可用集，一个键可能由另一进程读取（[settings](../settings/design-settings.md#声明的收集与键表的建立)）；本包不按特性在场或启用集过滤设置项。平台设置页按层选读全局层或租户层，照列全部已声明项；组织设置页读租户层，服务端只返回声明为租户级的项，页面照列读回的项，不补也不推断（[settings.tenantadmin](../settings/design-settings-tenantadmin.md)）。
- **平台权限页照列权限目录里的全部声明码，组织角色页照列完整治理集，都含本进程未运行模块的码。** 目录取全部已登记模块的声明（[authz](../design-authz.md#动作到查询的翻译)），组织侧只取治理集；一个码可以先于装配变更授予。本包不按特性在场过滤权限码，也不把调用者不持有的项从目录里删掉，只用 `grantable` 标出能否授予。
- **邀请链接只在签发或重发的应答里存在。** 令牌只交出一次、落表的是摘要，页面没有第二条取得它的路径；历史行不提供复制链接，关闭一次性面板之后也无法再复制。要再得到一条链接只能重发，而重发会让上一条立即失效。
- **邮件投递结果不保证送达。** `sent` 只说明载体接受了这条消息，不说明收件箱收到、被打开或地址可达；`failed` 也不保证消息没有送出（超时与未知结果同样记作 `failed`）。页面据此提示操作者是否还要手工转交。
- **成员行的角色名是读时快照。** 绑定或解绑成功后页面失效成员读，下一次读才追上；同一页的筛选与角色列取自同一次角色读，所以二者一致，但不保证与最新绑定一致。
- **前台静止的页面不保证反映别处刚做的改动。** 管理后台不轮询、不推送，页面在重新挂载、标签页重新可见、重新联网与本页写入成功之后更新；平台管理面在其余时刻的最新状态靠页的刷新动作取得（见“页的刷新动作”），组织管理面的页面没有刷新动作，只在自动重读时更新。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 管理后台壳与声明接口接入 | 已实现 | `web/packages/admin-ui/src/AdminShell.tsx` `AdminShell`、`AdminShellProps`；`web/packages/admin-ui/src/route.ts` `AdminRoute`、`AdminRouteTable` |
| 导航按分组表聚合（壳侧） | 已实现 | `web/packages/admin-ui/src/AdminShell.tsx` `AdminShell`、`buildNavEntries`；`web/packages/admin-ui/src/route.ts` `AdminNavGroup`、`AdminRoute.group`；`web/packages/admin-ui/src/nav-groups.tsx` `adminNavGroups` |
| 导航项图标（收起窄栏为图标栏） | 已实现 | `web/packages/admin-ui/src/route.ts` `AdminRoute.icon`；`web/packages/admin-ui/src/AdminShell.tsx` `navItemFor`；`web/packages/admin-ui/src/routes.tsx`；`web/packages/admin-ui/src/internal/icons.tsx` |
| 桌面侧边栏收起（框架 prop 对透传） | 已实现 | `web/packages/admin-ui/src/AdminShell.tsx` `sidebarCollapsed`、`onSidebarCollapsedChange` |
| 外壳形态透传（`shellLayout`） | 已实现 | `web/packages/admin-ui/src/AdminShell.tsx` `AdminShell`、`AppShellPassthroughProps` |
| 管理后台仪表盘（租户 KPI、近 24 小时活动与最近活动） | 已实现 | `web/packages/admin-ui/src/DashboardPage.tsx` `DashboardPage`；`web/packages/admin-ui/src/routes.tsx` `dashboardAdminRoutes` |
| 租户管理页（PageHeader 开篇） | 已实现 | `web/packages/admin-ui/src/TenantRosterPage.tsx` `TenantRosterPage`；`web/packages/admin-ui/src/routes.tsx` `tenantAdminRoutes` |
| 名册的 `deleted` 状态文案、已删除行的只读渲染与停用来源文案 | 已实现 | `web/packages/admin-ui/src/TenantRosterPage.tsx` `TenantRosterPage`、`disabledByLabel`；`web/packages/admin-ui/src/TenantDetailPage.tsx` `TenantDetailPage`、`disabledByLabel`；测试 `TenantRosterPage.test.tsx`、`TenantDetailPage.test.tsx`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`（`tenants.status.deleted`、`tenants.disabledBy.*`） |
| 租户详情页（主栏与侧栏） | 已实现 | `web/packages/admin-ui/src/TenantDetailPage.tsx` `TenantDetailPage` |
| 名册行与详情页的组织生命周期入口（发起转移请求、待处理面板与取消、删除组织、两条目标选择路径、一次确认与错误文案） | 已实现 | `web/packages/admin-ui/src/internal/tenant-lifecycle.tsx` `TenantLifecycleActions`、`TenantLifecycleMenu`、`isPersonalTenant`；`web/packages/admin-ui/src/operations.tsx` `usePendingTenantOwner`、`useRequestTenantOwner`、`useCancelTenantOwner`、`useDeleteTenant`；`web/packages/admin-ui/src/TenantRosterPage.tsx` `TenantRosterPage`；`web/packages/admin-ui/src/TenantDetailPage.tsx` `TenantDetailPage`、`TenantLifecycleCard`；测试 `tenant-lifecycle.test.tsx`、`tenant-lifecycle.browser.test.tsx` |
| 名册的类别与所有者列、状态列里的状态标签、启停开关与停用确认、行菜单、页面级写入反馈、墓碑行的降调与删除时刻；详情页的类别、所有者与墓碑提示、侧栏的兄弟链接；登记页名称冲突落在字段上与登记确认；组织选择器标出个人与平台组织 | 已实现 | `web/packages/admin-ui/src/TenantRosterPage.tsx` `TenantRosterPage`；`web/packages/admin-ui/src/internal/status-tag.tsx` `StatusTag`；`web/packages/admin-ui/src/TenantDetailPage.tsx` `TenantDetailPage`；`web/packages/admin-ui/src/TenantCreatePage.tsx` `TenantCreatePage`；`web/packages/admin-ui/src/internal/tenant-status-control.tsx`；`web/packages/admin-ui/src/internal/tenant-lifecycle.tsx` `TenantLifecycleMenu` |
| 审计详情页（主栏与侧栏） | 已实现 | `web/packages/admin-ui/src/AuditDetailPage.tsx` `AuditDetailPage` |
| 审计详情页的标题写动作与对象，侧栏写结果、时间与操作者，明细单列一节，来源与已知明细键译出 | 已实现 | `web/packages/admin-ui/src/AuditDetailPage.tsx` `AuditDetailPage`；`web/packages/admin-ui/src/internal/layout.tsx` `DetailLayout`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`；测试 `web/packages/admin-ui/src/AuditDetailPage.test.tsx`、`AuditDetailPage.browser.test.tsx` |
| 设置页的二级导航、默认／已覆盖状态与粘性保存条 | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`、`settingState` |
| 读的失败情形（权限拒绝与其它失败分开） | 已实现 | `web/packages/admin-ui/src/internal/async-section.tsx` `AdminAsyncSection`、`isForbidden` |
| 读的失败占位文案不称服务端没有应答 | 已实现 | `web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`（各读的 `*.error.description`） |
| 页内导航接口（详情链接就地路由） | 已实现 | `web/packages/admin-ui/src/internal/navigation.tsx` `AdminNavigationProvider`、`AdminLink`；`web/packages/admin-ui/src/AdminShell.tsx` `AdminShell` |
| 详情页的按 id 读 | 已实现 | `web/packages/admin-ui/src/operations.tsx` `useTenant`、`useAuditRecord` |
| 账户页（按标识前缀、显示名前缀、状态与类型筛选列出，详情、创建与全部写入） | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`、`AccountCreateForm`、`AccountDetailWrites`；`web/packages/admin-ui/src/routes.tsx` `accountsAdminRoutes`；测试 `AccountsPage.list.test.tsx`、`AccountsPage.browser.test.tsx` |
| 账户页只建用户账户（创建表单没有账户类型选择）、详情没有服务密钥一节、服务账户行与详情显示所属组织、服务账户详情的状态控件只提供停用 | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`、`AccountCreateForm`；`web/packages/admin-ui/src/operations.tsx`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `accounts.detail.organizationLine`、`accounts.status.disableAction`、`accounts.status.enableAction`、`accounts.status.serviceAccountDisabledNote`；`web/packages/admin-ui/src/AccountsPage.create.test.tsx`、`AccountsPage.detail.test.tsx`、`AccountsPage.panels.test.tsx`、`AccountsPage.browser.test.tsx` |
| 账户页：服务账户标记与两行身份、状态标签、所属组织与 MFA `medium`、前缀下限、清除筛选、改状态后留在视野；面板五节、标识逐项移除、属性字段与 JSON 高级入口、因素与会话表的列、删除挪进面板、自己的账户不给删除与停用 | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`、`AccountDetailWrites`、`AccountFactorsSection`；`web/packages/admin-ui/src/internal/account-attributes.tsx` `AccountAttributesEditor`；`web/packages/admin-ui/src/internal/identifier-prefix.ts` |
| 服务账户页 `ServiceAccountsPage`（平台与租户两种模式、列表与新建、详情面板的只读字段、显示名、状态、角色、服务密钥与删除的一次确认与勾选） | 已实现 | `web/packages/admin-ui/src/ServiceAccountsPage.tsx` `ServiceAccountsPage`、`ServiceAccountCreatePanel`、`ServiceAccountDetailWrites`；`web/packages/admin-ui/src/internal/service-account-roles.tsx` `ServiceAccountRolesSection`；`web/packages/admin-ui/src/internal/service-account-secrets.tsx` `ServiceAccountSecretsSection`；`web/packages/admin-ui/src/internal/service-account-operations.ts` `useServiceAccountOperations`；`web/packages/admin-ui/src/routes.tsx` `serviceAccountsAdminRoutes`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `serviceAccounts.delete.message`；测试 `web/packages/admin-ui/src/ServiceAccountsPage.test.tsx`、`ServiceAccountsPage.browser.test.tsx`、`internal/service-account-roles.test.tsx`、`internal/service-account-secrets.test.tsx` |
| 服务账户页新签发服务密钥值的展示面板与关闭守卫 | 已实现 | `web/packages/admin-ui/src/ServiceAccountsPage.tsx` `ServiceAccountsPage`、`requestDetailClose`、`discardSecretOpen`；`web/packages/admin-ui/src/internal/service-account-secrets.tsx` `ServiceAccountSecretsSection`；测试 `web/packages/admin-ui/src/ServiceAccountsPage.test.tsx`、`ServiceAccountsPage.browser.test.tsx`、`internal/service-account-secrets.test.tsx` |
| 服务账户页签发、撤销、停用与删除经加强认证门控重放 | 已实现 | `web/packages/admin-ui/src/ServiceAccountsPage.tsx` `ServiceAccountDetailWrites`；`web/packages/admin-ui/src/internal/service-account-secrets.tsx` `ServiceAccountSecretsSection`；测试 `web/packages/admin-ui/src/ServiceAccountsPage.test.tsx`、`internal/service-account-secrets.test.tsx` |
| 平台管理面的服务账户声明 `serviceAccountsAdminRoutes` 与导航项 | 已实现 | `web/packages/admin-ui/src/routes.tsx` `serviceAccountsAdminRoutes`；`web/packages/admin-ui/src/internal/icons.tsx` `ServiceAccountsIcon`；测试 `web/packages/admin-ui/src/routes.test.tsx` |
| 组织管理面的服务账户声明、包装页 `OrganizationServiceAccountsPage` 与组织操作束的服务账户成员 | 已实现 | `web/packages/admin-ui/src/organization-routes.tsx` `organizationAdminRoutes`；`web/packages/admin-ui/src/organization-pages.tsx` `OrganizationServiceAccountsPage`；`web/packages/admin-ui/src/organization-operations.tsx` `OrganizationAdminOperations`、`organizationAdminOperations`；`web/packages/admin-ui/src/operations.tsx` `AdminOperations`、`adminOperations`；测试 `web/packages/admin-ui/src/organization-surface.test.tsx`、`organization-operations.test.tsx`、`internal/service-account-operations.test.tsx` |
| 服务账户页：空态说明与新建入口、`medium` 档创建面板与建成后打开详情、标识列、详情顶部的定义行（标签与值两列）与组织显示名、节标题与三种按钮外形、停用的危险样式、角色下拉的说明与权限数、一次性密钥紧跟签发表单并与关面板同一个确认、空密钥一行字、终态行降色、平台模式的页头说明与按模式的空态和创建说明 | 已实现 | `web/packages/admin-ui/src/ServiceAccountsPage.tsx` `ServiceAccountsPage`；`web/packages/admin-ui/src/internal/service-account-roles.tsx`；`web/packages/admin-ui/src/internal/service-account-secrets.tsx` `ServiceAccountSecretsSection` |
| `secret-expiry-required`、`secret-expiry-too-long`、`secret-escalation`、`service-account-membership` 与 `service-account-no-login` 的失败文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `errors.authn.*` |
| 409 `owner-not-user` 的失败文案（平台转移对话框按 `tenant.owner_not_user` 识别） | 已实现 | `web/packages/admin-ui/src/internal/tenant-lifecycle.tsx` `transferFailureText`；`web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `errors.tenant.owner_not_user` |
| 角色页使用情况的服务账户标记与成员数只计用户账户 | 已实现 | `pkg/authz/admin/role.go` `(*product).roleMemberCounts`；`pkg/authz/tenantadmin/views.go` `(*product).roleMemberCounts`；`pkg/authz/admin/role_counts_test.go`；`pkg/authz/tenantadmin/role_bindings_test.go`；`web/packages/admin-ui/src/internal/roles/RoleUsageSection.tsx` `RoleUsageSection`；`web/packages/admin-ui/src/internal/service-account-marker.tsx` `ServiceAccountMarker`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `serviceAccounts.marker`；测试 `web/packages/admin-ui/src/OrganizationRolesPage.test.tsx` |
| 账户身份单元为服务账户带类型标记，审计记录的操作者按记录视图的 `actor_kind` 带标记 | 已实现 | `web/packages/admin-ui/src/internal/account-identity.tsx` `AccountIdentity`、`AuditActorIdentity`、`AuditObjectIdentity`；`web/packages/admin-ui/src/internal/service-account-marker.tsx` `ServiceAccountMarker`；`web/packages/admin-ui/src/AuditPage.tsx`、`DashboardPage.tsx`、`AuditDetailPage.tsx`；测试 `web/packages/admin-ui/src/internal/account-identity.test.tsx`、`account-identity-display.test.tsx`、`AuditPage.test.tsx`、`DashboardPage.test.tsx`、`AuditDetailPage.test.tsx` |
| 账户详情对服务账户不渲染登录标识与已登记的因素两节（不发因素读），也不渲染口令重置、MFA 要求与重置 MFA 的控件；资料、会话、停用与删除照常渲染 | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`、`AccountDetailWrites`；测试 `web/packages/admin-ui/src/AccountsPage.detail.test.tsx` |
| 服务密钥一节的代为操作拒绝文案（签发与撤销各自说明须先结束代为操作） | 已实现 | `web/packages/admin-ui/src/internal/service-account-secrets.tsx` `ServiceAccountSecretsSection`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `serviceAccounts.secrets.impersonationRestrictedIssue`、`serviceAccounts.secrets.impersonationRestrictedRevoke`；测试 `web/packages/admin-ui/src/ServiceAccountsPage.test.tsx` |
| 账户详情的侧边面板（反馈随发起处，所选账户存续到 `onExited`） | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`、`AccountDetailWrites`、`detailExited` |
| 账户创建的侧边面板（页头打开、未保存守卫、成功文案在 `onExited` 后写入） | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountCreatePanel`、`AccountCreateForm`、`createPanelExited` |
| 加强认证对话框先读本人因素，没有启用的因素时给出提示而不发起流程 | 已实现 | `web/packages/admin-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge`、`activeFactorCount` |
| 加强认证对话框会发送验证码的答复先取其证明（`StepUpState.pending`） | 已实现 | `web/packages/admin-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge`；`web/packages/auth-core/src/step-up.ts` `useStepUp` |
| 加强认证对话框对 429 等待期的提交呈不可用（仍可聚焦）与倒计时 | 已实现 | `web/packages/admin-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge`；`web/packages/admin-ui/src/internal/inline-error.tsx` `InlineError`；`web/packages/i18n/src/error-text.ts` `waitCountdownText`；`web/packages/auth-core/src/step-up.ts` `useStepUp` |
| 前往账户设置的入口由宿主经 `accountHref` 给出 | 已实现 | `web/packages/admin-ui/src/AdminShell.tsx` `AdminShellProps.accountHref`；`web/packages/admin-ui/src/internal/account-href.tsx` `AdminAccountHrefProvider`、`useAdminAccountHref`；`web/packages/admin-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge` |
| 各页的反馈作用域与成功确认 | 已实现 | `web/packages/admin-ui/src/internal/write-feedback.tsx` `WriteFeedbackRegion`、`failureTextOf`、`useFailureScroll`；`web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`；`web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`；`web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/SmsPage.tsx` `SmsPage`；`web/packages/admin-ui/src/TenantRosterPage.tsx` `TenantRosterPage`；`web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`；`web/packages/admin-ui/src/SsoPage.tsx` `SsoPage`、`SsoProviderWriteForm` |
| 一次性值的展示面板（邀请链接、SSO 认领令牌含记录名与完整记录值） | 已实现 | `web/packages/ui-kit/src/components/OneTimeValuePanel.tsx` `OneTimeValuePanel`、`OneTimeValuePanelDetail`；`web/packages/admin-ui/src/internal/invitation-link-panel.tsx` `InvitationLinkPanel`；`web/packages/admin-ui/src/SsoPage.tsx` `ClaimTokenNotice` |
| 平台邀请页的邀请生命周期列表（默认待接受、状态筛选、游标分页、重发与撤销、终态时刻、状态标签、角色门控与固定有效期选项） | 已实现 | `web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/internal/invitation-status.ts` `InvitationStatus`、`statusLabel`、`statusTone`、`terminalNote`；`web/packages/admin-ui/src/internal/status-tag.tsx` `StatusTag`；`web/packages/admin-ui/src/operations.tsx` `useResendInvitation`；测试 `InvitationsPage.test.tsx` |
| 设置页的批量保存按一次尝试 | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；测试 `SettingsPage.test.tsx` |
| 设置页键行在点号处折行、类型与取值规则写在值框下、未保存行标记 | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；`web/packages/admin-ui/src/internal/setting-type.ts` `settingTypeKey`；测试 `SettingsPage.test.tsx`、`SettingsPage.browser.test.tsx`、`internal/setting-type.test.ts` |
| 设置页的反馈区域在保存条内、`invalid_value` 写在失败行、改动即清除，恢复默认用普通色调 | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；`web/packages/admin-ui/src/internal/confirm.tsx` `PendingConfirm`、`PendingConfirmDialog`；测试 `SettingsPage.test.tsx`、`SettingsPage.browser.test.tsx` |
| 设置页键格以标题为主、键为次，值格按声明的 `control` 渲染下拉、开关或文本输入，设置读的查询键带界面语言 | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；`web/packages/admin-ui/src/operations.tsx` `adminOperations`；测试 `SettingsPage.test.tsx`、`SettingsPage.browser.test.tsx`、`operations.test.tsx` |
| 设置表按自身容器窄于 `md` 时逐行堆叠（表头视觉隐藏、各格带不进可及名的列标签、当前值列与状态列与操作列定宽），复制控件紧跟键的最后一行 | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `stackedRowsSx`、`stackedLabelSx`、`keyLine`、`HyphenatedRun`；测试 `web/packages/admin-ui/src/SettingsPage.browser.test.tsx`、`SettingsPage.test.tsx` |
| 设置页的层选择：全局层与所选组织的组织层，组织层的读、写入与移除按所选组织寻址，全局写入失效所有层的设置读 | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；`web/packages/admin-ui/src/operations.tsx` `adminOperations`；测试 `web/packages/admin-ui/src/SettingsPage.test.tsx`、`operations.test.tsx` |
| 创建成功后表单复位与必填为空时提交呈不可用（仍可聚焦） | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountCreateForm`；`web/packages/admin-ui/src/PermissionsPage.tsx` `saveRole`；`web/packages/admin-ui/src/SsoPage.tsx` `SsoProviderWriteForm`；`web/packages/admin-ui/src/SmsPage.tsx` `register`、`offer`、`registerReady`、`offerReady`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage` |
| 确认对话框在确认点击时关闭（含平台权限页与组织角色页的角色删除，以及高危权限的授予） | 已实现 | `web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`；`web/packages/admin-ui/src/OrganizationRolesPage.tsx` `OrganizationRolesPage`；`web/packages/admin-ui/src/internal/confirm.tsx` `usePendingConfirm` |
| 代为操作状态读与结束后的呈现 | 已实现 | `web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`、`isNotImpersonating` |
| 读的陈旧提示、刷新忙态与详情页 404 占位 | 已实现 | `web/packages/admin-ui/src/internal/async-section.tsx` `AdminAsyncSection`、`refreshing`、`notFoundState`、`isNotFound`；`web/packages/admin-ui/src/TenantDetailPage.tsx` `TenantDetailPage`；`web/packages/admin-ui/src/AuditDetailPage.tsx` `AuditDetailPage`；`web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage` |
| 租户选择器的加载、失败与空态 | 已实现 | `web/packages/admin-ui/src/internal/tenant-scope.tsx` `TenantScope` |
| 加强认证对话框的失败情形 | 已实现 | `web/packages/admin-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge`；`web/packages/admin-ui/src/internal/flow-step.tsx` `FlowStep` |
| 加强认证步骤的字段取本地化标签、口令字段取 `current-password`、标识预填本人用户名并只读、取消与验证同处一行 | 已实现 | `web/packages/admin-ui/src/internal/flow-step.tsx` `FlowStep`；`web/packages/admin-ui/src/internal/step-up-challenge.tsx` `lockedFieldsOf`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `stepUp.field.*`、`stepUp.lockedIdentifierHelp` |
| TOTP 登记步以二维码与手动密钥渲染，URI 不作文本 | 已实现 | `web/packages/admin-ui/src/internal/flow-step.tsx` `FlowStep`、`TotpEnrollStep`；`web/packages/auth-core/src/otpauth.ts` `parseOtpauth`、`formatSecretForDisplay`；`web/packages/ui-kit/src/components/TotpEnrollmentPanel.tsx` `TotpEnrollmentPanel` |
| 通行密钥仪式失败各取自身文案（含设备已登记，通用句按登记与登录区分） | 已实现 | `web/packages/admin-ui/src/internal/flow-step.tsx` `webauthnErrorKey`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| 写入失败的裸 403 与裸 401 文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `useAdminUiErrorText`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| `authn.factor_not_seasoned` 的失败文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| `authn.login_identifier_required` 的失败文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| `authn.username_immutable` 的失败文案（错误文案说明用户名不可移除） | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `errors.authn.username_immutable`；`web/packages/admin-ui/src/AccountsPage.writes.test.tsx`（用户名不可删除的拒绝渲染为自身文案） |
| `authn.email_taken` 的失败文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| `urn:speed:authn:contact-required` 的失败文案（客户端码 `authn.contact_required`，未验证账户的管理写，指向账户页的验证节） | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/{zh-CN,en-US}.json` `errors.authn.contact_required` |
| `authn.domain_verification_failed` 的失败文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `errors.authn.domain_verification_failed`；`web/packages/admin-ui/src/SsoPage.test.tsx`（验证被 409 `domain-verification-failed` 拒绝时渲染该码文案，域仍标为未验证） |
| 写入在途时改变上下文的控件不可操作 | 已实现 | `web/packages/admin-ui/src/internal/tenant-scope.tsx` `TenantScope`；`web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`、`anyPending`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`；`web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；`web/packages/admin-ui/src/SsoPage.tsx` `SsoPage` |
| 详情面板内写入在途时 `busy` | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`（`detailBusy`） |
| 账户身份单元区分已删除或非账户行动者与无权限 | 已实现 | `web/packages/admin-ui/src/internal/account-identity.tsx` `AccountIdentity`、`useAccountIdentity` |
| 权限页账户绑定查询的加载、失败与空占位 | 已实现 | `web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`、`bindingColumns` |
| 各列表页的列优先级与宽度上限（账户、会话、代为操作记录、邀请与成员、SSO、审计及账户详情面板里的表） | 已实现 | `web/packages/ui-kit/src/components/DataTable.tsx` `PRIMARY_COLUMN_MAX_WIDTH`、`LONG_TEXT_COLUMN_MAX_WIDTH`、`primaryColumnMaxWidthSx`；`web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`；`web/packages/admin-ui/src/SessionsPage.tsx` `SessionsPage`；`web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/SsoPage.tsx` `SsoPage`；`web/packages/admin-ui/src/AuditPage.tsx` `AuditPage`；`web/packages/admin-ui/src/DashboardPage.tsx` `DashboardPage`；`web/packages/admin-ui/src/internal/account-identity.tsx` `AccountIdentity`；`web/packages/admin-ui/src/internal/identifier-prefix.ts` `identifierPrefix`；状态标签的测试 `AccountsPage.panels.test.tsx`、`ImpersonationsPage.test.tsx`、`SsoPage.test.tsx`、`SmsPage.test.tsx`、`ServiceAccountsPage.test.tsx`、`TenantDetailPage.test.tsx`、`internal/service-account-secrets.test.tsx` |
| 会话页标记调用方自己的当前会话并在确认文案里说明 | 已实现 | `web/packages/admin-ui/src/SessionsPage.tsx` `SessionsPage`；`web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| 会话页（按账户列出与撤销） | 已实现 | `web/packages/admin-ui/src/SessionsPage.tsx` `SessionsPage`；`web/packages/admin-ui/src/routes.tsx` `sessionsAdminRoutes` |
| 会话页的设备、来源地址与验证强度 | 已实现 | `web/packages/admin-ui/src/SessionsPage.tsx` `SessionsPage`；`web/packages/ui-kit/src/user-agent.ts` `summarizeUserAgent`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| 代为操作页（记录倒序列出、游标分页与终止；本会话代为操作的状态、发起与结束） | 已实现 | `web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`、`StartImpersonationForm`；`web/packages/admin-ui/src/routes.tsx` `impersonationsAdminRoutes` |
| 开始代为操作被拒的文案、代为操作期间记录区的收起 | 已实现 | `web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`；`web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`；`web/packages/admin-ui/src/operations.tsx` `useImpersonations` |
| 代为操作页的版式（页面级租户选择与三张卡）、发起表单的就地检查、有效期预设与缩短确认、已结束记录不渲染终止控件、租户选择器先列业务租户 | 已实现 | `web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`、`StartImpersonationForm`；`web/packages/admin-ui/src/internal/tenant-scope.tsx` `TenantScope`；`web/packages/admin-ui/src/internal/account-selector.tsx` `AccountSelector` |
| 代为操作页按状态读的 `limits` 写出验证时限、最长时长与理由上限，提交前提示需要重新验证，目标候选按租户成员过滤 | 已实现 | `web/packages/admin-ui/src/ImpersonationsPage.tsx` `StartImpersonationForm`；`web/packages/admin-ui/src/internal/account-selector.tsx` `AccountSelector`；`web/packages/admin-ui/src/internal/duration.ts` |
| `onImpersonationChange` 宿主回调 | 已实现 | `web/packages/admin-ui/src/AdminShell.tsx` `AdminShell`、`onImpersonationChange`；`web/packages/admin-ui/src/internal/impersonation-change.tsx` `AdminImpersonationChangeProvider`、`useAdminImpersonationChange`；`web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage`、`StartImpersonationForm` |
| 权限页（角色、授权、目录、绑定） | 已实现 | `web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`；`web/packages/admin-ui/src/routes.tsx` `permissionsAdminRoutes` |
| 权限目录按服务端 `group` 分组显示，高危与不可授予标记取服务端元数据，授予选择器只列 `grantable=true` 的项；平台权限页与组织角色页共用折叠、可搜索的目录参考区，平台页把它放在绑定与按账户查询之后 | 已实现 | `web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`、`PermissionLabel`；`web/packages/admin-ui/src/internal/roles/PermissionCatalogReference.tsx` `PermissionCatalogReference`、`groupCatalog`；`web/packages/admin-ui/src/internal/roles/PermissionName.tsx` `PERMISSION_GROUPS`、`permissionGroupOf` |
| 内建角色只读（保留查看授权入口，隐藏授予与撤销控件） | 已实现 | `web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| 平台管理面的邀请与成员页（邀请读写、成员列出与移除、会员 SSO 豁免） | 已实现 | `web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/routes.tsx` `invitationsAdminRoutes` |
| SSO 页（创建、改动、列出、删除、元数据、域名列表与认领、验证、移除） | 已实现 | `web/packages/admin-ui/src/SsoPage.tsx` `SsoPage`、`SsoProviderWriteForm`；`web/packages/admin-ui/src/routes.tsx` `ssoAdminRoutes` |
| 设置读写页（PageHeader 开篇） | 已实现 | `web/packages/admin-ui/src/SettingsPage.tsx` `SettingsPage`；`web/packages/admin-ui/src/routes.tsx` `settingsAdminRoutes` |
| 短信模板页（列出、登记、提交、开关、移除） | 已实现 | `web/packages/admin-ui/src/SmsPage.tsx` `SmsPage`；`web/packages/admin-ui/src/routes.tsx` `smsAdminRoutes` |
| 短信模板页的读取失败一律落到通用失败处理，写入表单不收起 | 已实现 | `web/packages/admin-ui/src/SmsPage.tsx` `SmsPage`；`web/packages/admin-ui/src/internal/async-section.tsx` `AdminAsyncSection` |
| 审计查询页（筛选、游标分页、操作者可读身份） | 已实现 | `web/packages/admin-ui/src/AuditPage.tsx` `AuditPage`；`web/packages/admin-ui/src/routes.tsx` `auditAdminRoutes` |
| 审计查询页的导出控件（按已应用的筛选下载 NDJSON 文件） | 已实现 | `web/packages/admin-ui/src/AuditPage.tsx` `AuditPage`、`startExport`；`web/packages/admin-ui/src/operations.tsx` `exportAuditRecords`；`web/packages/admin-ui/src/internal/export-file.ts` `exportFileName`、`saveBlob`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` |
| 审计的动作与结果按取值词汇呈现（可读名称、结果类别、旧拼写归并），动作与结果筛选从词汇里选并连同旧拼写送出，词汇读的查询键带界面语言 | 已实现 | `web/packages/admin-ui/src/operations.tsx` `useAuditVocabulary`、`AdminAuditVocabulary`、`AdminAuditActionTerm`、`AdminAuditOutcomeTerm`；`web/packages/admin-ui/src/internal/audit-vocabulary.ts` `buildAuditVocabularyLookup`、`useAuditVocabulary`；`web/packages/admin-ui/src/internal/audit-term-filter.tsx` `AuditTermFilter`；`web/packages/admin-ui/src/internal/audit-outcome.tsx` `AuditOutcome`；`web/packages/admin-ui/src/internal/audit-record-columns.tsx` `auditRecordColumns`；`web/packages/admin-ui/src/AuditPage.tsx`、`DashboardPage.tsx`、`AuditDetailPage.tsx`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`；测试 `operations.test.tsx`、`usage-example.test.tsx`、`internal/audit-vocabulary.test.ts`、`internal/audit-term-filter.test.tsx`、`internal/audit-outcome.test.tsx`、`AuditPage.test.tsx`、`AuditPage.browser.test.tsx`、`DashboardPage.test.tsx`、`DashboardPage.browser.test.tsx`、`AuditDetailPage.test.tsx` |
| 审计表的对象写在动作格第二行，结果为带图标的状态标签，窄于 `sm` 时失败标签写进动作格 | 已实现 | `web/packages/admin-ui/src/internal/audit-record-columns.tsx` `auditRecordColumns`、`internal/audit-outcome.tsx` `AuditOutcome`；`web/packages/admin-ui/src/AuditPage.tsx`、`DashboardPage.tsx`；测试 `AuditPage.test.tsx`、`AuditPage.browser.test.tsx`、`DashboardPage.test.tsx`、`DashboardPage.browser.test.tsx`、`internal/audit-outcome.test.tsx` |
| 审计查询页的已应用筛选与游标写在地址里，详情页回链带回，结束时间包含所填的那一分钟 | 已实现 | `web/packages/admin-ui/src/AuditPage.tsx` `AuditPage`；`web/packages/admin-ui/src/AuditDetailPage.tsx` `AuditDetailPage`；`web/packages/admin-ui/src/internal/datetime.ts` `inclusiveUntil`；测试 `AuditPage.test.tsx`、`AuditDetailPage.test.tsx`、`internal/datetime.test.ts` |
| 审计查询页的 `TablePager`、两种空态、已应用时间窗与导出后的文件名和条数 | 已实现 | `web/packages/admin-ui/src/AuditPage.tsx` `AuditPage`；`web/packages/admin-ui/src/internal/export-file.ts` `countExportedRecords`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`；测试 `AuditPage.test.tsx`、`AuditPage.browser.test.tsx`、`internal/export-file.test.ts` |
| 按租户寻址页面的租户选择器 | 已实现 | `web/packages/admin-ui/src/internal/tenant-scope.tsx` `TenantScope` |
| 租户选择器不列已删除的租户，`tenant` 查询参数点名已删除的租户视同未选 | 已实现 | `web/packages/admin-ui/src/internal/tenant-scope.tsx` `TenantScope`、`useTenantUrlSeed`；测试 `tenant-scope.test.tsx`、`InvitationsPage.test.tsx`、`PermissionsPage.test.tsx`、`SsoPage.test.tsx`、`ImpersonationsPage.test.tsx` |
| 账户选择器（按显示名或登录标识检索，交出账户 id） | 已实现 | `web/packages/admin-ui/src/internal/account-selector.tsx` `AccountSelector` |
| 账户的创建、改动、状态变更、MFA 要求、口令重置、标识新增 | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountCreateForm`、`AccountDetailWrites`；`web/packages/admin-ui/src/operations.tsx` `useCreateAccount`、`usePatchAccount`、`useSetAccountStatus`、`useSetMFARequired`、`useResetPassword`、`useAddIdentifier` |
| SSO 提供方的创建与改动、域名的认领、验证、移除与重新验证 | 已实现 | `web/packages/admin-ui/src/SsoPage.tsx` `SsoProviderWriteForm`、`ClaimTokenNotice`；`web/packages/admin-ui/src/operations.tsx` `useCreateSsoProvider`、`useUpdateSsoProvider`、`useClaimSsoDomain`、`useVerifySsoDomain`、`useRemoveSsoDomain`、`useReverifySsoDomains` |
| 成员的写入与 SSO 豁免 | 已实现 | `web/packages/admin-ui/src/InvitationsPage.tsx` `AddMemberForm`；`web/packages/admin-ui/src/internal/member-panel.tsx` `MemberPanel`；`web/packages/admin-ui/src/operations.tsx` `useWriteMember`、`useSetMemberSsoExempt` |
| 页头、双语资源与错误码白名单 | 已实现 | `web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`；`web/packages/admin-ui/src/internal/error-text.ts` |
| 页面声明的 `requires`（每条声明非空，元素类型 `FeatureName`） | 已实现 | `web/packages/admin-ui/src/routes.tsx` `adminRoutes`；`web/packages/admin-ui/src/route.ts` `AdminRoute` |
| 详情声明的权限码（`/tenants/:id` 带 `tenant.read`，`/audit/:id` 带 `audit.read`） | 已实现 | `web/packages/admin-ui/src/routes.tsx` `tenantAdminRoutes`、`auditAdminRoutes` |
| `AdminShell` 的 `hasFeature` 与包内特性判定上下文 | 已实现 | `web/packages/admin-ui/src/AdminShell.tsx` `AdminShell`；`web/packages/admin-ui/src/internal/features.tsx` `AdminFeatureProvider`、`useAdminHasFeature` |
| 页内控件按特性在场渲染（仪表盘、审计页操作者解析、账户详情、SSO 元数据刷新、成员 SSO 豁免） | 已实现 | `web/packages/admin-ui/src/DashboardPage.tsx` `DashboardPage`；`web/packages/admin-ui/src/internal/account-identity.tsx` `useAccountIdentity`；`web/packages/admin-ui/src/AccountsPage.tsx` `AccountsPage`、`AccountDetailWrites`；`web/packages/admin-ui/src/SsoPage.tsx` `SsoPage`；`web/packages/admin-ui/src/InvitationsPage.tsx` `ssoExemption` |
| 刷新动作的放置（选择器寻址的页在选择器行内，其余带刷新动作的平台管理面页面在页头）、读忙态带 `aria-busy` 而不置原生 `disabled` 且再次激活不发第二次请求 | 已实现 | `web/packages/ui-kit/src/components/RefreshButton.tsx` `RefreshButton`；`web/packages/admin-ui/src/internal/selector-row.tsx` `SelectorRow`；`web/packages/admin-ui/src/internal/tenant-scope.tsx` `TenantScope`；`web/packages/admin-ui/src/internal/account-selector.tsx` `AccountSelector` |
| 页面寻址取值为空时刷新动作呈不可用（可聚焦、`aria-disabled`）并以 `aria-describedby` 指向选择提示（会话页、权限页、邀请页）；代为操作页在租户为空时刷新动作保持可用 | 已实现 | `web/packages/admin-ui/src/SessionsPage.tsx` `SessionsPage`；`web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/ImpersonationsPage.tsx` `ImpersonationsPage` |
| 刷新动作重读该页描述页面主体且此刻启用的每一个读，同键的读只重读一次（平台权限页、设置页、仪表盘） | 已实现 | `web/packages/ui-kit/src/use-page-refresh.ts` `usePageRefresh`、`pageRefreshRead` |
| 刷新动作先 `reset` 本页描述页面主体的反馈作用域与页面标记，作用域写入在途时呈不可用（可聚焦、`aria-disabled`）（含租户名册行作用域的刷新世代） | 已实现 | `web/packages/ui-kit/src/use-page-refresh.ts` `usePageRefresh`；`web/packages/admin-ui/src/TenantRosterPage.tsx` `TenantRosterPage` |
| 会话页与租户详情页的写入反馈迁入反馈作用域，租户详情的重命名与启停落成功确认 | 已实现 | `web/packages/admin-ui/src/SessionsPage.tsx` `SessionsPage`；`web/packages/admin-ui/src/TenantDetailPage.tsx` `TenantDetailPage` |
| 平台权限页刷新后所选角色已不存在时清空选择并提示 | 已实现 | `web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`（`roleGone`） |
| 仪表盘近 24 小时活动的窗口起点随刷新动作、标签页重新可见与重新联网前移，旧数值保持到新值落定 | 已实现 | `web/packages/admin-ui/src/DashboardPage.tsx` `DashboardPage` |
| SSO 页行内元数据刷新的可见文字与可及名 | 已实现 | `web/packages/admin-ui/src/SsoPage.tsx` `SsoPage` |
| 审计查询页与仪表盘的更新时间与刷新完成播报 | 已实现 | `web/packages/admin-ui/src/internal/refresh-status.tsx` `RefreshStatus`；`web/packages/ui-kit/src/use-page-refresh.ts` `usePageRefresh` |
| 写入成功后失效它改变的每一个屏上可见的读 | 已实现 | `web/packages/admin-ui/src/operations.tsx` `adminOperations` |
| 组织管理面的声明表 `organizationAdminRoutes`（邀请与成员、SSO、角色与权限、设置、组织资料）与五个包装页（`organization-routes.tsx`、`organization-pages.tsx`） | 已实现 | `web/packages/admin-ui/src/organization-routes.tsx` `organizationAdminRoutes`；`web/packages/admin-ui/src/organization-pages.tsx` `OrganizationInvitationsPage`、`OrganizationSsoPage`、`OrganizationPermissionsPage`、`OrganizationSettingsPage`、`OrganizationProfilePage` |
| 组织资料页（只读身份卡、可编辑资料卡、显示名清空后回退名称、保存落地后经 `onTenantUpdated` 重读调用方租户表） | 已实现 | `web/packages/admin-ui/src/TenantProfilePage.tsx` `TenantProfilePage`；`web/packages/admin-ui/src/TenantProfileFields.tsx` `TenantProfileFields`；`web/packages/admin-ui/src/TenantProfileForm.tsx` `TenantProfileForm`；`web/packages/admin-ui/src/organization-pages.tsx` `OrganizationProfilePage` |
| 组织所有权卡（所有者陈列、仅所有者可见的转移请求与删除、转移对话框的成员搜索与一次确认、待确认状态行与取消、确认后重读资料并收掉控件、删除对话框的名称输入与一次确认、按写自身应答的拒绝分类、删除落地后经 `onOrganizationLeft` 离开组织并在落点展示成功文案） | 已实现 | `web/packages/admin-ui/src/TenantOwnership.tsx` `TenantOwnership`、`DeleteOrganizationDialog`；`web/packages/admin-ui/src/TenantProfilePage.tsx` `TenantProfilePage`；`web/packages/admin-ui/src/organization-operations.tsx` `useTenantOwnerPending`、`useTenantOwnerRequest`、`useTenantOwnerCancel`、`useTenantOwnerDelete` |
| 两侧所有权转移共用一个可搜索组合框的对话框与同一组文案键，都不列当前所有者，失败留在对话框里；取消待处理请求的确认写“保留请求” | 已实现 | `web/packages/admin-ui/src/internal/transfer-owner-dialog.tsx`；`web/packages/admin-ui/src/TenantOwnership.tsx`；`web/packages/admin-ui/src/internal/tenant-lifecycle.tsx` |
| 平台创建页与共享创建表单（`/tenants/new`，平台模式；客户端校验含标识域、显示名与网站界限） | 已实现 | `web/packages/admin-ui/src/TenantCreatePage.tsx` `TenantCreatePage`；`web/packages/admin-ui/src/routes.tsx` `tenantAdminRoutes`；`web/packages/org-create-ui/src/OrganizationCreateForm.tsx` `OrganizationCreateForm`；`web/packages/org-create-ui/src/validation.ts` `validateOrganizationCreateValues`、`isRejectedIdentifier` |
| 组织管理面的上下文与面包屑提供者（`OrganizationAdminProvider.tsx` 的 `OrganizationAdminProvider`、`OrganizationAdminBreadcrumb.tsx` 的 `OrganizationAdminBreadcrumbProvider`） | 已实现 | `web/packages/admin-ui/src/OrganizationAdminProvider.tsx` `OrganizationAdminProvider`、`useOrganizationAdminTenant`、`useOrganizationAdminProtectedRoles`；`web/packages/admin-ui/src/OrganizationAdminBreadcrumb.tsx` `OrganizationAdminBreadcrumbProvider`、`useOrganizationAdminBreadcrumbs` |
| 组织操作束（`organization-operations.tsx` 的 `OrganizationAdminOperations`、`organizationAdminOperations`）及其发布上下文 | 已实现 | `web/packages/admin-ui/src/organization-operations.tsx` `OrganizationAdminOperations`、`organizationAdminOperations`、`OrganizationAdminOperationsProvider`、`useOrganizationAdminOperations` |
| SSO 页的租户模式页面行为 | 已实现 | `web/packages/admin-ui/src/SsoPage.tsx` `SsoPage` |
| 组织安全与访问页（两项准入策略、平台强制只读、即时保存、按声明 `danger` 的关闭确认、受保护租户只读、行内反馈） | 已实现 | `web/packages/admin-ui/src/OrganizationSecurityPage.tsx` `OrganizationSecurityPage`、`SettingSwitchRow`；`web/packages/admin-ui/src/organization-pages.tsx` `OrganizationSettingsPage` |
| 组织设置页的设置拒绝文案（受保护、只读、平台强制、掩码写回） | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json`（`errors.settings.*`）；测试 `web/packages/admin-ui/src/internal/error-text.test.ts` |
| 组织角色与权限页（角色区、授权区、使用情况与可折叠的权限目录参考区） | 已实现 | `web/packages/admin-ui/src/OrganizationRolesPage.tsx` `OrganizationRolesPage`、`grantsLockNote`；`web/packages/admin-ui/src/internal/roles/RoleTable.tsx` `RoleTable`、`lockedReason`；`web/packages/admin-ui/src/internal/roles/RoleCreateForm.tsx` `RoleCreateForm`；`web/packages/admin-ui/src/internal/roles/RoleDescriptionPanel.tsx` `RoleDescriptionPanel`；`web/packages/admin-ui/src/internal/roles/RoleGrantsSection.tsx` `RoleGrantsSection`、`groupGrantable`；`web/packages/admin-ui/src/internal/roles/RoleUsageSection.tsx` `RoleUsageSection`；`web/packages/admin-ui/src/internal/roles/PermissionCatalogReference.tsx` `PermissionCatalogReference`、`groupCatalog`；`web/packages/admin-ui/src/internal/roles/PermissionName.tsx` `PermissionName`、`PERMISSION_GROUPS`、`permissionGroupOf`；`web/packages/admin-ui/src/organization-pages.tsx` `OrganizationPermissionsPage` |
| 组织角色页的选中行标记（`currentRowKey` 与“已选中”）、未选角色时以一句引导代替授权与使用情况、统一的行菜单与带危险标记的删除、使用情况的授予时间 `medium` | 已实现 | `web/packages/admin-ui/src/OrganizationRolesPage.tsx` `OrganizationRolesPage`；`web/packages/admin-ui/src/internal/roles/RoleTable.tsx` `RoleTable`；`web/packages/admin-ui/src/internal/roles/RoleUsageSection.tsx` `RoleUsageSection`；`web/packages/admin-ui/src/internal/row-action-menu.tsx` `RowActionMenu`、`RowAction`；`web/packages/admin-ui/src/internal/icons.tsx` `WarningIcon` |
| 组织角色页的成员页入口（仅在持有 `authn.membership.manage` 时渲染） | 已实现 | `web/packages/admin-ui/src/OrganizationRolesPage.tsx` `OrganizationRolesPage`（`memberHref`、`INVITATIONS_ROUTE_ID`）；`web/packages/admin-ui/src/internal/roles/RoleUsageSection.tsx` `RoleUsageSection` |
| 平台权限页只服务平台管理面（角色描述、服务端权限码、保留绑定与账户查询） | 已实现 | `web/packages/admin-ui/src/PermissionsPage.tsx` `PermissionsPage`、`PermissionLabel` |
| 组织管理面的入口派生 | 已实现 | `starters/demo/web/src/organization-admin.ts` `useOrganizationAdminAdmission`、`useOrganizationAdminPermission` |
| 组织管理面的成员与邀请页（单路由、成员在前、成员搜索防抖、角色筛选写入 URL、两表游标分页、邀请默认筛选待接受、服务端 state、终态时间与无终态操作、邀请角色下拉与越权预检、按邀请 id 重发、只有持有链接的面板关闭才确认） | 已实现 | `web/packages/admin-ui/src/OrganizationMembersPage.tsx` `OrganizationMembersPage`；`web/packages/admin-ui/src/internal/use-debounced-value.ts` `useDebouncedValue`；`web/packages/admin-ui/src/internal/cursor-pager.tsx` `CursorPager`；`web/packages/admin-ui/src/internal/status-tag.tsx` `StatusTag`；`web/packages/admin-ui/src/organization-pages.tsx` `OrganizationInvitationsPage` |
| 组织成员与邀请页：邀请区分“发出邀请”与“邀请记录”两个小节与两个反馈作用域、新组织的空态探测读、地址冲突标在邮箱字段、一次性面板的首行与单独成行的风险提示、成员面板以成员名为标题、来源列 `medium`、框内清除按钮 | 已实现 | `web/packages/admin-ui/src/OrganizationMembersPage.tsx` `OrganizationMembersPage`；`web/packages/admin-ui/src/internal/invitation-link-panel.tsx`；`web/packages/admin-ui/src/internal/member-panel.tsx` `MemberPanel` |
| 平台成员与邀请页改用共享的成员卡、成员面板、邀请小节与一次性面板，成员在前、邀请在后；平台模式的成员面板按角色读定档、带企业单点登录豁免；直接添加成员不再手写来源 | 已实现 | `web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/internal/member-section.tsx`；`web/packages/admin-ui/src/internal/invitation-sections.tsx`；`web/packages/admin-ui/src/internal/member-panel.tsx` `MemberPanel` |
| 成员管理面板（三档角色权限、绑定前防提权、停用／恢复、移除的一次确认与勾选、面板内统一反馈） | 已实现 | `web/packages/admin-ui/src/internal/member-panel.tsx` `MemberPanel`；`web/packages/admin-ui/src/internal/member-section.tsx` `roleTierOf`；`web/packages/admin-ui/src/organization-operations.tsx` `useTenantAccountBindings`、`useTenantRoles`、`useTenantGrants`、`useTenantBindRole`、`useTenantUnbindRole`、`useWriteMember`、`useRemoveMember` |
| 邀请状态与状态筛选（两页都读服务端 `state`，不按本机时钟派生；筛选值原样交给服务端） | 已实现 | `web/packages/admin-ui/src/internal/invitation-status.ts` `InvitationStatus`、`InvitationStatusFilter`、`INVITATION_STATUS_FILTERS`、`statusLabel`、`statusTone`、`terminalNote`、`remainingText`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/OrganizationMembersPage.tsx` `OrganizationMembersPage` |
| 共享状态标签（成员表与邀请表同一组件，终态可带时间脚注；待接受 `info`、已接受 `success`、已过期与已撤销 `default`） | 已实现 | `web/packages/admin-ui/src/internal/status-tag.tsx` `StatusTag`、`StatusTone`；`web/packages/admin-ui/src/OrganizationMembersPage.tsx` `OrganizationMembersPage`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage` |
| 邀请邮件投递三态与一次性链接关闭确认（只有持有链接的面板关闭才确认；两个邀请页面） | 已实现 | `web/packages/admin-ui/src/OrganizationMembersPage.tsx` `OrganizationMembersPage`；`web/packages/admin-ui/src/internal/invitation-link-panel.tsx` `InvitationLinkPanel`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `invitations.issued.delivery.*` |
| 账户、会话、短信模板、SSO 与服务账户页的确认按钮写动作、SSO 行菜单危险项、停用账户与停用服务账户的确认、新建面板放弃确认的“继续编辑”、关闭一次性密钥确认的“继续查看”、给服务账户绑定含高危权限角色前的确认、确认对话框退场期间保留最后一次的内容 | 已实现 | `web/packages/admin-ui/src/AccountsPage.tsx` `AccountDetailWrites`；`web/packages/admin-ui/src/ServiceAccountsPage.tsx` `ServiceAccountsPage`；`web/packages/admin-ui/src/internal/service-account-roles.tsx`；`web/packages/admin-ui/src/SsoPage.tsx` `SsoPage`；`web/packages/admin-ui/src/internal/confirm.tsx` `PendingConfirmDialog` |
| `authn.cannot_suspend_self` 与最后一名管理员冲突的失败文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `errors.authn.cannot_suspend_self`、`members.cannotSuspendSelf`、`members.lastAdminConflict`；`web/packages/i18n/src/platform-errors/locales/zh-CN.json`、`en-US.json` |
| `authn.cannot_delete_self`、`authn.cannot_disable_self` 的失败文案 | 已实现 | `web/packages/admin-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/admin-ui/src/locales/zh-CN.json`、`en-US.json` `errors.authn.cannot_delete_self`、`errors.authn.cannot_disable_self`；`web/packages/i18n/src/platform-errors/locales/zh-CN.json`、`en-US.json` |
| 绑定／解绑成功后同时失效成员读（角色列与面板不互相落后），成员读保留上一页直到新页落定 | 已实现 | `web/packages/admin-ui/src/organization-operations.tsx` `organizationAdminOperations`、`invalidateTenantMembers`；`web/packages/admin-ui/src/operations.tsx` `useMembers`（`keepPreviousPageWithinTenant`，`src/internal/keep-previous-page.ts`） |
| 成员与邀请两页的确认按钮写动作（重发邀请、撤销邀请、解绑角色、停用成员、恢复成员），恢复成员与重发邀请用默认色调，邀请行菜单的“撤销”是危险项 | 已实现 | `web/packages/admin-ui/src/internal/member-panel.tsx` `MemberPanel`；`web/packages/admin-ui/src/internal/invitation-sections.tsx`；`web/packages/admin-ui/src/InvitationsPage.tsx` `InvitationsPage`；`web/packages/admin-ui/src/OrganizationMembersPage.tsx` `OrganizationMembersPage` |
