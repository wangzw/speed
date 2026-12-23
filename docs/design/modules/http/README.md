# HTTP 入口

HTTP 入口的文档索引。主文档给出监听与端点、路由与中间件的登记、监听级分派与进程内分派、中间件排序、请求上下文、panic 兜底与停机排空；跨源层与入站主机防护层为其子模块。

## 索引

| 文档 | 内容 |
|---|---|
| [http](design-http.md) | HTTP 入口：监听与端点、路由与中间件的登记、监听级分派与进程内分派、中间件排序、请求上下文、panic 兜底、停机排空 |
| [http-cors](design-http-cors.md) | 入口的跨源层：桥接 gin-contrib/cors（[REF-gin-contrib-cors](../../../references.md)），逐端点策略，登记在防护阶段最外侧 |
| [http-hostguard](design-http-hostguard.md) | 入口的入站主机防护层：逐端点检查请求的主机、拒绝带 `Origin` 的请求，经 `Fail` 答 403，登记在防护阶段、跨源层之内 |

## 实现状态

| 子模块 | 状态 |
|---|---|
| [http-cors](design-http-cors.md) | 已实现 |
| [http-hostguard](design-http-hostguard.md) | 已实现 |
