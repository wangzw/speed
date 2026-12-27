# account-ui

account-ui 是已登录账户管理在浏览器里的界面族，处在能力 UI 包这一层，向下取 ui-kit、i18n、auth-core 与生成的 api-sdk 钩子，向上由[宿主](../../../glossary.md)的账户页组合。它拥有账户档案、口令、手机、登录标识与联系方式、偏好、外观、会话、社交绑定与两步验证这些节的渲染与写动作，以及账户级的所有者转移请求页。它不拥有会话状态机、查询客户端、路由与权限判定。进入职责清单前的心智模型只有一句：每一节与所有者转移请求页都是受控界面，读写经生成接口，会话只以操作的形式出现。

第一遍为“职责”与“外部接口契约”，先给出各节的受控约定与宿主接线；“依赖”“UML 图”“核心数据结构”随读随查，“核心算法与流程”按遇到的节查阅其中的分段，“错误与失败语义”与“并发与事务边界”作查表用。竞态与边界情形（加强认证门控、身份切换窗口、待验证记录的唯一性）是读完接口契约之后的最后自检项。

## 职责

`@speed/account-ui` 是一个 speed 前端已登录一方的账户管理组件族：一组节（section）组成宿主的账户页。账户自助写接口归本包的理由见 [ADR-web-account-ui-selfservice](../../../adr/adr-web-account-ui-selfservice.md)。它交付下列各节：

- **档案节 `ProfileSection`。** 让持有人编辑账户显示名：读 `GET /api/v1/auth/me` 取存下的值、写 `PATCH /api/v1/auth/me` 提交单字段的修改，走账户档案的自写接口（[authn-profile](../authn/design-authn-profile.md)）。它不接会话；宿主需要把存下的显示名同步进当前会话时，经可选属性 `onDisplayNameSaved` 收到服务端落定的名字，再转给 [auth-core](design-web-auth-core.md) 会话的本地镜像（见“档案节交回存下的显示名”）。
- `PasswordSection`：改口令，走登录自助接口的 `PUT /api/v1/auth/password`（[authn 登录](../authn/design-authn-login.md)）。账户 `password_set` 为假（经提供方开户、无口令）时不显示当前口令字段，只给新口令两项；确认口令是客户端自己的校验，不上线。表单里另有一个隐藏的用户名字段（`autocomplete="username"`），取账户的用户名，没有用户名时取已选作登录方式的邮箱，两者都没有时不渲染，供浏览器的密码管理器把新口令记在这个账户名下；它不在 Tab 序里，也不进可及性树。加强认证对话框被取消时，本节在动作行之下说明密码未修改（`password.notChanged`），已填的输入保留。账户没有可作登录名的标识（没有用户名，也没有已选作登录方式的邮箱）时，`PUT /api/v1/auth/password` 答 409 `login-identifier-required`，口令节渲染这条码的文本，说明账户需要至少一个登录名（REQ-account-012、REQ-signin-006）。
- `PhoneSection`：添加或更换手机号的两步：`POST /api/v1/auth/phone` 发送验证码、`POST /api/v1/auth/phone/verify` 提交它；第二步只带验证码，号码是服务端按会话存下的（[authn 登录](../authn/design-authn-login.md)）。号码经 ui-kit 的共享两段式控件（`PhoneNumberField`：国家/地区选择器加本地号码）录入，提交前组装为 E.164（[REF-itu-t-e164](../../../references.md)）并按国家/地区本地校验；它与 `SMSSignInForm` 用同一控件与同一套规则，两处不会各自漂移。手机与邮箱一样，登记即作为联系方式：验证只证明账户对该号码的归属，不把它选作登录方式，也不使它成为默认联系地址（REQ-account-061、REQ-account-062）；被持有人选作登录方式后，该号码才可用于短信登录（REQ-account-064、REQ-signin-011）。它同时是额外安全因素，验证手机不解除注册验证的限制（REQ-signup-026）。`onCancel` 与 `onAdded` 成对给出或都不给。宿主自己控制添加表单显隐时给出这两个：号码验证落定后，本节先在结果区写下成功句，并失效档案查询：本节不订阅档案，交回因此等宿主自己挂载的档案重读完成；宿主未挂载档案读时，失效返回即交回；`onAdded` 随后收到已绑定号码（E.164），宿主据此收起表单并在手机号区块确认。成功句在验证落定的一刻即成立，并在宿主收起本节之前留在屏幕上；它不是宿主区块确认之外的第二条结果，本节随宿主确认而卸载。两个回调都不给时本节按独立挂载处理，退回号码一步并在自己的结果区确认（`phone.added`）。
- `IdentifiersSection`：分组呈现账户的登录方式与联系方式，逐条删除联系方式，并让持有人选择与自助添加。邮箱与手机各带归属状态与联系方式标记，登录方式与默认联系地址的选择规则见“联系方式与登录方式的呈现与选择”；每条已登记的邮箱与手机都在联系方式组，未作登录方式的值只出现在联系方式组，不由任一开关决定它是否为联系方式。标识读自 `GET /api/v1/auth/me` 的 `identifiers` 字段（规格无独立的清单路由），删除走 `DELETE /api/v1/auth/identifiers/{id}`。添加界面走登录自助的 `POST /api/v1/auth/identifiers`（体 `{kind, value}`，`kind` 取 `username` 或 `email`）：用户名一次写入；邮箱先发验证码、再经 `POST /api/v1/auth/identifiers/verify` 提交码，通过才写标识（[authn 登录](../authn/design-authn-login.md)）。每条标识的 `proven` 表示它是否已证明归属：`email-code`、`sms-code` 与 `idp:<provider>` 为真，`invite`、`admin`、`import-unverified` 与 `self` 为假；`verified_at` 不参与这个判断。用户名是登录名、没有归属可验证，故登录方式组里的用户名以说明句呈现、不渲染归属 chip；联系方式组里邮箱与手机行的 chip 是二值的，只看 `proven`：为真读“已验证”，为假读“未验证”，不按 `verified_via` 细分来源，也没有第三态。经管理员或导入写下的地址就是一条其持有人尚未证明的地址，它与自助注册写下的地址受同一条限制、拦下同一批能力；界面不为“账户可用”另造一个标签。未验证的邮箱在联系方式组的行在行尾另给一个“验证”按钮：它把验证码发到该行已经显示的地址，兑现后由账户模块就地证明这一行，重取的列表把 chip 改为“已验证”；地址在这条流程里不可编辑，换地址走添加界面或验证节。该动作在档案的 `verification.state` 为 `pending` 时不渲染（验证节与宿主的横幅已经在同一条待验证记录上发码，两个并发请求会互相覆盖），没有邮件通道的部署也不渲染它。删除动作与验证动作互不牵连：联系方式行的删除可以被“最后登录名”的规则扣下，验证不受这条规则影响。手机在联系方式行上的 chip 同样二值，手机的行级验证走手机回路，不在标识节里。带口令（`password_set`）的账户经用户名或已选作登录方式的邮箱登录：档案里的用户名与选作登录方式的邮箱合计恰好一条时，该邮箱在联系方式组里的行不渲染移除按钮，改为说明“先添加另一个登录名再删除”；用户名在登录方式组以说明句陈述它是固定登录名、不能更改或删除（`identifiers.usernamePermanent`），不渲染移除动作；选作登录方式的手机与已绑定的外部身份是别的登录方式，不计入这个豁免，也不因此保留删除按钮（REQ-account-044、REQ-security-040）。服务端仍是最后登录方式的判定者。`verification.state` 为 `pending` 时，添加界面不提供邮箱一项：未验证的地址由 `ContactVerificationSection` 管理（`pending` 必有目标地址，由该节显示与发码），避免同一账户出现两个待验证目标；用户名与手机选项照常。`emailAvailable` 表示添加界面是否提供邮箱一项（缺省提供）；`offerUsername` 表示添加界面是否提供用户名一项（缺省提供），与“档案已列出用户名”求交。添加界面在 `kind=email` 时先按服务端规则本地校验（去空白、可打印 ASCII、恰好一个 `@` 且两侧非空、不超过 254 字节），不合格在该字段显示 `identifiers.add.invalidEmail` 且不发请求，提交的是去空白后的值；服务端仍答 400 `authn.bad_request` 且 kind 为 email 时同样落在该字段，而不是通用横幅；服务端答 409 `authn.email_taken` 时也落在该字段（`identifiers.add.emailTaken`），预留的插入是原子的，被拒的是地址这一个值。验证码一步在地址于发码之后被别的账户取得时同样答 `authn.email_taken`，添加界面退回值字段并显示同一条文案，不停在无法完成的验证码一步。用户名的 400 走通用文案：服务端的用户名规则还拒绝本节不复述的格式（静态凭据前缀、UUID 格式、保留字）。首登开户在建号前取得用户名不改变本节：没有用户名的账户（只可能来自绕过写入接口的写入）仍在此补写。取消添加清空失败横幅、字段错误、成功提示与已发码状态。
- `ContactVerificationSection`：渲染账户的邮箱验证节，读 `GET /api/v1/auth/me` 的 `verification` 字段：`pending` 且 `email` 非空时显示目标邮箱、发送与重发验证码、验证码输入与更换邮箱；`pending` 且 `email` 为空时显示添加邮箱表单（`POST /api/v1/auth/identifiers`）；`verified` 显示完成态；`none` 不渲染。`pending` 的目标地址可能是自助注册写下的未证明预留，也可能是一条经管理员或导入写下的未证明邮箱标识；来源不同不改变验证路径。发送、验证与更换邮箱走标识回路（`POST /api/v1/auth/identifiers` 与 `/identifiers/verify`），手机走手机回路（`POST /api/v1/auth/phone` 与 `/phone/verify`）；登记与证明本身不要求新鲜认证。发送（登记与更换目标地址）被拒时本节按普通失败渲染，不重放；验证的后果改变账户据以证明或找回自己的事实时（一条将成为默认联系地址或唯一邮箱地址的邮箱、一个将取代已启用短信因素目标的新手机号），服务端以 401 要求加强认证，本节打开加强认证对话框，成功后重放同一验证码恰好一次（REQ-security-013、REQ-security-014）。宿主可传 `autoSend`：`pending` 且有目标邮箱、更换表单未展开时，本次挂载自动发送一次验证码，重渲染与写后重读都不重复；自动发送不打开加强认证对话框，被拒绝时保留手动发送按钮并渲染该拒绝码的文本（`verification.autoStepUp`），用户点击后是一次普通发送。落地即展开更换表单（`initialChangeOpen`）的挂载整次都不自动发送，关闭表单后也不补发：来访者是来更换地址的，旧地址不该在本挂载收到验证码。宿主只在账户页的 `?verify=1` 落地传。验证节与宿主挂在应用栏之下的验证提示都以邮箱为主路径；手机入口标注为额外安全因素，不承诺解除限制：只有邮箱被证明才把验证状态转为已验证。验证只证明归属，不把目标地址选作登录方式；默认联系地址按已证明邮箱中恰好一条的规则成立，验证动作本身不指定它（REQ-account-062、REQ-account-063）。
- `PreferencesSection`：渲染语言下拉与时区组合框，各占一行、各带自己的行标题（控件本身不带浮动标签），编辑账户存下的偏好，走账户档案的自写接口（`PATCH /api/v1/auth/me`，[authn-profile](../authn/design-authn-profile.md)）。语言的取值集是 i18n 实例自己的受支持集，每个选项用该语言自己的名字（`languageDisplayName` 以标签本身为取名语言），不随界面语言改变；语言的选取先写账户、确认写入后再落设备（手选槽位），清空偏好只动账户。时区取值集是引擎的 IANA 列表（[REF-iana-tz](../../../references.md)）加一个显式的“未选”，用可检索的组合框呈现：“未选”在最前，其后是本包固定的一组常用时区，再后是其余时区，两组各按当前 UTC 偏移从小到大排列；每项读作城市名加 UTC 偏移（偏移由 `formatTimeZoneOffset` 按当前时刻给出），常用时区的城市名随界面语言，其余时区取 IANA 标识的城市段，引擎仍以旧名列出的城市读作现名（`Asia/Calcutta` 读作 Kolkata）；输入的文字按城市名、英文城市名、IANA 标识与偏移检索，偏移按时数精确匹配（“+1”不命中 UTC+10:00）。账户已存而两组都没有的时区并入其余时区，取不到偏移的常用时区也一样，控件不会把它显示成别的时区。清空偏好是行为而不是某个取值，成功句读“语言已设为跟随设备语言”/“时区已设为跟随浏览器时区”，不把“未选择”嵌进“……已设为〈取值〉”的句式。
- `ColorModeSection`：渲染颜色模式的一个下拉，选项是固定闭集，依次为未选择（跟随设备外观）、深色、浅色。“未选择”是账户不保存偏好的状态，存储值仍是 `system`；选择它时成功句读“颜色模式已设为跟随设备外观”，不把选项名嵌进“颜色模式已设为〈取值〉”的句式。它读账户存下的 `color_mode`、写同一字段（`PATCH /api/v1/auth/me`），与 `PreferencesSection` 走同一条自写接口、同一个“先写账户、确认写入后再生效”的次序。账户没有保存过时，控件显示宿主给出的当前生效值；选择成功后经 `onApplied` 通知宿主把偏好交给主题 provider 并更新设备镜像。选项集合与文案归本包，宿主不提供取值。下拉下方以 `appearance.colorMode.description` 作为控件说明，与语言、时区与主题的说明同一位置与形态；节标题不重复该句。
- `AppearanceSection`：渲染受控的外观主题选择节。预设列表、每个预设的显示名与可选的色样、当前值与选择回调都由宿主给出，本包不 import `@speed/theme-presets`、不读主题 provider，也不持有选择状态。宿主把选择接到主题 provider 后，切换立即生效。控件说明写明这项选择只保存在这台设备上（REQ-presentation-013）。
- `SessionsSection`：列出账户的会话与设备，给当前会话所属的那条打上当前徽标，提供逐条撤销与批量撤销“其它会话”。授权码换来的会话带客户端，这样的行以客户端名字作首行标签、以批准时间（会话的 `created_at`）作第二行的时间，撤销控件的可及名与撤销成功的文案点名这个客户端，撤销本身与其他会话相同。撤销自己的会话是低损失动作（行上不再确认），撤销其余走 ui-kit 危险 `ConfirmDialog` 的单次确认：它是可恢复的动作（被登出的设备再登录即可），不另带勾选确认项，免得与不可逆的删除一样重。
- `SocialBindingsSection` 渲染社交绑定界面，`BindingCallbackHandler` 在宿主的回调路由上完成一次绑定。已绑定的社交与企业身份是登录方式组的一类，不列在联系方式组（REQ-account-067）。外部身份只经本节的显式添加建立；登录不按提供方声明的地址接管账户或并入绑定（REQ-signup-049）。添加区的渠道取自部署的发现文档（`GET /api/v1/auth/methods` 中 `kind=redirect` 的方法）。
- **所有者转移请求页 `OwnerTransferRequestsPage`。** 账户级页面，列出点名调用方的待处理请求，详情视图读取一条请求的任一状态并让目标确认或拒绝。它不要求租户权限，也不要求该组织是当前租户；确认是唯一改变所有权的动作，拒绝不改变所有权。
- **待处理所有权转移请求一节 `PendingOwnerTransferRequests`。** 宿主通知页上的一张卡片，读与所有者转移请求页同一份账户级列表，只列仍待处理的请求，每行点名组织、来自的账户与两个时刻，并链到详情。有待处理请求才渲染；读取中与没有待处理请求时返回空，读取失败时渲染一行错误与重试，不静默隐藏。它不读通知收件箱，不要求租户权限，也不要求该组织是当前租户。宿主若不装通知收件箱，通知页不存在，要把这一节放到别的账户级位置，才满足 REQ-tenancy-067 与 REQ-tenancy-070。
- `MfaSection`：渲染经加强认证门控的两步验证设置。清单经读发现，按种类分组：每个已装配种类成一节，标题取 `mfa.factor.kind.<kind>`（未知种类用通用的其它名称）；部署公布该种类可登记时，标题右侧有唯一一个动作：通行密钥与短信恒为“添加”，验证器应用在该组已有启用行时为“更换验证器应用”（可及名同文本）。它一个账户只有一个，再登记即替换。组内只列已启用与已停用条目，待确认（pending）行是登记流程的中间态、由登记面板持有，不渲染；已停用行带弱化的“已停用”标记。行内显示名称与最近使用时刻（按显示时区格式化，该值由宿主交给 ui-kit 解析）：通行密钥行显示名称（无名称回退种类名），验证器应用行恒显示种类名、不显示名称。通行密钥行的行尾把重命名与移除作为一个 `ActionRow size="small"` 同组渲染，重命名在行内展开编辑器：名称字段独占一行并占满编辑区的文本列宽，取消与保存的动作行在其下方靠右（取消在前、保存在后）；验证器应用行与已停用行只在行尾渲染一个移除按钮。重命名走 `PATCH /api/v1/auth/factors/{id}`；移除走 `DELETE /api/v1/auth/factors/{id}`，经 ui-kit 危险 `ConfirmDialog`，需要新鲜多因素认证时开加强认证对话框并在成功后重跑一次；对话框把被删的那个因素排除在可选项之外（它是可能已经丢失的那一个），账户只剩它这一种可用方式时改由口令再证明完成，没有口令的账户仍给重新登录出口。登记入口按发现文档的 `mfa.factors` 逐个生成：点击后在该节就地展开登记面板、替换该节的条目，面板把该方法的正文与唯一一个确认控件放在一起，通行密钥另有名称字段（验证器应用不取名），标题取参数化的 `mfa.enroll.title` 并点名正在添加的种类，正文之上给一句确认之后会发生什么的说明，取消在左、确认为主且相邻。只启用一种方式且部署公布可登记种类时，分组之上显示建议再添加一种的提示。因素行不渲染状态 chip。

