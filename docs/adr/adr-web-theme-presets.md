# 主题预设是纯数据的 token 覆写，效果由 ui-kit 映射，预设不承载组件覆盖

## 背景

token 树是一棵默认树加一次深合并，层数与层名由调用方决定；白标已有项目层与租户层，但没有成品风格，也没有供用户切换的通道。同一模板服务不同客户，视觉风格是客户之间的一类差异。

随包的每一套预设都要在渲染它的各包里审查与测试：各包的测试按随包货架逐套断言，随包风格每多一套，这份成本就多一份。

表面系统已把填充、描边、模糊与阴影收进语义表面 token，并经主题映射绘制（[ADR-web-surface-system](adr-web-surface-system.md)）。风格只能建立在它之上，不能另造一套效果机制。断点与层级不是风格：`md` 与 MUI（[REF-mui](../references.md)）默认相等是布局契约，层序被侧边面板与对话框依赖。

`@speed/tokens` 的运行时导出只有 `defaultTokens` 与 `deepMerge`，不认识任何具名风格；风格数据需要另一个归宿。

## 考虑过的选项

### 把预设并入 `@speed/tokens`

**否决**：tokens 是机制（一棵默认树加一次合并），层数与层名由调用方决定；让机制认识具名风格，每新增一套风格都要改平台包，运行时导出也不再只有两个符号。

### 预设直接携带 MUI `components` 覆盖

**否决**：效果映射是适配器的事。预设与主题工厂成为两个效果来源，彼此漂移；预设里的 `components` 也到不了 `useTheme()` 与宿主组件，读取方拿到两个不一致的答案。

### 在 `ui-kit` 里加一个风格开关

**否决**：风格是 token 的取值，不是主题工厂的模式开关。开关与 token 成为两个来源，传了 token 却没传开关的宿主得到不一致的结果。

### 随包提供只在圆角、阴影、行高、间距与主色上偏离默认的风格

例如传统管理后台、时尚产品页与信息密集型的观感。

**否决**：这类风格与默认的区分度小，每一套却都带来背景所述逐包的审查与测试成本。

### 独立纯数据包承载预设，`ui-kit` 负责合并、映射与切换

**采纳**，见决策。

## 决策

采纳：**新建 `@speed/theme-presets` 纯数据包，每个预设是一份 `TokensOverride`；`ui-kit` 在项目层之前叠加预设层，并把新增的设计取值映射到组件；效果映射不写进预设。**

- 与 `@speed/tokens` 同层同性质：只有数据与类型，不 import React，不 import MUI，只 `import type { TokensOverride }`，没有运行时依赖。
- 预设可改的段排除 `breakpoints` 与 `zIndex`（`ThemePresetTokens = Omit<TokensOverride, 'breakpoints' | 'zIndex'>`），由类型排除并有测试守住随包预设。
- 装配层序从低到高为 `defaultTokens`、预设、`projectTokens`、`tenantOverrides`：客户品牌色与项目级 token 压过预设，租户层最高。
- `AppThemeProvider` 新增 `presets` 与 `defaultPreset`，新增 `useAppThemePreset()`；`createAppTheme` 的签名不变。活动预设是 provider 的局部状态，与明暗模式正交；`presets` 缺席或为空时不叠预设层；`defaultPreset` 不在列表内时取列表第一项，不抛错；没有 provider 时读取抛错。
- 纯附加的 token 扩展：表面角色的 `opacity`（0～1）与深色对应字段 `fillDark`、`opacityDark`、`borderColorDark`、`backdropFilterDark`，模态遮罩 `surface.backdrop`（`color`、`backdropFilter` 及其深色对应字段），表面角色的光泽 `sheen` 与 `sheenDark`（`rim`、`shade`、`gloss`、`glow`）和边缘折射 `refraction`（像素数），嵌套卡片 `surface.nested`（字段逐项覆盖 `container`），排版的 `textGlow`（`text-shadow` 值），背景的 `canvas`（明暗各一套 `from`/`to` 色标，每套可带一列 `{ color, x, y, radius }` 光斑）。这些字段缺席时默认树逐字节不变。深色模式先取 `…Dark` 字段，缺席取共用字段；选出的 alpha 乘在已按模式解析的填充色上；`canvas` 只接受两套色标与按结构给出的光斑，不接受任意 CSS 背景与图片，是表面系统“不引入背景图”边界的有意延伸。
- 新增取值的映射归 `ui-kit` 适配器：表面解析按模式选字段，选出的 alpha 小于 1 时把填充色转成对应 alpha 的 rgba，非十六进制颜色原样保留；给了 `fillDark` 的角色，其 Paper 槽在深色模式不叠 MUI 的 elevation 提亮；`surface.backdrop` 按模式落到可见遮罩（`MuiBackdrop` 的根），`invisible` 的遮罩不受影响；光泽的亮边、暗边与内发光落成排在外投影前的内阴影，光泽落成纸面顶部渐隐的背景图；嵌在 raised 表面里的 outlined 卡片取 `surface.nested`，不加背景滤镜；折射经 `AppThemeProvider` 在 Chromium 上渲染的 SVG 位移滤镜接在背景滤镜之后，其余浏览器保留原来的模糊；`prefers-reduced-transparency: reduce` 时半透明或带滤镜的角色取合成好的实色，光斑、光泽、折射与遮罩模糊一并去掉；`MuiCssBaseline` 的 body 背景色取 `surface.page.fill`（缺省等于 `palette.background.default`，对现有宿主是 no-op）；`textGlow` 落到 body 的 `text-shadow`；`canvas` 落到 body 的 `background-image` 与 `background-attachment: fixed`，浅色取 `canvas.light`、深色取 `canvas.dark`，光斑是叠在线性渐变之上的径向渐变层。模糊、描边与阴影仍由表面映射绘制；阴影槽的值本是完整的 `box-shadow`，多层取值（含 `inset` 高光）不需要新映射。
- 随包预置基线 `classic`（经典），以及与基线有质的区别的 `glass`（半透明的玻璃表面）与 `ascii`（等宽字形的终端观感）。预设不持有文案，显示名归宿主 i18n；包不注册命名空间，也不 import i18n。
- 切换入口在用户设置页，不占外壳 chrome；`account-ui` 交付受控的 `AppearanceSection`，预设列表与显示名由宿主提供。
- `ui-kit` 对 `@speed/theme-presets` 是类型依赖（只 `import type { ThemePreset }`），预设数据不打进运行时；`package.json` 声明该依赖，构建的 filter 链加入该包。

