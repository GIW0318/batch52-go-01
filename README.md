# batch52-go-safety-other-03

园区门禁换成刷脸加刷卡双通道后，行政和安保各收到一摞工单：有人在一楼刷进之后又连着刷了两次，闸机照样抬杆；某层办活动时容量早就满了，刷卡还是能进；访客跟着员工进实验室时，员工被拦在外面，访客反而先进去了。安保还发现网络抖动重投的事件被当成两次通行，占用数越算越乱。范围是 `gsb/batch52-go-safety-other-03` 的 `anti_passback_arbiter.go`，核心类型 `AntiPassbackArbiter`，负责按刷卡事件维护人员位置与区域占用、反潜回判定、陪同授权和人工重置。

公开接口：

```go
NewAntiPassbackArbiter(cfg ArbiterConfig) *AntiPassbackArbiter
SetNow(now time.Time)
Load(tenant string, zones []Zone, rules []Rule) error
Swipe(ev BadgeEvent) (Verdict, error)
Where(cardID string) (Zone, error)
Occupancy(zone string) (Usage, error)
SetMode(zone, mode string) error
Grant(cardID, zone, escorter string, ttl time.Duration) (Permit, error)
Reset(cardID, reason string) error
Reconcile(counts map[string]int) ([]Delta, error)
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

故障与边界：

1. `Load` 的租户为空、区域列表为空、区域编号为空或容量为负都返回 `ErrInvalidZone` 一类的拒绝，其中租户为空用 `ErrInvalidTenant`，重复区域返回 `ErrDuplicateZone`；规则引用未知区域返回 `ErrUnknownZone`，模式非法返回 `ErrInvalidMode`；新容量低于该区域当前占用返回 `ErrCapacityBelowUsage`；任何被拒绝的装载都不得改动原配置。
2. `Swipe` 对事件号、卡号为空返回 `ErrInvalidEvent`，租户与装载时不一致返回 `ErrInvalidTenant`，区域未配置返回 `ErrUnknownZone`，方向不是 `in` 或 `out` 返回 `ErrInvalidDirection`，卡片状态不是 `active`、`blocked`、`lost` 返回 `ErrInvalidCardStatus`。
3. 卡片处于挂失或停用状态时一律拒绝，结论里的原因为 `card_blocked`，且不占用任何区域容量。
4. 硬模式下，人已经在该区域又刷卡进入，或者人不在该区域却刷卡离开，都要拒绝，原因分别是 `passback` 与 `no_entry`，并标记为违规。
5. 软模式下同样的违规事件放行，但结论必须带上违规标记，供审计追查。
6. 区域满员只拒绝进入，离开事件始终放行且立即释放名额；进入被拒时原因为 `zone_full`，即使该区域此刻已经满员，离开也不受影响。
7. 需要陪同的区域里，访客没有授权记录返回 `escort_required`，授权已过期返回 `escort_expired`，陪同人不在同一区域返回 `escort_unavailable`；陪同人本人凭被他人授权记录中的陪同身份可以单独进入。
8. 判定顺序固定为卡片状态、反潜回模式、区域容量、陪同规则；同一事件同时命中多条时只能给出排在前面的那条原因，放行时原因为空。
9. 重复到达的同一事件按事件号返回首次结论，不再占一次容量，重复事件也不得再次计入占用。
10. 软模式下的违规放行不额外占用任何配额，但保留违规记录，便于事后统计。
11. `Reset` 的原因为空返回 `ErrInvalidReason`，重置要清掉该卡位置并释放其占用的名额，同时保留重置前后的位置快照；重置后该卡视为未登记，重复重置返回 `ErrCardUnknown`；`Reconcile` 按区域编号升序返回内部计数与上报计数的差异，差值等于内部计数减上报计数，未知区域返回 `ErrUnknownZone`；`Sweep` 删除过期陪同授权并返回条数；`Snapshot` 覆盖区域配置、模式、位置、占用与授权，`Restore` 载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：`Load`、`Swipe`、`Reset` 与 `Sweep` 共用同一临界区，并发刷卡不会把同一名额重复计入；快照必须原子读取，恢复要么全成要么全不成；区域容量与陪同授权有效期都是硬上限，过期授权不得继续放行。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-safety-other-03`，包名 `task`，测试位于 `tests/test_anti_passback_arbiter_test.go`。
