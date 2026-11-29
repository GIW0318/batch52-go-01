# 虚拟 CPU 绑定规划

私有云上线 vCPU 绑定后，业务方的投诉集中在三个方向：数据库节点在跨 NUMA 访问时延迟抖动，排查发现绑定没有优先落在本地节点；独占规格的机器上，兄弟线程被另一台虚拟机抢走，同一物理核跑了两份负载；还有一批虚拟机迁移到新宿主机后绑定被重新计算，性能比迁移前更差。值班同学手工绑核能顶住一时，第二天扩容又回到原样，说明规划器没有把局部性与独占语义真正落地。请在模块 `gsb/batch52-go-sys-virt2-02` 的 `vcpu_pinning_planner.go` 中补全 `VcpuPinningPlanner`，包名 `task`，测试通过 `gsb/batch52-go-sys-virt2-02` 导入。

关键签名：

```go
NewVcpuPinningPlanner() *VcpuPinningPlanner
SetPolicy(policy Policy) error
AddHost(h Host) error
AddVM(v VM) error
Plan(vm string) (Placement, error)
Apply(placementID string) error
Release(vm string) error
Migrate(vm, targetHost string) (Placement, error)
Explain(vm string) (Report, error)
Validate(placement Placement) error
ExportState() ([]byte, error)
ImportState(data []byte) error
```

行为要求：

1. 主机必须先登记，重复登记返回 `ErrHostExists`；CPU 号重复或拓扑为空返回 `ErrInvalidTopology`；主机数与单主机核数受上限约束。
2. 虚拟机登记要求宿主已存在，未登记宿主返回 `ErrHostNotFound`；虚拟 CPU 数非正返回 `ErrInvalidVM`，超过单机上限返回 `ErrVCPULimit`。
3. 策略只认 `exclusive` 与 `shared`，未知模式或超分比小于 1 返回 `ErrInvalidPolicy`。
4. 独占策略为每个虚拟 CPU 预留完整物理核，兄弟线程成对预留；共享策略允许按超分比复用线程，不绑定兄弟线程。
5. 绑定优先落在虚拟 CPU 所属 NUMA 节点的本地物理核；本地核不足时才跨节点回退，并在计划里标记降级，不允许静默跨节点。
6. 共享策略下可分配线程数等于物理线程数乘超分比，超出返回 `ErrOvercommitExceeded`，不静默裁剪。
7. 独占策略下物理核全部被预留后，新计划返回 `ErrNoCapacity`，不覆盖已有预留。
8. 同一虚拟机的计划与应用串行；重复应用同一计划返回 `ErrPlacementApplied`；`Validate` 校验绑定的 CPU 存在且独占模式下不重复，非法计划返回 `ErrInvalidPlacement`。
9. 迁移要求目标主机空闲核数满足原绑定，并保持原来的 NUMA 局部性；不满足时整次拒绝返回 `ErrMigrationRejected`，不在目标主机重算拓扑。
10. `Release` 释放该虚拟机的预留，之后容量可被其他虚拟机使用；未登记的虚拟机返回 `ErrVMNotFound`。
11. 状态快照保存策略、绑定表、预留核与降级标记；恢复后已应用的绑定保持已应用，容量占用不回退；载荷损坏返回 `ErrBadState`。

硬约束：同一虚拟机的计划与应用必须串行，主机与虚拟机视图按快照读取，读取期间不得看到半份绑定表；重启后凭快照恢复，已应用的绑定不得回退成未应用，预留核也不得凭空消失；主机数、单主机核数、单虚拟机虚拟 CPU 数与超分比都是硬上限，超出只能拒绝。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发计划与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-sys-virt2-02`
包名：`task`
实现文件：`vcpu_pinning_planner.go`
测试目录：`tests/`
