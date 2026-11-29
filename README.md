# batch52-go-data-analysis2-01

Module path: `gsb/batch52-go-data-analysis2-01`. Package: `task`.

## Problem Statement

经营分析会上，华东区的成交额在透视表里被并进了“其他”一栏，同一批明细刷新两次得到的单元格数值还不一样；运营把高基数商品维度的保留成员从十个改到五个之后，导出的汇总与明细彻底对不上。请在模块 `gsb/batch52-go-data-analysis2-01` 的 `pivot_cube_materializer.go` 中补齐 `PivotCubeMaterializer`，包名 `task`，测试经 `gsb/batch52-go-data-analysis2-01` 导入。

关键签名：

```go
NewPivotCubeMaterializer() *PivotCubeMaterializer
DefineCube(name string, spec CubeSpec) error
Load(cube string, rows []Row) error
Upsert(cube string, rows []Row) error
Retract(cube string, rows []Row) error
Cell(cube string, coords []Coord) (Cell, error)
Slice(cube string, fixed map[string]string) (View, error)
Pivot(cube string, rowDim, colDim, measure string) (Grid, error)
TopK(cube string, dim string, k int) ([]Member, error)
SetCellCap(n int) error
Stats() Stats
Snapshot() ([]byte, error)
Restore([]byte) error
```

行为要求：

1. 维度名与度量名都不能重复，度量种类只认 sum、count、min、max、distinct，未知种类返回 `ErrUnknownMeasure`；重复定义同名立方体返回 `ErrCubeExists`，被拒绝的定义不得占用名字。
2. 每条明细必须给齐全部维度成员，缺项或空白返回 `ErrRowShape`；整批校验失败时，立方体的行数、单元格数与成员计数保持调用前的值。
3. 度量按声明语义聚合：sum 求和、count 计行、min 与 max 取极值、distinct 按每行给出的去重键计数；distinct 在单元格内保留有界摘要，超出摘要容量后只能给出下界并在单元格上标记。
4. `Load` 整份替换明细，`Upsert` 追加，`Retract` 按整行相等删除一条；`Retract` 找不到对应明细返回 `ErrRowNotFound`，本次调用不得改动任何聚合。
5. 单元格坐标必须恰好覆盖全部维度各一次，缺维或重复维返回 `ErrCoordShape`，未声明的维度返回 `ErrUnknownDimension`；`Cell` 按维度声明顺序归一化输出坐标。
6. `Slice` 固定若干维度后对其余维度汇总，固定值可以是层级里的祖先节点；上卷只沿 `DimSpec.Hierarchy` 中声明的父子边展开，未声明父子关系的成员一律视为同级，不得按名称前缀猜测层级。固定值既不是成员也不是祖先时返回 `ErrUnknownMember`。
7. 维度声明 Keep 时，按首个度量的汇总值降序保留前 Keep 个成员，其余折叠进“其他”桶；视图与网格要用 `Folded` 标记结果含折叠桶。桶内的去重计数按被折叠成员各自的摘要合并，不能与保留成员的去重计数重叠。
8. min 与 max 在明细被裁剪后只能作为上界或下界给出，`Cell` 与 `Slice` 要用 `LowerBound` 标出不能冒充精确值的那一项。
9. `Pivot` 的行列成员按名称升序稳定排列，“其他”固定排最后；缺失组合对 sum 与 count 填 0，网格尺寸必须与行列标签一一对应。
10. `TopK` 按首个度量的汇总值降序取前 k 个成员，同值按成员名升序；k 非正返回 `ErrInvalidK`，维度未声明返回 `ErrUnknownDimension`。
11. `SetCellCap` 设置单立方体单元格硬上限；写入若新增单元格并超过上限，整批拒绝并返回 `ErrCellCapExceeded`。单维成员数与单立方体明细保留行数同样是硬上限，超限返回 `ErrMemberCapExceeded` 或 `ErrRowCapExceeded`，不得截断后继续写入。
12. 同一立方体的写入串行执行，查询只能看到某个完整写入批次之后的状态；快照要保存维度定义、成员集合与单元格聚合，恢复后 `Cell`、`Slice` 与 `Stats` 和快照前一致，载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前立方体。

硬约束：写入按立方体串行、读取看到一致快照；单元格数、单维成员数、维度数与明细保留行数都是硬上限，超限拒绝整批；并发写入与恢复后计数请自行构造场景核验。

验收：在包目录执行 `go test ./...`，15 条用例必须全过；不得修改用例、跳过或按固定输入写死结果；只做本地实现。

## Run

```bash
go test ./...
```
