# batch52-go-data-analysis2-02

Module path: `gsb/batch52-go-data-analysis2-02`. Package: `task`.

## Problem Statement

运营看板上的“近三次滚动销售额”在并列订单出现时忽高忽低，排名从第 2 名直接跳到第 4 名；同一个窗口定义在按小时分区和按天分区上算出的帧边界也不一致，值班同学拿着两份导出对不上账。请在模块 `gsb/batch52-go-data-analysis2-02` 的 `window_frame_evaluator.go` 中补齐 `WindowFrameEvaluator`，包名 `task`，测试经 `gsb/batch52-go-data-analysis2-02` 导入。

关键签名：

```go
NewWindowFrameEvaluator() *WindowFrameEvaluator
DefineWindow(name string, spec WindowSpec) error
Feed(partition string, rows []Row) error
Eval(partition, window string) ([]Value, error)
Running(partition, window string) ([]Value, error)
Rank(partition, window string, method RankMethod) ([]int, error)
FrameBounds(partition, window string, idx int) (Frame, error)
Peers(partition string, key []string) ([][]int, error)
SetRetention(n int) error
Explain(partition, window string) (Plan, error)
Snapshot() ([]byte, error)
Restore([]byte) error
```

行为要求：

1. 窗口必须有非空 `OrderBy`，帧模式只认 `ROWS` 与 `RANGE`，其他取值返回 `ErrInvalidFrameMode`；空值位置只认 `first` 与 `last`，其他取值返回 `ErrInvalidNullsPosition`。
2. 帧边界只认无界前驱、当前行、偏移前驱、偏移后继与无界后继，未知种类返回 `ErrInvalidBoundKind`；偏移必须是非负整数，否则返回 `ErrInvalidOffset`；聚合只认 sum、count、min、max、avg。
3. 重复定义同名窗口返回 `ErrWindowExists`，被拒绝的定义不得覆盖已有窗口；排序按 `OrderBy` 逐个键升序稳定进行，空值按声明的前置或后置摆放，原始行号只在键相同时决定先后。
4. 未声明帧时默认是 `RANGE` 无界前驱到当前行；`RANGE` 帧的当前行包含全部对等行，`ROWS` 帧只包含当前物理行，两者不能混用。
5. 偏移帧遇到不可比较的排序键要整窗拒绝并返回 `ErrIncomparableKey`，不得退化成按行计数；`RANGE` 偏移要求排序键为单一数值键。
6. 空值在前置与后置下参与的帧范围不同，但同一排序键下所有空值互为对等，判定对等时不能只看是否为空。
7. `ROWS` 帧的边界要按分区两端裁剪，裁剪后起点大于终点时该帧为空，空帧的 sum 为 0、count 为 0 且 `Has` 为假，不能沿用上一行的值。
8. `Running` 按排序后的顺序给出从首行到当前行的累计聚合，累计口径与帧定义无关；`Eval` 按同一排序顺序逐行给出帧聚合，结果切片与排序位置一一对应。
9. 排名只看 `OrderBy` 键，并列跳号给出 1、2、2、4 这样的名次，并列不跳号给出 1、2、2、3；未知排名方法返回 `ErrInvalidRankMethod`。
10. `FrameBounds` 的序号必须落在排序后的行区间内，越界返回 `ErrIndexOutOfRange`；`Peers` 按给定键分组，键为空返回 `ErrEmptyKey`，组内位置升序、组间按首个位置升序。
11. `Feed` 拒绝空批次与重复行号，分别返回 `ErrEmptyFeed` 与 `ErrDuplicateRowID`；`SetRetention` 的非正值返回 `ErrInvalidRetention`，单分区行数超过保留上限时整批拒绝并返回 `ErrRetentionExceeded`，分区数超过上限返回 `ErrPartitionLimit`。
12. 同一分区的写入与求值串行，跨分区可以并行；快照保存窗口定义、排序结果与已物化列，恢复后 `Explain` 的行序、`FrameBounds` 的边界与 `Rank` 的名次逐行一致，载荷损坏返回 `ErrBadSnapshot`。

硬约束：分区写入与求值共用同一临界区，读取不得看到半批行；单分区行数与分区数是硬上限，超限拒绝整批而不是截断；恢复必须整份替换，不能把新旧分区混在一起。

验收：在包目录执行 `go test ./...`，15 条用例必须全过；不得修改用例、跳过或按固定输入写死结果；并发求值与恢复后名次请自行构造场景核验，只做本地实现。

## Run

```bash
go test ./...
```
