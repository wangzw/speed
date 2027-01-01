# theme-presets

theme-presets 是[主题预设](../../../glossary.md)的数据货架，位于依赖图的底部，只依赖 tokens 的类型，由 ui-kit 的主题 provider 取用。它交付随包的成品风格，每个预设是相对默认 token 树的一份差异。它不定义合并机制、不认识 React、MUI 与 i18n，也不拥有活动预设。进入职责清单前的心智模型只有一句：预设只是可写给 `deepMerge` 的一层数据，显示名与切换都归宿主与主题 provider。

## 职责

本包交付主题预设的货架（包 `web/packages/theme-presets`）：它是一个纯数据包，每个预设是一份 `ThemePreset`，内容是相对默认 token 树的一份差异，由装配层与其它层一并交给主题 provider。

- **交付随包的成品风格。** 基线 `default`，以及 `classic`（传统管理后台）、`modern`（时尚产品页）、`compact`（信息密集型）、`glass`（液态玻璃）、`ascii`（ASCII 终端）。
- **只写设计取值。** 预设改 token 的段（配色、排版、间距、圆角、阴影、表面），不写 MUI（[REF-mui](../../../references.md)）的组件覆盖。效果映射是主题适配器的事（[ui-kit](design-web-ui-kit.md)）。
- **不持文案。** 预设只有 `id` 与 `tokens`；显示名是产品文案，归宿主的 i18n 资源。

### 非职责

- **不定义合并机制。** 一棵默认树、`deepMerge` 与覆写类型归 [tokens](design-web-tokens.md)。本包不认识层的数量与层名，只产出可作一层的数据。
- **不认识 React、MUI 与 i18n。** 包不 import 任何运行时依赖，不注册命名空间，不渲染文案。
- **不拥有活动预设。** 当前选中哪一项、切换后如何生效、是否持久化，归 [ui-kit](design-web-ui-kit.md) 的 provider 与宿主。
- **不改布局与层叠契约。** `breakpoints` 是被布局设计钉死的功能契约，`zIndex` 被侧边面板与对话框的层序依赖；两者都不在预设可写的段内。

## 外部接口契约

```ts
import type { TokensOverride } from '@speed/tokens'

/** 预设可改的段：布局与层叠的契约段被排除。 */
export type ThemePresetTokens = Omit<TokensOverride, 'breakpoints' | 'zIndex'>

export interface ThemePreset {
  readonly id: string
  readonly tokens: ThemePresetTokens
}

export const defaultThemePreset: ThemePreset   // { id: 'default', tokens: {} }
export const classicThemePreset: ThemePreset
export const modernThemePreset: ThemePreset
export const compactThemePreset: ThemePreset
export const glassThemePreset: ThemePreset
export const asciiThemePreset: ThemePreset
export const themePresets: readonly ThemePreset[]
```

- **每个预设是“相对默认树的差异”。** `tokens` 的结构与 `@speed/tokens` 的 `TokensOverride` 相同，只是类型层排除了 `breakpoints` 与 `zIndex`：预设改这两段不是风格问题，而是破坏布局与层序契约，因此在编译期拒绝。随包预设由测试守住这条限制。
- **`themePresets` 是随包货架。** 第一项是 `defaultThemePreset`，其后依次是 `classic`、`modern`、`compact`、`glass`、`ascii`。宿主可以直接把它交给主题 provider，也可以只取其中几项或自行提供预设。
- **预设是冻结的共享数据。** 随包预设经深度冻结，读方不能就地改写；`themePresets` 本身也是冻结数组。
- **包不携带显示名。** 一个预设的显示名不属于它的数据；宿主按 `id` 从自己的语言资源取文案。
- **预设的 id 在货架内唯一。** 主题 provider 按 id 建索引，重复 id 时后项覆盖前项，前项在索引中不可达。

随包风格的判别性取值：

