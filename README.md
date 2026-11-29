# batch52-go-safety-other-05

上周的钓鱼邮件演练里，值班员按剧本手动点了七八步：同一封邮件在两个窗口各触发了一次隔离，外部动作重复生效；需要审批的封禁步骤没等到审批就自己往下走了，事后谁也说不清是谁批的；失败回滚时，前一班已经手工恢复过的步骤又被补偿了一遍。安全负责人要求把剧本执行器做成可核对的状态机。范围是 `gsb/batch52-go-safety-other-05` 的 `soar_playbook_executor.go`，核心类型 `SoarPlaybookExecutor`，负责按依赖图推进步骤、审批闸门、幂等重试与逆序补偿。

公开接口：

```go
NewSoarPlaybookExecutor(cfg ExecutorConfig) *SoarPlaybookExecutor
SetNow(now time.Time)
Load(tenant string, pb Playbook) error
Start(tenant, incident, playbook string) (Run, error)
Step(runID, step string) (Outcome, error)
Approve(runID, step, approver string) (Outcome, error)
Reject(runID, step, reason string) (Outcome, error)
Status(runID string) (State, error)
Retry(runID, step string) (Outcome, error)
Compensate(runID string, reason string) (State, error)
Resume(runID string) (State, error)
Report(runID string) (Summary, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

故障与边界：

1. `Load` 的租户为空返回 `ErrInvalidTenant`；剧本名为空、步骤为空、失败次数为负、审批步骤没给正的闸门时限都返回 `ErrInvalidPlaybook`；步骤重名返回 `ErrDuplicateStep`；依赖不存在的步骤返回 `ErrUnknownDependency`；依赖成环含自依赖返回 `ErrDependencyCycle`；步骤数超过配置上限返回 `ErrPlaybookTooLarge`。
2. `Start` 的租户为空返回 `ErrInvalidTenant`，事件号为空返回 `ErrInvalidRun`，剧本未装载返回 `ErrUnknownPlaybook`；同一租户在跑实例数超过上限返回 `ErrRunQuota`。
3. 同一事件的重复启动返回原实例，不产生第二个在跑实例，重复提交方拿到的编号与阶段必须与首次一致。
4. 步骤按依赖图推进，前置步骤没有完成就调用返回 `ErrDependencyPending`；步骤不属于该剧本返回 `ErrUnknownStep`；运行编号不认识返回 `ErrRunNotFound`。
5. 每个步骤带幂等语义，同一步重复调用只生效一次，之后再调用返回已完成且不再产生外部动作；首次生效的返回要标记为已应用并带尝试次数。
6. 需要审批的步骤在闸门处停住，返回等待状态且不应用；此时运行阶段为等待审批，重复推进仍停在闸门。
7. `Approve` 只对等待中的步骤有效，审批人为空返回 `ErrInvalidApprover`，步骤不在等待态返回 `ErrNotAwaiting`；审批通过后才应用该步骤并记录审批人。
8. `Reject` 的原因为空返回 `ErrInvalidReason`，拒绝后该步骤为已拒绝、整个运行进入失败阶段，并记录拒绝原因。
9. 审批闸门超时按拒绝收口，已完成的步骤不自动回退，闸门之后的步骤也不得继续执行。
10. 失败后 `Compensate` 按已完成步骤的逆序补偿，只补偿可补偿且尚未补偿的步骤；补偿失败时停在可接手状态，已补偿与未补偿步骤分开记录，不重复补偿已完成的逆序步骤。
11. `Retry` 只对失败步骤有效，其它状态返回 `ErrNotRetryable`；`Resume` 只对可人工接手的状态有效，其它阶段返回 `ErrNotResumable`；`Compensate` 对非失败运行返回 `ErrNotFailed`；`Report` 按已完成、失败、已补偿、未补偿四类清单输出。
12. `Snapshot` 覆盖装载的剧本定义、运行、步骤状态、尝试次数与补偿记录，`Restore` 整份替换；载荷损坏返回 `ErrBadSnapshot`，且不得破坏当前可用状态。

硬约束：`Step`、`Approve`、`Retry` 与 `Compensate` 共用同一临界区，同一步并发推进只能生效一次；快照必须原子读取，恢复要么全成要么全不成；剧本步骤数与每租户在跑实例数都是硬上限。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-safety-other-05`，包名 `task`，测试位于 `tests/test_soar_playbook_executor_test.go`。
