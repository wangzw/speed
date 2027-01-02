# tokens

tokens 是设计取值的数据层，位于依赖图的地板，被 ui-kit 的主题工厂取用。它拥有默认 token 树 `defaultTokens`、唯一一个不修改入参的合并函数 `deepMerge`，以及各段的取值类型。它不成主题、不出样式表、不认识[租户](../../../glossary.md)与品牌，也不含运行期依赖与宿主可见文本。进入职责清单前的心智模型只有一句：一棵不可变的默认树加一个纯合并，层数与层名由调用方决定。

## 职责

把平台的设计取值（语义配色、表面语义、字体栈与字号、间距基数、圆角、断点、层级、阴影）作为**纯数据**交付：一棵默认 token 树 `defaultTokens`，加唯一一个不修改入参的覆写方式 `deepMerge`。使用方在这棵树上叠加自己的差异层，得到一份新的 token 树，交给 `ui-kit` 的主题工厂建成 MUI（[REF-mui](../../../references.md)）主题。

运行时**刻意只有这两个符号**，其余导出全是类型：token 作者与主题适配器因此拿到完整的编译期结构，而不为此背任何运行时代价。

白标分层由调用方用 `deepMerge` 的多层入参表达：`deepMerge(defaultTokens, projectTokens, tenantOverrides)`，靠后的层覆盖靠前的层。本包只定义“一棵树加一个合并”，**层数与层名由调用方决定**（内置默认、项目、租户），分层这一事实不在这里固化。

### 非职责

- **不成主题，不出样式表。** 本包不 import React，不做 CSS-in-JS，不产出 MUI 主题对象。token 如何变成 MUI 主题（阴影数组的插值、中性色阶到 `palette.grey` 的映射、字号到排版角色的指派）是 `ui-kit` 主题工厂的适配决策，见 [ui-kit](design-web-ui-kit.md)。本包不预先替它做这类导出。
- **不认识租户、项目、品牌。** 分层的名字、层数、每一层由谁提供，都在调用方；本包只提供合并机制。
- **不含运行期依赖，也不含宿主可见文本。** 本包不登记语言资源，不渲染任何文案，因而不参与前端的语言协商。
- **不产出布局与组件。** 断点是取值，不是排版行为；把断点用成响应式规则是使用方的事。

## 外部接口契约

### 交付的符号

```ts
export const defaultTokens: SpeedTokens
export function deepMerge<T extends object>(base: T, ...overrides: Array<DeepPartial<T>>): T

export type SpeedTokens        // 完整 token 树
export type TokensOverride     // DeepPartial<SpeedTokens>
export type DeepPartial<T>     // 递归可选；数组与函数是叶子
// 外加各段的取值类型（颜色、表面、排版、间距、圆角、断点、层级、阴影）
```

**`deepMerge` 的契约，约束的主体是每一次调用**：

- 不改任何入参。写时复制：未被覆写触及的分支按标识与 `base` 共享，被触及的分支重建为新对象，归该结果独有。
- 结果是 `base` 的忠实副本：`base` 的每个自有键都留在结果里，即使其值为 `undefined`：一次覆写省略某个键，不会让该键从结果中消失。
- 覆写里的 `undefined` 值被跳过，一次局部覆写不会把一个 token 抹空。其余任何值（含 `null`）整体替换。
- 同一个键上两个纯对象递归合并；其余一律替换。
- 覆写按入参次序生效，靠后者胜，每一层叠加在前一层的结果上。
- 每个键经 `Object.defineProperty` 落为自有数据属性：`__proto__` 这类恶意键既不能改动结果的原型，也不被静默丢弃：它被定义为不可枚举，深合并后仍可从结果读出，但任何基于 `[[Set]]` 的拷贝（如 `Object.assign`）都带不走它。

**`defaultTokens` 的契约**：装配时深度冻结。不可变性由运行期强制，而不只由类型声明：经 `defaultTokens` 本身，或经一次合并结果中与它按标识共享的分支写值，在严格模式下抛错，而不会静默污染每一层覆写都从它出发的那棵树。`SpeedTokens` 的每个字段都是 `readonly`。

