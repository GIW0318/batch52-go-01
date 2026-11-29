# batch52-go-infra-sre-05 / chaos_experiment_guard

模块路径：`gsb/batch52-go-infra-sre-05`
包名：`task`
实现文件：`chaos_experiment_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre-05` 导入实现）

## 题面

季度故障演练周第一天，值班群里炸了锅：原定只在两台预发机器上做的网络延迟注入，实际打到了整个可用区的四十多台实例，订单链路直接超时；排查发现装载阶段只登记了目标列表，没有任何数量上限校验。第二场演练更尴尬，探针还没上报过稳定结果，页面上的起跑按钮就能点，流量一注入立刻把业务打挂；第三场是运行中探针连续失败，系统中止了演练，可操作员手慢又点了一次中止，页面显示的理由变成了后一次输入的“手滑”，后续到达的探针结果还把已经结束的统计继续往上加。修复落在模块 gsb/batch52-go-infra-sre-05 的 chaos_experiment_guard.go，包名为 task，类型 ChaosExperimentGuard，测试经 gsb/batch52-go-infra-sre-05 导入。

关键方法签名保持如下：

NewChaosExperimentGuard(maxExperiments int) *ChaosExperimentGuard
SetNow(now time.Time)
Register(exp Experiment) error
Arm(id string, at time.Time) (Run, error)
Start(runID string) error
Observe(runID string, probe ProbeResult) error
Abort(runID, reason string) error
Finish(runID string) (Outcome, error)
Run(runID string) (Run, error)
BlastRadius(id string) (Radius, error)
SetWindow(w Window) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 实验标识去空白后为空返回 ErrInvalidExperiment，重复登记返回 ErrDuplicateExperiment，登记数超过上限返回 ErrExperimentLimit。
2. 登记时探针列表为空返回 ErrNoProbes，探针数超过三十二返回 ErrTooManyProbes，探针名称重复返回 ErrDuplicateProbe；目标列表为空返回 ErrInvalidTargets。
3. 影响百分比必须在一到一百之间，绝对上限必须大于零，否则返回 ErrInvalidRadius。
4. 爆炸半径按受影响目标数与绝对数量取更小值，超限目标在装载阶段直接拒绝并返回 ErrBlastRadius，不得先把运行记录建出来。
5. Arm 对未登记实验返回 ErrUnknownExperiment，装载时刻为空返回 ErrInvalidTime；同一实验同时只允许一个未结束的运行实例，重复装载返回 ErrRunActive；Start 只接受已装载状态，其他状态返回 ErrInvalidRunState。
6. 起跑前所有稳态探针必须各自连续通过达到阈值次数，未达到时 Start 返回 ErrSteadyNotReached 并停在已装载状态，不自动重试。
7. 变更冻结窗口内不允许起跑，Start 返回 ErrFrozen 且运行保持已装载，当前时刻由 SetNow 设定；冻结窗口由 SetWindow 设置，起止时刻缺失或起点不早于终点返回 ErrInvalidWindow。
8. 运行中探针连续失败达到阈值即自动中止并把原因记为探针失败；中止后到达的探针结果被丢弃，重复中止保持首次原因不变。
9. Abort 对未知运行返回 ErrUnknownRun，理由空白返回 ErrReasonRequired；中止把运行置为已中止并计入统计。
10. Finish 只对运行中的实例生效，返回运行阶段的观测数、失败数与最终结论（起跑前的稳态观测不计入），失败数为零判成功、大于零判失败；对已结束实例重复调用返回同一结论，对已装载实例返回 ErrInvalidRunState。
11. Observe 对未知运行返回 ErrUnknownRun，探针名为空或未声明的返回 ErrUnknownProbe，观测时刻为空返回 ErrInvalidTime；Stats 汇总实验数、运行数、各状态计数与探针结果数（含起跑前的稳态观测）；Snapshot 保存实验、运行、探针连续计数、冻结窗口与统计，Restore 整份替换，载荷损坏返回 ErrBadSnapshot 且不得破坏当前状态。

硬性约束：同一实验的并发装载只能有一个成功，起跑、观测、中止与结束共用同一临界区，探针结果数不得丢失或重复；快照必须原子读取，恢复要么全成要么全不成，重启后运行状态、探针连续计数与冻结窗口都要还在；实验数、探针数与目标数都是硬边界，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发装载与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
