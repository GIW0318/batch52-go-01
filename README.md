数据平台凌晨的账单汇总跑了六个小时，运维打开执行计划才发现查询把三年的分区全扫了一遍，按天分区的表一个都没跳过；同一天另一条按渠道列表分区的查询把本该保留的空值分区直接略过，空值渠道的汇总少了整月数据；负责裁剪的同事说统计任务昨天才补上，可新注册的分区仍然被当成没有数据跳过。请在模块 `gsb/batch52-go-data-analysis-03` 的 `partition_prune_evaluator.go` 中修正 `PartitionPruneEvaluator`，包名 `task`，测试经 `gsb/batch52-go-data-analysis-03` 导入。

关键签名：

```go
NewPartitionPruneEvaluator() *PartitionPruneEvaluator
Register(p Partition) error
Build(pred Predicate) (Plan, error)
Prune(plan Plan) (Result, error)
Explain(plan Plan) ([]Decision, error)
UpdateStats(partID string, s PartitionStats) error
Expire(before time.Time) int
SetMaxPartitions(n int) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(payload []byte) error
```

行为要求：

1. `Register` 校验分区声明：分区号为空或类型未知返回 `ErrInvalidPartition`，区间下界大于上界返回 `ErrInvalidRange`，列表没有任何取值返回 `ErrInvalidList`，重复分区号返回 `ErrDuplicatePartition`，被拒绝的声明不占用任何名额。
2. 分区条目总数受 `SetMaxPartitions` 硬顶约束，已满时再注册返回 `ErrPartitionLimit`；上限非正数返回 `ErrInvalidCapacity`。
3. `Build` 遇到零值谓词返回 `ErrEmptyPredicate`，未知算子返回 `ErrUnknownOp`；与、或节点没有子项，非节点不是恰好一个子项，比较算子却带子项，都返回 `ErrBadPredicate`。构建失败不得增加已构建计数。
4. 区间分区按闭区间求交：等值落在任一端点都算命中，完全在区间外才算裁剪；大于、大于等于、小于、小于等于按端点的开闭关系判断，边界值不能算错。
5. 列表分区按取值集合求交，只要集合里有一个值满足谓词就保留，全部不满足才裁剪。
6. 与运算只要有一个子项可裁剪就整段裁剪，或运算必须所有分支都可裁剪才裁剪，只有一支能判定裁剪时整体保留；非运算把可裁剪与可命中对调。
7. 空值分区只被空值判断命中，非空判断对它必然裁剪；空值分区不与任何显式比较或区间谓词相交。带可空标志的非空值分区还要能被空值判断命中。
8. 统计缺失、或统计版本早于分区数据版本时，该分区一律保留并在结果里标记为不确定，不能因为没有统计就按零值或空值把它裁掉。
9. `UpdateStats` 校验版本必须为正、行数与空值数不能为负，否则返回 `ErrInvalidStats`；分区不存在返回 `ErrPartitionNotFound`，被拒绝的统计不能覆盖旧值。
10. `Expire` 删除创建时间严格早于给定时刻的分区并返回删除条数，统计随分区一并清理；等于该时刻的分区保留。
11. `Prune` 的结果里每个分区恰好出现在扫描、裁剪、不确定三桶之一，各桶按分区号升序排列，`Total` 等于三桶数量之和；`Explain` 逐分区给出同样的结论与原因。
12. `Snapshot` 覆盖分区声明、统计与全部计数，`Restore` 整份替换；载荷损坏或结构不合法返回 `ErrBadSnapshot`，且不得破坏当前目录。

硬约束：注册与裁剪可以并发执行，裁剪只读取调用开始时刻的稳定分区视图，不能看到注册到一半的分区；分区总数是硬上限；快照必须原子读取、恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发注册与裁剪请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-data-analysis-03`，包名 `task`。