**覆写结构错误是编译期错误**：`TokensOverride` 由 `SpeedTokens` 派生，未知的段、错误的取值种类、用对象覆写字符串都在类型检查时报出，由测试里的 `@ts-expect-error` 行钉住。

### MUI 对齐口径是承诺

`breakpoints.values`、`zIndex.values` 与间距基数**有意等于 MUI 主题的默认值**，并由测试对着**安装的 MUI 主题本身**钉住（测试经仅开发期的 `@mui/material` 依赖 import MUI 的真 `createTheme`，与本包出不出运行期依赖无关）。`shape.borderRadius` 是记录在案的例外：token 出 8，MUI 默认为 4，这一偏离本身被钉住，MUI 的默认一旦收敛到该值测试即失败。参照物从不是树内抄下的期望值：抄来的期望只能与它抄自的 token 一致。

### 对外接口

`defaultTokens`、`deepMerge`、`SpeedTokens` 及其各段类型的字段名与结构，以及 MUI 对齐口径，是使用方（`ui-kit` 主题工厂、取用原始取值的应用）据以编写的接口。变更按 TypeScript 的源码语义分类：新增导出、新增可选字段是源码兼容的；删除导出或字段、改既有导出或字段的含义或名、改签名（参数或返回类型），是不兼容变更。把必选与可选互转按位置判：输入位（宿主提供的 prop 或参数）放宽兼容、收紧不兼容；输出位（宿主读取的返回类型或结果字段）相反：放宽为可选使读出的值成为 `T | undefined`，strictNullChecks 下只有在要求 `T` 处使用它的消费者无法编译（对可能为 undefined 的值做成员访问报 TS18048，赋给 `T` 或传入要求 `T` 的形参报 TS2322/TS2345），仅转发或在宽松处使用（模板串、比较、`??`、可选链）的消费者仍编译，故可能破坏消费者、是不兼容变更。MUI 大版本升级若改了默认值，本包的对齐测试指名要重新裁定哪一条，而不是放宽测试。

## 依赖

本包**零运行期依赖**：任何加进来的依赖都会落进每个使用方的产物，因此合并行为若需要一个新的辅助函数，在本包内写（小而测得），而不是引入一个库。

仅开发期依赖 `@mui/material`，只用于让对齐测试对着 MUI 安装版本的真默认值比较；本包不发布它，也不在源码里 import 它。

本包不依赖任何同族前端包：它是前端依赖图的地板，其余包（`i18n`、`ui-kit`）读它，方向到这里终止。

## UML 图

图给出 `SpeedTokens` 的段划分与运行时符号的位置。图里画不出的约束：每个段字段都是 `readonly`，装配后的整棵树深度冻结；`SurfaceRoleTokens` 的每个字段可选，共用字段缺省表示继承既有槽；默认树给 `container`、`overlay`、`header` 写了 `fillDark`，这三处只覆写 `fill` 或 `opacity` 的覆写层深色仍取默认的实色填充，要改深色就写 `fillDark`，默认树没给的 `…Dark` 字段缺省时深色沿用同名共用字段（见核心数据结构）；`ColorTokens.neutralDark` 与 `SemanticColor.lightDark` 同样可选，默认树两者都给出，只覆写 `neutral` 或 `light` 的覆写层深色仍取默认值，要改深色就写对应的 `…Dark` 字段，缺这两个字段的树深色才沿用 `neutral` 与 `light`；`opacity` 与 `opacityDark` 只作用于已解析的 `#RRGGBB` 填充，其它 CSS 颜色原样保留；`SurfaceTokens.backdrop` 与 `SurfaceBackdropTokens` 的每个字段都可选，默认树不含 `backdrop`；`SurfaceTokens.nested` 与角色的 `sheen`、`sheenDark` 同样可选，默认树都不含，`sheenDark` 在深色模式整体替换 `sheen`，不逐字段回落；`typography.textGlow` 与 `color.background.canvas` 同样缺席即无声明；`DeepPartial` 把数组与函数当叶子（整体替换，不逐项合并），token 树里唯一的数组是画布光斑列表 `spots`，覆写层给出它就整体换掉下层的列表，树不含函数，辅助函数是泛型的因而必须如此；`deepMerge` 的层数是变参，图上的入参只是当次调用。

