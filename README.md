# AsyncJobRegistry

夜间批量转码上线后，作业面板开始对不上账：有的作业一直停在排队，实际早就跑完；运维点了取消，页面过一会儿又变回成功；同一条进度来回跳，前端进度条忽快忽慢；还有客户重复提交同一批任务，后台起了两份，结果目录互相覆盖。请在模块 `gsb/batch52-go-app-server2-03` 的 `async_job_registry.go` 中把 `AsyncJobRegistry` 的状态机、进度与结果保留链路补齐，包名 `task`，测试经 `gsb/batch52-go-app-server2-03` 导入。

关键签名：

```go
NewAsyncJobRegistry() *AsyncJobRegistry
SetNow(at int64)
Submit(req JobRequest) (Job, error)
Start(id string) error
Progress(id string, p Progress) error
Succeed(id string, result Result) error
Fail(id, reason string) error
Cancel(id string) error
Get(id string) (Job, error)
Wait(id string, at int64) (Job, error)
List(filter Filter) ([]Job, error)
Retain(id string, until int64) error
Reap(now int64) int
SetLimits(l Limits) error
ExportState() ([]byte, error)
ImportState(data []byte) error
```

需要修好的行为：

1. 提交时租户与作业类型去空白后都必须非空，否则返回 `ErrInvalidRequest`；作业编号非空，创建序号随提交递增。
2. 状态按排队、运行、成功、失败、取消推进，终态不可逆；任何非法跃迁返回 `ErrInvalidTransition`，未知编号返回 `ErrJobNotFound`。
3. 取消只对尚未进入终态的作业生效，已成功或已失败的作业保持原结果并返回 `ErrInvalidTransition`。
4. 进度由阶段名与百分比组成，百分比限定 0 到 100，阶段名去空白后非空，否则返回 `ErrInvalidProgress`；只有运行中的作业能更新进度。
5. 进度只允许单调不减，回退更新被忽略但异常计数加一，不得覆盖已经上报的最大进度。
6. 单个作业的阶段数设硬顶，出现新阶段超限返回 `ErrStageLimit`；重复上报已有阶段不增加阶段数。
7. 结果大小设硬顶，超出返回 `ErrResultTooLarge` 且作业保持运行中；失败原因去空白后为空返回 `ErrInvalidReason`。
8. 提交可带客户端令牌，同令牌重复提交返回首次作业而不新建；等待接口在截止时刻已过时返回当前快照而不是错误。
9. 结果按保留截止时间回收，元数据保留更久；回收后结果正文标记为已清除，作业仍可按编号查询，`Reap` 返回本轮回收数量。
10. 租户作业数、全局作业数、等待者数都是硬上限，超出分别返回 `ErrTenantQuota`、`ErrGlobalQuota`、`ErrTooManyWaiters`，已有作业不受影响；未配置时按全局 10000、单租户 1000、单作业阶段 32、结果 1 MiB、等待者 64 执行。
11. `List` 按提交顺序返回，可按租户与状态过滤，`Limit` 大于零时只取前 N 条。
12. 快照保存作业状态、进度、结果与保留截止，恢复后等待者在下一轮轮询看到一致结果；损坏载荷返回 `ErrBadSnapshot` 且旧状态仍可用。

硬约束：同一作业的进度更新与终态推进串行执行，并发读取只能看到完整旧状态或完整新状态；快照导出必须原子读取，导入要么全成要么全不成；作业数、阶段数、结果大小与等待者数都是硬边界，不能先写入再裁掉。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发更新与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-app-server2-03`，包名 `task`，实现文件 `async_job_registry.go`，用例位于 `tests/`。
