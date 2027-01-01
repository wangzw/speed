# 程序化访问

## 问题陈述

终端用户不只在浏览器里使用系统：命令行工具与 agent 也要代表用户调用接口，自动化作业（例如 CI 的一次运行）也要调用接口。没有专门的途径时，用户只能把口令交给程序，或由管理员为作业签发服务密钥再分发出去：口令落在程序手里，密钥长期有效，泄露之后难以察觉。本能力规定这几类调用方如何取得访问：[客户端程序](../../glossary.md)经用户在浏览器里的批准，取得代表该用户的访问；agent 以 MCP（[REF-mcp](../../references.md)）工具调用系统的接口操作，并订阅系统提供的 [MCP 事件](../../glossary.md)；自动化作业凭受信签发方为它签发的身份令牌，换取服务账户的短期访问。

## 范围

本能力覆盖客户端程序取得代表用户的访问、用户查看与撤销已授权的客户端、agent 经 MCP 调用系统导出的接口操作并订阅 MCP 事件，以及[工作负载](../../glossary.md)以外部签发的身份令牌换取访问令牌。

### 不在范围内

- 面向第三方开发者的开放平台：客户端的自助登记、按范围收窄的权限、按客户端的配额。
- 个人访问令牌。
- 作为 OpenID 提供方向客户端签发身份令牌。
- 客户端程序本身：命令行工具与 agent 由产品或第三方提供，本能力只规定系统一侧。
- 以轮询或回调地址送达 MCP 事件。
- 服务账户的建立与管理、服务密钥及其用法，见[服务账户](prd-service-account.md)。

## 参与者

- **终端用户**：批准或拒绝客户端程序的访问请求，查看并撤销本人已授权的客户端。
- **客户端程序**：代表批准它的用户调用接口的程序，例如命令行工具或 agent 的 MCP 客户端。它或由部署者登记，或以一个 https 地址自述名字与回跳地址。
- **工作负载**：持有受信签发方为它签发的身份令牌的自动化作业。
- **部署者**：登记客户端程序，声明受信的工作负载签发方。
- **平台运营者**：决定是否接受自述的客户端程序。

## 功能需求

### REQ-programmatic-access-001

系统必须让客户端程序在用户的浏览器里请求代表该用户的访问：已登录的用户看到客户端的名字、回跳地址的主机，以及该客户端是部署者登记的还是自述的，由用户批准或拒绝；批准时用户可以把这次访问限定到本人所属的一个组织。未登录的用户先登录，再回到同一个请求。代为操作中的运营者不能批准。

- **验收**：客户端发起请求后，已登录的用户看到上述三项与本人所属的组织，批准后客户端取得访问令牌与刷新令牌；拒绝后客户端得到拒绝的结果，取不到令牌；未登录的用户登录之后回到这次请求；以代为操作身份提交批准被拒绝，客户端取不到令牌。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts` `client-program-authorization: a user approves a registered tool for one organization and revokes it`、`client-program-authorization: a redirect sign-in returns to the same request`、`client-program-authorization: a denial leaves the tool without access`；`starters/demo/server/e2e_authorize_test.go` `TestE2EAnImpersonatedSessionCannotDecide`

### REQ-programmatic-access-002

客户端程序取得的访问必须不超过批准它的用户本人：批准不额外授予权限；批准时限定了组织的，访问不能进入别的组织，进入时得到与组织不存在相同的结果。用户被停用、失去某个组织的成员关系或改了口令之后，客户端随之失去相应的访问。

- **验收**：客户端以取得的令牌调用一个用户本人有权调用的操作成功，调用一个用户本人无权调用的操作被拒绝；批准时限定到组织 A 的客户端进入组织 B 被拒绝，结果与组织 B 不存在相同；用户失去某组织的成员关系后，客户端进入该组织被拒绝；用户被停用或改口令后，客户端的令牌与刷新令牌都不再被接受。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts` `client-program-authorization: a user approves a registered tool for one organization and revokes it`、`client-program-authorization: the tool loses access with the user's`

### REQ-programmatic-access-003

用户必须能在本人的会话列表里看到每个已授权的客户端程序，带客户端的名字与批准时刻，并能撤销其中任一个；撤销之后，该客户端的访问令牌与刷新令牌都不再被接受。