```mermaid
classDiagram
    class SpeedTokens {
        +color ColorTokens
        +typography TypographyTokens
        +spacing SpacingTokens
        +shape ShapeTokens
        +breakpoints BreakpointTokens
        +zIndex ZIndexTokens
        +shadows ShadowTokens
        +surface SurfaceTokens
    }
    class SurfaceTokens {
        +page SurfaceRoleTokens
        +container SurfaceRoleTokens
        +overlay SurfaceRoleTokens
        +header SurfaceRoleTokens
        +backdrop SurfaceBackdropTokens
        +nested SurfaceRoleTokens
    }
    class SurfaceRoleTokens {
        +fill string
        +fillDark string
        +opacity number
        +opacityDark number
        +borderColor string
        +borderColorDark string
        +borderWidth number
        +elevation number
        +backdropFilter string
        +backdropFilterDark string
        +sheen SurfaceSheenTokens
        +sheenDark SurfaceSheenTokens
        +refraction number
    }
    class SurfaceSheenTokens {
        +rim string
        +shade string
        +gloss string
        +glow string
    }
    class SurfaceBackdropTokens {
        +color string
        +colorDark string
        +backdropFilter string
        +backdropFilterDark string
    }
    class ColorTokens {
        +semantic SemanticPalette
        +neutral NeutralScale
        +neutralDark NeutralScale
        +divider string
        +dividerDark string
        +action 明暗各一对禁用色
    }
    class SemanticColor {
        +main string
        +light string
        +lightDark string
        +dark string
        +contrastText string
    }
    class defaultTokens
    class deepMerge {
        +deepMerge(base, ...overrides) T
    }
    class TokensOverride {
        <<type>>
    }
    SpeedTokens *-- ColorTokens
    SpeedTokens *-- TypographyTokens
    SpeedTokens *-- SpacingTokens
    SpeedTokens *-- ShapeTokens
    SpeedTokens *-- BreakpointTokens
    SpeedTokens *-- ZIndexTokens
    SpeedTokens *-- ShadowTokens
    SpeedTokens *-- SurfaceTokens
    SurfaceTokens *-- SurfaceRoleTokens
    SurfaceTokens *-- SurfaceBackdropTokens
    SurfaceRoleTokens *-- SurfaceSheenTokens
    ColorTokens *-- SemanticColor
    defaultTokens ..> SpeedTokens : 类型为
    deepMerge ..> defaultTokens : base
    deepMerge ..> TokensOverride : overrides
```

## 核心数据结构

| 概念 | 类型 | 说明 |
|---|---|---|
| token 树 | `SpeedTokens` | `color`、`typography`、`spacing`、`shape`、`breakpoints`、`zIndex`、`shadows`、`surface`；每个字段 `readonly` |
| 覆写结构 | `TokensOverride` | `DeepPartial<SpeedTokens>`，一次覆写能写到的最深结构 |
| 递归可选 | `DeepPartial<T>` | 对象递归可选；数组与函数是叶子，覆写整体替换 |
| 默认树 | `defaultTokens` | 由各段装配成的单棵树，装配时深度冻结 |
| 合并辅助函数 | `deepMerge` | 基加若干覆写层，纯函数，见外部接口契约 |

**各段的取值结构**（摘要，详细字段在代码与各段模块）：