这些账户管理界面多数是节，不是一个带路由的屏：拥有它们的页面、它们之上的标题以及本包之外的其它界面（通用属性集的编辑、登录历史）都是宿主内容。`OwnerTransferRequestsPage` 是例外：它是一个账户级页面，由宿主挂在自己的路径上，不在账户页内。`PendingOwnerTransferRequests` 则是放进宿主通知页的一节。

**账户页把登录方式与联系方式分成两组。** 登录方式组列出用户名、被持有人选作登录方式的邮箱与手机、通行密钥，以及已绑定的社交与企业身份；联系方式组列出每一条已登记的邮箱与手机，其中默认联系地址另行标出。账户登记的邮箱或手机恒为联系方式，登录方式由持有人另行选择；同一个值可以同时出现在两组，未作登录方式时只出现在联系方式组（REQ-account-061）。`IdentifiersSection` 呈现用户名、邮箱与手机在这两份列表中的位置：登录方式组按种类分段，每段只渲染组标题、该段的组级控件与一句说明（用户名段没有登录方式开关，也没有移除动作），不渲染逐条地址或号码行；地址在选择框里呈现，用户名与手机由说明句呈现。用户名段的说明句陈述用户名是固定登录名、不能更改或删除；邮箱段的开关表示账户是否用邮箱登录，开启后由一个选择框在已证明的地址中选一条，关闭后选择框让位给一行说明；手机段有一个切换代表号码的开关，号码未作登录方式时该段的说明与关着的开关一致。写同一条 `sign_in` 字段：打开把该值移入登录方式组，关闭把它退回联系方式组。联系方式组不承载登录方式的选择，只列出每一条已登记的邮箱与手机，默认联系地址另行标出。`SocialBindingsSection` 把已绑定的外部身份列在登录方式组（REQ-account-067）。验证只证明归属，不决定一个值是否作登录方式（REQ-account-062）；未证明的邮箱或手机不能作登录方式，未证明的邮箱不能作默认联系地址（REQ-account-065、REQ-account-066）。**账户只有一条邮箱地址时，这条地址在验证之后已经由服务端选作登录方式**，本节按读到的标记把它渲染在登录方式组里；持有人可以关掉它，账户因此不再持有任何可用的登录方式时服务端拒绝这次写，本节渲染该码的文案，登录方式组退回原状态（REQ-account-068、REQ-account-069）。

