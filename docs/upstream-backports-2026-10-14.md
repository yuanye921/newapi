# 2026-10-14 上游定点同步

本地基线：`1f1852f098aca3d02742bfd52598e86e683cd412`。
核查时上游主分支：`7de10f2c602b50122017556e8a09cb7c488c273c`，最新发布为 `v1.0.0-rc.44`。
本次在 `codex/upstream-critical-fixes` 分支移植以下修复，未整体合并上游版本。

| 修复 | 上游依据 | 本地适配 |
| --- | --- | --- |
| Suno 重复退款 | [e0d51561](https://github.com/QuantumNous/new-api/commit/e0d51561) | 状态条件更新成功后才退款；保持钱包/订阅退款方式和商户 API 适配 |
| 易支付充值一致性 | [50e5377e](https://github.com/QuantumNous/new-api/commit/50e5377e)、[47ba9d2c](https://github.com/QuantumNous/new-api/commit/47ba9d2c) | 订单和余额在同一事务更新；重复回调只入账一次；失败返回 fail；付款前及结算时校验额度上限；保留原金额换算和缓存增量更新 |
| Responses 中断流用量 | [55a6cd2a](https://github.com/QuantumNous/new-api/commit/55a6cd2a) | 在现有 Responses 处理器补齐推理/工具参数等输出估算及终态用量；保留空回复补偿的有效输出与结束状态判断 |
| 永久删除账户清理认证 | [b6b97a66](https://github.com/QuantumNous/new-api/commit/b6b97a66) | 同一事务删除令牌、通行密钥、双重验证和 OAuth 绑定；提交后清理缓存 |
| 等待响应头超时 | [b518d003](https://github.com/QuantumNous/new-api/commit/b518d003) | 应用于直连和 HTTP/HTTPS/SOCKS 代理；防止秒数转换溢出 |

新增环境变量 `RELAY_RESPONSE_HEADER_TIMEOUT`，默认 1800 秒；0 或负数关闭。它限制等待上游开始返回响应的时间，已返回响应头后的流式传输不受此项限制。非流式生成也受响应头等待时间约束。

## 二开保留范围

Suno 商户 API、支付宝当面付、分层/按次/按时计费、价格快照、空回复补偿、每日模型限额、预填兼容、模型监控、密钥排序及前端保持现有实现。共用后端文件仅修改上述修复涉及的函数。

本次未启用上游的历史失败任务自动退款扫描：本地旧任务在退款后仍保留 quota，直接将其视为欠退款会导致历史订单重复退款。今后若需要该功能，须先设计退款标记和旧账迁移。

未迁入上游的新转发架构、目录迁移和大规模界面更新；未改动数据库结构和 Go 依赖。

## 验证

新增回归覆盖重复 Suno 通知、订阅退款、任务状态写入失败重试、已完成任务保护；易支付重复回调、写入失败回滚、充值上限和网关隔离；账户删除事务回滚；Responses 中断/显式失败/空回复；各代理的响应头超时配置。

已运行 `go test -p 1 ./...`。除 `service` 和 `service/authz` 的临时测试程序被 Windows 拒绝启动外，其余包通过；这两个包随后使用 `go test -c` 编译，并从各自包目录执行，均返回 `PASS`（退出码 0）。新增及既有二开后端回归均通过。`git diff --check` 通过。

测试使用本地临时 SQLite 数据库和模拟上游，不调用真实支付或商户接口。MySQL/PostgreSQL 沿用项目的 `lockForUpdate` 和通用条件更新，未在真实数据库实例上执行集成验证。