| 段 | 结构 |
|---|---|
| `color` | `semantic` 为若干语义角色，每个角色带 `main`/`light`/`dark`/`contrastText` 与可选的 `lightDark`：`main` 是浅色表面上的色调、`light` 是浅色调（浅色模式下提示组件的文字色与描边变体的描边由它派生）、`lightDark` 是深色模式的角色色调、`dark` 是最深的一档、`contrastText` 是落在 `main` 上的文字色；`neutral` 为数值色阶，`neutralDark` 可选，是深色模式读取的色阶；`text`/`background`/`divider`；`dividerDark` 可选，给出深色模式的分隔线与表格行线颜色；缺席时深色的 `palette.divider` 回落到中性色阶 700，而分隔线与表格行线的规则色回落到 `alpha(text.primary, 0.16)`（见 [ui-kit](design-web-ui-kit.md) 的分隔线一节）；`background.canvas` 可选，按明暗两模式各给一对渐变止色 `{from, to}`，每种模式可另带光斑列表 `spots`；`action` 可选，按明暗两模式各给一对不可用控件的颜色 `{disabled, disabledBackground}`：前者是文字、图标与轮廓色，后者是实心控件的填充 |
| `typography` | `fontFamily.sans`/`mono`（拉丁优先、附 CJK 回退）、`fontSize` 命名步、`fontWeight` 命名权重、`lineHeight`、`letterSpacing`；可选 `textGlow`（正文 `text-shadow` 值） |
| `spacing` | `unit`，布局间隙为它的整数倍 |
| `shape` | `borderRadius` 是基础圆角，表面、按钮、标签等都取它；`controlRadius` 可选，是输入控件（文本框、下拉选择一类）的圆角；`nestedRadius` 可选，是嵌在另一个 raised 表面里的 outlined 卡片（嵌套卡片）的圆角；这两项缺席时都取 `borderRadius`，默认树都不写 |
| `breakpoints` | `values`，若干命名断点 |
| `zIndex` | `values`，槽名与 MUI 同名 |
| `shadows` | 按高度槽名给出的完整 `box-shadow` 值，可含多层，含 `inset` 层 |
| `surface` | `page`、`container`、`overlay`、`header` 四个语义角色，每个角色可带 `fill`/`opacity`/`borderColor`/`borderWidth`/`elevation`/`backdropFilter`，其中 `fill`、`opacity`、`borderColor`、`backdropFilter` 各有深色对应字段 `fillDark`/`opacityDark`/`borderColorDark`/`backdropFilterDark`；字段全部可选，缺省继承既有槽；角色另可带 `sheen` 与 `sheenDark`，各是一组 `{ rim, shade, gloss, glow }`；另有可选的 `backdrop`，给出模态遮罩的 `color`/`colorDark`/`backdropFilter`/`backdropFilterDark`，以及可选的 `nested`，给出嵌在另一个 raised 表面里的 outlined 卡片 |

### 表面段

**表面段的字段缺省即继承。** `surface` 的每个角色只为“主题需要加重的那几项”留位：`fill`、`opacity`、`borderColor`、`borderWidth`、`elevation`、`backdropFilter` 及其深色对应字段全部可选，缺省值不是写死的颜色，而是表示“沿用主题本来读取的那个槽”：`page` 继承 `color.background.default`，`container` 与 `overlay` 继承 `color.background.paper`，边框继承 `color.divider`，`header` 浅色继承 `color.neutral` 的 50，深色继承深色色阶（`color.neutralDark`，缺席时为 `color.neutral`）的 900。因此共用字段不携带表面颜色字面量：只覆写 `background.paper` 的项目，浅色表面取值不会改变。缺省槽的解析由 [ui-kit](design-web-ui-kit.md) 主题工厂完成，本包只陈述这份继承契约。默认值为 `page: {}`、`container: { borderWidth: 1, fillDark }`、`overlay: { fillDark }`、`header: { fillDark }`，不含 `backdrop`：容器、浮层与表头在深色模式下取实色填充，给了 `fillDark` 的角色不叠 MUI 的 elevation 提亮，对话框与菜单的纸面因此是确定的颜色。这三个深色填充是字面量，不随 `neutralDark` 移动；只覆写这三个角色 `fill` 或 `opacity` 的预设与覆写层深色仍取它们，`opacity` 乘在实色填充上，要改深色或换深色色阶就写 `fillDark`；`elevation` 缺省时保留各 MUI 组件自身的层级，不被拉平；表面圆角复用 `shape.borderRadius`，表面段不带圆角字段，嵌套卡片与输入控件的圆角另由 `shape` 段可选的 `nestedRadius` 与 `controlRadius` 给出，缺席时都即 `shape.borderRadius`。语义分层与主题映射的决策见 [ADR-web-surface-system](../../../adr/adr-web-surface-system.md)。