- **验收**：批准一个客户端后，会话列表里出现一项，标出客户端的名字；撤销该项后，客户端以原访问令牌调用被拒绝，以刷新令牌换新令牌被拒绝；同一用户的其他会话与其他客户端不受影响。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts` `client-program-authorization: a user approves a registered tool for one organization and revokes it`

### REQ-programmatic-access-004

系统必须只接受部署者登记的客户端程序，以及平台运营者开启之后以 https 地址自述名字与回跳地址的客户端程序；缺省不接受自述的客户端。请求给出的回跳地址必须在该客户端登记或自述的回跳地址之列，否则拒绝这次请求，且不把用户代理送往请求给出的地址。

- **验收**：未登记的客户端发起请求被拒绝；运营者开启后，自述文档合规的客户端可以发起请求，批准页面标明它是自述的；关闭后同一客户端被拒绝；回跳地址不在列表里时，用户看到一个错误页面，浏览器没有被送往该地址。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-client-program-authorization.spec.ts` `client-program-authorization: an unknown tool or a foreign return address stops on the consent page`、`client-program-authorization: a self-described tool is accepted only while the operator allows it`

### REQ-programmatic-access-005

一次批准的结果必须只能由发起请求的那个客户端程序兑换，且只能兑换一次：截获回跳的第三方取不到令牌；同一结果兑换第二次被拒绝，并使第一次兑换取得的令牌失效。

- **验收**：以截获的批准结果、但不持有发起请求时的秘密去兑换，被拒绝；同一结果兑换两次，第二次被拒绝，第一次取得的访问令牌与刷新令牌随后都不再被接受；批准结果超过有效期后兑换被拒绝。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_authorize_test.go` `TestE2EACodeIsRedeemedOnceAndOnlyWithItsVerifier`；授权码到期由 `pkg/authn/authorize` 的包内用例覆盖

### REQ-programmatic-access-006

系统必须以 MCP 工具提供它导出给 agent 的接口操作：工具的列表与参数来自导出的操作，一次工具调用的结果与以同一身份经 HTTP 接口调用同一操作相同，准入、授权、审计与限流同样适用。组织内的操作落在这次访问限定的组织里，调用方不能另行点名组织；访问没有限定组织时，组织内的工具调用以错误结果返回。

- **验收**：agent 列出的工具与导出的操作一一对应；以同一身份分别经工具与 HTTP 接口调用同一操作，得到相同的结果与相同的审计记录；调用一个无权调用的操作，工具调用以错误结果返回；以限定到一个组织的访问调用组织内的工具，操作落在这个组织里；访问没有限定组织时，组织内的工具调用以错误结果返回；限定的组织是调用者不能进入的组织时，得到与组织不存在相同的结果。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-agent-calls-tools.spec.ts` `agent-calls-tools: an agent given only the endpoint address authorizes and calls a tool`、`agent-calls-tools: a tool call outside the approval returns an error result`；`starters/demo/server/e2e_mcp_test.go` `TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall`、`TestE2EToolCallsCountAgainstTheMCPEndpoint`

### REQ-programmatic-access-007

MCP 端点必须让遵循 MCP 授权规范的客户端程序只凭端点地址找到授权入口并完成授权，不需要用户另外配置授权地址。

- **验收**：一个只配置了 MCP 端点地址的客户端，首次调用被拒绝后找到授权入口，经用户批准取得令牌，再次调用成功。
- **状态**：已实现
- **端到端测试**：`starters/demo/web/e2e/specs/journey-agent-calls-tools.spec.ts` `agent-calls-tools: an agent given only the endpoint address authorizes and calls a tool`；`starters/demo/server/e2e_authorize_test.go` `TestE2ETheMetadataIsServedFromTheBackendListener`

### REQ-programmatic-access-008

部署者必须能声明受信的工作负载签发方，并为每个签发方指定可接受的受众；只有这些签发方签发、受众相符、在有效期内且签名有效的身份令牌能换取访问令牌，其余一律拒绝。没有声明任何签发方时，换取不可用。

