# batch52-go-sys-virt-03

- 模块路径：`gsb/batch52-go-sys-virt-03`
- 包名：`task`
- 源文件：`device_access_ledger.go`

## 题面

容器平台放宽设备直通后，租户陆续报障：给某个次设备号补了一条更具体的规则，实际仍被前面的通配规则放行；子作用域没有命中任何规则时，却沿用了父作用域的放行默认；审计脚本按通配方式查询，得到的结论与运行时裁决对不上；删掉一条中间规则后，剩余规则的生效顺序也变了。相关实现位于 gsb/batch52-go-sys-virt-03 的 device_access_ledger.go，类型为 DeviceAccessLedger，请保持公开签名不变修正它。

公开接口：NewDeviceAccessLedger(Config) *DeviceAccessLedger、CreateScope(name string) error、AddRule(scope string, rule Rule) error、RemoveRule(scope, ruleID string) error、Check(scope string, dev Device) (Verdict, error)、Rules(scope string) []Rule、SetDefault(scope, action string) error、Inherit(parent, child string) error、Validate(rule Rule) error、Explain(scope string, dev Device) (Match, bool)、Stats() Stats、Snapshot() ([]byte, error)、Restore([]byte) error。

必须落到的行为：

1. 构造时固定存在 root 作用域，默认动作是 deny；作用域名非空且不含空白，重复与超过作用域上限分别报 ErrScopeExists、ErrScopeLimit。
2. 规则由设备类型、主设备号、次设备号与动作组成，类型只接受 char 与 block，主次号只能是非负十进制或通配符 "*"，动作只接受 allow 与 deny；任一字段不合法报 ErrInvalidRule，且不得进入规则列表。
3. 同一作用域内按声明顺序取首个命中的规则，后面追加的更具体规则不能覆盖前面的通配规则；规则一旦追加，顺序不再重排。
4. 子作用域继承父作用域的规则列表，但不继承父作用域的默认动作；未命中任何规则时一律使用子作用域自己的默认值。
5. 通配只存在于规则一侧，查询设备给出具体类型与主次号；不存在把查询值当通配去匹配规则的路径，主号通配只表示任意主号，次号仍需按规则比较。
6. Check 先查本作用域规则，再沿继承链向父作用域逐级查找，命中即返回裁决与来源作用域；未命中时返回默认裁决并标记 Default。
7. 删除规则后后续规则整体前移且保持原有相对顺序；删除不存在的规则报 ErrRuleNotFound，作用域不存在报 ErrScopeNotFound。
8. 同一作用域内规则编号唯一，重复编号报 ErrRuleExists，且重复检查先于数量上限；超过单作用域规则条数报 ErrRuleLimit。
9. SetDefault 只接受 allow 与 deny，非法动作报 ErrInvalidAction；作用域不存在报 ErrScopeNotFound，失败的设置不得改动原默认值。
10. Inherit 要求父子作用域都存在，重复继承报 ErrAlreadyInherited，自继承或形成环报 ErrInheritCycle，失败时不得留下半条继承边。
11. Stats 汇总作用域数、规则总数与检查次数，并分别累计放行与拒绝；Explain 返回命中规则、来源作用域、在所属作用域内的下标与是否继承而来。
12. 快照要带作用域、规则顺序、默认动作与继承边；恢复后的裁决与计数要和快照前一致，坏负载报 ErrBadSnapshot，恢复失败不得破坏现有账本。

硬约束：所有入口要在同一把锁下完成读改写，并发添加同一编号的规则只能有一个成功，其余必须看到 ErrRuleExists，不能出现编号重复或规则列表半更新；检查计数器必须原子累加；重启恢复只依赖快照，不允许靠重放调用补齐；作用域数与单作用域规则数都是硬顶。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发添加与快照恢复自行构造场景验证；只做本地实现，不改动其它包。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