**取值随底色明暗而变的字段各带一个深色对应字段。** `fill`、`opacity`、`borderColor`、`backdropFilter` 决定表面在底色上合成出来的样子，各有一个可选的 `fillDark`、`opacityDark`、`borderColorDark`、`backdropFilterDark`；`borderWidth` 与 `elevation` 是几何取值，与模式无关，不带深色字段。取值次序逐字段独立：深色模式先取合并后的树里的 `…Dark`，缺席时取同名共用字段，再缺席时继承既有槽；浅色模式只读共用字段。默认树没给 `…Dark` 的字段，共用字段既是浅色取值，也是深色取值，两种模式只需一套取值的预设不必写对应的 `…Dark`；默认树给了 `container`、`overlay`、`header` 的 `fillDark`，这三处只写 `fill` 或 `opacity` 不写 `fillDark` 的预设，深色仍取默认的实色填充，`opacity` 乘在它上面。一份填充加一份 alpha 无法同时服务两种模式：深色的继承纸色（深色色阶 800）比画布暗，半透明合成后与画布分不开，深色面需要比画布亮的低 alpha 浅色填充，浅色面需要的 alpha 则高得多。上层只覆写共用字段时，下层（默认树或预设）给出的 `…Dark` 仍在深色模式生效；要同时改两种模式，两个字段都要写。

**`opacity` 是填充色的 alpha。** 它与 `opacityDark` 都取 0～1，缺省为 1（不透明）。主题适配器把按模式选出的 alpha 乘在**按模式选出并解析好的**填充色上：填充是 `#RRGGBB` 时转成同色相的 `rgba(...)`；填充不是六位十六进制时原样保留，与主题工厂其它颜色派生的口径一致。

**遮罩是表面段的可选字段，不是表面角色。** `surface.backdrop` 描述模态弹层打开时铺在页面之上、弹层之下的那一层：`color` 是一个完整的 CSS 颜色，透明度由颜色自带；`backdropFilter` 是 CSS `backdrop-filter` 的值；`colorDark`、`backdropFilterDark` 是两者的深色对应字段，取值次序与表面角色相同。遮罩不承载内容，没有描边与层级，也没有可继承的主题槽，因此不进闭合的角色集。整个字段缺席时主题不改 MUI 的遮罩；字段给出而某一项按模式选不出取值时，该项沿用 MUI 的缺省。映射与“只作用于可见遮罩”的规则归 [ui-kit](design-web-ui-kit.md)。

**光泽描述表面捕到的光。** 角色的 `sheen` 是 `{ rim, shade, gloss, glow }`，各项都是可选的 CSS 颜色：`rim` 是沿上内缘的 1px 亮边，`shade` 是沿下内缘的 1px 暗边，`gloss` 是顶边的光泽色，向下到一半高度渐隐为透明，`glow` 是沿四周内缘的柔和内发光，向内 12px 渐隐。`sheenDark` 在深色模式整体替换 `sheen`，不逐项回落：深色的光泽常常只能要亮边、暗边与内发光这类边缘光，浅色的 `gloss` 落到深色表面上会抬高合成色、压低浅色文字的对比度，逐项回落会把它带进深色。缺席的项不绘制。

**折射是几何取值。** 角色的 `refraction` 是边缘折射的像素数：表面最外缘的背景向内位移这么多像素，到宽、高的十分之一处减为零。它排在背景滤镜之后，只在角色有背景滤镜、浏览器能在 `backdrop-filter` 里渲染 SVG 滤镜时生效；与 `borderWidth`、`elevation` 一样与模式无关，不带深色字段。

**嵌套卡片是表面段的可选字段，不是表面角色。** `surface.nested` 描述嵌在另一个 raised 表面（outlined 卡片、对话框、抽屉或弹出层）里的 outlined 卡片，类型与表面角色相同：它的字段逐项覆盖 `container` 角色的同名字段，未写的字段沿用 `container`。嵌套卡片从不加背景滤镜，外层的模糊里不叠第二层模糊，与表头“不叠第二层”的做法一致；层级由它自己的填充、透明度与阴影拉开。整个字段缺席时嵌套卡片与任何 `container` 一样绘制。选择器与映射归 [ui-kit](design-web-ui-kit.md)。

