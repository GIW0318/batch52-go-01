# batch52-go-data-analysis2-03

Module path: `gsb/batch52-go-data-analysis2-03`. Package: `task`.

## Problem Statement

数据地图改版后，影响面报告把下游一张早已下线的报表也列了进来，还把两条不同变换的血缘合并成一条，审计同事追问某个指标到底来自哪张表时找不到证据；另一头，重命名过的字段在旧版本血缘里查不到旧列名，回溯链路直接断掉。请在模块 `gsb/batch52-go-data-analysis2-03` 的 `column_lineage_graph.go` 中补齐 `ColumnLineageGraph`，包名 `task`，测试经 `gsb/batch52-go-data-analysis2-03` 导入。

关键签名：

```go
NewColumnLineageGraph() *ColumnLineageGraph
RegisterDataset(ds Dataset) error
AddEdge(e Edge) error
RemoveEdge(e Edge) error
Upstream(dataset, column string, depth int) ([]Node, error)
Downstream(dataset, column string, depth int) ([]Node, error)
Impact(dataset, column string) (Report, error)
Resolve(node Node, at Version) (Node, error)
Rename(dataset, from, to string, v Version) error
SetLimits(l Limits) error
Snapshot() ([]byte, error)
Restore([]byte) error
```

行为要求：

1. 数据集登记要求名称与至少一个列名非空，列名不能重复；重复登记同名数据集返回 `ErrDatasetExists`，空数据集返回 `ErrEmptyDataset`，重复列返回 `ErrDuplicateColumn`。
2. 边的两个端点必须是已登记数据集里的已声明列，未知数据集返回 `ErrUnknownDataset`，未知列返回 `ErrUnknownColumn`；变换类型只认直接、派生与聚合三类，其他取值返回 `ErrInvalidEdgeKind`。
3. 同一对列可以同时存在多条不同变换类型的边，查询结果要分别保留，不能合并成一条带权重的边；同端点、同类型、同版本的重复登记幂等成功，不重复计入。
4. 每个版本内的图必须无环，新增边若从终点能走回起点则整条拒绝并返回 `ErrCycle`，原图保持不变；自环同样按成环处理。
5. `RemoveEdge` 只删除四个字段完全一致的边，找不到返回 `ErrEdgeNotFound`；删除后上下游遍历立即看不到这条边。
6. `Upstream` 与 `Downstream` 按深度逐层展开，深度必须为正数，非正返回 `ErrInvalidDepth`，超过配置上限返回 `ErrDepthExceeded`；返回结果按距离、数据集名、列名、变换类型稳定排序。
7. 影响报告按数据集分组，多条路径只保留最近距离；同一数据集里距离更远的列不得覆盖更近的距离，组内列名升序，组间按距离与数据集名升序。
8. 报告的条目数受 `MaxReportEntries` 硬顶约束，超出时截断并置 `Truncated`，`Available` 要给出截断前的数据集数量。
9. 重命名建立从旧列名到新列名的别名区间，旧版本查询仍要能解析出旧列名，新版本解析到新列名；别名只在声明的版本区间内生效，跨出区间不自动桥接。同一旧列名重复声明返回 `ErrAliasConflict`，未知列返回 `ErrUnknownColumn`，版本非正返回 `ErrInvalidVersion`。
10. 软删除的数据集仍保留列名解析与血缘遍历能力，但默认不计入影响报告；影响面统计不能因为软删除标记而丢失其他数据集的结果。
11. `SetLimits` 的各字段必须为正，否则返回 `ErrInvalidLimits`；上限低于当前已登记的数据集数或边数时返回 `ErrLimitTooSmall`，不得先截断再接受。

硬约束：读写以不可变快照隔离，遍历期间新增或删除边不得让调用方看到半张图；数据集数、边数、遍历深度与报告条目数都是硬上限；快照保存边集、别名区间与软删除标记，恢复后按版本解析与影响面结果保持一致，载荷损坏返回 `ErrBadSnapshot`。

验收：在包目录执行 `go test ./...`，15 条用例必须全过；不得修改用例、跳过或按固定输入写死结果；并发遍历与恢复后解析请自行构造场景核验，只做本地实现。

## Run

```bash
go test ./...
```
