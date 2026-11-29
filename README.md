# batch52-go-safety-net2-04

## 题面

机房授时改造后，几台从时钟开始跟错主时钟：日志时间比标准时间快十几秒，证书校验随即失败，运维把设备重启又好了几天。抓包看到链路上有两条通告，其中一条来自未登记的测试时钟，优先级还更优；换主时钟的时刻也没有任何稳定期，状态在两条通告之间来回跳。请在模块 `gsb/batch52-go-safety-net2-04` 的 `ptp_master_guard.go` 中把 `PtpMasterGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-04` 导入。

关键签名：

NewPtpMasterGuard(cfg GuardConfig) *PtpMasterGuard
SetNow(now time.Time)
Pin(e AllowEntry) error
Unpin(clockID string) error
IngestAnnounce(a Announce) (Selection, error)
Select() (Selection, error)
CheckSync(s SyncMessage) (bool, error)
GuardOffset(tenant string, offset time.Duration) (OffsetVerdict, error)
EnterHold(tenant string) error
State(clockID string) (MasterState, bool)
Snapshot() ([]byte, error)
Restore(data []byte) error

行为要求：

1. `Pin` 时钟号空白返回 `ErrInvalidMaster`，优先级区间下界大于上界返回 `ErrInvalidPriorityRange`；重复登记按更新处理，不得留下两份，被拒登记不得改动原有条目。
2. 未登记主时钟的通告只记录不接管，返回 `ErrUnpinnedMaster`，当前选定主时钟保持不变；已登记但优先级超出允许区间同样不得接管，通告计数照常累加。
3. 最优主时钟按全局优先级、时钟等级、精度、第二优先级、时钟号依次比较，任一层分出胜负即停止。
4. 主时钟切换需要连续多个通告周期稳定后才生效，稳定期未满足时 `Select` 仍返回旧主时钟，候选的稳定计数单独累计。
5. 首个主时钟同样要走稳定期，未稳定前 `Select` 返回 `ErrNoSelection`，稳定计数可以在 `State` 里查到。
6. `CheckSync` 的主时钟与当前选定不一致返回 `ErrForeignSync`，且不推进最近序列。
7. 同一序列号的重复同步只处理一次并返回 false；序号倒退返回 `ErrSequenceRegression` 并清零该主时钟的稳定计数，迫使重新走稳定期。
8. `GuardOffset` 超过租户阈值拒绝直接步进，步进为零、原因记为 `offset-gate` 并保留偏移证据，返回 `ErrOffsetTooLarge`。
9. 阈值内的偏移按最大步进量夹紧，正负号保留，租户名为空白返回 `ErrInvalidTenant`。
10. 主时钟在通告中翻转协调世界时偏移标志视为配置变更，必须重新走稳定期，不得立即应用新偏移。
11. 从时钟处于保持状态时收到更优主时钟通告，必须先退出保持再切换，不得带着旧频偏直接跟随。
12. 快照覆盖主时钟状态、通告计数与最近偏移，恢复后选定主时钟、稳定计数与最近序列一致；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：`IngestAnnounce` 与 `CheckSync` 共用同一临界区，同一序列只能被处理一次；快照必须原子读取；稳定期周期数、偏移阈值与最大步进量都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发同步与快照恢复请自行构造场景核验，只做本地实现。

机房授时改造后，几台从时钟开始跟错主时钟：日志时间比标准时间快十几秒，证书校验随即失败，运维把设备重启又好了几天。抓包看到链路上有两条通告，其中一条来自未登记的测试时钟，优先级还更优；换主时钟的时刻也没有任何稳定期，状态在两条通告之间来回跳。请在模块 `gsb/batch52-go-safety-net2-04` 的 `ptp_master_guard.go` 中把 `PtpMasterGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-04` 导入。

关键签名：

```go
NewPtpMasterGuard(cfg GuardConfig) *PtpMasterGuard
SetNow(now time.Time)
Pin(e AllowEntry) error
Unpin(clockID string) error
IngestAnnounce(a Announce) (Selection, error)
Select() (Selection, error)
CheckSync(s SyncMessage) (bool, error)
GuardOffset(tenant string, offset time.Duration) (OffsetVerdict, error)
EnterHold(tenant string) error
State(clockID string) (MasterState, bool)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Pin` 时钟号空白返回 `ErrInvalidMaster`，优先级区间下界大于上界返回 `ErrInvalidPriorityRange`；重复登记按更新处理，不得留下两份，被拒登记不得改动原有条目。
2. 未登记主时钟的通告只记录不接管，返回 `ErrUnpinnedMaster`，当前选定主时钟保持不变；已登记但优先级超出允许区间同样不得接管，通告计数照常累加。
3. 最优主时钟按全局优先级、时钟等级、精度、第二优先级、时钟号依次比较，任一层分出胜负即停止。
4. 主时钟切换需要连续多个通告周期稳定后才生效，稳定期未满足时 `Select` 仍返回旧主时钟，候选的稳定计数单独累计。
5. 首个主时钟同样要走稳定期，未稳定前 `Select` 返回 `ErrNoSelection`，稳定计数可以在 `State` 里查到。
6. `CheckSync` 的主时钟与当前选定不一致返回 `ErrForeignSync`，且不推进最近序列。
7. 同一序列号的重复同步只处理一次并返回 false；序号倒退返回 `ErrSequenceRegression` 并清零该主时钟的稳定计数，迫使重新走稳定期。
8. `GuardOffset` 超过租户阈值拒绝直接步进，步进为零、原因记为 `offset-gate` 并保留偏移证据，返回 `ErrOffsetTooLarge`。
9. 阈值内的偏移按最大步进量夹紧，正负号保留，租户名为空白返回 `ErrInvalidTenant`。
10. 主时钟在通告中翻转协调世界时偏移标志视为配置变更，必须重新走稳定期，不得立即应用新偏移。
11. 从时钟处于保持状态时收到更优主时钟通告，必须先退出保持再切换，不得带着旧频偏直接跟随。
12. 快照覆盖主时钟状态、通告计数与最近偏移，恢复后选定主时钟、稳定计数与最近序列一致；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：`IngestAnnounce` 与 `CheckSync` 共用同一临界区，同一序列只能被处理一次；快照必须原子读取；稳定期周期数、偏移阈值与最大步进量都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发同步与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
