# batch52-go-safety-net2-01

## 题面

接入交换机上线二层防护后，办公区反复报同一类故障：有人把一台家用路由器插到墙口，交换机的根桥当场被抢走，随后环路指示灯狂闪，监控里同一个端口一会儿显示转发一会儿显示阻塞。请在模块 `gsb/batch52-go-safety-net2-01` 的 `stp_topology_guard.go` 中把 `StpTopologyGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-01` 导入。

关键签名：

NewStpTopologyGuard(cfg GuardConfig) *StpTopologyGuard
SetNow(now time.Time)
ConfigurePort(cfg PortConfig) error
Ingest(b BPDU, at time.Time) (Verdict, error)
Evaluate(portID string, vlan int) (Verdict, error)
TopologyChange(portID string, vlan int, at time.Time) (ChangeRecord, error)
Status(portID string, vlan int) (PortStatus, error)
AllStatus() []PortStatus
SuppressionRemaining(portID string, vlan int, at time.Time) (int, error)
ChangeCount(portID string, vlan int) int
Snapshot() ([]byte, error)
Restore(data []byte) error

行为要求：

1. 配置端口时端口号空白返回 `ErrInvalidPort`，角色不是根、指定、替代三者之一返回 `ErrInvalidRole`，VLAN 不在配置允许集合内返回 `ErrInvalidVLAN`，允许优先级区间下界大于上界返回 `ErrInvalidPriorityRange`；被拒绝的配置不得留下半份记录。
2. `Ingest` 只接受协议版本 0、2、3，其他版本返回 `ErrUnsupportedVersion`；桥优先级必须是 4096 的整数倍且不超过 61440，否则返回 `ErrMalformedPriority`。
3. 路径开销超过配置上限返回 `ErrPathCostTooLarge`；端口与 VLAN 组合未登记返回 `ErrUnknownPort`。
4. 开启报文过滤的端口收到通告时只给出阻塞结论，不返回错误，也不改动已记录的根桥。
5. 未开启根保护时，收到更优根桥通告要接管根桥，根桥代际加一，角色为根或指定的端口进入转发状态。
6. 开启根保护的端口收到更优根桥通告必须进入不一致状态并返回 `ErrRootGuardViolation`，原根桥不得被替换。
7. 端口从根保护改成普通端口后，下一次收到通告不得继续沿用旧的不一致结论，要按普通端口重新收敛。
8. 同一端口收到带不同 VLAN 标签的通告时按 VLAN 各自判定，不能以最后一个 VLAN 的结果覆盖全部 VLAN。
9. 抑制窗口内的拓扑变更只累加计数，不翻转状态也不推进代际；窗口结束后的变更推进代际并把端口恢复为转发。
10. 同一端口同一 VLAN 任何时刻只能有一个状态，不得同时处于转发与阻塞；`Status` 返回根桥、角色、状态和剩余抑制毫秒，`SuppressionRemaining` 在从未发生变更时为零。
11. `AllStatus` 按端口号与 VLAN 升序稳定输出，不得依赖映射遍历顺序。
12. `Snapshot` 要覆盖每个 VLAN 的根桥代际、变更计数与最近变更时刻，`Restore` 载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前状态，恢复后抑制窗口按原时刻继续计算。

硬约束：`Ingest` 与 `TopologyChange` 共用同一临界区，同一端口同一 VLAN 的状态转换要么完整生效要么完全不变；快照必须原子读取；抑制窗口、路径开销与允许优先级区间都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发通告与快照恢复请自行构造场景核验，只做本地实现。

接入交换机上线二层防护后，办公区反复报同一类故障：有人把一台家用路由器插到墙口，交换机的根桥当场被抢走，随后环路指示灯狂闪，监控里同一个端口一会儿显示转发一会儿显示阻塞。请在模块 `gsb/batch52-go-safety-net2-01` 的 `stp_topology_guard.go` 中把 `StpTopologyGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-01` 导入。

关键签名：

```go
NewStpTopologyGuard(cfg GuardConfig) *StpTopologyGuard
SetNow(now time.Time)
ConfigurePort(cfg PortConfig) error
Ingest(b BPDU, at time.Time) (Verdict, error)
Evaluate(portID string, vlan int) (Verdict, error)
TopologyChange(portID string, vlan int, at time.Time) (ChangeRecord, error)
Status(portID string, vlan int) (PortStatus, error)
AllStatus() []PortStatus
SuppressionRemaining(portID string, vlan int, at time.Time) (int, error)
ChangeCount(portID string, vlan int) int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 配置端口时端口号空白返回 `ErrInvalidPort`，角色不是根、指定、替代三者之一返回 `ErrInvalidRole`，VLAN 不在配置允许集合内返回 `ErrInvalidVLAN`，允许优先级区间下界大于上界返回 `ErrInvalidPriorityRange`；被拒绝的配置不得留下半份记录。
2. `Ingest` 只接受协议版本 0、2、3，其他版本返回 `ErrUnsupportedVersion`；桥优先级必须是 4096 的整数倍且不超过 61440，否则返回 `ErrMalformedPriority`。
3. 路径开销超过配置上限返回 `ErrPathCostTooLarge`；端口与 VLAN 组合未登记返回 `ErrUnknownPort`。
4. 开启报文过滤的端口收到通告时只给出阻塞结论，不返回错误，也不改动已记录的根桥。
5. 未开启根保护时，收到更优根桥通告要接管根桥，根桥代际加一，角色为根或指定的端口进入转发状态。
6. 开启根保护的端口收到更优根桥通告必须进入不一致状态并返回 `ErrRootGuardViolation`，原根桥不得被替换。
7. 端口从根保护改成普通端口后，下一次收到通告不得继续沿用旧的不一致结论，要按普通端口重新收敛。
8. 同一端口收到带不同 VLAN 标签的通告时按 VLAN 各自判定，不能以最后一个 VLAN 的结果覆盖全部 VLAN。
9. 抑制窗口内的拓扑变更只累加计数，不翻转状态也不推进代际；窗口结束后的变更推进代际并把端口恢复为转发。
10. 同一端口同一 VLAN 任何时刻只能有一个状态，不得同时处于转发与阻塞；`Status` 返回根桥、角色、状态和剩余抑制毫秒，`SuppressionRemaining` 在从未发生变更时为零。
11. `AllStatus` 按端口号与 VLAN 升序稳定输出，不得依赖映射遍历顺序。
12. `Snapshot` 要覆盖每个 VLAN 的根桥代际、变更计数与最近变更时刻，`Restore` 载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前状态，恢复后抑制窗口按原时刻继续计算。

硬约束：`Ingest` 与 `TopologyChange` 共用同一临界区，同一端口同一 VLAN 的状态转换要么完整生效要么完全不变；快照必须原子读取；抑制窗口、路径开销与允许优先级区间都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发通告与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
