# 分区表布局校验与应用

一次磁盘扩容后，两台虚拟机直接起不来：一台的主备分区表不一致，工具按主表覆盖了本来有效的备份，引导项全部丢失；另一台的两个分区只是首尾相接，却被判成重叠，扩容脚本当场放弃并留下了半套布局；还有一台机器的老分区在重新规划时被对齐逻辑搬走，引导记录指向了空扇区。请在模块 `gsb/batch52-go-sys-virt2-05` 的 `partition_table_planner.go` 中补全 `PartitionTablePlanner`，包名 `task`，测试通过 `gsb/batch52-go-sys-virt2-05` 导入。

关键签名：

```go
NewPartitionTablePlanner() *PartitionTablePlanner
Load(image string, table Table) error
AddPartition(part Partition) error
RemovePartition(id string) error
Validate() (Report, error)
Plan(l Layout) (Layout, error)
Apply(planID string) (Result, error)
Align(n int64) (int64, error)
Fix(planID string, issue string) error
Partitions() []Partition
ExportState() ([]byte, error)
ImportState(data []byte) error
```

行为要求：

1. 加载要求镜像名非空且未加载过，重复加载返回 `ErrImageExists`；表类型只认 `gpt` 与 `mbr`，其它取值返回 `ErrInvalidTableType`。
2. 扇区大小只认 512 与 4096，否则返回 `ErrInvalidSectorSize`；扇区数、最后可用扇区与对齐粒度必须为正，否则返回 `ErrInvalidGeometry`。
3. 分区标识全局唯一，重复返回 `ErrDuplicatePartition`；分区数按表类型上限约束，`gpt` 为 128、`mbr` 为 4，超出返回 `ErrPartitionLimit`。
4. 分区必须落在可用区间内，起点不能为负、终点不能越过最后可用扇区，否则返回 `ErrOutOfRange`。
5. 分区结束扇区按包含语义计算，相邻分区首尾相接不算重叠；真正重叠返回 `ErrOverlap`。
6. 分区与保留区重叠返回 `ErrReservedRange`，保留区不可被分配。
7. 主备分区表不一致时以校验和有效的备份为准并标记修复项，不静默采用主表；两份校验和都无效返回 `ErrTableCorrupt`。
8. 对齐只应用于新分配的分区，已有分区不被强制搬迁；非法对齐值返回 `ErrInvalidAlignment`，对齐后越过分区终点返回 `ErrOutOfRange`。
9. 应用计划时先写备份再写主表，任一步失败按原内容回滚；重复应用同一计划号幂等，返回首次结果并标记为重放，结果里的来源固定为主表。
10. 删除分区后释放其区间，未登记的分区返回 `ErrPartitionNotFound`；删除同时作用于主表与备份；未加载镜像时的操作返回 `ErrImageNotFound`，未知计划号返回 `ErrPlanNotFound`。
11. 状态快照保存分区项、对齐粒度与修复标记，恢复后校验结论保持一致；载荷损坏返回 `ErrBadState`；磁盘容量与单分区大小受硬上限约束。

硬约束：应用计划必须原子完成，先备份后主表，中途失败不能留下半套内容；同一计划号重复应用只生效一次，返回结果保持首次的写入计数；加载、规划与读取共用同一临界区，读取只能看到完整快照；重启后凭导出的快照恢复出相同的分区项、对齐粒度与修复标记。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发规划与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-sys-virt2-05`
包名：`task`
实现文件：`partition_table_planner.go`
测试目录：`tests/`