| id | 判别性取值 |
|---|---|
| `default` | 空差异，等于默认树 |
| `classic` | 圆角 2；行高 1.15 / 1.4 / 1.6；间距基数 `spacing.unit` 为 7；主色更深（`#163A73`），次要色取次要文字的灰（`#58616C`）；分隔线（`#858E84`）与阴影更硬 |
| `modern` | 圆角 20；行高 1.35 / 1.7 / 1.95；间距基数 `spacing.unit` 为 9；主色取紫（`#6A45C2`），次要色取玫红（`#A8335F`）；阴影更柔更大 |
| `compact` | 字号阶整体缩小；行高 1.15 / 1.35 / 1.5；间距基数 `spacing.unit` 为 6 |
| `glass` | 圆角 24，输入控件圆角 `shape.controlRadius` 为 12：40 与 56 像素高的输入框都保持圆角矩形，不成胶囊形；`container`/`overlay` 半透明加背景模糊与饱和：浅色不写填充，继承白色纸面，`overlay` 比 `container` 更实；深色经 `fillDark`、`opacityDark` 取比画布亮的低透明度浅色填充，并取自己的 slate 深色色阶 `neutralDark`（继承默认的深色页面时，半透明浮层把次要文字与 error 文字压到 4.5:1 以下）；`header` 填充在两种模式下都透明且不加模糊，表头随卡片本身呈玻璃效果、由分隔线区分；画布渐变的明暗两套止色，浅色从淡青灰 `#D5E9E5` 到淡天青 `#BEDCE7`，深色从深湖青 `#0F2B2D` 到墨绿黑 `#0A1916`；浅色另带三团大半径光斑：薄荷白 `#E2FFF6`、湖青 `#8CE9DB` 与天青 `#ABE2FA`；深色另带四团：墨绿暗池 `#010E0C`、靛蓝 `#0C188C`、青蓝 `#002B4B` 与湖青 `#00302C`，发光的几团落在内容留白处；画布止色、浅色光斑、主色的各色调与浅色遮罩同在 HSL 色相 160° 到 200° 的青绿一带，深色光斑放宽到 240° 的靛蓝；遮罩 `surface.backdrop` 浅色带湖青色调并加模糊，深色为中性压暗且不加模糊；`container` 与 `overlay` 带光泽，浅色有近白亮边、湖青暗边与白色光泽，深色是压在较淡描边上的亮边、暗边与青色内发光，背景模糊的饱和度加成浅色 180%、深色 110%；`container` 与 `overlay` 的边缘折射分别为 8 与 10 像素；嵌套卡片 `surface.nested` 浅色取 0.72 的白色填充，比 0.5 的卡片更实，深色取 `#021A1A` 0.32 的凹陷深色，两种模式都不加模糊、elevation 为 0；阴影取带湖青色调的 `rgba(2, 30, 33, …)`，逐档更大更柔，8、16、24 档另带一层内侧顶部高光；`color.divider` 与 `color.dividerDark` 各给浅色、深色的分隔线与表格行线墨色；raised 表面的描边也分两套（浅色深描边、深色近白描边），描边与分隔线墨色都带画布的青色调；浅色语义主色取保留色相的深色调（主色 `#0E5956`），次要文字取浅于正文的 `#475569`；深色语义角色的 `lightDark` 色调保持可辨彩度，主色取青绿 `#84D0CC`，供链接与焦点环使用；次要色取石板蓝（浅色 `#34467E`，深色 `#B6C3EC`），两种模式下与 info 的色相都相差 20° 以上 |
| `ascii` | 全站等宽字体栈（末尾补 CJK 回退）；圆角 0；近黑表面配硬绿描边，深色的 `container`、`overlay`、`header` 写回自己色阶的 800、900 作 `fillDark`；绿/琥珀语义色；阴影全为 `none`；正文辉光 |

**对外接口。** `ThemePreset`、`ThemePresetTokens`、`defaultThemePreset`、`classicThemePreset`、`modernThemePreset`、`compactThemePreset`、`glassThemePreset`、`asciiThemePreset` 与 `themePresets` 的类型与结构，是宿主与 [ui-kit](design-web-ui-kit.md) 据以编写的接口。新增导出、新增可选字段是源码兼容的；删除导出或字段、改既有导出或字段的含义或名、改签名是不兼容变更。随包预设的 `id` 是宿主的语言资源键与设备存储值，改名同样是不兼容变更。

