增长团队上周做活动复盘时发现漏斗看板的支付人数比订单系统少了三成，报表负责人查了两天也没对上。现象集中在几处：用户在落地页反复刷新，同一步被记成多次推进；浏览、加购、支付三个埋点分散在不同服务，支付事件先到、加购后到，后到的加购把整条链路卡在第一步；容器迁移后常驻用户表被清空，已完成的用户重新出现又从第一步开始计数，看板人数直接腰斩。请在模块 `gsb/batch52-go-data-analysis-02` 的 `funnel_step_tracker.go` 中修正 `FunnelStepTracker`，包名 `task`，测试经 `gsb/batch52-go-data-analysis-02` 导入。

关键签名：

```go
NewFunnelStepTracker() *FunnelStepTracker
Define(steps []Step) error
Ingest(userID string, ev Event) (Progress, error)
Progress(userID string) (Progress, bool)
Complete(userID string) bool
Reset(userID string) error
CohortCounts() []int64
SetMaxUsers(n int) error
SetWindow(d time.Duration) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(payload []byte) error
```

行为要求：

1. `Define` 至少两步、至多 `MaxFunnelSteps` 步；步号空白返回 `ErrBlankStep`，重复返回 `ErrDuplicateStep`，步数不足返回 `ErrNoSteps`，超过上限返回 `ErrTooManySteps`，被拒绝时已定义的漏斗不受影响。
2. 只要已经接收过事件，`Define` 就返回 `ErrFunnelLocked`；锁定后步数与顺序都不能再变。
3. `Ingest` 在未定义时返回 `ErrNotDefined`，用户号空白返回 `ErrInvalidUser`，步号越界返回 `ErrInvalidStep`，事件时间为零返回 `ErrInvalidEventTime`；这些拒绝都不计入接收数，也不建立用户状态。
4. 新用户的第一个事件必须是第一步，否则返回 `ErrStepSkipped` 且不留下任何状态；第一步事件建立进度，窗口起点与最近活跃时间都等于该事件时间。
5. 只有比当前步号大一的步号能推进，一次只前进一格；推进时该步的到达人数加一。
6. 重复上报当前步号不推进步骤但算成功，重复计数加一；这类重复事件仍会刷新该用户的最近活跃时间，影响后续淘汰顺序。
7. 步号回退或跳跃返回 `ErrStepSkipped` 并计入跳过数，进度保持不变；跳跃事件不缓存，之后补报中间步骤时仍按当前步号判断能否推进。
8. 窗口从第一步事件时刻起算，事件时间减起点超过窗口时先把该用户清回未开始，再按第一步规则重新判断这次事件；恰好等于窗口边界不算超窗。窗口到期计数加一。
9. `Complete` 只在用户到达最后一步时为真，未跟踪的用户返回假；`CohortCounts` 长度等于步数加一，下标从一对应第一步，按到达人数累计且只增不减。
10. 活跃用户数受 `SetMaxUsers` 硬顶约束，超限时淘汰最近活跃时间最早的在线用户；容量下调立即收缩；非正数返回 `ErrInvalidCapacity`。被淘汰的用户再次出现时从第一步重新累计，旧进度与完成状态都不恢复，也不回填已完成人数。
11. `SetWindow` 只接受正数，否则返回 `ErrInvalidWindow`；`Reset` 删除单个用户的进度并让重置计数加一，用户不存在返回 `ErrUserNotFound`。
12. `Snapshot` 覆盖步骤、窗口、容量、每个用户的进度与全部计数，`Restore` 整份替换；载荷损坏或结构不合法返回 `ErrBadSnapshot`，且不得破坏当前可用状态。

硬约束：同一用户的事件处理串行，并发读取统计不阻塞摄取，也不能读到半个用户；活跃用户数是硬上限，不能靠无限追加绕过；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发摄取与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-data-analysis-02`，包名 `task`。