- **验收**：受信签发方签发、受众相符的令牌换取成功；签发方未声明、受众不符、已过期或签名无效的令牌各自被拒绝；没有声明签发方的部署上，换取被拒绝。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_workload_test.go` 的 `TestE2EWorkloadExchangeTrustsOnlyTheDeclaredIssuer`、`TestE2ERunWithoutIssuersRefusesTheExchange`

### REQ-programmatic-access-009

换取得到的访问令牌必须属于宿主为这个工作负载指定的服务账户，有效期不超过一小时，不附刷新令牌。宿主可以按身份令牌的声明拒绝换取，也可以把由声明得出的事实绑定到这次访问上，之后带这个访问令牌的每个请求都能读到它们。

- **验收**：换取成功后，以访问令牌调用接口，身份是宿主指定的服务账户，并带有宿主绑定的事实；访问令牌在一小时内到期，应答里没有刷新令牌；宿主拒绝的声明组合得不到访问令牌；宿主指定的账户不是已启用的服务账户时换取被拒绝。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_workload_test.go` 的 `TestE2EWorkloadTokenCarriesTheHostsDecision`

### REQ-programmatic-access-023

换取得到的访问必须限定在承接它的服务账户所属的组织；宿主不能为一次换取另选组织。

- **验收**：承接的服务账户属于组织 A 时，以换得的访问令牌调用组织 A 内的操作按该账户的权限判定，进入组织 B 得到与组织 B 不存在相同的结果；宿主无论作出何种决定，换得的访问都落在承接账户所属的组织。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_workload_test.go` 的 `TestE2EWorkloadTokenCarriesTheHostsDecision`

### REQ-programmatic-access-011

系统必须把数据属于调用方组织的接口操作，即使用路径不写组织名，也提供为落在令牌限定组织里的 MCP 工具：组织取自调用方的限定组织，调用方不能另行点名组织。令牌没有限定组织、限定的组织不存在或已删除时，系统必须在执行操作之前以错误结果拒绝。

- **验收**：以限定在组织 A 的令牌调用一个数据属于组织 A、路径不带组织名的工具（例如收件箱读取），操作落在组织 A，结果只含组织 A 的数据；调用参数里不出现组织一项，自行带上组织参数时以参数不成立得到错误结果，接口没有收到调用；令牌没有限定组织、限定的组织从未存在或已删除时得到错误结果，接口没有收到调用；组织成员关系由目标端点照常核对，失去成员关系后调用得到与组织不存在相同的错误结果。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_test.go` `TestE2EInboxToolsReadOnlyTheBoundTenantsInbox`（只读到限定组织的数据、自带组织参数被拒、没有限定组织被拒）、`TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall`（失去成员关系）；限定的组织不存在或已删除由 `pkg/mcp` 的 `TestAnEndpointGuardedToolRefusesAMissingOrDeletedBoundTenant`、`TestTheTenantNameComesFromTheBoundTenant` 覆盖；组织之间的隔离另由 `pkg/notification/inbox` 的 `TestRowsAreScopedToTheTenant` 覆盖

### REQ-programmatic-access-015

系统必须让 agent 经 MCP 的 events 扩展（[REF-mcp-events](../../references.md)）列出它提供的 [MCP 事件](../../glossary.md)，并按名字与订阅参数订阅其中一种；订阅成立之后发生的、符合订阅参数的事件，必须连同内容送给 agent，不需要 agent 再发出请求。

- **验收**：列出的每种 MCP 事件带有名字、说明、订阅参数的结构与内容的结构；订阅成立之后发生一个符合订阅参数的事件，agent 没有发出别的请求就收到它，内容符合声明的结构；订阅一种不存在的 MCP 事件，或订阅参数不合结构时，订阅不成立，答复说明原因。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription`；不存在的 MCP 事件与不合结构的订阅参数由 `pkg/mcp` 的包内用例覆盖

### REQ-programmatic-access-016

agent 带着上次收到的[事件位置](../../glossary.md)重新订阅时，系统必须按发生的先后补送中断期间的事件；订阅因连接断开而中断与因系统重启而中断，补送相同。

- **验收**：agent 断开订阅，其间发生几个事件，agent 带着断开前最后收到的事件位置重新订阅，依次收到这几个事件，每个一次，断开前已经收到的不再出现；系统停止期间写入的事件，在系统恢复、agent 重新订阅之后同样依次收到；同一个事件两次送出时标识相同。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsResumeAfterADisconnect`、`TestE2EInboxEventsResumeAfterARestart`

### REQ-programmatic-access-017

