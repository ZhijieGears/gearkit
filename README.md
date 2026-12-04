# gearkit

每个 Gear 都要的部分，Gear 仓库里只放它自己的工作。Gear 的规则见 launchpad 的 `docs/platform/gears.md`。

| 文件夹 | 内容 | 谁用 |
| --- | --- | --- |
| `go/` | Go 模块 `github.com/ZhijieGears/gearkit/go`：单独运行的入口（`serve --socket PATH` 或 `--port N`、`--ui`、`version`）、`/healthz`、`/manifest`、`Gear-Timeout` 头（剩余的时间预算，毫秒，作为请求的截止时间）、生成的服务拒绝的请求统一回 problem（RFC 9457，带 `code` 与 `retryable`）、优雅退出、JSON 日志 | Go 的 Gear |

别的语言与共用的契约片段，等第一个用到它们的 Gear 时再加。

## 错误

错误的响应体都是 `application/problem+json`，带 `type`、`status`、`code` 与 `retryable`：

| code | 状态码 | 可重试 | 什么时候 |
| --- | --- | --- | --- |
| `gear.invalid_request` | 4xx | 否 | 请求体解不开或不符合契约；`Gear-Timeout` 不合法 |
| `gear.not_found`、`gear.method_not_allowed` | 404、405 | 否 | 不是契约里的操作 |
| `gear.timeout` | 504 | 是 | 调用方的时间预算用完了 |
| `gear.internal` | 500 | 否 | 其余意外；原因记进日志，不返回 |

## 版本

Go 模块的标签是 `go/vX.Y.Z`。Go 1.27.2；生成的服务来自 ogen v1.27.0。

## 许可证

Apache-2.0。