## 依赖

| 依赖 | 类型 | 用途 |
|---|---|---|
| `@speed/tokens` | 仅类型 | `TokensOverride` 的类型；本包只 `import type`，没有运行时依赖 |

**方向是自下而上。** 本包只取 `@speed/tokens` 的类型，位于它之上；本包之上由 [ui-kit](design-web-ui-kit.md) 的主题 provider 取用，再之上是装配壳与宿主。[`@speed/tokens`](design-web-tokens.md) 仍是唯一的合并机制与默认树；本包只是它的数据消费者。

## UML 图

图给出预设的结构与随包条目。图里画不出的约束：`tokens` 在类型层不含 `breakpoints` 与 `zIndex`；随包预设深度冻结；预设不携带显示名，合并次序与切换归主题 provider。

```mermaid
classDiagram
    class ThemePreset {
        +string id
        +ThemePresetTokens tokens
    }
    class ThemePresetTokens {
        <<type>>
    }
    class defaultThemePreset
    class classicThemePreset
    class modernThemePreset
    class compactThemePreset
    class glassThemePreset
    class asciiThemePreset
    ThemePreset *-- ThemePresetTokens
    defaultThemePreset ..> ThemePreset : 类型为
    classicThemePreset ..> ThemePreset : 类型为
    modernThemePreset ..> ThemePreset : 类型为
    compactThemePreset ..> ThemePreset : 类型为
    glassThemePreset ..> ThemePreset : 类型为
    asciiThemePreset ..> ThemePreset : 类型为
```

## 核心数据结构

| 概念 | 类型 | 说明 |
|---|---|---|
| 预设 | `ThemePreset` | 一个 `id` 加一份相对默认树的 token 差异 |
| 可写段 | `ThemePresetTokens` | `Omit<TokensOverride, 'breakpoints' \| 'zIndex'>`；排除布局与层叠契约 |
| 基线 | `defaultThemePreset` | `id` 为 `default`，`tokens` 为空对象 |
| 随包货架 | `themePresets` | 基线在首位的冻结数组 |

## 核心算法与流程

### 一次预设的装配

预设不参与合并本身；它由主题 provider 作为一层交给 `@speed/tokens` 的 `deepMerge`。

1. 宿主把 `themePresets`（或自选的预设集合）与一个起始 id 交给主题 provider，或经装配壳的 `theme` 选项转交。
2. provider 解析活动预设：显式选择优先，其次是起始 id，其次是货架第一项；空货架不叠预设层。
3. provider 把活动预设的 `tokens` 合到项目层之前：`deepMerge(preset.tokens, projectTokens)`，再由主题工厂按 `defaultTokens`、该结果、`tenantOverrides` 的次序建成主题。

装配层序因此是 `defaultTokens`、预设、`projectTokens`、`tenantOverrides`：客户的品牌色压过预设，租户覆写仍最高。预设因此可以只声明风格差异，不必知道项目的品牌色。

### 半透明与画布的合成

`glass` 一类预设经 `surface.*.opacity`、表面角色的深色对应字段与 `color.background.canvas` 表达半透明。预设不写共用的 `fill`：浅色模式下主题适配器解析出继承的白色纸面，再乘 `opacity`，与深色文字保持对比度。深色模式另写 `fillDark` 与 `opacityDark`：继承的深色纸面比画布暗，半透明合成后与画布分不开，深色面因此取比画布亮的低 alpha 浅色填充；浅色填充合成得越亮，浅色文字的对比度越低，`opacityDark` 的上限由下文的最差合成色决定。浅色 `overlay` 的 `opacity` 高于 `container`，浮层因此比其下的卡片更实。画布按模式取对应的止色，绘制在页填充之上。各字段的结构与绘制次序见 [tokens](design-web-tokens.md)；映射归 [ui-kit](design-web-ui-kit.md)。

**对比度按模式各算一次，每个表面取最差合成色。** 随包预设的对比度测试（`web/packages/theme-presets/src/index.test.ts`）对每种模式分别求出每个表面可能呈现的全部合成色，文字色在其中最差一个上的对比度须达到各自的下限。所有预设共用的下限与 `glass` 的专属断言用同一套求法：