**深色模式的角色色调与色阶取颜色段的深色对应字段。** ui-kit 的主题工厂在深色模式下把 `main` 与 `light` 都取角色的 `lightDark`，缺席时取 `light`，悬停填充由该色调向白色派生；深色的背景、正文、分隔线的回落色、语义角色的 `contrastText`、表头底色与 `palette.grey` 读 `neutralDark`，缺席时读 `neutral`。取值次序与表面段的 `…Dark` 字段相同：共用字段 `light`、`neutral` 是浅色取值，合并后的树缺对应的 `…Dark` 时也是深色取值。一套色阶无法同时服务两种模式：浅色要的是衬白色表面的浅色页面与看得见的描边，深色要的是一组由暗到亮的表面，两端的色相与间距都不同。默认树两组深色字段都给出，因此只覆写共用字段的预设与覆写层深色仍取默认值：给品牌换色只覆写 `main` 或 `light` 时，深色仍取默认的 `lightDark`，要改深色就写 `lightDark`；覆写 `neutral` 的预设要写自己的 `neutralDark`。

### 页面画布与文字辉光

`color.background.canvas` 与 `typography.textGlow` 是另外两处纯附加的设计取值，都由主题适配器映射到页面的 body 上。

- **画布按模式各带一套止色。** `canvas` 是 `{ light: { from, to }, dark: { from, to } }`，浅色模式取 `light`、深色取 `dark`，映射为 `linear-gradient(160deg, from, to)` 与 `background-attachment: fixed`。两套色标是必需的结构：一套色标无法同时在明暗两种页面上保持可读。缺席即不渲染渐变。
- **光斑是叠在渐变上的径向光团。** 每种模式可带可选的 `spots` 列表，每项是 `{ color, x, y, radius }`：`color` 是中心色，由中心向外渐变到透明；`x`、`y` 是中心在视口中的横、纵百分比；`radius` 是半径，单位为视口长边的百分比，光斑在任何视口上都是圆的。列表靠前的光斑画在上层，全部光斑都在两止色渐变之上。`spots` 缺席或为空时只画两止色渐变，与没有这个字段时逐字节一致。光斑让半透明表面背后的模糊有明暗与色相可透：两个相近止色的平滑渐变经背景模糊后看不出变化。
- **绘制次序：背景图在背景色之上。** 不透明的画布会盖住 `surface.page.fill`；需要页填充参与合成时，画布止色要自带透明度。以画布作为页面底色的预设不设 `surface.page` 填充。
- **`textGlow` 是正文的 `text-shadow` 值。** 它放在排版段，因为它是文字的取值而不是表面的取值；沿用 `surface.backdropFilter` 允许一个 CSS 值的先例，它是设计取值而非组件覆盖。缺席即无辉光。

`color.dividerDark`、`opacity`、表面角色的深色对应字段、光泽 `sheen`、`sheenDark` 与折射 `refraction`、`surface.backdrop`、`surface.nested`、`textGlow`、`canvas` 与画布的 `spots` 都是有意的纯附加扩展，全为可选字段，缺席时默认树与引入它们之前逐字节一致，深度冻结不受影响。`color.neutralDark`、语义角色的 `lightDark` 以及 `container`、`overlay`、`header` 的 `fillDark` 同为可选字段，但默认树给出了它们，深色模式的取值因此来自它们：只覆写对应共用字段的预设深色仍取默认值，要改深色就写对应的 `…Dark` 字段；默认树没给的 `…Dark` 字段，缺省时深色沿用共用字段。`color.action` 同样可选而默认树给出：每种模式取该模式正文墨色的半透明版本，浅色 `rgba(28, 39, 54, 0.58)` 配填充 `0.12`，深色 `rgba(230, 232, 227, 0.52)` 配填充 `0.12`，半透明使它落在玻璃表面上也随底色变化。theme-presets 的对比度测试断言它在每个随包预设、两种模式的每个表面上不低于 3:1；叠在填充上的文字只在放实心控件的表面上断言不低于 3:1，即页面、卡片、嵌套卡片、对话框与临时抽屉。菜单、弹出层、提示气泡与表头上不放实心控件，不作这项断言：`glass` 深色最亮的合成色是叠在卡片上的菜单，要在那里达标，深色墨色的 alpha 得提到约 0.6，默认深色纸面上的禁用文字就接近次要文字，不再读作禁用。它与 `canvas` 一样是整体叶子：覆写须同时给出两种模式与每种模式的两色；合并后的树里没有它时，主题保留 MUI 的禁用色。`dividerDark` 供以画布为底色的预设声明自身的深色线色：单一 `divider` 只能服务浅色表面，深色表面需要另一份墨色才能在画布渐变与半透明填充上保持可读。画布是对表面系统“不引入背景图”边界的有意延伸：它只接受两套色标与按结构给出的光斑，不接受任意 CSS 背景，也不引入图片资源。

