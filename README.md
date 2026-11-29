数据湖的明细扫描这周出了两类事故。第一类：运营在控制台只勾选了订单号一个字段，读出来的列却把整个订单结构都算进去，反解回记录时结构里多出一堆没勾选的兄弟字段，值全是空；第二类：商品标签是空列表的记录和标签为空的记录混在一起，下游把它们都当成空值处理，补数脚本把三万个空列表改成了空值，第二天的报表口径全错。负责列式落盘的同事还说，路径校验放过了不存在的字段，任务跑到一半才崩。请在模块 `gsb/batch52-go-data-analysis-04` 的 `nested_shred_planner.go` 中修正 `NestedShredPlanner`，包名 `task`，测试经 `gsb/batch52-go-data-analysis-04` 导入。

关键签名：

```go
NewNestedShredPlanner() *NestedShredPlanner
Declare(schema Schema) error
Plan(paths []string) (Projection, error)
Shred(row Row, p Projection) (Chunk, error)
Assemble(chunks []Chunk, p Projection) (Row, error)
Depth(path string) (int, error)
Columns(p Projection) []ColumnMeta
SetLimits(l Limits) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(payload []byte) error
```

行为要求：

1. `Declare` 校验声明：空模式返回 `ErrNoFields`，字段名空白返回 `ErrBlankField`，同一层出现重名返回 `ErrDuplicateField`，标量字段带子字段或结构字段没有子字段返回 `ErrInvalidFieldKind`，列表字段缺少元素声明返回 `ErrMissingElement`。
2. 列表元素本身又是列表返回 `ErrUnsupportedShape`；嵌套深度超过 `Limits.MaxDepth` 返回 `ErrSchemaTooDeep`；任一列路径上的重复层数超过 `MaxRepLevel` 返回 `ErrTooManyRepLevels`。这些都在声明阶段拒绝。
3. 路径按点号分段，反斜杠加点号表示字段名里的字面点，两个反斜杠表示字面反斜杠；空路径、连续点号、尾随点号、尾随反斜杠都返回 `ErrMalformedPath`。
4. `Plan` 要求每条路径都能在声明里解析到标量叶子：未知字段返回 `ErrUnknownPath`，落在结构或结构列表上返回 `ErrNotScalar`；空路径列表返回 `ErrNoPaths`，重复路径返回 `ErrDuplicatePath`，超过 `MaxPaths` 返回 `ErrTooManyPaths`。
5. 每个输出列的最大重复层级等于该路径上列表节点的个数，最大定义层级等于路径分量个数加上列表节点个数；`Columns` 按请求顺序返回这些元数据。
6. 定义层级逐分量累计：标量叶子与结构字段各贡献一级；列表节点贡献两级，一级表示列表本身存在，另一级表示当前落在某个元素里。
7. 空列表与空值必须停在不同的定义层级上：空值停在字段本身未定义的那一级，空列表停在列表存在但没有任何元素的那一级，反解时不能都还原成空值。
8. 列表第一个元素的重复层级沿用进入该列表时的层级，后续元素使用当前列表的嵌套深度，外层与内层各按自己的深度取值。
9. 只投影部分子字段时，未选中的兄弟字段不参与所选列的定义层级计算；声明阶段的上限只在那里拒绝，展开阶段不再截断或补齐。
10. `Shred` 遇到行值与声明类型不符返回 `ErrBadRow`；`Assemble` 收到的列数与投影不一致、列路径对不上、重复层级或定义层级越界返回 `ErrBadChunk`。
11. `Assemble` 把多列合成同一棵树：结构字段取并集，列表按下标逐元素对齐合并，长度不一致返回 `ErrBadChunk`；只还原投影覆盖到的字段，未投影字段不出现在结果里。
12. `Snapshot` 覆盖模式、上限与全部计数，`Restore` 整份替换并重新校验声明；载荷损坏或结构不合法返回 `ErrBadSnapshot`，且不得破坏当前可用模式。

硬约束：投影对象构建后不可变，同一记录可以被多个投影并发展开，读取方不能看到半份列；声明阶段的深度与重复层数是硬约束；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发展开与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-data-analysis-04`，包名 `task`。
