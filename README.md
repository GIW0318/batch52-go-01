# FieldProjectionPlanner

商品详情页接入字段裁剪后，前端开始报错：同一份数据换一次请求字段顺序就变，表格列跟着错位；运营把成本价配成隐藏，接口里仍能读到真实数字；调用方写了排除父节点，响应里却还带着它的子字段；商品没有规格时，预检直接报了一串不存在的路径。请在模块 `gsb/batch52-go-app-server2-05` 的 `field_projection_planner.go` 中把 `FieldProjectionPlanner` 的解析、裁剪与遮罩链路补齐，包名 `task`，测试经 `gsb/batch52-go-app-server2-05` 导入。

关键签名：

```go
NewFieldProjectionPlanner() *FieldProjectionPlanner
DefineSchema(s Schema) error
Parse(fields string) (Selection, error)
Plan(schema string, sel Selection, subject Subject) (Plan, error)
Project(doc Document, plan string) (Document, error)
SetMask(schema string, subject Subject, paths []string) error
Allowed(schema, path string, subject Subject) bool
Explain(schema string, sel Selection) (Report, error)
SetLimits(l Limits) error
ExportState() ([]byte, error)
ImportState(data []byte) error
```

需要修好的行为：

1. 模式名与字段名去空白后必须非空，同一层字段名不得重复，重复模式名返回 `ErrDuplicateSchema`；未定义的模式返回 `ErrUnknownSchema`。
2. 字段路径按点号分层、按下标写数组元素；空表达式返回 `ErrEmptySelection`，空段、未闭合下标与裸减号返回 `ErrBadSelection`；重复路径去重并保留首次出现顺序。
3. 包含与排除同时出现时排除优先，被排除的父路径整棵省略，不输出任何子孙字段。
4. 未知字段与非法路径在预检阶段汇总，不得静默忽略；主体编号去空白后为空返回 `ErrInvalidSubject`；`Plan` 遇到未知字段返回 `ErrUnknownField`，返回的计划编号非空，`Explain` 收集诊断并给出有效路径的模式声明顺序；未知计划编号在投影时返回 `ErrPlanNotFound`。
5. 输出字段顺序按模式声明顺序而非请求顺序；计划里的路径按同一顺序排列并标注 `include`，嵌套路径只输出被选中的叶子，未选中的兄弟字段不出现。
6. 数组元素按同一规则投影，空数组不产生路径诊断，也不应把整个数组当成未知字段。
7. 角色遮罩分隐藏与省略两档，隐藏返回占位值，省略整条移除，遮罩优先于显式包含；遮罩路径以 `!` 表示隐藏、`-` 表示省略，其他前缀返回 `ErrBadMask`。
8. 遮罩按模式与主体隔离，同一路径对未被遮罩的主体仍然可见；`Allowed` 对未知路径、隐藏路径与省略路径都返回 false。
9. 深度、单对象字段数、总输出节点数与诊断条数是硬上限，超限返回 `ErrLimitExceeded`；未配置时按深度 8、单对象字段 32、输出节点 1024、诊断 64 执行，被拒绝的限制更新保持原配置。
10. 快照保存模式、遮罩规则与限制配置，恢复后同一请求同一角色得到相同投影与相同路径顺序；损坏载荷返回 `ErrBadSnapshot` 且旧状态仍可用。
11. 投影只读，不得修改输入文档或已冻结的计划；同一计划的输出顺序稳定，并发投影同一计划结果一致。

硬约束：模式定义、遮罩写入与计划冻结共用同一临界区，并发投影不得看到半份模式；快照导入要么全成要么全不成；四项上限都是硬边界，超限只能整份拒绝，不能先输出再截断。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发投影与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-app-server2-05`，包名 `task`，实现文件 `field_projection_planner.go`，用例位于 `tests/`。
