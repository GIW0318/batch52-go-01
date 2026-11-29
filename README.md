# batch52-go-safety-other-04

数据门户开放自助取数后，风控和客服都能查同一张客户表，导出结果却开始对不上：同一列在两条查询里一会儿全遮、一会儿部分保留，审计抽查同一份报表时看到两种打码结果；有分析同学走了审批拿到的例外早已过期，系统还在放原值；按部门聚合的报表粒度细到能反推出个人，照样正常出数。范围是 `gsb/batch52-go-safety-other-04` 的 `column_masking_policy.go`，核心类型 `ColumnMaskingPolicy`，负责列级脱敏策略装载、按角色与用途求值、结果集遮蔽和例外管理。

公开接口：

```go
NewColumnMaskingPolicy(cfg PolicyConfig) *ColumnMaskingPolicy
SetNow(now time.Time)
Load(tenant string, rules []Rule) error
Compile(schema Schema) (Plan, error)
Decide(subject, purpose string, cols []Column) (Masking, error)
Apply(rows []Row, m Masking) ([]Row, error)
Explain(subject, purpose, col string) (Trace, error)
SetPurpose(subject, purpose string) error
AddException(subject, col, reason string, ttl time.Duration) error
Verify(view string) (Report, error)
Stats() (Counters, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

故障与边界：

1. `Load` 的租户为空返回 `ErrInvalidTenant`，规则列名为空或按桶方式没给桶宽返回 `ErrInvalidRule`，模式不在允许集合内返回 `ErrInvalidMode`；成功的装载计入 `Stats` 的装载次数。
2. `Compile` 要求表名非空、列非空、列名不重复、列类型只认文本与数值，否则分别返回 `ErrInvalidSchema`、`ErrDuplicateColumn`；规则引用了表结构里不存在的列返回 `ErrUnknownColumn`；编译结果按表结构顺序保存列序。
3. 只有角色命中规则且用途命中规则时才放行原值，结论里该列为放行标记；角色或用途任一不满足时按规则配置的方式遮蔽，并把角色、用途与原因写进 `Explain` 的返回；求值结论带回最近一次编译的表名。
4. 没有配置规则的列一律按全遮处理，不允许因为遗漏规则而返回原值。
5. 同一列在一条结果里只允许一种遮蔽方式，多规则冲突时取最严格的一条，不得让同一列在一份结果里出现两种打码。
6. 遮蔽方式包括全遮、部分保留、按桶取整和置空：部分保留首尾各两个字符、中间用星号，长度不足时退回全遮；按桶取整向下取整到桶宽的整数倍；置空输出空字符串。
7. 分组维度过细的聚合查询整列拒绝，不做部分遮蔽：分组列的基数乘积超过配置上限时，度量列不得只遮一部分。
8. `Apply` 逐行复制，不得修改调用方传入的行与映射；结果行缺少被遮蔽的列时跳过该列；遇到整列拒绝的决策返回 `ErrColumnRejected`。
9. 例外只对单个主体与单列生效，且必须在有效期内；例外到期后自动失效，无需重新加载策略即可生效，也不影响其它列。
10. `SetPurpose` 为主体登记可用用途，未知主体返回 `ErrUnknownSubject`，空用途返回 `ErrInvalidPurpose`；未登记的用途在求值时返回 `ErrPurposeDenied`。
11. `Verify` 按最近一次编译的表结构校验视图投影，视图写了一串 `输出=来源列`，引用了没有角色可看原值的列时在 `Report` 里报告泄露，未知列返回 `ErrUnknownColumn`；`Stats` 只统计 `Decide` 次数与遮掩、放行的列数。
12. `Snapshot` 覆盖规则、主体用途、例外与编译结果，`Restore` 整份替换；载荷损坏返回 `ErrBadSnapshot`，且不得破坏当前可用状态。

硬约束：`Load`、`Decide`、`Apply` 与例外变更共用同一临界区，同一列并发求值不得出现两种方式；快照必须原子读取，恢复要么全成要么全不成；分组基数与例外有效期都是硬边界，过期例外不得继续放行。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-safety-other-04`，包名 `task`，测试位于 `tests/test_column_masking_policy_test.go`。
