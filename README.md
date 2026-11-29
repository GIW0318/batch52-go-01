# BatchRequestExecutor

批量运维工单上线后，一次提交上百个子操作成了常态，问题也随之堆起来：中间某个子操作失败，整批却没有回滚，前面的变更留在线上；另一些批次里某个子操作挂了，依赖它的后续步骤照样执行，还把错误记到不相干的项上；客服点重试，已经成功的子操作又跑了一遍，重复改了配置。请在模块 `gsb/batch52-go-app-server2-04` 的 `batch_request_executor.go` 中把 `BatchRequestExecutor` 的校验、排序、执行与汇总链路补齐，包名 `task`，测试经 `gsb/batch52-go-app-server2-04` 导入。

关键签名：

```go
NewBatchRequestExecutor() *BatchRequestExecutor
RegisterHandler(op string, fn Handler) error
RegisterRollback(op string, fn Rollback) error
Submit(batch Batch) (BatchID, error)
Add(batch string, item Item) error
Validate(batch string) (Report, error)
Execute(batch string) (Result, error)
Item(batch string, idx int) (ItemResult, error)
Cancel(batch string) error
Retry(batch string, idxs []int) (Result, error)
SetMode(m Mode) error
SetLimits(l Limits) error
Explain(batch string) (Plan, error)
ExportState() ([]byte, error)
ImportState(data []byte) error
```

需要修好的行为：

1. 提交时至少要有一条子操作，子操作编号去空白后非空且批内唯一，依赖下标必须落在已有范围内，违反分别返回 `ErrInvalidBatch`、`ErrInvalidItem`。
2. 子操作可声明前置依赖形成有向无环图，出现环时整批在预检阶段拒绝并返回 `ErrCycleDetected`，不得执行任何一条。
3. 执行严格按拓扑序推进，同层按下标升序保持稳定；`Validate` 给出的顺序、`Explain` 给出的计划与真实执行顺序三者一致，结果按子操作下标顺序返回。
4. 全有或全无模式在任一子操作失败后按逆序回滚已成功项，回滚失败单独标记且不阻断其余回滚。
5. 部分成功模式保留每项状态并返回 `ErrBatchFailed`，没有依赖关系的其他子操作照常执行；批次未声明模式时使用执行器默认模式，初始为全有或全无。
6. 依赖项失败时，后继子操作标记为跳过而不是失败，被跳过的项不得调用处理函数。
7. 批次提交可带幂等令牌，重复提交返回首次批次而不新建；同一子操作重复执行按幂等键返回首次结果。
8. 重试只执行失败项，成功项保持首次结果与首次输出，不因重试被重新调用。
9. 批次开始执行后不能再追加子操作，返回 `ErrBatchStarted`；已取消的批次不能执行，返回 `ErrBatchCanceled`；未知批次返回 `ErrBatchNotFound`，缺少对应处理函数返回 `ErrHandlerMissing` 且不执行任何子操作。
10. 批次数、单批子操作数、依赖深度与单项负载大小是硬上限，超限返回 `ErrLimitExceeded`；依赖深度按最长依赖链上的子操作条数计。
11. 状态快照保存批次、子操作状态与回滚进度，恢复后未完成批次从中断项继续；损坏载荷返回 `ErrBadSnapshot` 且旧状态可用。
12. 取消只对尚未开始的批次生效，并把全部子操作标记为取消；并发提交不同令牌必须得到互不相同的批次号，执行与查询不得看到半更新状态。

硬约束：同一批次的执行与状态写入串行，不同批次互不阻塞；批次令牌与子操作幂等键必须持久化到快照，重启后重复提交仍只得到首次结果；批次数、子操作数、依赖深度与负载大小都是硬边界，不能先写入再裁掉。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交、回滚与重启续跑请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-app-server2-04`，包名 `task`，实现文件 `batch_request_executor.go`，用例位于 `tests/`。
