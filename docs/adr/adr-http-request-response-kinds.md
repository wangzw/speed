# operation 声明覆盖完整的 HTTP 输入与应答形态

## 背景

绑定式 operation 的第一个版本只覆盖“参数 + JSON 请求体 + 固定成功应答”。而 `*gin.Context`（[REF-gin](../references.md)）在实际 handler 里还包括：动态响应头与 Cookie、重定向、流式与二进制应答、表单与 multipart 请求、handler 自选状态、client IP 与路由模板、请求内的错误清单。作为库，绑定式模型若表达不了这些，宿主遇到其中之一就只能退回 Gin handler，契约与实现重新出现分歧。这正是要消灭的那类分歧。

## 考虑过的选项

### 只保留简单形态，其余继续用 Gin handler

**否决**：把库的完备性让给宿主自己补；退回的路由没有声明与生成，等于在同一个框架里维护两套契约来源。

### 把 `*gin.Context` 传给 handler，运行时再核对

**否决**：handler 又能读请求，就回到了“读得到未声明参数”的原点；核对只能事后发现，而且无法阻止。

### 声明覆盖完整形态，handler 只拿类型化输入与应答构造器

**采纳**，见“决策”。

### 向 SSE handler 暴露底层 `net/http.ResponseWriter`

**否决**：handler 拿到底层响应写出者后可以改写状态与响应头，绕过应答声明的运行期核对，`Reply` 的封闭集合不再成立。

### 允许 SSE handler 接管连接

**否决**：接管绕过 HTTP 响应的写出路径与失败路径，而打断慢客户端上的阻塞写只需要设定连接上的写时限。

### 在 `SSEWriter` 上增加 `SetWriteDeadline`

**采纳**，见“决策”。

## 决策

采纳：

- **请求体按媒体类型声明与绑定。** `Operation.Request` 是 `*RequestBody`，其 `MediaType` 取值 JSON、表单、multipart 或二进制媒体类型；`In` 的字段按媒体类型取用：JSON 用 `json` tag，表单用 `form` tag，multipart 用 `form`/`file` tag，二进制用唯一的 `raw` tag 字段。未知成员按类别拒绝。解码后若 `In` 实现 `Validate() error`，按 422 拒绝。`RequestBody.Description` 与 `RequestBody.Required` 是契约发布的内容，不改变绑定。
- **应答用类型化的 `Reply` 构造。** `JSON`、`Empty`、`Bytes`、`Stream`（`func(context.Context, io.Writer) error`）、`SSE`、`Redirect` 六种；`WithHeaders`/`WithCookies` 携带动态头与 Cookie。`ReplyOperation[In]` 的 handler 返回 `Reply`，并拿到只读的 `Meta`（client IP、路由模板、请求 Content-Length，未知为 -1）。
- **SSE 写出者可以设定写时限。** `SSEWriter.SetWriteDeadline(deadline time.Time) error` 经 `net/http.ResponseController` 设定底层响应写出者的写时限：过去的时刻打断阻塞中的写或刷新，使 `Send` 返回错误；零值清除写时限，包括监听配置的写时限，该请求余下的写因而不再受配置的写时限约束；底层响应写出者不支持写时限时返回匹配 `net/http.ErrNotSupported` 的错误。`NewSSEWriter` 与 `SSEReply` 的签名不变。底层响应写出者链路提供 `FlushError() error` 时，刷新经 `net/http.ResponseController` 报告错误，否则仍用 `http.Flusher.Flush`。handler 为单条事件设定时限后，须在 `Send` 返回后调用 `SetWriteDeadline(time.Time{})` 以零值清除该时限；排空时回调在另一个协程观察 `Draining(ctx)` 并以过去的时限打断阻塞的 `Send`，流以该错误结束，入口模块随后放弃连接，该时限不必清除；观察协程须在回调返回时退出（经回调结束时关闭的局部通道或 `ctx.Done()`），且回调返回后不得再调用 `SetWriteDeadline`，否则观察协程在回调返回后仍然存留，会与底层响应写出者随后的复用竞争。
- **声明仍是封闭集，动态部分运行期核对。** 应答的状态必须在 `Responses` 里；媒体类型必须与该状态的声明一致；响应体声明 `*/*` 表示 handler 在该状态内自选媒体类型，只接受 bytes 与 stream 应答。动态响应头的名字必须已声明；JSON 应答的 body 类型必须等于该状态声明的结构。`Fault` 携带的响应头同样只在匹配应答声明过其名字时写出，未声明的名字按内部错误处理。不满足按内部错误处理，不写出未声明的应答。
- **简单形态保留。** `Operation[In, Out]` 与 `Handle` 仍是编译期最强的路径，成功状态与 body 类型由类型参数给出；复杂形态按 operation 选用，两者都实现同一个 `Declared` 描述符，生成器一视同仁。
- **生成器按形态产出。** JSON 出 schema；表单/multipart 出对象 schema（文件字段为二进制）；`application/octet-stream` 出二进制字符串；`text/event-stream` 出事件流媒体类型；`*/*` 出二进制字符串的 content 项；重定向只出状态与 `Location`。请求体的媒体类型、描述与 required 一并发布。

## 后果

- 绑定式 operation 能表达本仓库使用中的全部 HTTP 形态；Gin handler 只留给 OpenAPI（[REF-openapi](../references.md)）描述不了或模型尚未覆盖的协议，且这种保留是显式的。
- 请求侧保持了编译期边界：handler 只能通过 `In` 读输入。
- 应答侧的状态/媒体类型/头名是运行期核对；JSON body 类型在构造应答时也只在运行期可比。这是动态应答无法做成编译期闭集的代价。
- SSE 应答在排空时可以用写时限打断阻塞的 `Send`，回调以错误结束，排空能在时限内走完。

**付出的代价：**

- `Reply` 的构造与声明校验增加了入口模块的复杂度；错误路径变多（未声明状态、未声明媒体类型、未声明头名、body 类型不符）。
- multipart 与二进制请求体受端点的请求体上限约束；超限仍由请求体上限层拒绝。
- 流式应答的写失败无法改变已写出的状态，只能终止连接并记录。
- `Meta` 是只读快照；除 SSE 应答经 `SSEWriter.SetWriteDeadline` 设定连接写时限外，需要在 handler 中途改变响应的场景仍不在模型内。
- SSE 写时限只覆盖底层连接的写时限；底层响应写出者不支持写时限时，`SetWriteDeadline` 返回匹配 `net/http.ErrNotSupported` 的错误；handler 须在单次 `Send` 返回后调用 `SetWriteDeadline(time.Time{})` 清除该次时限，否则后续写继续受同一时限约束；该零值也清除监听配置的写时限，此后该请求的写不再受监听配置的写时限约束。

## 失效条件

出现需要协商内容（同一状态多种媒体类型由请求决定）、HTTP/2 推送或双向流这类形态时，`Reply` 的封闭集不再够用，需要为那一类单独建模。若动态应答的校验规则无法覆盖宿主真实用法，说明封闭集的设计需要重新划界。若 SSE 应答需要写时限以外的连接控制，如读时限、接管连接或任意改写响应头，`SetWriteDeadline` 这个窄接口不再够用，应答模型的控制面需要重新划定。
