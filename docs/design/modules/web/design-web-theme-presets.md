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
| `classic` | 圆角 2；行高 1.15 / 1.4 / 1.6；间距基数 `spacing.unit` 为 7；主色更深（`#1E3A8A`）；分隔线与阴影更硬 |
| `modern` | 圆角 20；行高 1.35 / 1.7 / 1.95；间距基数 `spacing.unit` 为 9；主色更亮（`#7C3AED`）；阴影更柔更大 |
| `compact` | 字号阶整体缩小；行高 1.15 / 1.35 / 1.5；间距基数 `spacing.unit` 为 6 |
| `glass` | 圆角 24；`container`/`overlay` 半透明（不写填充，按模式继承纸色）加背景模糊与饱和；`header` 填充透明且不加模糊，表头随卡片本身呈玻璃效果、由分隔线区分；画布渐变的明暗两套止色；`color.divider` 与 `color.dividerDark` 各给浅色、深色的分隔线与表格行线墨色；raised 表面的描边也分两套（浅色深描边、深色白描边）；浅色语义主色取保留色相的深色调（主色 `#3730A3`），次要文字取浅于正文的 `#475569`；深色语义角色的 `light` 色调保持可辨彩度，主色取饱和的蓝，供链接与焦点环使用 |
| `ascii` | 全站等宽字体栈（末尾补 CJK 回退）；圆角 0；近黑表面配硬绿描边；绿/琥珀语义色；阴影全为 `none`；正文辉光 |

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

`glass` 一类预设经 `surface.*.opacity` 与 `color.background.canvas` 表达半透明。预设不写 `fill`：主题适配器先按活动模式解析出继承的纸色（浅色为白、深色为深色纸面），再乘 alpha，因此同一份 `opacity` 在明暗两种模式下都与该模式的文字色保持对比度；写死白色填充会在深色画布上合成出中灰，令深色模式的浅色文字跌破 4.5:1。画布按模式取对应的止色，绘制在页填充之上。三个字段的结构与绘制次序见 [tokens](design-web-tokens.md)；映射归 [ui-kit](design-web-ui-kit.md)。

**玻璃预设为两种模式各声明一条分隔线墨色，并让深色语义色保持可辨彩度。** `color.divider` 与 `color.dividerDark` 是两份半透明墨色：浅色用深墨、深色用浅墨，合成到该模式的画布止色与 `container`／`overlay` 半透明填充上，最差值都不低于 1.5:1，且保持半透明以透出玻璃表面。深色模式下的语义角色取各自的 `light` 色调，`glass` 给主色、error、success、info 与 warning 选带彩度的中间调而非近白：状态标签的描边与标签同色、链接取主色，因而在玻璃深色底上仍可按色相区分，并各自在表面角色上守住语义文字的 4.5:1 下限。

**玻璃预设的浅色语义色保留色相，次要文字浅于正文。** 浅色模式下语义角色取 `main`，`glass` 给每个语义角色选保留色相的深色调而非近黑，悬停用的 `dark` 比 `main` 更深：链接、错误态、危险按钮、成功标签与主按钮因而可按色相与正文区分。`color.text.secondary` 取 `#475569`，次要文字、表头与输入框描边随之与正文分出层级，输入框描边仍不低于控件边界的 3:1。浅色的正文、次要文字、语义文字与填充按钮标签在最差合成色上不低于 5:1：对比度模型只按画布止色与半透明填充合成，不含背景滤镜的模糊与饱和，5:1 比 4.5:1 的下限为此留出余量。次要文字与语义文字对正文的对比度不低于 1.5:1。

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
| 随包货架与冻结 | 已实现 | `web/packages/theme-presets/src/index.ts` `themePresets`、`createPreset` |