**颜色字面量按段各置一处**：`defaultTokens` 从各段模块装配，同一段里的十六进制值只在该段模块里拼写一次。

## 核心算法与流程

### 一次覆写

1. 调用方给出一个 `TokensOverride`，或若干层（内置默认之下依次为项目层、租户层）。
2. `deepMerge(defaultTokens, ...layers)` 先浅拷贝 `defaultTokens` 的每个自有键，再按次序把每一层并入。
3. 并入一个键时：值为 `undefined` 则跳过；纯对象则取出同键的已有值（纯对象就拷贝它）递归并入；其余值直接替换。每次写入经自有数据属性落值，`__proto__` 被降为非枚举。
4. 返回一份新的树。未被任何层触及的分支仍与 `defaultTokens` 按标识共享，因而仍是冻结节点；被触及的分支是归该结果独有的新对象。

### 合并的写时复制

合并**从不就地写**任何入参：结果从一个新对象起，只并入差异。分层因此可以任意叠加而不互相污染：租户层覆盖在一份由项目层覆盖默认层得到的新树之上，每一层都拿得到完整的树，而默认树始终不被触及。写时复制也让“默认树冻结”这条运行期约束与“分支按标识共享”这条结构事实相容：共享出去的分支就是冻结节点，重建出来的分支才是可写的。

## 错误与失败语义

| 情形 | 表现 |
|---|---|
| 通过 `defaultTokens`，或通过一次合并结果中与它共享的分支写值 | 严格模式下抛 `TypeError`（冻结对象写入失败），不静默改到默认树 |
| 覆写结构错误（未知段、错误取值种类、用对象覆写字符串） | 编译期错误，不发散到运行期 |
| 覆写值为 `undefined` | 跳过该键，不抹空白 |
| 覆写键为 `__proto__` 等恶意键 | 落为不可枚举的自有数据属性，深合并但不改原型，也不被拷贝带走 |

`deepMerge` 自身不抛错：它不改入参、不做校验、不依赖运行期状态。本包无降级、无重试面。

## 扩展点

**新增一段 token 即新增一个段模块并扩一次树。** 以下各条是准入条件的全部：

- 在 `types.ts` 的 `SpeedTokens` 上加一个 `readonly` 字段，并在段模块里给出该段的接口与默认值。
- 在 `defaultTokens` 的装配里并入该段，使冻结覆盖到它。
- `DeepPartial` 的机制随 `SpeedTokens` 一起生长：覆写类型由树派生，段一旦加入即自动覆盖，无需另写。
- 该段若镜像某个 MUI 默认值，在 README 的对齐表里加一行，并加一条对着 MUI 安装版本钉住的测试。

**`surface` 段对上述条件的落实：** 它在 `SpeedTokens` 上是一个 `readonly` 字段，结构与默认值在 `surface.ts`，经 `defaultTokens` 的装配受深度冻结，`TokensOverride` 由树派生而自动覆盖四个角色与 `backdrop`。该段不对应 MUI 的某个默认值，故不在对齐表上加行，MUI 对齐口径的测试不涉及它。

