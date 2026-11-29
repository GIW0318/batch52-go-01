# batch52-go-data-analysis2-05

Module path: `gsb/batch52-go-data-analysis2-05`. Package: `task`.

## Problem Statement

凌晨的小文件合并任务跑完后，查询侧连续报了几分钟“清单不存在”，重跑又正常；值班同学还发现同一份计划被调度器重试了两次，结果分区里多出一批重复文件，旧代际在还有读者的时候就被清掉了。请在模块 `gsb/batch52-go-data-analysis2-05` 的 `partition_compaction_planner.go` 中补齐 `PartitionCompactionPlanner`，包名 `task`，测试经 `gsb/batch52-go-data-analysis2-05` 导入。

关键签名：

```go
NewPartitionCompactionPlanner() *PartitionCompactionPlanner
RegisterPartition(p Partition) error
AddFile(f FileMeta) error
RemoveFile(f FileID) error
Plan(partition string, budget Budget) (Plan, error)
Apply(planID string) (Result, error)
Cancel(planID string) error
Readers(partition string) (int, error)
OpenReader(partition string) error
CloseReader(partition string) error
SetTargetSize(n int64) error
Generation(partition string) (int, error)
Snapshot() ([]byte, error)
Restore([]byte) error
```

行为要求：

1. 分区名必须先去除首尾空白再判重，空白名返回 `ErrInvalidPartition`，重复登记返回 `ErrPartitionExists`，分区数超过上限返回 `ErrPartitionLimit`。
2. 文件必须挂在已登记分区上，未知分区返回 `ErrUnknownPartition`；文件号不能为空，大小必须为正，分别返回 `ErrInvalidFile` 与 `ErrInvalidFileSize`；文件号全局唯一，重复返回 `ErrDuplicateFile`，单分区文件数超过上限返回 `ErrFileLimit`。
3. `RemoveFile` 按文件号在全部分区里查找，找不到返回 `ErrUnknownFile`；增删文件都要推进文件集合版本，供计划失效判断使用。
4. `Plan` 按文件号升序装箱，小于目标大小的相邻文件优先合并，累计到不超过目标大小就封箱；剩余的小文件单独成箱。
5. 超过单文件上限的大文件不参与合并也不拆分，只作为一个独立的装箱项，标记为大文件；它同样占用预算，预算不够时进未覆盖列表。
6. 预算同时限制字节数与文件数，任意一项不足即停止装箱；预算不足时只产出部分计划，并把未纳入的文件按文件号升序放进 `Uncovered`，不能悄悄丢掉。
7. 计划生成时记录当前文件集合版本；应用前若文件集合已经变化，整份计划失效并返回 `ErrPlanStale`，不得把新文件并入旧计划。
8. `Apply` 按计划把每个箱子的原文件替换成一个新文件，分区代际加一，文件集合版本推进；同一计划号重复应用幂等返回首次结果，不能再次改写文件或抬高代际。
9. `Cancel` 把待执行计划置为取消，重复取消幂等；已应用的计划不能再取消并返回 `ErrPlanApplied`；已取消的计划再应用返回 `ErrPlanCancelled`。
10. 读者在打开时钉扎当前代际，`Readers` 给出钉扎数量，超过上限返回 `ErrReaderLimit`，没有读者时关闭返回 `ErrNoReaders`；旧代际在钉扎它的读者归零前不删除，新读者只看到新代际。
11. `SetTargetSize` 的非正值或超上限值返回 `ErrInvalidTargetSize`；快照保存代际指针、文件集合、文件集合版本与在途计划，恢复后未完成计划保持可取消、可应用状态，载荷损坏返回 `ErrBadSnapshot`。

硬约束：计划应用与代际切换在同一临界区内完成，读者要么看到旧代际的完整文件集合、要么看到新代际的完整文件集合；文件数、分区数、计划条目数与并发读者数都是硬上限；重复应用同一计划号必须幂等，不能靠调用方去重。

验收：在包目录执行 `go test ./...`，15 条用例必须全过；不得修改用例、跳过或按固定输入写死结果；读者排空与恢复后在途计划请自行构造场景核验，只做本地实现。

## Run

```bash
go test ./...
```