agent 给出的事件位置已经过期或无法识别时，系统必须仍然接受订阅，从仍保留的最早一个事件开始送，并告知 agent 可能有遗漏；agent 给出补送的时间下限时，早于它的事件不送。

- **验收**：带着无法识别的事件位置订阅，订阅成立，agent 得到可能有遗漏的标记，随后收到仍保留的事件；同时给出时间下限时，只收到不早于它的事件；带着有效的事件位置、但时间下限使其后的事件没有送出时，agent 同样得到可能有遗漏的标记。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsResumeAfterADisconnect`（无法识别的事件位置）；时间下限由 `pkg/notification/inbox` 的包内用例覆盖

### REQ-programmatic-access-018

系统必须只让有权读取同一份数据的调用方订阅：订阅时以调用方的凭据执行读取这份数据的接口操作，认证、组织、准入、授权与审计都适用，操作不成功时订阅不成立。数据属于组织时，组织取自这次访问限定的组织，agent 不能另行点名。

- **验收**：以限定在组织 A 的访问订阅属于组织的数据，只收到组织 A 的事件；访问没有限定组织、限定的组织已删除，或用户已经失去组织 A 的成员关系时，订阅不成立，答复的原因是没有权限。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsNeedAccessToTheInbox`、`TestE2EInboxEventsStayWithTheirRecipient`

### REQ-programmatic-access-019

订阅成立之后，系统必须每 5 分钟核对一次调用方是否仍有权读取这份数据，失去访问时结束订阅，并告知原因是没有权限；核对一时得不到结果时不得结束订阅。打开订阅所用的访问令牌在核对时已经到期或被吊销的，必须正常结束订阅，不得表示为订阅被终止，使 agent 可以换用新的访问令牌重新订阅。

- **验收**：订阅期间用户失去组织的成员关系，订阅在下一次核对时结束，答复的原因是没有权限，此后不再送出事件，重新订阅不成立；核对时读取操作答复服务不可用，订阅继续；打开订阅所用的访问令牌到期之后，订阅在下一次核对时正常结束，没有给出终止的原因，agent 以新的访问令牌带着上次收到的事件位置重新订阅成立；以被吊销的访问令牌重新订阅不成立。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsNeedAccessToTheInbox`（失去成员关系后重新订阅不成立）；打开的订阅因失去访问而结束由 `pkg/mcp` 的用例经 HTTP 覆盖，访问令牌到期与核对得不到结果由 `pkg/mcp` 的包内用例覆盖

### REQ-programmatic-access-020

系统必须只对使用 2026-07-28 及更晚 MCP 协议的 agent 提供 MCP 事件；对使用更早协议的 agent，不得声明支持 events 扩展。

- **验收**：以 2026-07-28 的协议连接，系统声明支持 events 扩展，列出与订阅都可用；以更早的协议连接，声明里没有 events 扩展，列出与订阅的请求按不认识的方法拒绝。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription`（两种协议下的声明）；更早协议的列出与订阅请求由 `pkg/mcp` 的包内用例覆盖

### REQ-programmatic-access-021

系统停机时必须在排空时限内结束打开的订阅，且不得表示为订阅被终止，使 agent 在系统恢复后可以带着上次的事件位置重新订阅。

- **验收**：订阅打开期间系统开始停机，订阅在排空时限内正常结束，没有给出终止的原因，系统随后退出；系统恢复后，带着上次收到的事件位置重新订阅成立。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsResumeAfterARestart`

### REQ-programmatic-access-022

系统必须把新到的站内信作为一种 MCP 事件提供：内容是这条站内信的标识、类型、分组、标题、正文、消息携带的参数、链接与写入时间；范围是调用方账户在限定组织里的收件箱，agent 可以只订阅其中一个分组；已过期的站内信不送。

- **验收**：订阅期间为用户写入一条站内信，agent 收到一次，内容与经收件箱列出的同一条相同，只是不含已读时刻；同一组织里别的账户的站内信、同一账户在别的组织里的站内信都不出现；只订阅一个分组时，别的分组的站内信不出现；中断期间已经过期的站内信不补送。
- **状态**：已实现
- **端到端测试**：`starters/demo/server/e2e_mcp_events_test.go` `TestE2EInboxEventsReachAnOpenSubscription`、`TestE2EInboxEventsStayWithTheirRecipient`；过期的站内信由 `pkg/notification/inbox` 的包内用例覆盖
