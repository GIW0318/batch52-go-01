跨服务下单改成三步之后，库存在第一步已经扣掉，第三步失败时补偿只回滚了一半，用户重试又新建了一个实例，把同一批库存再扣一次；更麻烦的是补偿开始之后，先前步骤的迟到成功回调把实例又拉回执行中，账目彻底对不上。请在模块 `gsb/batch52-go-app-server-05` 的 `saga_compensation_planner.go` 中修复 `SagaCompensationPlanner`，包名 `task`，测试通过 `gsb/batch52-go-app-server-05` 导入。

关键签名：

```go
NewSagaCompensationPlanner() *SagaCompensationPlanner
SetMaxSteps(n int) error
Define(saga Saga) error
Begin(sagaID, bizKey string) (Instance, error)
Complete(instID, stepID, result string) error
Fail(instID, stepID, reason string) error
Compensate(instID string) ([]Action, error)
Confirm(instID, stepID string) error
FailCompensation(instID, stepID, reason string) error
Actions(instID string) ([]Action, error)
Status(instID string) (State, error)
Recover(bizKey string) (Instance, bool)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Define` 要求事务标识非空白、步骤非空、步骤标识唯一且动作非空白，否则返回 `ErrInvalidSaga` 或 `ErrInvalidStep`；同一标识重复定义返回 `ErrSagaExists`。
2. `SetMaxSteps` 拒绝小于 1 的取值并返回 `ErrInvalidConfig`；定义步骤数或发起实例时超过上限都返回 `ErrTooManySteps`。
3. `Begin` 要求事务已定义、业务键非空白，否则返回 `ErrUnknownSaga` 或 `ErrInvalidBizKey`；新实例从执行中开始，步骤按定义顺序排列且首步就绪。
4. 同一业务键重复发起返回既有实例，不复位进度、不新建实例，也不重复占用步骤额度。
5. 步骤只能按定义顺序推进；提前完成后续步骤返回 `ErrStepOutOfOrder`，重复完成已经成功的步骤返回 `ErrStepAlreadyDone`，未知实例返回 `ErrInstanceNotFound`。
6. 全部步骤完成后实例进入已完成态；失败只允许发生在当前步骤，标记该步失败并进入补偿态，空白原因返回 `ErrInvalidReason`。
7. `Compensate` 只对已经成功、且定义了补偿动作的步骤按完成逆序生成动作；没有补偿动作的步骤直接跳过，不占位、不阻塞其后的补偿。
8. 补偿开始后实例收到原步骤的成功回调必须丢弃并计数，返回 `ErrCallbackDiscarded`，不得把实例改回执行中，也不得推进后续步骤。
9. `Confirm` 把一个补偿动作标记完成，全部动作完成后实例进入已补偿态；动作不存在返回 `ErrNoAction`，重复确认返回 `ErrActionAlreadyDone`。
10. 补偿动作自身失败时用 `FailCompensation` 标记待重试并记录原因，其他动作仍可继续确认；待重试动作再次确认成功后实例才可结束。
11. `Status` 返回当前实例状态，未知实例返回 `ErrInstanceNotFound`；`Recover` 按业务键取回实例，找不到时返回 `false`，返回的实例不得与内部状态共享切片。
12. `Stats` 汇总事务数、实例数、完成数、失败数、补偿动作数、重试数与丢弃回调数；`Snapshot` 覆盖事务定义、实例步骤、补偿动作、业务键索引与计数，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且保留原状态。

硬约束：状态迁移、步骤推进、回调丢弃计数与补偿动作规划共用同一临界区，任何一次查询只能看到完整实例；业务键幂等必须覆盖并发发起；每实例步骤数、补偿动作数与待重试记录都有硬顶；快照必须一次性读取，恢复要么全成要么全不成；服务重启后凭快照继续推进未完成实例，已完成的步骤不得重放。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发发起、逆序补偿与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-app-server-05`；包名：`task`；实现文件：`saga_compensation_planner.go`；测试文件：`tests/test_saga_compensation_planner_test.go`。