- **填充与 alpha 按 ui-kit 的选取次序取。** 深色先取合并后的树里的 `fillDark`、`opacityDark`，缺席取共用字段，再缺席取继承的纸色；填充是否为 `transparent` 也按选出的填充判定。
- **合成按组件计，每个组件合成在它实际落上的底色上。** 页面一层的底色是该模式画布的两个止色、各光斑的中心色与页填充：光斑由中心向外渐变到透明，中心色是它偏离渐变最远的一处，带透明度的中心色按它的 alpha 合成在两个止色上计；`container` 合成在页面一层上；`header` 合成在 `container` 的合成色上；嵌套卡片按 `surface.nested` 叠在 `container` 上的取值，合成在 `container` 与对话框的合成色上。`overlay` 的组件分两类：菜单、弹出层与提示气泡不压遮罩，合成在页面一层、`container` 与嵌套卡片的合成色上，因为它们会叠在卡片之上；对话框与临时抽屉只压在遮罩上，底色是页面一层与 `container` 的合成色经遮罩合成后的结果。遮罩色取该模式从 `surface.backdrop` 选出的颜色，选不出时按 MUI 的缺省遮罩色 `rgba(0, 0, 0, 0.5)` 计。深色面用浅色填充时，叠层越多合成越亮，叠在卡片上的菜单与提示气泡因此是深色模式下最亮的合成色。
- **MUI 的深色提亮按主题实际绘制的结果计入。** MUI 在深色模式下给 `elevation` 变体的 Paper 叠一层白色，alpha 按 MUI 的公式随组件的 elevation 增大；ui-kit 在给了 `fillDark` 的角色上去掉它（见 [ui-kit](design-web-ui-kit.md)）。给了 `fillDark` 的角色不计这层提亮，未给的角色按组件的 elevation 计，应用栏取 MUI 的缺省 4，菜单与弹出层取 8，临时抽屉取 16，对话框取 24。
- **光泽按顶边计入。** 组件按模式选出的光泽带 `gloss` 时，`gloss` 合成在该组件每个合成色上的结果一并计入，光泽在顶边最浓；浮层纸面上的光泽取代 MUI 的深色提亮，带光泽的浮层不再计提亮。亮边与暗边是 1px 的边缘，不落在文字下面；内发光从内缘向内 12px 渐隐，密集菜单项文字离上缘 12px，该处约为 alpha 的 2.3%，对 error 的影响约 0.06，深色 error 的最差值扣掉它仍高于 4.5:1。三者都不计入。
- **饱和滤镜计入，模糊与折射不计入。** 角色的背景滤镜带 `saturate()` 时，它下面的每个底色先按 CSS 的饱和矩阵变换，再与角色填充合成：一次在 sRGB 编码值上算，一次在线性值上算，结果截到 0～255，两个结果都计入，较差的一个决定最小值；叠在卡片上的菜单对卡片与菜单各变换一次。嵌套卡片、表头与遮罩不带饱和滤镜，不变换。背景模糊只在相邻像素间取平均，光斑半径远大于模糊半径，光斑中心附近的底色近似不变；边缘折射只在表面边缘位移已模糊的背景；两者测试都不模拟。减少透明度时的实色是角色填充直接合成在第一个画布止色上的结果，不经饱和滤镜，测试对两种模式下卡片、浮层与嵌套卡片的六个实色另行断言文字对比度。
- **两种模式各取各的最小值。** 每种模式的文字色只与同一模式的合成色比，两套结果各自判定。

**默认系的浅色页面与纸面分层，分隔线在纸面上看得见。** `default`、`compact`、`classic`、`modern` 在浅色模式下，`background.default` 对 `background.paper` 不低于 1.08:1，`color.divider` 对 `background.paper` 不低于 1.35:1。随包取值是微暖的灰绿页面衬白色纸面，配灰绿描边与蓝黑正文。