## 后果

- 客户新增一种风格 = 写一份 `ThemePreset` 数据交给装配，平台包不变；随包预置只是随包交付的起点。
- 随包不带更硬朗、更柔和或更紧凑的观感：需要它们的客户自写预设数据，并自行承担它的审查与测试。
- 预设改不了 `breakpoints` 与 `zIndex`：这两者是布局与层叠的功能契约，需要改它们的需求不是风格需求。
- 预设不携带组件覆盖：新效果的落点是主题工厂与适配器，不是预设；这是表面系统“整体换风格只改一处”的延续。
- 预设层位于项目层之下：客户品牌色始终压过预设，预设对主色与强调色的取值在那些客户处不显现。
- 半透明与画布的对比度由预设作者负责：半透明填充按该模式选出的填充与 alpha，逐个组件合成到它实际落上的底色上取最坏值，其中页面一层是画布的两个色标、各光斑的中心色与页填充，嵌套卡片落在卡片与对话框上，菜单还会落在卡片与嵌套卡片上，对话框与临时抽屉只压在遮罩上，光泽按顶边最浓处计入；正文对比度仍须不低于 4.5:1，明暗两套各算一次。
- 模态遮罩 `surface.backdrop` 不承载内容，没有描边、层级与继承槽，不是 [ADR-web-surface-system](adr-web-surface-system.md) 意义上的表面：它不进闭合的角色集，不触发该记录“出现四个角色覆盖不了的表面”的失效条件。嵌套卡片 `surface.nested` 是 `container` 角色的一档：字段逐项覆盖 `container`，没有自己的继承槽，同样不进角色集、不触发该失效条件。
- 改变间距基数的预设会改变所有按 `spacing` 计算的尺寸；触摸目标下限由外壳与控件自身保证，窄栏宽度取 `max(theme.spacing(7), 44)`（见 [ADR-web-shell-layout-variant](adr-web-shell-layout-variant.md)），不由预设重新裁定。
- 预设显示名不在包内：新增预设时宿主须补语言包条目；未补时显示名没有来源。
- 活动预设是 provider 的局部状态，不进 URL、不进会话；刷新后的恢复由宿主的设备存储完成，部署配置的默认只作用于没有设备选择的访问。
- 新增的 token 字段都是可选字段，缺席时默认树与主题逐字节不变；`defaultTokens` 仍深度冻结。

## 失效条件

- MUI 原生提供主题预设机制，或半透明表面与画布渐变可由主题接口直接表达：本包的适配器映射与 token 扩展随之收缩。
- 客户的风格需求需要改动断点、层级或组件覆写才能满足：“预设只承载设计取值”的边界不再成立，重新裁定预设可改的段。
- 随包预设无法在明暗两种模式下同时满足对比度下限：表面系统需要新的合成能力，而不是在预设里补颜色。
