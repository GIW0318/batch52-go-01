# batch52-go-infra-sre-02 / runbook_execution_ledger

模块路径：`gsb/batch52-go-infra-sre-02`
包名：`task`
实现文件：`runbook_execution_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre-02` 导入实现）

## 题面

周五晚上执行一次数据库主备切换手册，工程师按步骤逐条点，第三步没跑完，第四步已亮绿灯，原因是依赖判断只看上一步“已提交”，不看是否真的成功；随后审批人驳回一次高危操作，页面却把后面的步骤推起来，等负责人发现时流量已切到只读库。复盘还发现，回退从第一步正着跑，几步互相踩踏，重复上报完成会把后继步骤再触发一遍，执行记录只在内存，重启就得重来。修复落在模块 gsb/batch52-go-infra-sre-02 的 runbook_execution_ledger.go，包名为 task，类型 RunbookExecutionLedger，测试经 gsb/batch52-go-infra-sre-02 导入。

关键方法签名保持如下：

NewRunbookExecutionLedger(maxRuns int) *RunbookExecutionLedger
Define(rb Runbook) error
Start(rbID string, params map[string]string) (Run, error)
StepState(runID, stepID string) (StepState, error)
RunState(runID string) (string, error)
Approve(runID, stepID, by string) error
Reject(runID, stepID, reason string) error
Complete(runID, stepID, result string) error
Fail(runID, stepID, reason string) error
Rollback(runID string) ([]StepState, error)
Cancel(runID string) error
Progress(runID string) []StepState
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 手册标识去空白后为空返回 ErrInvalidRunbook，步骤列表为空返回 ErrEmptyRunbook，步骤数超过六十四返回 ErrTooManySteps，步骤标识为空白返回 ErrInvalidStep；被拒定义不进入台账。
2. 同一本手册内步骤标识重复返回 ErrDuplicateStep；依赖指向未定义步骤返回 ErrUnknownStep；依赖成环或自依赖返回 ErrDependencyCycle。
3. Start 对未定义手册返回 ErrUnknownRunbook，执行数达到上限返回 ErrTooManyRuns；起跑时无依赖且免审批的步骤直接可执行，无依赖但需审批的进入待审批，其余保持等待。
4. 依赖全部成功的等待步骤才转为可执行；Complete 只能作用于可执行步骤，否则返回 ErrStepNotReady，成功后写回结果并推进后继；重复上报完成按幂等处理，不得重复触发后继步骤。
5. 待审批步骤在批准前 Complete 返回 ErrStepNotReady；Approve 只接受待审批状态，其他状态返回 ErrInvalidTransition，批准人为空白返回 ErrInvalidApprover，批准后记录批准人并转可执行。
6. 驳回必须给出理由，理由空白返回 ErrReasonRequired；驳回把该步骤记为失败并让本次执行进入失败终态，其他已经就绪的步骤不再启动。
7. Fail 只能作用于可执行步骤，理由空白返回 ErrReasonRequired；失败后进入失败终态并触发回退。
8. 回退只覆盖已成功且有回退动作的步骤，按完成逆序执行；未执行或没有回退动作的步骤直接跳过；某个回退动作失败记为回退失败并保留原因，但不阻断其余回退。
9. Cancel 只对进行中的执行生效，已结束的执行返回 ErrRunFinished；取消把未完成步骤记为跳过并回退。
10. Rollback 对进行中的执行执行回退、把执行置为已回退并返回各步状态，对已经失败或取消的执行返回当时记录的回退状态且不重复执行，对全部成功结束的执行返回 ErrInvalidTransition。
11. Progress 按声明顺序返回全部步骤状态；StepState 对未知执行返回 ErrUnknownRun、对未知步骤返回 ErrUnknownStep；RunState 返回执行的生命周期状态。
12. Stats 汇总手册数、执行数、进行中数、成功结束数、失败数、成功步数、失败步数、批准数与回退数；Snapshot 保存手册定义、进度、完成顺序与回退记录，Restore 整份替换，载荷损坏返回 ErrBadSnapshot 且不得破坏当前台账。

硬性约束：同一次执行的推进必须串行，并发上报同一步完成只能一次生效，后继步骤不得触发两次；快照必须原子读取，恢复要么全成要么全不成，重启后完成顺序、回退记录与批准人都还在，进行中的执行可接着推进；单本手册步骤数与执行数都是硬顶，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