**默认系的深色表面是实色，不带 MUI 的提亮。** 默认树给 `container`、`overlay` 与 `header` 实色 `fillDark`：页面 `#22272B`、卡片 `#2B3136`、浮层与表头 `#313840` 由暗到亮，对话框、侧板与菜单的纸面因此是确定的颜色，深色语义文字落在最亮的浮层上也不低于 4.5:1。`classic`、`modern` 只换主色与次要色的 `lightDark`。只写 `fill` 或 `opacity` 不写 `fillDark` 的预设，深色仍取这些实色，`opacity` 乘在实色上；不用这些实色的预设写自己的 `fillDark`：默认值无法被覆写层清掉，而给了 `fillDark` 的角色总不带提亮。

**玻璃预设为两种模式各声明一条分隔线墨色，并让深色语义色保持可辨彩度。** `color.divider` 与 `color.dividerDark` 是两份半透明墨色：浅色用深墨、深色用浅墨，合成到该模式的画布止色与 `container`／`overlay` 半透明填充上，最差值都不低于 1.5:1，且保持半透明以透出玻璃表面。深色模式下的语义角色取各自的 `lightDark` 色调，`glass` 给主色、error、success、info 与 warning 选带彩度的中间调而非近白：状态标签的描边与标签同色、链接取主色，因而在玻璃深色底上仍可按色相区分，并各自在表面角色上守住语义文字的 4.5:1 下限。

**玻璃预设的浅色语义色保留色相，次要文字浅于正文。** 浅色模式下语义角色取 `main`，`glass` 给每个语义角色选保留色相的深色调而非近黑，悬停用的 `dark` 比 `main` 更深：链接、错误态、危险按钮、成功标签与主按钮因而可按色相与正文区分。`color.text.secondary` 取 `#475569`，次要文字、表头与输入框描边随之与正文分出层级，输入框描边仍不低于控件边界的 3:1。浅色的正文、次要文字、语义文字与填充按钮标签在最差合成色上不低于 5:1：对比度模型计入背景滤镜的饱和，不含模糊，5:1 比 4.5:1 的下限为此留出余量。次要文字与语义文字对正文的对比度不低于 1.5:1。

**玻璃预设的浅色光斑不压暗画布，深色光斑在对比度下限之内发光。** 浅色模式的文字是深色，最差合成色落在最暗的底色上，浅色光斑因此只比两止色更亮或更饱和：薄荷白的相对亮度比较亮的止色高出 0.1 以上，湖青与天青的彩度（最大与最小通道之差）高于两止色，三者的相对亮度都不低于较暗的止色 `#BEDCE7`，浅色的最差合成色仍落在两个止色上。深色模式的文字是浅色，最差合成色落在最亮的底色上，也就是叠在卡片上的菜单压在最亮的光斑上。深色光斑要隔着 22～32px 的模糊透出来，相对亮度至少比较亮的止色 `#0F2B2D` 高 20%、彩度至少是止色的两倍；能花的亮度以 error 文字的 4.5:1 为界。绿通道在相对亮度里的权重最大，蓝通道最小，卡片与菜单的浅色填充把底色提亮后，饱和滤镜又把各通道的差距拉大，绿色分量越多越费亮度；发光感因此集中在几乎不含绿的靛蓝 `#0C188C` 上，青蓝与湖青只比止色略亮。暗池的相对亮度不到较暗止色 `#0A1916` 的一半，给画布留出明暗。对比度测试把光斑与饱和滤镜计入，深色各文字色在叠卡片的菜单上最差仍不低于 4.5:1，最低的是青蓝光斑上的 error，4.63:1。

**玻璃预设的遮罩按模式分开。** 浅色遮罩取带湖青色调的低透明度颜色并加背景模糊，对话框与侧边面板透出的底色保留画布的色相；深色遮罩为中性压暗，不加模糊。遮罩的取值次序与表面角色相同，深色字段缺席时深色沿用浅色的带色遮罩，`glass` 因此把 `colorDark` 与 `backdropFilterDark` 都写出。

