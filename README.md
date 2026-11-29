渲染图改造上线后，竞技场的后处理偶发花屏，同一个场景在两台机器上表现不同：一台把上一帧仍然被采样的阴影图当成当前帧的颜色附件继续写入，另一台在颜色附件写完之后立刻按纹理读取，却没有等待写入可见。回放显示通道登记顺序一致，问题集中在屏障生成与资源复用两处：布局迁移、可见性刷新和队列族归属被塞进同一条记录，别名复用同一块显存的两份资源之间也没有任何保护。请在模块 `gsb/batch52-go-game-render-01` 的 `pass_barrier_planner.go` 中修好 `PassBarrierPlanner`，包名 `task`，测试经 `gsb/batch52-go-game-render-01` 导入。

关键签名：

```go
NewPassBarrierPlanner(maxPasses, maxResources int) (*PassBarrierPlanner, error)
AddPass(desc PassDesc) error
DeclareResource(desc ResourceDesc) error
EnableAliasing(group string, members []string) error
Compile(frame uint64) (*BarrierPlan, error)
Plan() *BarrierPlan
BarriersFor(pass string) []Barrier
CullRedundant() int
Stats() BarrierStats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 通道数与资源数都受构造时给定的硬顶约束，超出分别返回 `ErrTooManyPasses` 与 `ErrTooManyResources`；名称为空白返回 `ErrInvalidPass` 或 `ErrInvalidResource`，重名返回 `ErrDuplicatePass` 或 `ErrDuplicateResource`，被拒的登记不得占用配额。
2. 资源第一次被使用时必须从 `StateUndefined` 迁移到声明状态，并在该通道上留下一条布局屏障，屏障记录通道名、前后状态与帧号。
3. 一次状态迁移按固定顺序输出屏障：先布局迁移，再在上一使用为写、本次为读时补可见性屏障，最后在队列族变化时补归属交接屏障，三类不得调换顺序。
4. 同一通道内对同一资源重复声明相同状态只算一次访问，计数记入 `MergedTransitions`；同一通道内同一资源被声明成两个不同状态属于冲突，登记时返回 `ErrConflictingAccess`。
5. 只写不读、且 `External` 为假的通道经 `CullRedundant` 整段剔除并返回剔除条数；被剔除通道里只被它使用的资源不得留在计划与统计中，被剔除通道的 `BarriersFor` 返回空。
6. 资源在相邻通道之间跨队列族时产生归属屏障，`FromQueue` 取上一通道的队列族，`ToQueue` 取当前通道的队列族；同一队列族内不产生归属屏障。
7. 别名组按对齐粒度计算成员大小，向上取整后必须一致，否则返回 `ErrAliasMismatch`；同一资源不得同时属于两个组，返回 `ErrAliasConflict`；组内成员数与整组页大小分别受 `MaxAliasMembers` 和 `AliasPageBytes` 约束。
8. 别名组内成员按首次使用通道排序，相邻成员之间在后者首次使用时插入一条 `BarrierAlias`，记录前者末态到后者首态，并排在该通道布局屏障之前。
9. 别名组中任一成员被图外通道读取时，整组放弃别名，已生成的别名屏障必须整体重算，不能在旧序列上追加。
10. 同一资源的两个只读状态之间允许不插布局屏障；带 `Persistent` 标记的资源跨帧末态必须写进快照并在恢复时显式还原。
11. 快照覆盖通道与资源登记、每个资源的末态和已编译帧号；恢复时帧号小于当前帧号返回 `ErrFrameRegression`，整份计划作废，载荷损坏返回 `ErrBadSnapshot`。
12. 编译失败时上一次成功编译的序列必须仍然可以继续提交，失败期间新登记的通道和资源不得污染旧结果。

硬约束：`Compile`、`CullRedundant`、`EnableAliasing` 与读取计划的方法共用同一临界区，并发编译与查询只能看到完整的一份计划；快照必须原子读取，恢复要么整份成功要么保持原状态不变；通道数、资源数、别名成员数和单组页大小都是硬上限，不能靠重复登记绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发编译与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-game-render-01`；包名：`task`；测试文件位于 `tests/`，经模块路径导入。
