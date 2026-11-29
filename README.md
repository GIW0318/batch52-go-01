# ResourceExpansionPlanner

复合文档详情接口灰度后，客服陆续收到三类反馈：带评论的文档里作者昵称整块消失，页面只剩评论正文；同一份附件在正文和侧栏各出现一次，前端渲染成两份；有的文档一点开就返回上百个节点，接口耗时从几十毫秒涨到两秒多。排查发现关联展开请求是在线拼的：关系名写错时被静默跳过，重复到达的资源没有合并，环路没有截断，调用方的可见范围也没有参与计算。请在模块 `gsb/batch52-go-app-server2-01` 的 `resource_expansion_planner.go` 中把 `ResourceExpansionPlanner` 的展开链路补齐，包名 `task`，测试经 `gsb/batch52-go-app-server2-01` 导入。

关键签名：

```go
NewResourceExpansionPlanner() *ResourceExpansionPlanner
DefineType(t Type) error
Relate(from, to string, rel Relation) error
Parse(include string) (Selection, error)
Plan(root Resource, sel Selection) (Plan, error)
Expand(plan string) (Document, error)
Prune(plan string, subject Subject) error
Explain(plan string) (Report, error)
SetLimits(l Limits) error
ExportState() ([]byte, error)
ImportState(data []byte) error
```

需要修好的行为：

1. 类型名去空白后为空返回 `ErrInvalidType`，同名类型重复定义返回 `ErrDuplicateType`；关系只能挂在已声明的类型之间，任一端未声明返回 `ErrUnknownType`，同名关系重复声明返回 `ErrDuplicateRelation`。
2. 选择表达式按逗号拆同层、按点号拆层级；空串返回 `ErrEmptySelection`，出现空段或末尾点号返回 `ErrBadSelection`；重复路径去重并保留首次出现顺序。
3. 展开按关系名逐级下降，支持嵌套路径与同层多选；根资源单独记在 `Root`，不重复计入步骤与节点；每一级到达的资源都产生一个节点，中间层不省略；每个步骤记录资源键、到达路径与所用关系名，按选择声明顺序排列，`Plan` 返回的计划编号非空，同输入重复规划步骤完全一致。
4. 未声明的关系在规划阶段返回 `ErrUnknownRelation`，不得生成半份计划或空壳节点；未知计划编号在展开或裁剪时返回 `ErrPlanNotFound`。
5. 环路按具体资源实例判定，同一类型的不同实例互相引用仍算环；环在该分支截断并写入元信息，其他分支照常展开。
6. 同一资源经多条路径到达时只输出一份，挂首次出现的位置，其余路径登记为别名，不重复输出正文。
7. 无权访问的关系整条省略并在元信息标记，不返回只有标识没有内容的空壳对象。
8. 展开深度、单层广度、总资源数与单请求关系数四项上限，任一项超限整份拒绝并返回 `ErrLimitExceeded`，不能先展开再截断；未配置时按深度 8、单层广度 16、总资源 512、单请求关系 64 执行，被拒绝的限制更新保持原配置。
9. 规划与裁剪读取同一份类型和关系快照，快照之后的定义变更不影响已建计划；`Prune` 可重复调用，后一次替换前一次的可见范围，`Subject.AllowedTypes` 非空时只保留列出的类型，`Subject.Grants` 用于带权限声明的关系。
10. 快照保存类型定义、关系声明与限制配置；损坏载荷返回 `ErrBadSnapshot` 且不破坏当前状态，恢复后同一请求得到相同步骤。
11. 同一计划的节点顺序、别名顺序与元信息顺序稳定，重复展开逐项一致。
12. 并发展开与类型、关系变更互不干扰，导出快照要么全旧要么全新，不允许一半新一半旧。

硬约束：类型定义、关系声明与计划共用一个临界区，并发展开不得读到半份类型表；快照导入要么全成要么全不成，被拒绝后旧配置仍能继续规划；四项上限是硬边界，任何一项超限都只能整体失败。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发展开与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-app-server2-01`，包名 `task`，实现文件 `resource_expansion_planner.go`，用例位于 `tests/`。