**玻璃预设的光与深度分三处写。** `container` 与 `overlay` 的 `sheen` 给出近白亮边 `rgba(255, 255, 255, 0.85)`、`0.9` 与湖青暗边，浅色另有 `0.42`、`0.5` 的白色光泽；`sheenDark` 只给不承载文字的边缘加光，不带光泽：深色的白色光泽会把叠在卡片上的菜单继续提亮，而深色光斑与饱和滤镜已把那里 error 文字的余量用到 4.63:1。深色描边调淡到 `0.36`（浮层 `0.42`），亮边提到 `0.62`（浮层 `0.7`），顶边因此亮、两侧淡、底边压上暗边，形成由亮到透的边；再加 `rgba(120, 214, 226, 0.12)`（浮层 `0.14`）的青色内发光，卡片从暗底上浮起来。嵌套卡片一档浅色比卡片更亮、深色比卡片更暗，两种模式下文字在它上面的对比度都高于在外层卡片上，外层面与内层卡片由此拉开。外投影取带湖青色调的 `rgba(2, 30, 33, …)`，最大模糊半径从 1 档的 12px 逐档加大到 24 档的 120px，2 档起带负的扩散，阴影落在面的下方而不是四周。

**玻璃预设的浮层高光写在阴影槽里。** `glass` 的阴影 8、16、24 档在外投影之外各带一层白色低 alpha 的内侧顶部高光（`inset` 阴影），深色画布上的浮层因此有一道上缘。高光不另设 token 字段：`shadows` 的槽值本是完整的 `box-shadow`，可含多层。高光随高度槽生效，凡按 8 档及以上取阴影的组件都带它，包括 `overlay` 角色与 MUI 实心按钮的按下态，后者的 `:active` 取 8 档阴影。浮层在浅色模式是近白的半透明面，白色高光落在上面几乎不可见，浮层的高光因此一份取值服务两种模式；实心按钮按下时高光落在按钮底色上，在浅色主色 `#0E5956` 这样的深色调上看得见。

## 错误与失败语义

| 情形 | 表现 |
|---|---|
| 预设声明 `breakpoints` 或 `zIndex` | 类型检查报错，预设不能编译 |
| 货架内两个预设同 id | 后项覆盖前项；前项在 provider 的索引中不可达 |
| 活动预设 id 不在货架里 | 由 provider 回退到第一项，不抛错（见 [ui-kit](design-web-ui-kit.md)） |
| 预设的 `tokens` 为空 | 合法；等于默认树 |

本包是纯数据，自身不抛错、不做运行期校验、无降级与重试面。

## 扩展点

- **新增一套风格。** 写一份 `ThemePreset` 数据交给装配，不需要改平台包；随包预设只是开箱用的起点。
- **只取一部分。** 宿主可以把 `themePresets` 的子集交给 provider，或提供一个完全自有的货架。
- **预设的呈现。** 宿主按 `id` 从自己的语言资源取显示名，经 [account-ui](design-web-account-ui.md) 的 `AppearanceSection` 呈现选择。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 预设结构与可写段（排除 `breakpoints`/`zIndex`） | 已实现 | `web/packages/theme-presets/src/index.ts` `ThemePreset`、`ThemePresetTokens` |
| 基线预设 | 已实现 | `web/packages/theme-presets/src/index.ts` `defaultThemePreset` |
| 随包风格 | 已实现 | `web/packages/theme-presets/src/index.ts` `classicThemePreset`、`modernThemePreset`、`compactThemePreset`、`glassThemePreset`、`asciiThemePreset` |
| `glass` 的深色表面、遮罩、浮层高光、画布光斑、光泽与嵌套卡片 | 已实现 | `web/packages/theme-presets/src/index.ts` `glassThemePreset` |
| 默认系的深色实色表面，`ascii` 与 `glass` 各自的深色取值 | 已实现 | `web/packages/tokens/src/surface.ts` `surfaceTokens`；`web/packages/tokens/src/color.ts` `colorTokens`；`web/packages/theme-presets/src/index.ts` `asciiThemePreset`、`glassThemePreset` |
| 对比度测试按模式选字段，并按组件计入叠层与遮罩的合成色 | 已实现 | `web/packages/theme-presets/src/index.test.ts` `paintedSurfaces` |
| 随包货架与冻结 | 已实现 | `web/packages/theme-presets/src/index.ts` `themePresets`、`createPreset` |