**[特性](../../../glossary.md)在场由宿主给出，本包不读特性态**（[ADR-web-feature-state](../../../adr/adr-web-feature-state.md)）。宿主只在特性 `authn.phone` 在场时挂 `PhoneSection`，只在特性 `authn.mfa` 在场时挂 `MfaSection`；`IdentifiersSection` 的邮箱添加可用性经可选属性 `emailAvailable`（缺省为真）传入，宿主取特性 `authn.identifiers.email` 是否在场。`ContactVerificationSection` 不经特性门控：它读本人档案的验证状态，`none` 时不渲染，宿主把它挂在账户页。其余节读写的接口由[不经特性门控的后端模块](design-web.md#不经特性门控的后端模块)服务，不受特性门控；`PasswordSection` 依赖的 `PUT /api/v1/auth/password` 随登录引擎恒挂。社交绑定可用的渠道集合只由发现文档发布，不经特性文档（[feature](../design-feature.md) 的“特性文档承载的事实”）。

### 非职责

- **不做通用属性集的编辑。** 自助档案接口（`PATCH /api/v1/auth/me`）的自写字段集是显示名、通用属性集、语言、时区与颜色模式（[ADR-authn-selfservice-profile](../../../adr/adr-authn-selfservice-profile.md)）；本包交付显示名（`ProfileSection`）、语言与时区（`PreferencesSection`）与颜色模式（`ColorModeSection`），不交付自由键值对的通用属性集编辑：那需要一个不属于账户页固定字段的通用编辑器，属宿主内容。
- **自助添加标识的 `kind` 是封闭集，限于用户名与邮箱。** 手机走它自己的两步界面（`PhoneSection`，`POST /api/v1/auth/phone`）；`IdentifiersSection` 的添加界面只给用户名与邮箱两种（[authn 登录](../authn/design-authn-login.md)）；档案已列出用户名时，添加界面不再提供用户名（REQ-account-008）：服务端对第二个用户名与对已被他人占用的用户名答同一个 409 `authn.conflict`，文案无法区分二者，客户端因此不发出第二个用户名。
- **不交付登录历史节。** 登录历史没有自助端点，只有管理员接口（[authn-admin](../authn/design-authn-admin.md) 的审计读）；普通账户看不到自己的登录历史，故本包不交付这一节。
- **不交付恢复码。** 认证的因素接口不提供恢复码（[authn-mfa](../authn/design-authn-mfa.md)），故本包不交付恢复码的显示或重生成。
- **不拥有查询客户端。** 每次读经 `@speed/api-sdk` 的生成 react-query（[REF-tanstack-query](../../../references.md)）钩子，跑在宿主拥有的 QueryClient 上；本包从不自造 QueryClient，也不手写查询键，失效一律用导出的查询键构造器。
- **不读存储、不 attach 会话、不导航、不直接触网。** 会话只在一条生在流程之上、由本包节驱动的会话操作存在时以属性传入：绑定添加区起一条 `purpose: 'link'` 流程（`session.startAuthenticatedFlow`），两步验证挑战与安全类自助写的加强认证门控各起一条 `purpose: 'step-up'` 流程（同）。`ProfileSection` 与 `PreferencesSection` 的写不要求新鲜认证，不接会话属性。`ProfileSection` 只经可选回调把服务端存下的显示名交回宿主，不写会话；把该值同步进会话是宿主的接线。没有会话操作要驱动的节不接会话属性（会话列表节就不接）。
- **不发明规格没有的操作。** 认证的因素接口只提供列出、改名与删除（`GET /api/v1/auth/factors`、`PATCH /api/v1/auth/factors/{id}`、`DELETE /api/v1/auth/factors/{id}`），登记的入口是流程；故 `MfaSection` 的状态经读发现，登记走流程，不声明一个不存在的启用端点。
- **不 import `@speed/auth-ui`。** 同层包互不 import。社交渠道是部署的登录方法名，取自已发现文档；本包不再持有宿主传入的渠道表，也不外导渠道配置类型。已绑定行上的提供方取值按方法描述符的 `binding_providers` 解析：取值等于其中一项或以一项为命名空间前缀即归到该方法，描述符没有该项时按方法名匹配；仍匹配不到时回退到本包自己的封闭词表（五个社交名、企业 SSO 族前缀与通用“其它”）。
- **不做服务端判定的替代。** 权限、租户隔离与账户归属都由服务端判定；本包只渲染应答。
- **不判定注册验证状态，也不自行解除限制。** `verification` 由 `GET /api/v1/auth/me` 读出，哪些能力在未验证期间受限由服务端判定；本包只按读到的状态渲染验证节与完成态。判据与账户来源无关，界面因此不对管理员预置或导入的账户另走一条路径。本包也不判定一条已证明地址是否被选作登录方式或默认联系地址：选择由持有人做出，账户唯一一条邮箱地址的自动选择由服务端写下，本包只读标记并按它渲染。
- **地址占用在发码前即被明确拒绝。** 发送与验证两步对已被其他账户预留或持有的地址答 409 `email-taken`，文案点明该地址已被另一个账户使用并让用户换一个；预留的插入是原子的，界面不再用相同的应答隐藏占用。
- **不定义主题预设，也不让预设生效。** 预设的集合、显示名与切换后的效果归宿主与主题 provider；`AppearanceSection` 只排布宿主给出的选项并上报选择。颜色模式不受此条：它的三个取值是本包的固定闭集，落在账户偏好上，但把偏好变成配色仍是主题 provider 的事。

## 外部接口契约

`web/packages/account-ui/src/index.ts` 是公开接口：`ProfileSection`；`PasswordSection`（连同 `PasswordSectionProps`）；`PhoneSection`（连同 `PhoneSectionProps`）；`IdentifiersSection`（连同 `IdentifiersSectionProps`）；`ContactVerificationSection`（连同 `ContactVerificationSectionProps`）；`PreferencesSection`；`AppearanceSection`（连同 `AppearanceSectionProps`、`ThemePresetChoice`、`ThemePresetSwatch`）；`ColorModeSection`（连同 `ColorModeSectionProps`）；`SessionsSection`（连同 `SessionsSectionProps`）；`SocialBindingsSection`（连同 `SocialBindingsSectionProps`）；`BindingCallbackHandler`（连同 `BindingCallbackHandlerProps`）；`MfaSection`（连同 `MfaSectionProps`）；`OwnerTransferRequestsPage`（连同 `OwnerTransferRequestsPageProps`）；`PendingOwnerTransferRequests`（连同 `PendingOwnerTransferRequestsProps`）；`StepUpDialog`（连同 `StepUpDialogProps`）；以及命名为 `ACCOUNT_UI_NAMESPACE`、`accountUiResources` 的资源对。`web/packages/account-ui/src/internal/` 下的错误文案解析器、失败横幅、流程步渲染器与翻译钩子是族内管线，不外导（`StepUpDialog` 是对内部对话框的有意外导）。加强认证对话框与门控的归属由 [ADR-web-auth-seams](../../../adr/adr-web-auth-seams.md) 裁定：对话框以 `StepUpDialog` 外导、**只给宿主用**（同层的 `admin-ui` 与 `auth-ui` 不得 import 它，那是一条同层边），安全类自助写的加强认证门控用 `@speed/auth-core` 的 `useStepUpGate`。

```tsx
interface PasswordSectionProps {
  readonly session: AuthSession
  readonly withoutLoginName?: 'form' | 'explain' // 缺省 'form'；'explain' 时无登录名则先说明 409
}

interface PhoneSectionProps {
  readonly session: AuthSession
  readonly humanGate?: AuthnHumanGate // 已读到的发现文档的人机门槛；缺省由本节读方法文档
  readonly onCancel?: () => void // 与 onAdded 成对给出或都不给；宿主自己控制添加表单显隐时给出，收起宿主持有的表单
  readonly onAdded?: (phone: string) => void // 验证落定且宿主挂载的档案重读完成之后交给宿主的已绑定号码（E.164）；本节只失效档案查询、不订阅它。给出时本节保留成功句、由宿主收起表单并在区块内确认；两个回调都不给时本节退回号码一步并在自己的结果区确认
}

interface IdentifiersSectionProps {
  readonly session: AuthSession
  readonly emailAvailable?: boolean // 添加界面是否提供邮箱一项；缺省提供
  readonly offerUsername?: boolean // 添加界面是否提供用户名一项；缺省提供
  readonly humanGate?: AuthnHumanGate // 已读到的发现文档的人机门槛；缺省由本节读方法文档
  readonly returnPath?: string // 宿主当前路径，随加强认证流程作 return_to；缺省用部署的默认回跳目标
  readonly axis?: 'both' | 'signIn' | 'contact' // 本节管理哪条轴：both 缺省；signIn 去掉联系方式控件与列表；contact 去掉登录方式开关与列表
  readonly showAddButton?: boolean // 本节是否渲染自己的添加入口；false 时把入口留给宿主，经 openAddSignal 打开；contact 轴没有邮箱可列时，本节自己的入口落在空态里
  readonly openAddSignal?: number // 宿主递增以打开添加界面；首次之后的每次变化打开；与本节自带的添加入口走同一条开启路径，开启时关闭行内验证并清空节内共享结果，因此一节同时至多一条码流程
}

interface ContactVerificationSectionProps {
  readonly session: AuthSession // 发送验证码前的人机验证块；发送不开加强认证门控，受保护后果的验证经同一属性开门控
  readonly initialChangeOpen?: boolean // 进页即展开更换邮箱表单；缺省关闭（停在验证码一步）
  readonly autoSend?: boolean // 未验证且有目标邮箱时于本次挂载自动发一次码；缺省 false
  readonly humanGate?: AuthnHumanGate // 已读到的发现文档的人机门槛；缺省由本节读方法文档
}

interface ThemePresetSwatch {
  readonly primary: string // 预设在当前颜色模式下的主色
  readonly surface: string // 页面背景色，作方块的填充
  readonly border: string  // 描边色，与 surface 的对比不低于 3:1
}

interface ThemePresetChoice {
  readonly id: string
  readonly label: string // 宿主已翻译
  readonly swatch?: ThemePresetSwatch // 宿主按当前颜色模式算出；缺省不画色样
}

interface AppearanceSectionProps {
  readonly presets: readonly ThemePresetChoice[] // 宿主提供的预设，按显示次序
  readonly value: string                          // 当前预设 id
  readonly onChange: (id: string) => void         // 选择回调，收到预设 id
}

interface ColorModeSectionProps {
  readonly effective: AppThemeModePreference      // 账户未保存过时显示的当前生效值
  readonly onApplied: (value: AppThemeModePreference) => void // 写入成功后的通知
  readonly hideLabel?: boolean                    // 由宿主用行标题命名
}

interface SocialBindingsSectionProps {
  readonly session: AuthSession
  readonly returnTo: string // 宿主的绑定回调路由；作为 link 流程的顶层 return_to 发出。分离源部署传受信源下的绝对 URL；服务端接受路径或该 URL
  readonly onAuthorizeUrl?: (url: string) => void
  readonly providerIcon?: (provider: string) => ReactNode // 渠道品牌图标，按方法名
  readonly returnPath?: string // 宿主当前页；link 流程把它作为 return_to 的 return 查询带上，也是 step-up 流程的 return_to
}

interface StepUpDialogProps {
  readonly open: boolean
  readonly session: AuthSession
  readonly onSuccess: () => void
  readonly onCancel: () => void
  readonly accountHref?: string // 宿主的账户设置路由；给出时在「先登记两步验证」旁渲染链接
  readonly onRelogin?: () => void // 重新登录出口（本部署无法升级、会话方法无法复证或企业单点登录要求）先触发它，供宿主记录待恢复的操作；随后才取消门控并结束会话
  readonly excludeFactorId?: string // 本次加强认证不得提供的因素（正要被删除的那一个）；其它入口不给
  readonly notice?: string // 渲染在控件上方的后果说明，由调用方译好；不给则不渲染
  readonly requiresMultiFactor?: boolean // 被拒的要求本身是多因素（组织的多因素要求、无论有无因素都要求第二因素的写）；给出时没有因素的账户直接得到先登记两步验证的说明，不读会话、不起流程
}

interface BindingCallbackHandlerProps {
  readonly session: AuthSession
  readonly onBound?: () => void
  readonly absent?: ReactNode // 读不到流程、且部署没有 redirect 方法时渲染
  readonly initialError?: string // 回跳片段里的问题码；给出时直接渲染它，不读流程
  readonly onDismiss?: () => void // 流程已确定不存在（回跳被拒、流程读不到）时的唯一动作：返回账户页
}

interface MfaSectionProps {
  readonly session: AuthSession // 登记与挑战都驱动流程
}

interface OwnerTransferRequestsPageProps {
  readonly request?: string // 详情视图读取的请求；缺省或空串渲染列表
  readonly requestHref?: (id: string) => string // 列表行的详情链接；缺省时列表行交给 onOpenRequest
  readonly onOpenRequest?: (id: string) => void // 宿主打开详情视图
  readonly listHref?: string // 列表的地址；详情视图的面包屑经它回到列表
  readonly listLabel?: string // 面包屑里这一段的文字；缺省取页面标题“所有权转移请求”，listHref 指向别的页面时由宿主写那个页面的名称
  readonly onOpenOrganization?: (tenant: string) => void | Promise<unknown> // 确认成功后打开该组织
}

interface PendingOwnerTransferRequestsProps {
  readonly requestHref?: (id: string) => string // 行的详情链接；缺省时行交给 onOpenRequest
  readonly onOpenRequest?: (id: string) => void // 宿主打开详情视图
}
```

自助写节的 `session` 属性按用途分述。`PasswordSection` 与 `IdentifiersSection` 取它驱动加强认证门控的对话框：一次写被拒为 401 `authn.insufficient_user_authentication` 时开一条 `purpose: 'step-up'` 流程（`session.startAuthenticatedFlow`），成功后重跑那次被拒的写恰好一次。加强认证服务于改口令、添加用户名、选作或取消登录方式、设置默认联系地址、删除标识，以及后果受保护的验证。`PhoneSection` 与 `ContactVerificationSection` 的发送一步不要求新鲜认证，不开加强认证门控：它们取 `session` 是为了发送验证码前的人机验证块（`useHumanVerification`），`IdentifiersSection` 的邮箱发送也从同一属性取得证明；发送（登记与更换目标地址）被拒时按普通失败渲染，不重放。验证的后果改变账户据以证明或找回自己的事实时（一条将成为默认联系地址或唯一邮箱地址的邮箱、一个将取代已启用短信因素目标的新手机号），服务端以 401 要求加强认证，两节用同一条门控打开对话框，成功后重放同一验证码恰好一次（REQ-security-013、REQ-security-014）。替换调用方凭据的写另用同一个会话操作开身份切换窗口、在写后的失效与重读结算之后释放（见“轮换点上的身份切换窗口”）。`ProfileSection` 与 `PreferencesSection` 的写不要求新鲜认证，不接会话属性，也不改凭据、不打开这一窗口；它们的读与写本身是走共享访问令牌的生成调用，不经会话操作。`ProfileSection` 另经可选属性 `onDisplayNameSaved` 把写落定的显示名交回宿主，宿主把它转给会话的 `setDisplayName`；本节既不 import 也不调用会话。

`SocialBindingsSection` 的 `session` 属性经 `session.listMethods`（`GET /api/v1/auth/methods`）读部署的发现文档：添加区只渲染 `kind=redirect` 且未绑定的方法，名称取描述符的 `label`（缺省用方法名），并为点击起一条 `purpose: 'link'` 的流程（`session.startAuthenticatedFlow`），`returnTo` 作为该流程请求的顶层 `return_to` 发出，`returnPath` 是站内相对路径时另以 `return` 查询参数附在其后，指明绑定从哪个账户页起手；分离源部署传受信源下的绝对 URL，服务端接受路径或该 URL。方法是否已绑定，以及已绑定行的提供方取值归到哪个方法，都经同一份描述符的 `binding_providers` 解析：取值等于其中一项或以一项为前缀即归到该方法，描述符缺少该项时按方法名匹配；该方法就此与任一已绑定取值匹配上时，添加区不再提供该渠道。`MfaSection` 的 `session` 属性为登记起一条 `purpose: 'enroll'` 的流程、为挑战起一条 `purpose: 'step-up'` 的流程，并经 `session.listMethods`（`GET /api/v1/auth/methods`）读本部署装配的因素以决定提供哪些登记入口：读因子清单、删因子与解绑的读写本身是走共享访问令牌的生成调用；删已启用因素与解绑另用同一属性开身份切换窗口（见“轮换点上的身份切换窗口”）。`SessionsSection` 不接会话属性，只接一个可选的 `renderHeaderAction` 渲染槽：它显示谁的会话、谁有权撤销，来自调用方绑定的客户端与它的访问令牌。该槽收到“退出其他设备”控件并返回代其渲染的节点，宿主借此把动作放进自己的块标题动作区（演示宿主以 portal 渲染进标题槽）；不传时本节在列表上方自行渲染该动作，纯表面上即独立一行。槽只在动作确实会渲染时（列表已结算且另有一条可撤销会话）被调用。

**社交卡片的出现由装配决定。** 本包导出 `useSocialMethodsAvailable(session)`：它读发现文档，回答是否至少有一个 `kind=redirect` 的方法，读失败答“没有”。宿主据此与账户已绑定的身份数共同决定是否渲染整张社交卡片（含标题、图标与说明）：没有任何社交方式且账户没有已绑定身份时，整张卡片不出现；有方式而无绑定，卡片照旧出现并列出可绑定的提供方；账户已有绑定身份时，即使发现文档读失败也照常显示，不把用户已有的数据藏起来。

**`AppearanceSection` 是受控的外观选择。** 它经 `SectionCard` 渲染一节，标题与说明取自本包命名空间；下拉列出宿主传入的全部预设，当前值标记为选中，选择时把该预设的 id 交给 `onChange`。预设带 `swatch` 时，选项与收起后的当前值都在名称前画一块与文字同高的色样：底色取页面背景色，描边取与背景对比不低于 3:1 的颜色，中间一个主色圆点；圆角取方块宽度的固定比例（不超过四分之一），不随预设的圆角变化；不用渐变与阴影；色样只作装饰，不进可及名。不带 `swatch` 的预设只渲染名称。`hideLabel` 去掉控件自己的可见标签，由宿主用行标题命名它，可及名仍由控件携带。预设列表为空或只有一项时，标题与带标签的控件照常渲染，不塌陷。控件下方有一行说明（`appearance.theme.helper`），说预设改变什么，并写明这项选择只保存在这台设备上；它与偏好节语言、时区两条说明同位置同形态。它不 import `@speed/theme-presets`、不读主题 provider：预设存在与否、叫什么、色样取什么颜色、选中后如何生效都是宿主的事实。

**`ColorModeSection` 自己读写账户，但按偏好生效仍归宿主。** 它经 `SectionCard` 渲染一节，下拉固定三项，依次为未选择（跟随设备外观）、深色、浅色，名称取自本包命名空间。“未选择”是账户不保存偏好的状态，存储值仍是 `system`；选择它时成功句读“颜色模式已设为跟随设备外观”，不把选项名嵌进“颜色模式已设为〈取值〉”的句式。账户的 `color_mode` 非空时它就是选中项；为空时选中项是宿主给的 `effective`，即当前实际生效的偏好。选择后先 `PATCH /api/v1/auth/me` 的 `color_mode`，成功才失效档案读并调用 `onApplied`，失败保留原值、由本节自己的反馈作用域报错。它不读主题 provider、不碰设备存储：把值交给 provider、更新设备镜像都是宿主在 `onApplied` 里做的事。

**查询键构造器是公开接口。** 失效用本包导出的查询键构造器（如 `getAuthnSessionListQueryKey`），不经手写键。账户自己的标识与绑定读自 `GET /api/v1/auth/me`（其 `identifiers` 与 `links` 字段），无独立的清单端点，故无对应查询键。

**对外接口。** 公开接口是上述导出集；渠道词表不外导，社交渠道与已绑定提供方都由发现文档解析。变更按 TypeScript 的源码语义分类：新增导出、新增可选字段是源码兼容的；删除导出或字段、改既有导出或字段的含义或名、改签名（参数或返回类型），是不兼容变更。把必选与可选互转按位置判：输入位（宿主提供的 prop 或参数）放宽兼容、收紧不兼容；输出位（宿主读取的返回类型或结果字段）相反：放宽为可选使读出的值成为 `T | undefined`，strictNullChecks 下只有在要求 `T` 处使用它的消费者无法编译（对可能为 undefined 的值做成员访问报 TS18048，赋给 `T` 或传入要求 `T` 的形参报 TS2322/TS2345），仅转发或在宽松处使用（模板串、比较、`??`、可选链）的消费者仍编译，故可能破坏消费者、是不兼容变更。文档化的用法由 `web/packages/account-ui/src/usage-example.test.tsx` 端到端编译并运行，故 README 的装配不能与 API 漂移。

## 依赖

| 依赖 | 用途 |
|---|---|
| `@speed/auth-core` | 流程操作与本部署方法发现的 `AuthSession` 类型与操作（`startAuthenticatedFlow`、`answerFlow`、`readFlow`、`listMethods`），加强认证门控的 `useStepUpGate`，以及 `./webauthn` 子路径的通行密钥驱动 |
| `@speed/api-sdk` | 每次读的生成 react-query 钩子、每次写的生成 mutation、查询键构造器，以及档案读取（`authnProfileGet`）与社交回跳读取（`authnLoginCurrent`）的调用 |
| `@speed/ui-kit` | `AsyncSection`、`ConfirmDialog`、`ListSkeleton`、`TotpEnrollmentPanel` 与跨表面状态原语（`errorCodeOf`、`InlineError`、`InlineSuccess`、`WriteFeedbackRegion`、`useWriteFeedback`、`visuallyHiddenSx`）；手机号的起始国家上下文（`usePhoneCountryDefault`）与显示时区（`useResolvedTimeZone`，经 `useAccountTimeZone` 转出） |
| `@speed/i18n` | 命名空间注册与文案的翻译钩子；语言名（`languageDisplayName`）、时间格式化（`formatInstant`）与时区偏移（`formatTimeZoneOffset`） |
| `@tanstack/react-query` | peer（必需）：宿主供给的 QueryClient 与它上面的钩子 |
| `react`、`react-dom`、`@mui/material`（[REF-mui](../../../references.md)）、`@emotion/*`（[REF-emotion](../../../references.md)） | peer（必需）：宿主拥有的 React／MUI 树 |

`@speed/api-client` 是 devDependency：公开类型不引用它，只有测试夹具绑定真实客户端。方向是 `@speed/account-ui` 比 `@speed/auth-ui` 的层高一档，处于生成钩子这一层之上；`@speed/auth-ui` 从不被 import。

## UML 图

一次读取与一次写入的路径。图里画不到的约束：读经生成的钩子跑在宿主 QueryClient 上，写经同一 `bindRequestFn` 绑定的生成 mutation；两步验证的登记入口另经会话操作 `session.listMethods`（`GET /api/v1/auth/methods`）读本部署装配的因素，绑定添加区经同一操作读本部署的 redirect 方法，安全类自助写被拒要求加强认证时另经会话操作 `session.startAuthenticatedFlow` 起一条 `purpose: 'step-up'` 流程；验证节读同一档案读取的 `verification`，它的发送、验证与更换复用标识与手机的自助回路；时间一律按显示时区显式格式化（该值由宿主交给 ui-kit 解析），不用 Intl 的进程本地缺省；显示时间之外，服务端词表（登录方式、因素种类、渠道）只在白名单内渲染，白名单外的因素种类在流程步里按原值呈现。

```mermaid
sequenceDiagram
    participant U as 用户
    participant S as 账户节
    participant Q as QueryClient(宿主)
    participant C as 绑定的客户端
    U->>S: 打开账户页
    S->>Q: 生成钩子（useAuthnSessionList、useAuthnMfaFactors、authnProfileGet）
    Q->>C: 请求（宿主访问令牌）
    C-->>Q: 应答
    Q-->>S: 数据
    S->>S: 按显示时区与语言渲染
    U->>S: 一次写（撤销、解绑、存偏好）
    S->>C: 生成 mutation
    C-->>S: 应答
    S->>Q: 用查询键构造器失效相关查询
```

## 核心数据结构

| 概念 | 结构 | 说明 |
|---|---|---|
| 显示时区 | `useResolvedTimeZone`（经 `useAccountTimeZone` 转出） | 宿主把账户存下的时区装进 ui-kit 的显示时区上下文，本包读已解析的值；上下文、浏览器时区与 UTC 的解析链只在 i18n 一处，本包不另读偏好。时间经 `formatInstant` 按该时区渲染 |
| 渠道词表 | 发现文档的描述符 | 添加区取 `kind=redirect` 的方法名与 `label`，并以描述符的 `binding_providers` 判定方法是否已绑定；已绑定行按同一组 `binding_providers` 匹配（相等或以一项为前缀），缺该项时按方法名，仍匹配不到回退到本包自己的封闭词表 |
| 注册验证状态 | `verification` | `GET /api/v1/auth/me` 的 `{state, email, since}`：`state` 取 `none`（没有邮箱，本规则不适用）、`pending`（有邮箱而没有一条已证明的）、`verified`（已有一条证明），判定与账户来源无关；`email` 是当前状态下的地址：`pending` 时是未证明标识或未证明预留中最早的一条，`none` 时为空；`since` 是首次证明时刻，从未证明过邮箱时为 `null`。`pending` 的 `email` 可能已经是登录标识（管理员或导入写下的邮箱），也可能只是一条未证明预留；界面只按地址发码，不假设它的来源 |
| 标识的已证明性 | `proven`、`verified_via` | `proven` 对 `email-code`、`sms-code` 与 `idp:<provider>` 为真，对 `invite`、`admin`、`import-unverified` 与 `self` 为假。chip 只看 `proven`，二值：真读“已验证”，假读“未验证”；`verified_via` 不参与 chip 的取值，也不为未证明来源另造标签。用户名行不渲染归属 chip（登录名没有归属可证明）。`proven` 同时是选择的前提：只有已证明的邮箱与手机可以被选作登录方式，只有已证明的邮箱可以被选作默认联系地址（REQ-account-065、REQ-account-066） |
| 联系方式与登录方式 | 档案读出的标识条目上的选择事实 | 每条已登记的邮箱与手机都是联系方式；是否作登录方式由持有人选择，邮箱另有它与默认联系地址的关系。未作登录方式的地址与号码仍列在联系方式中。未证明的邮箱或手机不能作登录方式，未证明的邮箱不能作默认联系地址（REQ-account-061、REQ-account-065、REQ-account-066）。验证只写归属，不改登录方式的位置（REQ-account-062）；默认联系地址在已登记并已证明的邮箱中恰好一条（REQ-account-063） |
| 加强认证流程 | `StepUpFlow` | 一条 `purpose: 'step-up'` 流程的驱动；成功后重跑被门控的动作 |
| 外观选择 | `ThemePresetChoice`、`ThemePresetSwatch` | 宿主提供的一个预设：id、已翻译的显示名与可选的色样（主色、页面背景色、与背景对比不低于 3:1 的描边色，按当前颜色模式取值）；`AppearanceSection` 只渲染与上报 |
| 颜色模式偏好 | `AppThemeModePreference` | ui-kit 的三态偏好 `light`、`dark`、`system`；本包只取类型，账户上的字段名是 `color_mode` |
| 命名空间 | `accountUiResources` | `zh-CN` 与 `en-US` 两份目录，叶子键集相同 |

## 核心算法与流程

### 表单的动作行与字段宽度

本包的每个表单把动作行排在字段之下：主操作在最右，次要操作在其左，相邻控件只隔主题间距的一个步长；动作行占满表单的内容宽度，右缘落在表单内容区右缘。没有提交动作的表单（例如内联显示名的自动提交字段）不渲染动作行。

**表单字段宽度。** 文本字段占满所在容器的内容宽度：卡片内容区、对话框内容区或行内编辑器的文本列。同一页的表单字段取同一宽度，节内不以窄栏改写字段宽度；需要更窄的容器时由宿主限定容器，字段随之收窄。600px（ui-kit 的 `FORM_MAX_WIDTH`）是阅读宽度的上限：容器的内容宽度超过它时字段停在 600px，宿主与节都不为占满卡片把它改大。示范宿主的账户分页页框占满内容区，卡片里的表单字段停在这个上限，卡片宽于它时表单靠左，右侧留白（示范宿主见 [starters](../design-starters.md)）。行内重命名编辑器的名称字段占满该编辑器的文本列，取消与保存的动作行在其下一行靠右。登记面板的名称字段与流程步沿用同一规则。

**控件宽度。** 下拉与选择器等控件按自身内容取宽，不属于表单字段：语言、时区、外观预设与颜色模式的选择器上限 24rem，登录方式组的邮箱选择器最小 18rem，都低于表单字段的 600px 阅读宽度上限。这些收窄是控件的宽度，不是表单字段的宽度；同页的文本字段不因它们而收窄。

### 安全类自助写的加强认证门控

改口令、添加用户名、把邮箱或手机选作或取消登录方式、改选默认联系地址与删除标识要求新鲜认证（REQ-security-013）：一次写被服务端判为未完成加强认证时答 401 `authn.insufficient_user_authentication`。登记并验证一条邮箱或手机本身不要求新鲜认证；发送（登记与更换目标地址）被拒时按普通失败渲染，不重放。验证的后果改变账户据以证明或找回自己的事实时（一条将成为默认联系地址或唯一邮箱地址的邮箱、一个将取代已启用短信因素目标的新手机号），服务端以 401 要求加强认证，本节同样经门控打开对话框，成功后重放同一验证码恰好一次（REQ-security-014）。节把该次写的输入记在 `@speed/auth-core` 的 `useStepUpGate` 里，打开加强认证流程对话框（`StepUpDialog`，宿主亦可用）驱动一条 `purpose: 'step-up'` 流程；流程完成加强认证后，门控重跑被记住的那次写恰好一次，取消则不重跑。被拒的 401 也可是租户准入层的 `authn.sso_required`：本地的 TOTP（[REF-rfc6238](../../../references.md)）、短信与通行密钥都满足不了它，门控因此不开因素流程，对话框点名企业单点登录并只给重新登录出口（`session.logout` 结束会话，宿主会话门收敛到登录页），不读因素清单。

加强认证的拒绝码与登录失败码都在 401 上：改口令的当前口令不匹配是 401 `login-failed`，与加强认证的 401 靠问题码区分：改口令的 401 落在当前口令字段上，加强认证的 401 开门控。手机与邮箱的发送不要求新鲜认证，被拒时按普通失败渲染且不重放；验证的后果改变账户据以证明或找回自己的事实时同样以 401 要求加强认证，此时开门控并重放同一验证码恰好一次；添加用户名、登录方式的选择与默认联系地址的改选各自门控，被拒只重跑那次被拒的写。

写成功后按“改一次就失效”失效相关查询（读档的失效档案读、改口令、添加用户名与把邮箱或手机选作登录方式再失效会话列表，因为这些路由会撤销其余会话），让视图收敛到服务端应答。

### 代为操作期间的凭据节

代为操作期间服务端拒绝凭据写入（403 `impersonation-restricted`，[authn-impersonation](../authn/design-authn-impersonation.md)），本包据会话快照的 `impersonating` 把凭据节改成只读，不等写入被拒才说明。快照由各节已接收的 `session` 给出，本包订阅它的变化，不新增属性。列表类的节（`IdentifiersSection`、`MfaSection`、`SocialBindingsSection`）照常列出标识、因素与外部身份，不渲染添加、删除、改名、登录方式开关、默认联系地址、验证与解绑这些写入控件，也不渲染它们的对话框与面板；表单类的节（`PasswordSection`、`PhoneSection`、`ContactVerificationSection`）不渲染表单，只渲染一句 `impersonation.credentialsReadOnly`，`ContactVerificationSection` 也不自动发送。写入控件不渲染而不是设为不可用：这个状态贯穿整个代为操作期间，控件在其中不会变为可用。页面一级的说明由宿主给出。`ProfileSection`、`PreferencesSection` 与 `SessionsSection` 不受影响。

### 联系方式与登录方式的呈现与选择

账户页把账户的联系方式与登录方式分列呈现（REQ-account-061）。决策见 [ADR-authn-contact-and-login-ways](../../../adr/adr-authn-contact-and-login-ways.md)。登录方式组列出用户名、被持有人选作登录方式的邮箱与手机、通行密钥，以及已绑定的社交与企业身份；联系方式组列出每一条已登记的邮箱与手机，其中默认联系地址另行标出。登记的邮箱与手机恒为联系方式，登录方式由持有人另行选择；同一个值可以同时出现在两组，未作登录方式时只出现在联系方式组，两条事实互不派生。

**“作联系方式”不是一个开关。** 已登记的邮箱与手机恒在联系方式组，界面不为它提供关闭控件；`PUT /api/v1/auth/identifiers/{id}` 的 `contact` 字段不再是客户端的写入项，省略它或写为真都不改变任何事实，写成假被服务端拒绝（[authn 登录](../authn/design-authn-login.md)）。登录方式的选择是组级的，不是每行一个开关：合并视图把登录方式组按种类分段，每段只渲染组标题、该段的组级控件与一句说明（用户名段没有登录方式开关，也没有移除动作），不渲染逐条地址或号码行，联系方式组不承载登录方式的选择。地址在选择框里呈现，用户名与手机由说明句呈现。用户名段的说明句陈述用户名是固定登录名、不能更改或删除（`identifiers.usernamePermanent`），没有可切换的控件，也没有移除动作。`axis` 属性把同一节拆成两轴：用户名段只在登录方式轴渲染（`signIn` 视图与合并视图），`contact` 轴不渲染用户名段，也不提供用户名相关动作。邮箱段的开关表示账户是否用邮箱登录，开启后由一个选择框在已证明的地址中选一条，关闭后选择框让位给一行说明；写走同一条路由的 `sign_in` 字段，打开把所选地址移入登录方式组，关闭把它退回联系方式组，地址恒在联系方式组。手机段的开关切换该段的代表号码；号码已证明但未作登录方式时，该段的说明读“当前未使用该手机号登录”，与关着的开关一致。两段的开关各带一个可见标签，写明它控制的设置：邮箱段读“用邮箱登录”，手机段读“用手机号登录”（`identifiers.signInSwitch.email`、`identifiers.signInSwitch.phone`）。可见标签就是开关的可及名，不随开关状态变化，开或关只由开关的选中态表达，名字不写开关将要执行的动作。未证明的邮箱不进入选择框，未证明的号码也不进入可选值（REQ-account-065）。默认联系地址是邮箱行上的独立控件，不是登录方式的选择：选作默认的邮箱在联系方式组里标为默认，不改变它的 `contact` 与 `sign_in`。登录方式的组级写与改选默认联系地址走加强认证门控；登记与证明一条邮箱或手机不要求新鲜认证。

1. **登录方式与默认联系地址只从已证明的条目里取。** 验证一条邮箱或手机只证明账户对该值的归属，不把它选作登录方式，也不决定它是否为默认联系地址；默认联系地址按已证明邮箱中恰好一条的规则成立（REQ-account-062、REQ-account-063）。未证明的邮箱或手机不出现在登录方式的候选项里，也不能作默认联系地址；直接请求这样的选择由服务端拒绝（REQ-account-065、REQ-account-066）。
2. **登录方式由持有人选择。** 持有人在本人的已登记并已证明的邮箱与手机中，分别选择哪些可以登录；未被选中的地址或号码即使已登记并已证明，也不能完成对应的登录（REQ-account-064）。取消选中只取消它作为登录方式的资格，不改变归属；该值仍为已验证，可再次被选中，并照常留在联系方式组（REQ-account-062）。
3. **默认联系地址在已登记并已证明的邮箱中恰好一条。** 账户持有已登记并已证明的邮箱时，其中恰好一条是默认联系地址，用于向该账户发送通知；持有人尚未改选时，最早被证明的那条是默认联系地址，持有人改选后，新地址成为默认联系地址，原地址不再是。账户没有已登记并已证明的邮箱时没有默认联系地址（REQ-account-063）。默认联系地址只从邮箱中取，手机不作默认联系地址。
4. **外部身份与通行密钥是各自一类登录方式。** 已绑定的社交与企业身份列在登录方式组，标明哪些提供方可以登录该账户；联系方式组只有邮箱与手机，没有提供方（REQ-account-067）。通行密钥也列在登录方式组（REQ-signin-024）；它同时可作第二因素，因素清单与登记入口归 `MfaSection`（REQ-security-003）。解绑与删除的最后登录方式判定把已选作登录方式的邮箱、手机与已绑定外部身份一并计入，账户须至少保留一种非通行密钥的登录方式（REQ-security-040）。
5. **新的口令登录只接受用户名与已选作登录方式的邮箱。** 口令登录的标识是用户名，或账户持有并已选作登录方式的邮箱；已登记并已证明但未被选中的邮箱不能完成口令登录。提供方声明的地址从不作口令登录名，口令登录与提供方登录不混用（REQ-signin-006、REQ-signin-038）。
6. **既有数据不迁移。** 既有标识与绑定继续按写入时的方式工作，包括由提供方声明写下的邮箱标识；本包照常列出并使用这些行，不改写、不补写、不删除。本规则只作用于新的登录与新的写入（REQ-account-007、REQ-signin-037、REQ-signup-050）。新经社交或企业首登开立的账户不带提供方声明的地址，账户页因此只显示实际登记的联系方式与登录方式（REQ-signup-048）。

### 表格与行级动作

账户页的列表按内容分两种表法。会话列表是列表行，不是表格：`SessionsSection` 用 `<ul>`/`<li>` 一条会话一个条目，条目两行：第一行是设备名（粗体）与“当前会话”胶囊，第二行是弱化小字“地址 · 最近活动 时间”（`sessions.rowDetail`，地址或时间缺失时省略对应片段，只有时间时用 `sessions.rowActivity`）；授权码换来的会话（条目带 `client`）以客户端名字代替设备名作第一行（客户端没有名字时第一行仍用设备名），第二行的时间改用批准时间（`created_at`，`sessions.clientRowDetail` 与 `sessions.clientRowActivity`），地址仍按有无保留，撤销控件的可及名与撤销成功的文案则沿用本行的名字；行尾是非当前会话的退出图标按钮，当前会话那一行不渲染该按钮。没有列头，也不保留任何列宽与对齐规则。联系方式是短值列表：标识节的联系方式表（`contact` 轴）、合并视图的联系方式组与宿主账户页手机块的手机表都把每条地址或号码列成短值行，不带表头；首列是地址或号码，中间列只放归属 chip（合并视图的邮箱行另在行下放“默认联系”单选），行级动作放在行尾。行尾只有一项可用动作时，该动作渲染为一个直接的小号按钮；有多项可用动作时，它们作为一个 `ActionRow size="small"` 同组渲染。行级动作没有触发菜单。邮箱行的可用动作是验证、设为默认联系与移除：验证只在该行是未证明的邮箱、部署有邮件通道且账户不处于待验证时出现；设为默认联系只在该行是已证明的邮箱、且该行尚未是默认联系时出现：当前默认项上不渲染该按钮，原因由行上的默认联系标记说明；被“最后登录名”规则豁免的行不渲染移除按钮。合并视图的联系方式行把默认联系保留为行下的单选，行尾只放验证与移除，两项的出现规则与表格一致。手机行的动作是移除。两张联系方式表的地址列取同一宽度，chip 列与动作列因此对齐。

**联系方式表没有邮箱时显示空态。** `contact` 轴读到的档案里没有任何邮箱、账户也不处于待验证时，联系方式表的位置换成一段左对齐的空态：第一句说还没有添加邮箱，第二句说没有邮箱的后果（收不到邮件通知，忘记密码也无法通过邮件找回）。本节渲染自己的添加入口时（`showAddButton` 为真），入口“添加邮箱”是这段空态唯一的动作，也是这张卡片的主操作，渲染为实心按钮，列表之下不再重复；它与列表之下的入口走同一条开启路径：添加表单展开时空态随列表一起让位，取消后回到空态，焦点回到入口。部署不提供邮箱添加（`emailAvailable` 为假）时空态只有两句说明。`verification.state` 为 `pending` 时不渲染这段空态：账户已有待验证的地址，由验证节呈现。宿主把入口交给本节时，自己不在区块标题旁另给添加按钮，同一张卡片只有一个添加入口。

行尾的移除按钮用危险色，点击后经 `ConfirmDialog` 的危险变体确认。会话行的撤销不在行尾的动作组里：撤销自己的会话直接生效，撤销其余会话经一次确认。行尾按钮沿用各界面已有的措辞：验证取 `identifiers.verify`、设为默认联系取 `identifiers.axes.defaultContact`、移除取 `identifiers.remove`，宿主的手机行沿用账户页自己的删除文案。

### 所有者转移请求的确认与拒绝

列表读 `GET /api/v1/auth/me/owner-transfer-requests`，每条给出组织名称与显示名、发起与截止时刻，以及请求来自的账户的显示名与用户名；详情读同前缀的 `/{request}`，带同样的字段，包含终态，深链在一次决定之后打开时据此渲染结果。待处理时详情给确认与拒绝控件：确认与拒绝各经一次确认，对话框都用默认色调：确认让调用方获得所有权与管理员角色，不收回任何人的权限，后果写在正文里；拒绝时所有权不动。确认成功后失效列表、该请求与组织资料读（资料读以租户前缀套键），页面停在原处并显示点名该组织的确认；拒绝成功后同样失效列表与请求。失败按写自身的应答解析：404 是请求不存在或不属于调用方，403 `authn.contact_required` 是确认者未证明邮箱；409 时重读该请求，到期读作到期，其余终态读作已结束，都停在详情页而不猜测具体原因。
列表与详情各只有一张卡片。列表卡里每条请求是一行：组织显示名、来自的账户、发起与截止时刻，行末是“查看请求”；行与行之间用分隔线，不给每条请求另套边框；读取中、读取失败与没有待处理请求时的空态也在这张卡里，页面副标题是列表上唯一一句说明。详情页以面包屑回到列表，页标题是组织显示名；卡片先写状态，再写“来自”一行与两个时刻，再写一句随状态变化的说明：待处理时说明确认的后果，确认、拒绝、撤回或到期之后只说结果；待处理时的动作按 ui-kit 的操作行靠右成组，“确认并成为所有者”在最右。卡内不另放返回列表的按钮。待处理请求一节复用列表卡的行：一张标题为“待处理的所有权转移请求”的卡片，行内容与链接同列表，不另写说明；首次读取失败时是一行错误，取 `transferRequests.sectionError`，重试取 `transferRequests.retry`；重试进行中这一行保持挂载并标忙（`aria-busy`），焦点留在重试按钮上，成功后按有无待处理请求渲染。已有列表而刷新失败时，保留旧列表，卡内另加一行警告取 `transferRequests.sectionStale`，说明列表可能已过期，并给同一个重试；已有的列表为空而刷新失败时，按首次读取失败渲染。组织一律以显示名点名，显示名为空时用名称；交给宿主“打开组织”的仍是名称。发起与截止时刻之前另有一行“来自”，写出请求来自的账户：显示名与用户名都有且不同时两者并列，只有一个时写那一个，都没有时不写这一行。

### 轮换点上的身份切换窗口

替换调用方凭据的写在服务端提交时换上新的 cookie 与令牌。以旧凭据发出的读可能在新凭据生效前答匿名：已在进行中的读，或同一轮里由焦点、重连与 `staleTime` 0 触发的读。会话的静默分支默认把这一匿名应答当作会话结束，监听会话的壳随之清缓存并显示登出视图。因此，发起页在写之前同步调用 `session.beginIdentityTransition()` 打开一个窗口，并在写后的失效与重读结算之后调用它返回的释放函数。窗口打开期间、入口前已打开、或入口后才打开时仍在进行中的读，其匿名应答被丢弃：快照不变，发起该读的请求保留自己的 401，认证成功的应答照常接受。窗口不延迟或暂挂请求，只改变静默分支如何对待显式匿名应答；它只作用于 cookie 会话的静默分支，不影响令牌刷新路径。窗口计数可嵌套，释放幂等，被加强认证门控重跑的一次写自开自己的窗口。

窗口是否打开以写是否替换调用方凭据为准，与动作名称无关。适用入口：`PasswordSection` 的改口令、`IdentifiersSection` 的一步写入用户名与行内把一条已证明的邮箱选作登录方式的写、`SocialBindingsSection` 的解绑、`MfaSection` 删除已启用因素，以及 `starters/demo` 装配的开始代为操作。`MfaSection` 删除待确认或已停用的因素不轮换发起会话（服务端只为已启用因素结清会话并轮换），因而不开窗口；名单里已不存在的因素名按已删除处理、仍会轮换，故仍按开窗处理。窗口的释放点是写后的失效与重读结算之后。发送验证码与验证联系方式（邮箱或手机）、删除标识、撤销自己的会话、档案与偏好写入、发起外部身份关联流程这些写不替换调用方凭据，不开窗口。

### 邮箱的验证节

账户持有邮箱而没有一条已证明的邮箱时，档案视为 `pending`，不论这条邮箱由自助注册、管理员预置、导入还是首登开户写下；验证是登录后的账户动作，不建立会话（[ADR-authn-signup](../../../adr/adr-authn-signup.md)）。

1. **读状态。** `ContactVerificationSection` 读 `GET /api/v1/auth/me` 的 `verification`。`none` 不渲染；`verified` 渲染完成态；`pending` 且 `email` 非空时渲染目标邮箱、发送与重发、验证码字段与更换邮箱；`pending` 且 `email` 为空时渲染“添加邮箱”表单，提交 `POST /api/v1/auth/identifiers`（`{kind: 'email', value}`）。`pending` 的目标地址可能是未证明预留，也可能是一条未证明的邮箱标识（管理员或导入写下）；本节一视同仁，验证即证明该地址。**服务端契约下 `pending` 必有目标地址**（未验证的定义就是持有邮箱），所以“`pending` 而无目标”的添加邮箱分支在现行契约下不可达，组件保留它作为防御性兜底。删除最后一个已证明邮箱后，账户若还持有另一条未证明邮箱，本节照常显示那一条；一条也不剩时档案视为 `none`，本节不再渲染，账户也不受限制。
2. **发送与重发。** 发送调 `POST /api/v1/auth/identifiers`（`{kind: 'email', value: <目标邮箱>}`），验证调 `POST /api/v1/auth/identifiers/verify`（只带验证码）。重发是同一个发送动作，发往与展示同源的地址（本次挂载内已发送的地址，否则档案里的未证明预留），不会出现界面显示新地址而重发发往旧地址。发送落地后“验证码已发送”的目的地文字在验证码一步内持续显示，通知用先挂空、再填文本的 `role="status"` 播报一次，焦点落在验证码字段。重发控件在发送应答的 `resend_after` 给出的间隔内呈不可用（仍可聚焦）并说明原因；被 429 拒绝时按 `Retry-After` 起算。间隔到点后倒计时计时器自行清除，不在页面上留下常驻计时器。
3. **首次进入自动发送。** 宿主在账户页的 `?verify=1` 落地传 `autoSend`；`pending`、目标邮箱非空且更换表单未展开时，本次挂载在档案读到后自动发送一次，挂载内的重渲染与写后重读都不再发送（一次挂载一次）。落地即展开更换表单（`initialChangeOpen`）的挂载整次都不发送，关闭表单后也不补发：来访者要更换地址，旧地址的验证码不是他们要的。自动发送不打开加强认证对话框：被拒绝时保留手动“发送验证码”按钮并渲染该拒绝码的文本（`verification.autoStepUp`），用户点击后是一次普通发送；429 仍进入重发倒计时；其它失败走失败横幅。普通访问不传 `autoSend`，其验证节只在用户点击时发送。
4. **更换邮箱。** 以同一发送动作带新地址，服务端向新地址发码，同一会话的旧验证码记录随新记录写入而失效；验证通过后新地址写成标识与已持有预留。注册时写下的旧地址未证明预留不随这次更换删除，仍占用旧地址直到账户被删除。更换只在 `pending` 上提供；`verified` 后改邮箱走标识节的添加入口。宿主可经 `initialChangeOpen` 让本节落地即展开更换表单（提示里的“更换邮箱”就是这样到达的），缺省落地在验证码一步（提示里的“去验证”）。
5. **手机是安全因素。** 手机验证走 `POST /api/v1/auth/phone` 与 `/phone/verify`，与邮箱共用同一套发码与验证语义。手机可作登录方式，也是额外安全因素：验证手机不把它自动选作登录方式，也不解除注册验证的限制（REQ-account-062、REQ-signup-026）；入口标注为安全因素，不承诺解锁；只有邮箱被证明才把 `verification.state` 变成 `verified`。
6. **加强认证。** 发送与验证本身不要求新鲜认证。发送（登记与更换目标地址）被拒时按普通失败渲染，不重放；验证的后果改变账户据以证明或找回自己的事实时（一条将成为默认联系地址或唯一邮箱地址的邮箱、一个将取代已启用短信因素目标的新手机号），服务端答 401 `authn.insufficient_user_authentication`，本节打开加强认证对话框，成功后重放同一验证码恰好一次（REQ-security-014）；自动发送被拒绝的处理见“首次进入自动发送”，其它失败的文案见本节末。
7. **与标识节的边界。** `pending` 时标识节的添加界面不提供邮箱一项，未验证的地址（未证明预留或未证明标识）由本节管理；未验证的邮箱行也不渲染行级“验证”动作，两处并发发码会覆盖同一条待验证记录。不在 `pending` 时（`none` 或 `verified`），标识节的未验证邮箱行自带验证动作，与添加界面互不影响。标识行上的用户名不渲染归属 chip；邮箱与手机行的 chip 二值（`proven` 真读“已验证”，假读“未验证”）。

**反馈作用域是本节的一条不变量。** 发送与验证合并为单一作用域，一个结果区域紧贴动作行；更换目标地址是上下文变化，必须 `reset` 该作用域，使上一条结果不站在新上下文里。发送与验证不是两个控件组，不各自拆出作用域与区域。

失败文案：发送与验证两步对已被其他账户预留或持有的地址都答 409 `email-taken`，文案点明该地址已被另一个账户使用并给出更换邮箱；发送一步在发码之前判定，地址被拒时不发信。验证码错误的统一文案是“验证码无效或已过期，请重试或更换邮箱”。

### 发送验证码的人机证明

部署要求人机验证时，下列发送在证明到手之前都被扣住：手机节的发送、验证节的发送与重发、标识节的邮箱添加与行内重发，以及加强认证对话框的短信发送（选中短信第二因素，或按短信方式复证第一因素时提交手机号）。证明按发送面取得：手机节与加强认证对话框的短信发送取手机号面，验证节与标识节的邮箱发送取其余面。手机节、验证节与标识节各自经 [auth-core](design-web-auth-core.md) 的 `useHumanVerification` 取得证明；加强认证对话框的证明由 `useStepUp` 取得并经 `StepUpState.human` 与 `StepUpState.humanScope` 暴露，对话框只在 `StepUpState.pending` 为真（答复被扣住）时把门槛、面与证明渲染成同一个块，该步自己的动作保持挂载，发起答复的控件标忙、其余呈不可用；证明到手后答复自行带 `human_proof` 发出。门槛取自发现文档按面的 `human`（宿主已经读到时可经 `humanGate` 传入，缺省各节自己读一次），证明的取得、单次使用与重取由 `useHumanVerification` 承担，界面只渲染 ui-kit 的 `HumanVerification` 块并交出 `human_proof`。块位于发送控件上方；证明未就绪时动作被扣住、块随之出现，发送控件保持挂载并标忙，焦点停在它上面（REQ-presentation-040），证明到手后动作自行发出；每次发送之后消耗当前证明并取一份新的，重发因此带的是新证明。用户名写入、验证码提交、删除与改口令不发验证码，不取证明，也不受块约束；登记多因素不发验证码（短信因素绑定的是账户已证明的手机号），同样不取证明。验证节的自动发送没有用户的点击来取得证明，因此等块持有证明后才发；块没有证明时保留手动发送。

### 经流程门控的两步验证

`MfaSection` 不声明因子状态，状态经读发现（`GET /api/v1/auth/factors`）；它提供的添加动作也只取本部署装配的因素（`GET /api/v1/auth/methods` 的 `mfa.factors`，经 `session.listMethods` 读回）。装配没有通行密钥的部署不显示通行密钥的添加动作，宿主不得提供本部署无法完成的能力。因素按种类分组：每个已装配种类成一节，标题取种类名，部署公布该种类可登记时标题右侧有唯一一个动作：通行密钥与短信恒为“添加”，验证器应用在该组已有启用行时为“更换验证器应用”。各节按固定强度顺序排列（通行密钥、身份验证器应用、短信，未知种类殿后），不随哪一组已启用而变化：用户刚启用一个方式，它的位置不会因此移动。组内只列已启用与已停用条目，待确认行由登记面板持有、不渲染；已停用行带弱化的“已停用”标记。因素行显示名称与最近使用时刻：通行密钥行取服务端读回的 `label`、为空时回退种类名，验证器应用行恒显示种类名；最近使用时刻取 `last_used_at`，从未通过校验的行明确说明从未使用；时刻按显示时区显式格式化（该值由宿主交给 ui-kit 解析），与本节其他时间呈现同一口径。行尾对通行密钥把重命名与移除作为一个 `ActionRow size="small"` 同组渲染，验证器应用与已停用行只渲染一个移除按钮。两次入口动作走同一条“先生成流程、再按步答复”的机器：

1. 登记一个因素。入口直接在该种类自己的节内就地展开登记面板、替换该节的行，并立即以 `startAuthenticatedFlow({purpose: 'enroll', input: {kind, label: ''}})` 起流程：通行密钥的名称字段（验证器应用没有名称字段）、该方法的正文与唯一一个确认控件同在这个面板里，标题经参数化键 `mfa.enroll.title` 点名正在登记的种类，`{{method}}` 代入 `mfa.factor.kind.*` 的名称（未知种类取通用的其它名称）；取消在左、确认为主且相邻。通行密钥的名称字段预填本机浏览器与操作系统的摘要（与会话行同一归约，无法识别时为空），可改、可清空，不做必填校验，清空后的占位是一个中性的示例；流程首步在读者改名之前发出并携带空 `label`，面板里的名称于登记落定后经 `PATCH /api/v1/auth/factors/{id}` 写到这次流程新增的那一行，空名称不写、行上因此回退种类名。验证器应用不带名称：首步的 `label` 为空且面板不渲染该字段；登记验证器应用会替换已有的一条：新的一条在新码被证明之前，旧的一条照常可用。流程步按应答的 `next.kind` 分派：`webauthn` 步把该因素自己的 JSON 对象交给步进渲染器：TOTP 的 `otpauth_uri` 由 ui-kit 的 `TotpEnrollmentPanel` 渲染为可扫描的二维码，二维码下方一个展开项给出手动入口（本包用 `parseOtpauth` 解析出的 base32 密钥，按四位分组显示，配复制控件与算法、位数、周期说明），随后是一个六位长度、输入提示为数字键盘的验证码字段；二维码与手动密钥按内容块排版，不套普通字段的浮动标签；验证码不自动提交，由确认控件触发，登记被拒时保留已输入内容并在面板内的反馈区域渲染该错误码。通行密钥的创建选项（[REF-webauthn](../../../references.md)）由 `@speed/auth-core` 的 `./webauthn` 子路径驱动 `navigator.credentials.create` 并把返回的凭据序列化成答复键 `credential`；登记仪式的一次点击同时是面板的确认，因为创建仪式在部分浏览器要求用户激活。流程落到就绪（`ready`）、下一步是 `complete` 时，这一步没有输入，本节以 `{step: 'complete'}` 自动提交它（同一 `seq` 只自动提交一次），读者因此只确认一次；自动提交被拒时把该步连同其确认留给读者重试，拒绝码渲染在面板内。答完即因素登记完成，它不改变本次会话的等级。短信因素的登记以账户已验证的手机号为目标：账户有已验证的手机号时，面板的说明句点名验证码发往的号码，流程随即起手；账户还没有已验证的手机号时，本节不在短信入口下展开面板，而在该入口下就地给出一条信息提示，说明短信验证需要账户已验证的手机号、须先添加并验证一个，不发起流程，提示本身没有动作按钮，也没有关闭控件。直接调用接口的调用方在缺少已验证手机号时由服务端以 403 `authn.phone_required` 拒绝。
2. 加强认证用于安全类动作。一次 `startAuthenticatedFlow({purpose: 'step-up'})` 起一条加强认证流程；账户有早于本次认证启用、且与本次会话用过的方式不相交的因素时从 `factor` 步进入（清单在应答里）；因素都在本次会话期间登记，或都已用于本次会话的认证时，从 `password` 第一因素步进入、口令通过后进入 `factor` 步。挑战对话框驱动这条流程，成功后重跑被门控的动作。流程落到就绪（`ready`）状态、下一步是 `complete` 时，这一步没有输入，`useStepUp` 自动以 `{step: 'complete'}` 提交它（同一 `seq` 只自动提交一次），提交期间对话框显示起手文案；自动提交被拒时退回该步自带的确认按钮并渲染拒绝码，由用户手动重试。起手之前，对话框读一次本人已登记的因素（`GET /api/v1/auth/factors`）。没有任何启用因素而宿主给了 `requiresMultiFactor` 时，被拒的就是多因素的要求，对话框不读会话，直接按下文“被拒的是多因素的要求而账户没有因素”处理；宿主没有给时，对话框再读一次本人会话（`GET /api/v1/auth/session`），按会话是否已满足新鲜第一因素区分被拒的要求。请求层不暴露 401 的 `WWW-Authenticate` 挑战参数，由会话自身的状态回答同一个问题：会话的保证级别不低于单因素，且最近一次交互认证距今不超过五分钟（服务端 `authn.FreshFirstFactor` 固定的窗口，`account-ui` 内以一个常量镜像这个数值，两处同值）时，新鲜第一因素的要求本已满足，被拒的是多因素的要求；其余情形被拒的是新鲜第一因素。这条推断只对“无因素账户被要求的是新鲜第一因素”的拒绝成立，即本包各节的账户安全类动作（[authn-mfa](../authn/design-authn-mfa.md) 的要求表）；被拒的要求本身是多因素时，会话首因素陈旧就会被误判为新鲜第一因素，再证之后会话仍不满足要求，所以为这类拒绝打开对话框的宿主必须给 `requiresMultiFactor`。被拒的是新鲜第一因素时（注册后立即改口令撞上五分钟窗口就是这种），对话框以会话的 `methods` 里的 `pwd`（取 `password`）或 `sms`（取 `sms`）为方法起一条带 `method` 的加强认证流程，当场重新证明后重跑被拒的动作；会话方法既不是 `pwd` 也不是 `sms`（社交与企业登录建立的会话），或会话读失败而方法无从得知时，给出重新登录的出口，不起流程。被拒的是多因素的要求而账户没有因素时，对话框提示先在账户设置里登记两步验证，不发起流程；宿主给了 `accountHref` 时在该说明旁渲染一条普通链接（本包自己不导航），不给则不渲染链接。区分在每次打开对话框时判定一次，依据打开之后读到的会话，不取缓存里更早的视图，对话框开着期间不变；会话读未落定时对话框显示起手中的占位。因素读失败不判定为没有因素，照常起手，由服务端的拒绝决定；有因素而服务端以 401 `authn.insufficient_user_authentication` 拒绝起手时，对话框判定本部署无法完成升级，给出重新登录的出口，不渲染任何步骤；说明按本人资料的 `password_set` 只陈述适用的一种成因：为假时说这个账户没有密码可在这里再次验证，其余情形说本站目前无法在这里再次验证身份；代为操作期间不读被代账户的资料，一律用后一种说明，因为服务端的判据取的是发起者。答复被拒为 401 `authn.flow_invalid` 时（那条流程记录已不在：过期，或部署的流程存储随进程丢失），任何后续答复都落不上去，对话框因此不保留提交了也只会重复同一拒绝的表单：它只渲染该码的横幅，并以“重新开始验证”作为与取消并列的动作，点它重挂流程驱动、按同一判定起一条新流程。被拒的码是 401 `authn.sso_required` 时，本地因素满足不了它：对话框不读因素、不起流程，渲染点名企业单点登录的说明与重新登录出口。**口令挑战的标识是当前账户自己。** 第一因素（口令）挑战里的标识字段预填账户自己的登录名（用户名，恒存在，取自会话快照），渲染为只读并附一句“这是你当前登录的账户”；只读而非禁用，使值可读、可聚焦、仍在 Tab 序内，提交携带该值。**短信第一因素挑战里的手机号取账户已证明的号码。** 账户恰好有一个已证明的号码时，该字段预填这个号码、渲染为只读并附锁定号码的说明（`flowStep.lockedPhoneHelp`）；账户有多个已证明的号码时字段保持可编辑，由持有人从中选择一个。代为操作期间该字段不锁定：挑战证明的是发起者自己的号码（服务端的步骤流程账户是发起者），会话快照的 `principal` 却是被代为操作的账户，预填快照里的号码只会被服务端拒绝，只读时又无从改正；字段因此交给发起者填入自己的号码，是否接受由服务端判定。登录页、注册页与其它流程的标识字段照旧可编辑。

**移除一个因素。** 行尾的移除按钮（危险色）经 ui-kit 危险 `ConfirmDialog` 确认后提交 `DELETE /api/v1/auth/factors/{id}`；被新鲜认证的 401 拦下时开加强认证对话框，起手带 `exclude_factor` 点名被删因素，服务端因此不把它列为可选项。账户还有一个其它可用方式时，对话框照常从因素步进入并用其它方式完成；只剩这一个时服务端提供口令通道（对话框的起手步是口令），并在对话框里先说明删除后账户将只剩一种验证方式（`mfa.stepUpDeleteLastNote`）；账户没有口令时服务端仍答 401，对话框给重新登录出口。成功的确认照常点名被删的行；删掉的若是账户最后一个启用的因素，文案再说明此后只剩一种验证方式。被删因素为已停用或列表已不包含它时照旧按落地处理，不发加强认证请求。

**放弃登记流程。** 登记面板取消、或面板仍开着时节卸载时，本节经 `session.abandonFlow()` 发出 `DELETE /api/v1/auth/flows/current`，让服务端删掉这次登记写下的待确认因素行，而不等待确认清扫（[authn-mfa](../authn/design-authn-mfa.md)）。每个面板实例至多释放一次；已落定的流程不再释放；起流程的请求在面板关闭或节卸载之后才落定时，它开出的流程同样被释放。卸载时的释放延后一个微任务，StrictMode 在同一次提交内的重挂会取消它，重挂的节继续持有同一条流程。释放失败被忽略，不打断界面。

**重命名。** 通行密钥行的行尾动作组提供重命名，点击后名字在行内展开编辑器：名称字段占满编辑器的文本列，取消与保存的动作行在其下一行靠右；写经 `PATCH /api/v1/auth/factors/{id}` 提交 `{label}`。名称是元数据，路由不要求新鲜认证，本节不为它开加强认证对话框；空值清除名称，行回退种类名。成功在列表下方的节结果区确认，点名服务端存下的名称，并失效重读因素列表；被拒（400 的取值域）在同一区域渲染错误码文本。404 `authn.factor_not_found` 表示这个方式已不存在或不属于本人：关闭行内编辑器，失效重读因素列表一次，并在同一区域渲染该码的句子；重取的应答不再触发重取。重命名、登记与移除共用本节的一个结果槽：它们的落定结果落在同一区域，后一条替换前一条。

步进渲染器的通行密钥步把仪式做成可等待、可取消、可重试的一步。断言仪式步到达即进入等待态，没有第二次点击：打开该步的那次点击就是全部交互，界面直接显示等待文案与一个取消控件，不先渲染一个“继续”按钮。登记仪式步（选项带 `user`）仍需一次点击开始，因为创建仪式在部分浏览器要求用户激活。到达按步号与挑战共同辨认：服务端在下一步重发同一挑战时仪式重新开始，普通重渲染不重开。仪式可能在浏览器上停留很久（没有可用认证器时一直等到用户放弃），因此等待通知挂成空的 `role="status"` 区域、下一提交再填文本，焦点移到取消控件（等待态取代了继续/入口控件）。取消不等仪式落定，立即渲染取消文案并给出重试；重试以同一步重跑仪式，取消时只尽力请浏览器放弃原仪式（凭据 API 不保证响应中止）。被放弃仪式的迟到应答按尝试序号丢弃；步在仪式途中卸载时同样放弃仪式。浏览器不支持 WebAuthn、用户放弃提示、认证器已持有该账户的凭据与仪式失败各渲染自己的文案；通用失败句按仪式类型区分登记与登录。

一次门控动作在被拒时打开加强认证流程，记住被门控的动作；一次成功的流程完成加强认证，成功路径重试那次被门控的操作恰好一次，取消则不重试。加强认证只活在那次会话的存续期内，对话框从不承诺不再询问。

**重登之后回到原页并续做。** 对话框判定本部署无法升级（起手被 401 `authn.insufficient_user_authentication` 拒绝且会话仍在）、会话方法无法在本会话复证（`reloginOnly`），或拒绝为企业单点登录要求（`reason` 为 `sso`）时，重新登录出口先触发 `onRelogin`，再取消门控并以 `session.logout({ signInAgain: true })` 结束会话。宿主据快照上的 `signInAgain` 不放会话结束屏，在自己的会话门之后以同一 URL 直接呈现登录页，并把刚离开的账户的用户名预填进口令渠道，登录成功即回到原页。`unavailable` 分支的说明陈述本次会话无法用已登记的验证方式完成这次确认：这些方式可能是在本次登录之后才登记的，或本站没有能进一步加强本次登录的验证方式；并说明重新登录一次后回到原处继续。节在 `onRelogin` 里把“记录者账户 + 所在页 + 待办操作”写进本包的加强认证恢复记录（`internal/step-up-resume.ts`，标签页会话存储），回到该页挂载时经门控重跑一次并消费记录。记录者账户取会话快照（`AuthSnapshot.principal.account_id`）里的稳定用户标识：账户登出之前它不变，新登录落在另一个账户时取回比对不符，记录被丢弃而不重放；记录缺失该字段、或当前会话没有账户时同样不返回。记录承载记录者账户、所在页、所属节与节自己可重建的操作：节只取属于自己账户与节的记录，别节的记录原样留下。`SocialBindingsSection` 记绑定方法或解绑行；`IdentifiersSection` 记删除、登录方式开关、默认联系地址与整组登录邮箱选择。改口令的字段与一次性验证码不落盘，重新发起即可。记录命名的是另一页时，节原样放回，由该页的节恢复。

**只有一个启用因素时就地说明。** 因素读回的行里恰好一行处于启用状态（`status` 为 `active`；待确认与已停用的行不计）时，`MfaSection` 在分组上方就地说明本账户只启用了一种两步验证方式，并指向各分组标题上的添加动作再登记一种。计数取自同一份因素读（`GET /api/v1/auth/factors`），不另发请求；登录与登记的应答不带 `warnings`，这条补救提示由本节承担。零个或两个以上启用因素时不渲染该说明；部署没有可登记种类（`mfa.factors` 为空或读失败）时同样不渲染，因为说明要指向的添加动作不存在。

### 绑定添加区的渠道与回跳

添加区的渠道取自 `session.listMethods()` 读回的发现文档：其中 `kind=redirect` 的每个方法、且账户尚未绑定的，渲染一个按钮，名称取描述符的 `label`，缺省用方法名。被部署关闭的方法不在发现文档里，因而不出现在添加区。点击起一条 `purpose: 'link'` 的流程，请求以顶层 `return_to` 携带 `returnTo`，`returnPath` 是站内相对路径时另以 `return` 查询参数附在其后，指明绑定从哪个账户页起手：起流程只读顶层 `return_to`，回跳只用流程记录里的值（[authn 登录](../authn/design-authn-login.md)），提供方的往返因而落回宿主的绑定回调路由，由 `BindingCallbackHandler` 续接。`returnTo` 是宿主的回调路由：同源部署给路径即可，分离源部署给受信源下的绝对 URL（`return_to` 的取值规则见 [authn 登录](../authn/design-authn-login.md)）；服务端接受路径或该 URL。`return` 参数只接受站内相对路径：单个前导 `/`、非 `//`、无反斜杠与控制字符、无 `@`、不超过 2048 字节，与 `authn.login` 的相对回跳规则相同；来源缺失或非法时不着上，回调按自己的安全落点处理。

### 绑定回调的续接

`BindingCallbackHandler` 挂在宿主的回调路由上，以 `session.readFlow()` 读回那条 `purpose: 'link'` 流程：流程已就绪（`next.kind = complete`）时以 `step: 'complete'` 取走结果，`link` 落地（`state: 'linked'`）后失效身份读取并触发 `onBound`；流程仍停在一步时渲染该步续接；交换失败而拒绝不是 `authn.flow_invalid` 时渲染错误码文本与一个重试按钮。**读不到流程是流程已确定不存在，不是可重试的失败。** `session.readFlow()` 答 `null`（流程已过期、已在此前完成或绑定到别的浏览器），或交换被 `authn.flow_invalid` 拒绝时，重读一次只会得到同一个答案：处理器渲染一条终态说明（“这次绑定已失效或已完成。”）与唯一动作 `onDismiss`（“返回账户设置”），由宿主回到能重新起手绑定的页面；宿主没给 `onDismiss` 时退回错误码文本与重读流程的重试。绑定的 `link` 不把任何人签进去。**回跳的拒绝不经过流程读取**：服务端把拒绝以 303 落回这条回调路由，并把问题码放进 URL 片段（`authn_error`，与登录回跳同一格式）；宿主读出后交给 `initialError`，处理器据此渲染该码在本界面的文案，不读流程、不给重试按钮：同一次往返再试也不会成功，唯一动作是 `onDismiss` 回到起手页。`authn.conflict` 在本界面视为“这个社交账号已关联到另一个账户”，与账户信息变更无关；其余可重试的读取失败才保留重试。**回调把当事人送回起手页。** `onBound` 与 `onDismiss` 都以起手页为目标：宿主从 URL 的 `return` 参数读回（`bindingReturnTarget`，只接受站内相对路径），来源缺失或非法时落到账户安全页：绑定功能所在页，不是账户组地址落到的资料页。这次读取只决定导航目标，不读也不改流程。

**本部署不提供社交绑定时的落点。** 回调路由在租户框架内，只有已认证者到达。宿主给了 `absent` 时，`readFlow()` 返回 `null` 之后处理器读一次 `session.listMethods()`：发现文档里没有 `kind=redirect` 的方法，即本部署不提供社交绑定，渲染 `absent`，宿主借此给出与未登记路径相同的 404（[ADR-web-route-kit](../../../adr/adr-web-route-kit.md)）；有这类方法或发现读取失败时，照常渲染错误码文本与重试按钮。读到流程时不读发现文档。宿主没给 `absent` 时，处理器不读发现文档，`readFlow()` 返回 `null` 即渲染错误码文本与重试按钮。

### 写入的反馈

每个节按 [ui-kit](design-web-ui-kit.md) 的“写入的反馈”组织反馈：一个控件组是一个反馈作用域，区域紧贴该控件组之下（[ADR-web-write-feedback](../../../adr/adr-web-write-feedback.md)）。偏好节的语言与时区各是一个控件组，各有自己的作用域与区域；宿主挂了页面级协调时同页至多一条结果，一条的写入开始或落定会清空另一条（见 [ui-kit](design-web-ui-kit.md) 的“单槽”）。档案、口令与手机各一个作用域。**两步验证节只有一个结果位置，因此只有一个槽。** 登记、重命名与移除都写这个槽，区域固定在分组列表下方一处；每次新的写尝试（打开一个登记面板、保存一次重命名、确认一次移除、提交登记的一步）先清空它，后落定的结果替换先落定的，登记确认与行操作结果不会同时出现。登记面板内被拒绝的一步留在面板自己的失败区域，不写这个槽；面板落定 `enrolled` 后关闭，登记结果写这个槽。结果不自动消失，只有下一次写尝试、取消面板或离开本节会清掉它。

- **成功确认只经区域渲染。** 成功由 `WriteFeedbackRegion` 渲染，间距经区域的 `sx`；本包没有第二种成功区域，调用点不单独渲染 `InlineSuccess`。
- **每个由用户发起、落定且无一失败的动作都有成功文案**，含撤销单个会话、删除标识、两步验证的登记、重命名与移除，文案点明被改动的对象。档案的文案点名显示名；偏好节的文案点名语言或时区及其新值（语言用该语言自己的名字，时区用选项上的城市名与 UTC 偏移），清除时读跟随设备语言或浏览器时区的句子；手机验证的文案点名号码。社交绑定的完成是例外：`onBound` 是宿主离开回调路由的信号，离开的宿主以刷新后的绑定行呈现结果；留在该路由或未给 `onBound` 的宿主得到 `done` 阶段的绑定成功文案，挂在 `role="status"` 区域里。
- **一个节一个失败横幅。** 标识节的失败只经区域渲染一次，添加、验证与移除共用同一个槽；取消添加清空失败横幅、字段错误、成功提示与已发码状态，每次移除都 `reset`，使“已添加”的成功文案不在其后的移除之后停留，取消也不留下失败横幅。口令节的客户端校验失败同样以 `reset` 开头，不让上一次的服务端横幅与新的字段错误并存；口令策略句是作用域内的非码失败来源，与区域里的失败共用同一结果位置，二者互斥出现；当前口令未通过的句子在当前口令字段上，表单没有该字段时才进同一结果位置。
- **“验证码已发送”的目的地文字在验证码一步内持续显示。** 它说明验证码发往哪个号码或邮箱，不是槽的结果，验证失败、`reset` 与无关的移除都不清除它；一个先挂空区域、再填文本的 `role="status"` 只在发码落地时播报一次，发码成功后焦点落在验证码字段。标识节的添加表单与手机节没有重发控件，回退再发码的路径以 `reset` 开头，播报区的文本因此经空到非空；标识节的行内验证与验证节有重发控件，它在服务端给出的重发间隔内呈不可用（仍可聚焦）并说明原因，间隔内的重复点击不发请求。行内验证的发送与重发在等人机验证的证明期间由发起这一次发送的控件承担等待，取消与验证码提交保持可用。
- **验证节对地址占用给出明确的 409。** 发送与验证两步都在占用时渲染 `email-taken` 的文案，点明地址已被另一个账户使用并给出更换邮箱；发送一步在发码之前判定，被拒的地址不会收到验证码（见“邮箱的验证节”）。
- **偏好节与档案节的写直接提交，不经加强认证门控。** 两节不接会话属性，写入被服务端拒绝时，失败横幅渲染该错误码的文案，控件退回存下的值；语言写入在 `switchLanguage` 落定之后才落定成功，确认文案按新语言译出并点名所选语言与值。
- **通行密钥仪式的失败与区域里的失败横幅互斥。** 仪式失败是客户端原因，文本取自本包 bundle 的键，不经错误码白名单；一条出现时另一条被清掉。
- **读的失败占位由各节自带，刷新失败由各节标明。** 每个以读为首的节在自己的读失败时渲染占位与重试；会话列表节不读档案，显示时区取宿主交给 ui-kit 的已解析值，宿主读不到偏好时该值依次落到浏览器时区与 UTC。已有数据时的读刷新失败（含写入后的失效再取）经 `AsyncSection` 的 `staleState` 标明：旧内容保留，其上渲染陈旧提示与重试，例如撤销之后重读失败时，旧行留在陈旧提示之下。
- **错误白名单组合 `SESSION_LIFECYCLE_ERROR_CODES`。** 本包的白名单在自己的可达码与 `CLIENT_TRANSPORT_ERROR_CODES` 之外组合该族（[i18n](design-web-i18n.md) 的“扩展点”），每个码在 zh-CN 与 en-US 的 `errors.*` 下各有一条叶子，使会话在途中失效时到达的这类码渲染各自的文案，而不是 `errors.unknown`。

### 档案节交回存下的显示名

`ProfileSection` 的可选属性 `onDisplayNameSaved` 在 `PATCH /api/v1/auth/me` 成功、档案读已失效之后调用一次，收到的是该应答里服务端存下的 `display_name`，而不是用户键入的值：被服务端规整或改写的写入不会把未确认的值交给宿主。属性缺省时本节的行为不变。本节不接会话，也不判断谁消费这个值；宿主把它交给会话的本地镜像（[auth-core](design-web-auth-core.md) 的 `setDisplayName`），外壳的账户入口等读主体的消费者随会话通知一起更新。回调不改变本节的反馈文案与失效次序。

### 状态胶囊的选色判据

账户页的每个状态胶囊按所表示的状态选色，判据只有以下三条：

- `success`：已完成的正向状态：已验证、已绑定、已启用。
- `default`：未完成或中性：未验证、未绑定、未设置、默认联系地址标记。
- `primary`：只用于“你正在使用的这一项”：会话表的“当前会话”，不再用于状态。

注意类徽标不属于本判据：侧栏“通知”一项的计数徽标（layout-kit 的导航项徽标）表达注意度而非完成状态，仍用 `primary` 与其对比色；铃铛与宿主在账户行、菜单上画的未读徽标按通知 UI 设计用 `error.light` 填充、`grey.900` 字色，同样不由本判据定色。

## 错误与失败语义

**失败处理是一个错误码白名单加受守卫的词表。** 每条服务端与传输失败解析成一个错误码，渲染在一条 `role="alert"` 横幅里；通行密钥仪式的失败是唯一的客户端来源，文本取自本包 bundle 的键，不经白名单；白名单外的码渲染 `errors.unknown`，永不渲染裸键，唯一例外是 `client.http.<status>`：它走参数化的 `errors.client.http` 叶子并带上状态码，不落到 `errors.unknown`。白名单含 `authn.contact_required`：未验证账户发起外部身份绑定被拒时渲染该码文案，提示先验证邮箱。因素种类与渠道同样受守卫：列表行只在组件已知的取值表上才经 `t()` 渲染，否则渲染通用的其它标签；流程步渲染器里已知的字段名与因素种类经 `t()` 渲染、未知的按服务端原值呈现，因素选项自带的 `label` 优先。

| 情形 | 表现 |
|---|---|
| 一次写被拒（`authn.bad_request`、`authn.throttled`、`ratelimit.throttled`、`authn.unavailable`、`client.http.<status>`） | 一条横幅渲染错误码文本（`client.http.<status>` 渲染带状态码的参数化句子），相关查询在选择处失效 |
| 所有者转移请求页的请求不存在或不属于调用方（404） | 一条横幅渲染请求不存在的文案；非目标账户与不存在的请求得到同一个结果 |
| 所有者转移请求页的确认或拒绝遇到已到期或已结束的请求（409） | 重读该请求：到期渲染到期文案，其余终态渲染已结束文案；不猜测具体原因 |
| 所有者转移请求页的确认被 403 `authn.contact_required` 拒绝 | 一条横幅渲染该码文案，提示先证明邮箱；请求保持待处理，拒绝不受这条限制 |
| 一次发送缺少、无效、过期或已用的人机证明（403 `human-verification-required`） | 一条横幅渲染 `authn.human_verification_required` 的文本；块取得新证明后发送可重试 |
| 登记通行密钥时认证器已持有该账户的凭据（浏览器答 `InvalidStateError`，服务端下发的 `excludeCredentials` 命中） | 仪式失败横幅渲染 `flowStep.passkeyAlreadyRegistered`：说明此设备已登记过通行密钥，提示换一台设备或改用验证器应用；不把同一设备上的重试当作可修复的失败 |
| 需要新鲜认证的自助写被拒为 401 `authn.insufficient_user_authentication` | 打开加强认证对话框，成功后重跑那次被拒的写一次 |
| 经加强认证门控的自助写（`PasswordSection`、`IdentifiersSection`，以及受保护后果的验证）被拒为 401 `authn.sso_required` | 打开企业单点登录对话框：点名该要求并给重新登录出口，不读因素、不起流程、不重跑那次写；出口记录待恢复的操作，登录后回到原处续做。`ProfileSection` 与 `PreferencesSection` 不接会话、无门控 |
| 口令写被拒为 400 `authn.bad_request` | 一条横幅渲染口令策略句，覆盖长度不合适（过短或过长）、与账户的用户名、邮箱、手机号相同、与当前口令相同（修改时）；句子不写数字，长度下限是部署的设置 |
| 加用户名被拒为 409 `authn.username_taken`（或该路由仍答的 `authn.conflict`） | 用户名字段渲染 `identifiers.add.usernameTaken`（`aria-invalid`），焦点移到该字段；添加界面在账户已有用户名时不提供用户名，该码在此只意味着被他人占用 |
| 加用户名被拒为 400 `authn.username_reserved` | 用户名字段渲染 `identifiers.add.usernameReserved`（`aria-invalid`），焦点移到该字段 |
| 加用户名被拒为 400 `authn.username_invalid` | 用户名字段渲染 `identifiers.add.usernameInvalid`（`aria-invalid`），焦点移到该字段 |
| 加用户名被拒为 400 `authn.bad_request` | 一条横幅渲染该码文本：该路由的 bad-request 不是用户名的格式码（格式不合答 `username-invalid`），它可能描述别的值 |
| 添加邮箱时地址不符合服务端格式 | 邮箱字段渲染 `identifiers.add.invalidEmail`（`aria-invalid`），不发请求；服务端仍答 400 `authn.bad_request` 且 kind 为 email 时同样落在该字段，不出现通用横幅 |
| 添加邮箱被拒为 409 `authn.email_taken` | 邮箱字段渲染 `identifiers.add.emailTaken`（`aria-invalid`），焦点移到该字段；验证码一步收到该码时退回值字段并显示同一条文案，不出现通用横幅 |
| 改口令被拒为 401 `authn.login_failed`（当前口令不符，或账户级退避期内的静默拒绝） | 当前口令字段渲染本节自己的句子（`password.currentRejected`，`aria-invalid`），已填的值保留，写落定后焦点移到该字段；经加强认证重跑的那次写被拒时，焦点留在对话框归还的“修改密码”上，同一句话由一个始终挂载、视觉隐藏的 `role="status"` 区域播报，页面上不重复显示。改动该字段或再次提交时错误消失，播报区域同时清空；表单没有当前口令字段时这句话改由一条横幅渲染。句子不点名失败成因：账户级退避期内服务端对正确的当前口令也答该码，且该次尝试仍计入失败、延后退避，句子的重试指引因此带上“连续失败后稍候”的条件；不渲染该码在登录页的文本：那句话点名邮箱、手机号与验证码，在这里都不适用。与要求加强认证的 401 同状态码，靠问题码区分，不误开门控 |
| 加手机时号码已属另一账户（409 `authn.conflict`） | 一条横幅渲染该码文本 |
| 验证码错误或已过期 | 一条横幅渲染统一文案（验证码无效或已过期，请重试或更换邮箱），验证码字段清空，目标地址保留 |
| 发送验证码被 429 `authn.throttled` 拒绝 | 一条横幅渲染该码文本；重发控件按 `Retry-After` 倒计时呈不可用（仍可聚焦）并说明原因 |
| 发送阶段目标地址已被其他账户预留或持有（409 `authn.email_taken`） | 一条横幅渲染该码文本，点明地址已被另一个账户使用并给出更换邮箱；不发信 |
| 验证阶段目标地址已被其他账户预留或持有（409 `authn.email_taken`） | 一条横幅渲染该码文本，点明地址已被另一个账户使用并给出更换邮箱 |
| 验证节的发送被 401 `authn.insufficient_user_authentication` 拒绝 | 发送与更换目标地址本身不要求新鲜认证，本包不开加强认证对话框，按普通失败横幅渲染该码文本，且不重放 |
| 验证节的验证因受保护后果被 401 `authn.insufficient_user_authentication` 拒绝 | 打开加强认证对话框；成功后重放同一验证码恰好一次，取消则不重放 |
| 验证节的自动发送被 401 `authn.insufficient_user_authentication` 拒绝 | 不打开加强认证对话框；保留手动“发送验证码”按钮并渲染说明（`verification.autoStepUp`），用户点击后重试发送 |
| 带口令账户的最后一个邮箱登录名 | 该邮箱在联系方式组的行不渲染移除按钮，改渲染说明（`identifiers.lastLoginName`）。用户名不可删除，登录方式组不为它渲染移除动作，说明句陈述它是固定登录名（`identifiers.usernamePermanent`）。最后登录名规则只约束被选作登录方式的邮箱（REQ-account-044、REQ-security-040）；选作登录方式的手机与已绑定的外部身份是别的登录方式，不计入这条豁免，也不因此保留删除按钮。服务端仍判定最后登录方式 |
| 把未证明的邮箱或手机选作登录方式（直接请求） | 登录方式组的选择不提供该条目；服务端拒绝时渲染该错误码文本，档案重读后选择不变（REQ-account-065） |
| 把未证明的邮箱设为默认联系地址（直接请求） | 选择控件不提供该条目；服务端拒绝时渲染该错误码文本，默认联系地址不变（REQ-account-066） |
| 删除最后一个被选作登录方式的邮箱被服务端拒绝（409 `login-identifier-required`；客户端守卫因并发删除或陈旧档案未拦住） | 一条横幅渲染 `errors.authn.login_identifier_required` 的文本，说明账户需要至少一个登录名；删除不生效，列表重取以收敛 |
| 用户名被请求删除（409 `authn.username_immutable`；界面不渲染删除用户名的动作，正常路径不发出该请求） | 一条横幅渲染该码文本，说明用户名不可更改或删除；删除不生效，列表重取以收敛 |
| 撤销自己的会话命中已死的会话 | 一条横幅渲染该码文本，列表重取以收敛 |
| 解绑会抽掉最后一个登录方式 | 一条横幅渲染该错误码文本，服务端按自己的登录方式计数判定 |
| 未验证账户发起外部身份绑定被 403 `authn.contact_required` 拒绝 | 一条横幅渲染该码文本，说明先验证邮箱；绑定动作保持可重试 |
| 重命名时因素已不存在或不属于调用者（404 `authn.factor_not_found`） | 一条横幅渲染该码文本，说明该方式已不存在；因素列表重取一次，重取的应答不再触发重取；行内编辑器关闭 |
| 两步验证登记被拒（他人的登记抢先、因素消失） | 关掉面板并渲染错误码文本；一次错码是字段级错误、可重试 |
| TOTP 登记填写的验证码被拒 | 登记一组的 `WriteFeedbackRegion` 渲染该错误码文本；二维码与手动密钥保留，已输入的验证码不清空，可修改后重试 |
| 加强认证流程的码已被用过 | 清空字段、渲染用过的码文本，绝不用同一码重试 |
| 本人账户没有启用的因素（`GET /api/v1/auth/factors` 读回的行里没有处于启用状态的），宿主给了 `requiresMultiFactor`，或会话已满足新鲜第一因素 | 对话框提示先在账户设置里登记两步验证，不发起流程；宿主给了 `accountHref` 时在该说明旁渲染通往账户设置的普通链接，不给则不渲染链接 |
| 本人账户没有启用的因素，宿主没有给 `requiresMultiFactor`，会话未满足新鲜第一因素，会话方法为 `pwd` 或 `sms` | 对话框以该方法起带 `method` 的加强认证流程，重新证明后重跑被拒的写 |
| 本人账户没有启用的因素，宿主没有给 `requiresMultiFactor`，会话未满足新鲜第一因素，会话方法不是这两种或会话读失败 | 对话框给出重新登录的出口，不起流程，并记录待恢复的操作 |
| 读本人因素失败 | 不判定为没有因素，照常发起流程，由服务端的拒绝决定 |
| 加强认证流程的起手被 401 `authn.insufficient_user_authentication` 拒绝（有因素，但没有口令可再次证明，或部署不收口令方法或账户的因素种类） | 对话框判定本部署无法完成升级，给出重新登录的出口，不渲染步骤表单；说明按本人资料的 `password_set` 只陈述一种成因（没有密码可在这里再次验证，或本站目前无法在这里再次验证身份），资料读不出时用后一种，代为操作期间不读被代账户的资料并一律用后一种；并记录待恢复的操作，登录后回到原处续做 |
| 加强认证流程的起手因其它的原因失败（400 等） | 一条横幅渲染错误码文本 |
| 加强认证流程的起手或答复被 429 `ratelimit.throttled` 拒绝 | 失败横幅（`role="alert"`）只渲染该码无秒数的静态句，播报一次；剩余秒数在横幅之外的一条非 live 行（`aria-live="off"`）随每秒更新，读屏不整句重念；对话框在该时长内让这一步的提交呈不可用（仍可聚焦）（字段与取消仍可用），倒计时到点后恢复可提交，非 live 行消失 |
| 删除因素时它是账户最后一个 | 一条横幅渲染该错误码文本，服务端判定 |
| 偏好写入被拒（`authn.bad_request`） | 一条失败横幅，控件退回存下的值（天然回退，无撤销记账） |
| 绑定回调读不到流程，宿主给了 `absent`，且发现文档里没有 `kind=redirect` 的方法 | 渲染 `absent` |
| 绑定回调读不到流程的其余情形（有 `kind=redirect` 的方法、宿主没给 `absent`） | 终态说明“这次绑定已失效或已完成。”与唯一的“返回账户设置”动作（触发 `onDismiss`）；宿主没给 `onDismiss` 时退回错误码文本与一个重试按钮 |
| 绑定回调的 `complete` 交换被 `authn.flow_invalid` 拒绝 | 与读不到流程相同 |
| 绑定回调的 `complete` 交换被其它原因拒绝 | 错误码文本与一个重试按钮 |
| 绑定回调读回流程的请求失败（传输失败、5xx） | 错误码文本与一个重试按钮（重跑一次 `session.readFlow`） |
| 绑定回调读不到流程、宿主给了 `absent`、发现读取本身失败 | 错误码文本与一个重试按钮（重跑一次发现读取） |
| 代为操作期间一次凭据写被拒为 403 `authn.impersonation_restricted`（界面已收起这些控件，只在快照翻转之前的窗口里出现） | 一条横幅渲染该码文本，与只读说明同句；不打开加强认证、不重跑那次写 |

## 并发与事务边界

- **写后失效。** 每次成功的写（撤销、解绑、绑定、改显示名、改口令、加手机、加标识、删标识、验证邮箱、更换待验证邮箱、选择或取消登录方式、改选默认联系地址）都失效相关查询，让视图收敛到服务端应答；验证邮箱、更换邮箱与登录方式的选择、默认联系地址的改选另失效档案读，使 `verification`、`identifiers` 与分组同步翻转。改口令、添加用户名与把邮箱或手机选作登录方式另失效会话列表，因为这几条路由会撤销账户的其余会话。失效用导出的查询键构造器。
- **加强认证的存续期随会话。** 一次加强认证流程的完成更新会话的等级与认证时刻；未完成加强认证的安全类动作由服务端以 401 要求加强认证，本包据此打开挑战流程。
- **新鲜第一因素的判定用客户端时钟，边缘不保证。** 判定把会话的认证时刻（服务端时钟）与客户端当前时间相比；两个时钟有偏差时，落在窗口边缘的判定可能偏向任一侧：客户端时钟偏慢，则窗口刚过的偏差时长内给出登记两步验证的提示；偏快，则多一次重新证明。两种偏向都只持续到偏差时长过去，重新打开对话框即得到正确情形，账户的可进展性不受影响。认证时刻晚于客户端当前时间的会话不判为新鲜。
- **所有者转移的确认与拒绝以服务端条件更新仲裁。** `OwnerTransferRequestsPage` 不打开事务；确认或拒绝被 409 拒绝时重读该请求，以服务端状态收敛。确认成功失效列表、请求与组织资料读，拒绝成功失效列表与请求。
- 本包不打开事务；读与写都是宿主 QueryClient 与绑定客户端上的往返。

## 实现状态

| 能力 | 状态 | 代码 |
|---|---|---|
| 档案显示名节 | 已实现 | `web/packages/account-ui/src/ProfileSection.tsx` `ProfileSection` |
| 档案节经可选回调交回服务端存下的显示名 | 已实现 | `web/packages/account-ui/src/ProfileSection.tsx` `ProfileSection` |
| 口令节 | 已实现 | `web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection` |
| `login-identifier-required` 的文本覆盖设口令与删除最后一个登录名两种语义 | 已实现 | `web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `errors.authn.login_identifier_required` |
| 手机号节 | 已实现 | `web/packages/account-ui/src/PhoneSection.tsx` `PhoneSection` |
| 发送验证码的人机证明（手机节、验证节、标识节邮箱与加强认证对话框） | 已实现 | `web/packages/account-ui/src/PhoneSection.tsx` `PhoneSection`、`PhoneSectionProps`；`web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`、`ContactVerificationSectionProps`；`web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`、`IdentifiersSectionProps`；`web/packages/account-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge`；`web/packages/ui-kit/src/components/HumanVerification.tsx` `HumanVerification` |
| 登录标识节 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection` |
| 联系方式与登录方式的呈现与选择、默认联系地址的改选 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/PhoneSection.tsx` `PhoneSection`；`web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection` |
| 登录方式组邮箱段与手机段的开关带可见标签，标签即可及名，写设置名、不随状态变化 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `identifiers.signInSwitch.email`、`identifiers.signInSwitch.phone` |
| 安全类自助写的加强认证门控 | 已实现 | 各节使用 `@speed/auth-core` 的 `useStepUpGate` |
| 代为操作期间凭据节只读 | 已实现 | `web/packages/account-ui/src/internal/impersonating.ts` `useImpersonating`；`web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection`；`web/packages/account-ui/src/PhoneSection.tsx` `PhoneSection`；`web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`；`web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/MfaSection.tsx` `MfaSection`；`web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection` |
| 轮换点上的身份切换窗口 | 已实现 | `web/packages/account-ui/src/internal/identity-transition.ts` `runIdentityTransition` |
| 偏好节 | 已实现 | `web/packages/account-ui/src/PreferencesSection.tsx` `PreferencesSection` |
| 偏好节的语言自称与可检索的时区组合框（常用时区在前、每项带 UTC 偏移） | 已实现 | `web/packages/account-ui/src/PreferencesSection.tsx` `PreferencesSection`；`web/packages/account-ui/src/internal/time-zone-options.ts` `buildTimeZoneChoices`、`matchesTimeZoneQuery` |
| 外观节 `AppearanceSection`（受控的主题预设选择） | 已实现 | `web/packages/account-ui/src/AppearanceSection.tsx` `AppearanceSection`、`AppearanceSectionProps`、`ThemePresetChoice` |
| 外观节的预设色样与“只保存在这台设备上”的说明 | 已实现 | `web/packages/account-ui/src/AppearanceSection.tsx` `AppearanceSection`、`ThemePresetSwatch` |
| 颜色模式节 `ColorModeSection`（读写账户的颜色模式偏好） | 已实现 | `web/packages/account-ui/src/ColorModeSection.tsx` `ColorModeSection`、`ColorModeSectionProps` |
| 各节的反馈作用域与成功确认 | 已实现 | `web/packages/account-ui/src/internal/write-feedback.tsx` `WriteFeedbackRegion`；`web/packages/account-ui/src/ProfileSection.tsx` `ProfileSection`；`web/packages/account-ui/src/PreferencesSection.tsx` `PreferencesSection`；`web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection`；`web/packages/account-ui/src/PhoneSection.tsx` `PhoneSection`；`web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`；`web/packages/account-ui/src/SessionsSection.tsx` `SessionsSection`；`web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection`；`web/packages/account-ui/src/MfaSection.tsx` `MfaSection`；`web/packages/account-ui/src/BindingCallbackHandler.tsx` `BindingCallbackHandler` |
| 读的刷新失败的陈旧提示 | 已实现 | `web/packages/account-ui/src/internal/async-section.tsx` `AccountAsyncSection`；`web/packages/account-ui/src/ProfileSection.tsx` `ProfileSection`；`web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection`；`web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`；`web/packages/account-ui/src/PreferencesSection.tsx` `PreferencesSection`；`web/packages/account-ui/src/SessionsSection.tsx` `SessionsSection`；`web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection`；`web/packages/account-ui/src/MfaSection.tsx` `MfaSection` |
| 错误白名单组合会话生命周期码族及其双语文案 | 已实现 | `web/packages/account-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`、`useAccountUiErrorText`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `errors.authn.session_not_found`、`errors.authn.session_revoked`、`errors.authn.token_expired`、`errors.authn.refresh_token_invalid`、`errors.authn.refresh_token_reused` |
| 裸 HTTP 状态经 `errors.client.http` 参数化叶子渲染 | 已实现 | `web/packages/account-ui/src/internal/error-text.ts` `useAccountUiErrorText`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `errors.client.http` |
| 429 限流拒绝的等待倒计时与加强认证对话框的提交呈不可用（仍可聚焦） | 已实现 | `web/packages/auth-core/src/step-up.ts` `useStepUp`；`web/packages/account-ui/src/internal/step-up-challenge.tsx` `StepUpFlow`；`web/packages/account-ui/src/internal/inline-error.tsx` `InlineError`；`web/packages/i18n/src/error-text.ts` `waitCountdownText` |
| 加强认证对话框 `StepUpDialog` 外导（只给宿主用） | 已实现 | `web/packages/account-ui/src/internal/step-up-challenge.tsx`；`web/packages/account-ui/src/index.ts` |
| “验证码已发送”的 live region 与焦点 | 已实现 | `web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`；`web/packages/account-ui/src/PhoneSection.tsx` `PhoneSection`；`web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection` |
| 绑定回调完成阶段的成功文案 | 已实现 | `web/packages/account-ui/src/BindingCallbackHandler.tsx` `BindingCallbackHandler` |
| 会话列表与撤销 | 已实现 | `web/packages/account-ui/src/SessionsSection.tsx` `SessionsSection` |
| 授权码换来的会话在列表里显示客户端名字与批准时间，撤销可及名与成功文案点名客户端 | 已实现 | `web/packages/account-ui/src/SessionsSection.tsx` `SessionsSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `sessions.clientRowDetail`、`sessions.clientRowActivity` |
| 社交绑定与回调 | 已实现 | `web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection`；`web/packages/account-ui/src/BindingCallbackHandler.tsx` `BindingCallbackHandler` |
| 两步验证设置 | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection` |
| 取消登记面板或面板开着时卸载，释放登记流程 | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection`、`releaseEnrollFlow`；`web/packages/auth-core/src/session.ts` `AuthSession.abandonFlow` |
| 两步验证登记以一次确认完成，名称随后写入新增的行 | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection`、`advanceFlow`、`finishEnrollment`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `mfa.enroll.labelPlaceholder`、`mfa.enroll.starting` |
| TOTP 登记以二维码为主入口，手动密钥可展开复制 | 已实现 | `web/packages/account-ui/src/internal/flow-step.tsx` `FlowStep`、`TotpEnrollStep`；`web/packages/auth-core/src/otpauth.ts` `parseOtpauth`、`formatSecretForDisplay`；`web/packages/ui-kit/src/components/TotpQrCode.tsx` `TotpQrCode`；`web/packages/ui-kit/src/components/TotpEnrollmentPanel.tsx` `TotpEnrollmentPanel` |
| 两步验证因素行的名称、最近使用时刻、行尾动作（重命名与移除） | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `mfa.rename`、`mfa.renamed`、`mfa.renameLabel`、`mfa.renameHint`、`mfa.renameSave`、`mfa.renameCancel`、`mfa.remove`、`mfa.removeConfirm`、`mfa.factor.lastUsedAt`、`mfa.factor.neverUsed`、`mfa.factor.status.disabled`、`mfa.enroll.labelField`、`mfa.enroll.labelHelp` |
| 两步验证按种类分组，待确认行不渲染，登记面板就地展开并说明确认后果 | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `mfa.enroll.title`、`mfa.enroll.note`、`mfa.addAria`、`mfa.action.add` |
| 两步验证的登记、重命名与移除共用一个结果槽，位于分组列表下方 | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection`；`web/packages/ui-kit/src/write-feedback.ts` `useWriteFeedback`；`web/packages/account-ui/src/internal/write-feedback.tsx` `WriteFeedbackRegion` |
| 账户级所有者转移请求页（列表、详情、确认与拒绝、确认后失效组织资料读、列表与详情各一张卡片、详情的面包屑与随状态变化的说明、组织显示名与来自的账户） | 已实现 | `web/packages/account-ui/src/OwnerTransferRequestsPage.tsx` `OwnerTransferRequestsPage`、`OwnerTransferRequestsPageProps`；测试 `OwnerTransferRequestsPage.test.tsx` |
| 待处理所有权转移请求一节（只列待处理、有才渲染、读取失败给一行错误与重试、行与列表页共用） | 已实现 | `web/packages/account-ui/src/PendingOwnerTransferRequests.tsx` `PendingOwnerTransferRequests`；`web/packages/account-ui/src/internal/transfer-request-view.tsx`；测试 `PendingOwnerTransferRequests.test.tsx` |
| 命名空间资源 | 已实现 | `web/packages/account-ui/src/resources.ts` `ACCOUNT_UI_NAMESPACE`、`accountUiResources` |
| 登录标识节的邮箱可用性属性 `emailAvailable` | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`、`IdentifiersSectionProps` |
| 档案已列出用户名时，添加界面不提供用户名 kind | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection` |
| 口令写被拒为 400 `authn.bad_request` 时渲染不含数字的策略句 | 已实现 | `web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `password.policyFailure` |
| 改口令被 401 `authn.login_failed` 拒绝时在当前口令字段渲染本节自己的句子，不点名失败成因 | 已实现 | `web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `password.currentRejected` |
| 改口令表单带隐藏的用户名字段（`autocomplete="username"`），取用户名，没有时取登录邮箱 | 已实现 | `web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection` |
| 取消改口令的加强认证时在动作行之下说明密码未修改 | 已实现 | `web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `password.notChanged` |
| 标识节的一个失败横幅（添加、验证与移除共用一个槽） | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection` |
| 加强认证对话框对没有因素的账户以带 `method` 的加强认证流程重新证明第一因素 | 已实现 | `web/packages/account-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge`；`web/packages/account-ui/src/internal/queries.ts` `useSessionViewQuery` |
| 社交绑定的 link 流程以顶层 `return_to` 发出回跳地址，并把起手页作为 `return` 查询带上 | 已实现 | `web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection`；`web/packages/account-ui/src/internal/binding-return.ts` |
| 绑定回调从 `return` 读回起手页，仅接受站内相对路径 | 已实现 | `web/packages/account-ui/src/internal/binding-return.ts` `bindingReturnTarget` |
| 加强认证重登后记录并重跑待办操作，回到原页续做 | 已实现 | `web/packages/account-ui/src/internal/step-up-challenge.tsx` `StepUpChallenge`；`web/packages/account-ui/src/internal/step-up-resume.ts`；`web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection`；`web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/auth-core/src/step-up-gate.ts` `useStepUpGate` |
| 绑定添加区的渠道取自发现文档，`SocialBindingsSectionProps` 不含 `providers` | 已实现 | `web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection` |
| 已绑定行按描述符的 `binding_providers` 归到方法 | 已实现 | `web/packages/account-ui/src/SocialBindingsSection.tsx` `SocialBindingsSection` |
| 两步验证按种类分组的添加动作按 `mfa.factors` 逐个生成（含 `sms` 与未知种类的通用入口） | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection` |
| 只有一个启用因素时在分组上方就地说明并指向添加动作 | 已实现 | `web/packages/account-ui/src/MfaSection.tsx` `MfaSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `mfa.singleFactor` |
| 口令节的可选 `withoutLoginName`（`'form'` 缺省、`'explain'` 先说明） | 已实现 | `web/packages/account-ui/src/PasswordSection.tsx` `PasswordSection`、`PasswordSectionProps` |
| 标识节的可选 `offerUsername` | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`、`IdentifiersSectionProps` |
| `ContactVerificationSection`（未证明预留、发送与重发、验证码、更换邮箱、完成态） | 已实现 | `web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`、`ContactVerificationSectionProps` |
| 标识 chip 二值：只看 `proven`，真读“已验证”、假读“未验证”；用户名行不渲染归属 chip | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `identifiers.verified`、`identifiers.unverified` |
| 未验证邮箱行的行级“验证”动作（发码到该行地址、提交码、成功后行翻转），`pending` 与无邮件通道时不渲染 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`（`rowSend`、`rowVerify`）；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `identifiers.verify`、`identifiers.verifyCodeInvalid` |
| 带口令账户的唯一邮箱登录名不渲染删除并说明 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `identifiers.lastLoginName` |
| 用户名段以说明句陈述用户名是固定登录名、不能更改或删除（`identifiers.usernamePermanent`），不渲染移除动作 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `identifiers.usernamePermanent` |
| `authn.username_immutable` 的失败文案 | 已实现 | `web/packages/account-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `errors.authn.username_immutable` |
| 标识添加界面的邮箱本地校验、提交去空白值与字段级 400 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/ui-kit/src/email-address.ts` `parseEmailAddress`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `identifiers.add.invalidEmail` |
| 取消添加清空失败横幅、字段错误、成功提示与已发码状态 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`（`closeAdd`） |
| `contact` 轴没有邮箱时的空态与空态里的添加入口 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `identifiers.emailEmpty.title`、`identifiers.emailEmpty.description`、`identifiers.addEmail.open` |
| 验证节的首次挂载自动发码 `autoSend`（自动 401 不弹对话框） | 已实现 | `web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`、`ContactVerificationSectionProps`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `verification.autoStepUp` |
| 落地即展开更换表单的挂载不自动发码，关闭表单后也不补发 | 已实现 | `web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`（`autoSendSuppressed`） |
| `pending` 时标识节的添加界面不提供邮箱一项 | 已实现 | `web/packages/account-ui/src/IdentifiersSection.tsx` `IdentifiersSection` |
| `pending` 而无目标地址时验证节提供添加邮箱表单（防御性分支；现行契约下 `pending` 必有目标） | 已实现 | `web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection` |
| 手机入口标注为额外安全因素，不承诺解除验证限制 | 已实现 | `web/packages/account-ui/src/PhoneSection.tsx` `PhoneSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `phone.securityNote` |
| 验证节的重发倒计时、先空后填的 live region 与不泄露地址占用的失败文案 | 已实现 | `web/packages/account-ui/src/ContactVerificationSection.tsx` `ContactVerificationSection`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `verification.*` |
| 验证节与 `authn.contact_required` 的 i18n 键 | 已实现 | `web/packages/account-ui/src/internal/error-text.ts` `ERROR_TEXT_CODES`；`web/packages/account-ui/src/locales/en-US.json`、`zh-CN.json` `errors.authn.contact_required` |
| 时间格式与显示时区链改用 `@speed/i18n` 与 ui-kit 上下文 | 已实现 | `web/packages/account-ui/src/SessionsSection.tsx` `SessionsSection` |
| 绑定回调在本部署不提供社交绑定时渲染 `absent` | 已实现 | `web/packages/account-ui/src/BindingCallbackHandler.tsx` `BindingCallbackHandler` |