**纯附加字段同样走准入条件。** `SurfaceRoleTokens.opacity`、`sheen`、`refraction` 与各个 `…Dark` 字段、`SurfaceTokens.backdrop` 与 `nested`、`ShapeTokens.nestedRadius`、`TypographyTokens.textGlow`、`ColorTokens['background'].canvas` 与 `CanvasGradientTokens.spots` 都是可选字段：除 `container`、`overlay`、`header` 的 `fillDark` 外默认值不出现，`defaultTokens` 的精确相等断言与深度冻结不受影响；它们的主题映射归 [ui-kit](design-web-ui-kit.md)，本包只定义取值结构。给既有类型加这些可选字段、新增导出类型 `SurfaceBackdropTokens`、`SurfaceSheenTokens` 与 `CanvasSpotTokens`，按对外接口一节的分类都是源码兼容的变更。`ColorTokens.neutralDark` 与 `SemanticColor.lightDark` 在类型上同样是新增的可选字段，但默认树给出它们，深色模式改读它们：只覆写 `neutral` 或某个角色 `light` 的上层，深色结果从自己的覆写值变为默认的深色取值，`light` 与 `neutral` 的含义随之收窄为浅色取值，按对外接口一节的分类是不兼容变更。

**新增一个表面角色是段结构的变更。** 角色集是闭合的语义集；新增角色要在 `SurfaceTokens` 上加字段，并在 [ui-kit](design-web-ui-kit.md) 的主题解析与组件映射里给它落点，按不兼容变更处理。`backdrop` 不是角色：它是 `SurfaceTokens` 上的可选字段，没有继承槽，主题只在它给出时改动遮罩。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| token 树类型、覆写类型与递归可选 | 已实现 | `web/packages/tokens/src/types.ts` `SpeedTokens`、`TokensOverride`、`DeepPartial` |
| 各段取值与默认值 | 已实现 | `web/packages/tokens/src/color.ts`、`typography.ts`、`spacing.ts`、`shape.ts`、`breakpoints.ts`、`z-index.ts`、`shadows.ts`、`surface.ts` |
| 表面段四个角色与缺省继承契约 | 已实现 | `web/packages/tokens/src/surface.ts` `surfaceTokens`、`SurfaceRoleTokens`、`SurfaceTokens`；`web/packages/tokens/src/defaultTokens.ts` `defaultTokens` |
| 表面角色的深色对应字段 `fillDark`、`opacityDark`、`backdropFilterDark` 与遮罩字段 `surface.backdrop` | 已实现 | `web/packages/tokens/src/surface.ts` `SurfaceRoleTokens`、`SurfaceTokens.backdrop`、`SurfaceBackdropTokens` |
| 颜色段的深色对应字段 `neutralDark` 与语义角色的 `lightDark` | 已实现 | `web/packages/tokens/src/color.ts` `ColorTokens.neutralDark`、`SemanticColor.lightDark`、`colorTokens` |
| 表面填充的 `opacity`、正文的 `textGlow` 与页面画布 `canvas` | 已实现 | `web/packages/tokens/src/surface.ts` `SurfaceRoleTokens.opacity`；`web/packages/tokens/src/typography.ts` `TypographyTokens.textGlow`；`web/packages/tokens/src/color.ts` `CanvasTokens`、`ColorTokens.background.canvas` |
| 画布光斑 `spots` | 已实现 | `web/packages/tokens/src/color.ts` `CanvasGradientTokens.spots`、`CanvasSpotTokens` |
| 表面的光泽 `sheen`、`sheenDark`、折射 `refraction` 与嵌套卡片 `surface.nested` | 已实现 | `web/packages/tokens/src/surface.ts` `SurfaceSheenTokens`、`SurfaceRoleTokens.sheen`、`SurfaceRoleTokens.refraction`、`SurfaceTokens.nested` |
| 默认树装配与深度冻结 | 已实现 | `web/packages/tokens/src/defaultTokens.ts` `defaultTokens`、`deepFreeze` |
| 合并辅助函数与写时复制、恶意键处置 | 已实现 | `web/packages/tokens/src/merge.ts` `deepMerge` |
| MUI 对齐口径的钉住测试 | 已实现 | `web/packages/tokens/src/index.test.ts`、`defaultTokens.test.ts`、`merge.test.ts` |
