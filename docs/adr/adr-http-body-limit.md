# 请求体上限是入口模块内建的一层，落在防护阶段之内

## 背景

请求体上限要约束到达该端的每一条请求，无论哪个层或 handler 以哪种方式读 body。上限本身是配置项 `max-body-bytes`。

上限若施加在引擎之外、链路的一切层之前（`http:base` 那一级），超限的原因会静默丢失。按 gin（[REF-gin](../references.md)） v1.12 的实测，用 `MaxBytesReader` 包在 base 时：

- 走 `ShouldBindJSON` 的 handler，超限与格式错误被收成同一个 400，调用方分辨不出；
- 走 `BindJSON` 的 handler 得到 413，但原因只写进 `c.Errors`，当时的观测层不读它；
- handler 自己读 body 而忽略错误时，截断后的数据以 201 成功落地；
- 三种情形都不写任何日志。

上限的位置由两条约束决定。其一，它写出的 413 是一次拒绝，按 [ADR-http-stages](adr-http-stages.md) 与 [ADR-http-cors](adr-http-cors.md)，会拒绝的层要落在 CORS（[REF-whatwg-fetch](../references.md)）之内，否则 413 上没有 `Access-Control-Allow-Origin`，浏览器读不到这次拒绝。其二，防护阶段的层按契约不读 body（来源限流只看地址，CORS 只看头部与预检），所以上限不能落在防护阶段之前：那会在来源限流计数之前就把超限请求挡掉。

## 考虑过的选项

### 不设上限

**否决**：请求体大小由调用方决定，进程的内存与磁盘随之无界，这是拒绝服务的一条直接路径。

### 上限由 base 施加（现状）

在 `net/http` 一级用 `MaxBytesReader` 包住 body。

**否决**：看上面的实测。原因静默丢失，状态码与格式错误不可分，handler 忽略错误时截断数据被当作成功。

### 每个 handler 自己限制

**否决**：每个 handler 各写一遍同一件事；“漏一条就失效”，把横切能力交给每一处调用点正是 [ADR-db-plugin-scope](adr-db-plugin-scope.md) 否决过的形态。而超限的读取发生在 gin 的绑定路径里，handler 未必经手。

### 从 body 的 Read 里 panic，打断 handler

读到超限时 panic，让层外的东西接管。

**否决**：它会穿透 handler 自己的 recover；一个会 recover 的网关会把它记成 500，副作用太大。

### 入口模块内建一层，落在防护阶段之内

**采纳**，见决策。

## 决策

采纳：请求体上限是入口模块内建的一层，不经登记接口、不加 `Endpoint` 的方法，沿用 `max-body-bytes` 这一个配置项。它登记在每个防护层之内、鉴别阶段之外，分两步：

1. 请求声明了 `Content-Length` 且其值超过上限时，直接经 `Fail` 写出 413，`Cause` 是一个 `*http.MaxBytesError`，并记一行日志；原因同时写进 `c.Errors`。
2. 其余请求把 `c.Request.Body` 换成 `MaxBytesReader`，外层再包一层本模块的 `ReadCloser`。它读到 `*http.MaxBytesError` 时把原因写进 `c.Errors` 并记一行日志，每个请求只记一次（`sync.Once`）。这样不依赖 handler 配合：无论谁读、读几次，第一次越过上限的读取都被记下。

`max-body-bytes` 为 0 或负数时不设上限。层落在引擎之内，因而匹配不到路由的请求、方法不允许的请求照样被限界；防护阶段各层的 body 不被它包住，那是它们的契约：它们不读 body。接受压缩请求体的端点上，请求解码紧接本层之后：原始字节先受本层约束，解码后的字节另有上限（[ADR-http-request-decoding](adr-http-request-decoding.md)）。

## 后果

声明了 `Content-Length` 的超限请求得到确定性的 413，观测层与访问日志看到 413 而非别的状态，并有一行日志。

长度未知（分块传输）的请求由第二步限界，原因被记录，观测层据此把跨度标错。**这一档的状态码不统一**：由 handler 对失败读取的处理决定：走 gin 绑定的给 400，自己判 `ReadAll` 错误的给 413。层保证的是“读取有界、原因被记录、日志与访问日志看得到”，不是状态码统一。

**接受的代价：**

- **长度未知的超限请求，调用方看到的状态码由 handler 决定。** 需要统一状态码的宿主得不到保证；不采用从 `Read` 里 panic 打断 handler 的做法，代价与收益见上。
- **上限从鉴别阶段向内生效，防护阶段之内看不到限界后的 body。** 这是刻意的：防护层按契约不读 body，若它们将来需要读，位置与该契约都要重议。
- **记录进观测信号的是固定的错误类型。** 本层写进 `c.Errors` 的是 `*http.MaxBytesError`，不带请求内容，因此可变内容不会随错误类型进入跨度。

## 失效条件

若 gin 的绑定路径开始把 `*http.MaxBytesError` 作为可分辨的失败单独给出，或需求变成“所有超限请求一律同一个状态码”，则上限应当由本层自己写出状态，而不是留给 handler。
