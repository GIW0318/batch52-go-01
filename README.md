# batch52-go-safety-vuln2-03

模块路径 `gsb/batch52-go-safety-vuln2-03`，包名 `task`，实现文件 `graphql_depth_auditor.go`，测试位于 `tests/test_graphql_depth_auditor_test.go` 并以 `gsb/batch52-go-safety-vuln2-03` 导入。

开放平台上线两个月后，网关的查询耗时整点成倍抬高，运维在慢日志里看到同一个接口被两条内容几乎一样的查询打穿：一条把同一个字段写了十个别名，另一条把列表字段套了三层，参数里只传了 `first: 5`，实际下发的页大小却是五万。更麻烦的是审计结果和限流结果对不上，同一个查询换一组变量值就被判成另一次请求重新放行，而带片段展开的查询在深度统计里只算了一层，循环引用的片段把审计协程卡到超时。请在模块 `gsb/batch52-go-safety-vuln2-03` 的 `graphql_depth_auditor.go` 中把 `GraphqlDepthAuditor` 的解析、深度、复杂度、预算判定、解释与快照能力补齐，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln2-03` 导入。

关键签名：

```go
NewGraphqlDepthAuditor(limits Limits) (*GraphqlDepthAuditor, error)
DefineField(spec FieldSpec) error
SetLimits(limits Limits) error
Parse(query string, vars map[string]any) (Document, error)
Depth(doc Document) (int, error)
Complexity(doc Document, limits Limits) (Cost, error)
Audit(query string, vars map[string]any) (Verdict, error)
Explain(query string) ([]Finding, error)
Stats() (CacheStats, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
Reset() error
```

行为要求：

1. `Parse` 对空查询、花括号不配对、非法选择集返回 `ErrInvalidQuery`；查询文本超过 `MaxQueryBytes` 返回 `ErrQueryTooLarge`；变量未提供且声明没有默认值返回 `ErrMissingVariable`。

2. 片段按定义展开，内联片段与命名片段的深度从所在层级起算，不额外加层；同一命名片段被多次引用时，片段内字段的复杂度按引用次数累计，不能只算一次。

3. 变量默认值参与深度与复杂度计算：未提供的变量按声明默认值代入，只有既没有默认值又没有提供时才报缺变量。

4. 循环片段引用必须返回 `ErrFragmentCycle`，不能靠深度上限兜底。

5. `Depth` 返回最深层级，根选择集算第 1 层，空选择集返回 0；别名不改变深度。

6. `Complexity` 逐字段累加：字段贡献等于权重乘以直接子字段数（无子字段按 1 计），再乘以从根到该字段路径上所有列表字段声明页大小的乘积；未声明字段按权重 1、非列表处理。

7. 别名不能绕过字段计数：同一字段的多个别名产生多次字段出现并分别计入复杂度，`Cost.Fields` 与 `Cost.Aliases` 分开统计，`Cost.Path` 取最深的字段路径。

8. 超过 `MaxDepth` 或 `MaxCost` 时 `Audit` 返回 `ErrBudgetExceeded`，`Verdict.Allowed` 为假，`Reason` 记 `depth` 或 `cost`，`Path` 记最深的字段路径，路径由字段名用点号连接，不含操作名与参数。

9. 字段数、别名数与片段数分别受 `MaxFields`、`MaxAliases`、`MaxFragments` 硬顶，超限返回 `ErrBudgetExceeded` 或 `ErrTooManyFragments`，不得截断后继续。

10. `NewGraphqlDepthAuditor` 与 `SetLimits` 都要校验上限，深度、成本、字段、别名、片段、文本上限任一非正返回 `ErrInvalidLimits`；`DefineField` 的路径为空、权重非正、列表页大小非正返回 `ErrInvalidFieldSpec`。

11. `Explain` 按字段出现顺序返回每个字段的路径、类型与解析后的权重，未声明字段也要以默认权重出现。

12. 审计结果按查询哈希缓存，缓存键包含查询文本与变量取值，条目超过上限按最久未用淘汰；`Stats` 报告条目数、命中与未命中；相同查询与相同变量重复审计结论必须一致且第二次标 `Cached`。`Snapshot` 与 `Restore` 保存上限、字段表与缓存，恢复后计数与命中行为不变；并发审计同一查询只能产生一条缓存条目。

验收口径：`go test ./...` 的 15 条用例必须全部通过，测试文件不得修改、跳过或按固定输入写死；并发与重启恢复自行构造场景验证；只做本地实现。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
