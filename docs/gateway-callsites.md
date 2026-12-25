# Gateway 待删代码调用点

本表只列**仍然存在**的待删调用点；已删文件的行在 2026-12-25 重算时移除。

生成依据：`rg` 与 `go list ./...`，2026-12-25。

| 文件 | 符号 | 调用点 | 迁移目标 |
| --- | --- | --- | --- |
| `server.go` | `DeliverChannelOutbound` | `channelBus`、channel handlers | `channel.Service` |
| `server.go` | `PublishInbound` | `channel` inbound callback | `turn.Service.Submit` |
| `server.go` | `AttachREST` | `cmd/forebrain/serve.go` | 保留 transport |
| `server.go` | `HandleChatWS` | `AttachREST` 路由 | `turn.Service` + WS projector |
| `slash_handlers.go` | eight `Handle*Slash` methods | `turn.Execute` through `turn.Context` | `turn.CommandService` |

`AttachREST` 与 `HandleChatWS` 是最终保留的 HTTP/WS transport 边界；其余条目须在相应迁移阶段删除。
