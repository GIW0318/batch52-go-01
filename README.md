# batch52-go-safety-net2-03

## 题面

从库运维反馈两类事故：一次是异地一台未登记主机把整个区拉走，审计里只有一个成功计数，说不清是哪一个客户端在什么时候拉了什么；另一次是主库记录数暴涨时从库还在整区拉取，把主库连接池打满，传送既没有中途熔断，也没留下中止原因。请在模块 `gsb/batch52-go-safety-net2-03` 的 `zone_transfer_guard.go` 中把 `ZoneTransferGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-03` 导入。

关键签名：

NewZoneTransferGuard(cfg GuardConfig) *ZoneTransferGuard
SetNow(now time.Time)
SetZonePolicy(p ZonePolicy) error
Authorize(zone, client, keyName string, incremental bool, at time.Time) (Ticket, error)
Begin(ticketID string, startSerial uint32) (TransferState, error)
Append(ticketID string, records, bytes int) (TransferState, error)
Finish(ticketID string, endSerial uint32) (TransferResult, error)
VerifyDelta(zone string, startSerial, endSerial uint32) (DeltaCheck, error)
RotateKey(ticketID string, generation uint32) error
History(zone string) []TransferResult
ActiveStreams() int
Snapshot() ([]byte, error)
Restore(data []byte) error

行为要求：

1. `SetZonePolicy` 区名为空、允许前缀为空或 CIDR 非法、记录上限非正，一律返回 `ErrInvalidZonePolicy`，且策略整体不落地，不能只写入一半字段。
2. `Authorize` 对未登记区名与来源不在允许前缀内返回同一个 `ErrTransferDenied`，错误文本与返回时机也要一致，不能泄露区是否存在。
3. 密钥名与策略不一致返回 `ErrKeyMismatch`；策略未开放增量而请求增量返回 `ErrIncrementalDenied`，被拒请求不得占用配额。
4. 票据一次性使用，`Begin` 成功后再用同一票据返回 `ErrTicketUsed`，未知票据返回 `ErrTicketNotFound`，票据要带上签发时刻与到期时刻。
5. 每客户端并发传送数受配额约束，超出的票据进入先进先出队列，未轮到队首的 `Begin` 返回 `ErrTicketQueued`，前一条 `Finish` 之后自动轮到下一条，排队只影响该客户端。
6. `Append` 同时累计记录数与字节数，任一超过策略或配置上限立即中止，中止原因记为 `record-budget` 或 `byte-budget`，已计入的数值保留，中止后再次 `Append` 一律拒绝。
7. `Finish` 返回结果并把该区序列水位推进到结束序列，活动流计数减一；中止的流也要能在历史里查到结果与原因。
8. `VerifyDelta` 结束序列小于起始序列返回 `ErrNonMonotonicSerial`，单调窗口返回允许增量，起始与结束相等视为空增量但不报错。
9. 增量请求的起始序列比当前水位更新时回退为全量传送，不返回空增量。
10. 传送中途密钥轮换允许同一流内出现两代密钥并记录切换点，不得整条中止。
11. `History` 按区返回最近结果，新结果在前，条数受配置上限约束，超出淘汰最旧一条。
12. 快照覆盖策略、序列水位与进行中的票据，恢复后可继续 `Append` 与 `Finish`；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态，恢复后票据仍按原到期时刻计算。

硬约束：`Authorize`、`Begin`、`Append`、`Finish` 共用同一临界区，同一票据只能被消费一次；快照必须原子读取；记录数、字节数、并发配额与历史条数都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发配额与快照恢复请自行构造场景核验，只做本地实现。

从库运维反馈两类事故：一次是异地一台未登记主机把整个区拉走，审计里只有一个成功计数，说不清是哪一个客户端在什么时候拉了什么；另一次是主库记录数暴涨时从库还在整区拉取，把主库连接池打满，传送既没有中途熔断，也没留下中止原因。请在模块 `gsb/batch52-go-safety-net2-03` 的 `zone_transfer_guard.go` 中把 `ZoneTransferGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-03` 导入。

关键签名：

```go
NewZoneTransferGuard(cfg GuardConfig) *ZoneTransferGuard
SetNow(now time.Time)
SetZonePolicy(p ZonePolicy) error
Authorize(zone, client, keyName string, incremental bool, at time.Time) (Ticket, error)
Begin(ticketID string, startSerial uint32) (TransferState, error)
Append(ticketID string, records, bytes int) (TransferState, error)
Finish(ticketID string, endSerial uint32) (TransferResult, error)
VerifyDelta(zone string, startSerial, endSerial uint32) (DeltaCheck, error)
RotateKey(ticketID string, generation uint32) error
History(zone string) []TransferResult
ActiveStreams() int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `SetZonePolicy` 区名为空、允许前缀为空或 CIDR 非法、记录上限非正，一律返回 `ErrInvalidZonePolicy`，且策略整体不落地，不能只写入一半字段。
2. `Authorize` 对未登记区名与来源不在允许前缀内返回同一个 `ErrTransferDenied`，错误文本与返回时机也要一致，不能泄露区是否存在。
3. 密钥名与策略不一致返回 `ErrKeyMismatch`；策略未开放增量而请求增量返回 `ErrIncrementalDenied`，被拒请求不得占用配额。
4. 票据一次性使用，`Begin` 成功后再用同一票据返回 `ErrTicketUsed`，未知票据返回 `ErrTicketNotFound`，票据要带上签发时刻与到期时刻。
5. 每客户端并发传送数受配额约束，超出的票据进入先进先出队列，未轮到队首的 `Begin` 返回 `ErrTicketQueued`，前一条 `Finish` 之后自动轮到下一条，排队只影响该客户端。
6. `Append` 同时累计记录数与字节数，任一超过策略或配置上限立即中止，中止原因记为 `record-budget` 或 `byte-budget`，已计入的数值保留，中止后再次 `Append` 一律拒绝。
7. `Finish` 返回结果并把该区序列水位推进到结束序列，活动流计数减一；中止的流也要能在历史里查到结果与原因。
8. `VerifyDelta` 结束序列小于起始序列返回 `ErrNonMonotonicSerial`，单调窗口返回允许增量，起始与结束相等视为空增量但不报错。
9. 增量请求的起始序列比当前水位更新时回退为全量传送，不返回空增量。
10. 传送中途密钥轮换允许同一流内出现两代密钥并记录切换点，不得整条中止。
11. `History` 按区返回最近结果，新结果在前，条数受配置上限约束，超出淘汰最旧一条。
12. 快照覆盖策略、序列水位与进行中的票据，恢复后可继续 `Append` 与 `Finish`；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态，恢复后票据仍按原到期时刻计算。

硬约束：`Authorize`、`Begin`、`Append`、`Finish` 共用同一临界区，同一票据只能被消费一次；快照必须原子读取；记录数、字节数、并发配额与历史条数都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发配额与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
