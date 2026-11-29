# batch52-go-infra-cloud-03 / network_policy_evaluator

模块路径：`gsb/batch52-go-infra-cloud-03`
包名：`task`
实现文件：`network_policy_evaluator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-cloud-03` 导入实现）

## 题面

安全组这周接到三张互相矛盾的工单：同一对工作负载之间，A 策略放行八十端口、B 策略放行九千端口，结果只有一条生效，业务侧怀疑是后加的策略把前一条盖掉了；另一个集群里，网段规则写了排除段，声明被静默接受，可排除段里的地址照样能进；还有一次目标工作负载没有声明某个命名端口，判定接口直接报错，调用方把错误当成拒绝，整条链路超时。复盘确认，选择器解析、方向裁决和规则合并是三套独立实现。问题落在模块 gsb/batch52-go-infra-cloud-03 的 network_policy_evaluator.go，包名为 task，类型 NetworkPolicyEvaluator，测试经 gsb/batch52-go-infra-cloud-03 导入。

关键方法签名保持如下：

NewNetworkPolicyEvaluator(cfg EvaluatorConfig) *NetworkPolicyEvaluator
AddPolicy(p Policy) error
RemovePolicy(id string) error
Validate(p Policy) error
Evaluate(flow Flow) (Verdict, error)
Explain(flow Flow) []Match
ResolveSelector(sel Selector) ([]string, error)
SetNamespace(ns Namespace) error
SetDefaultDeny(direction string, on bool) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 策略标识为空白返回 ErrInvalidPolicy，方向不是 ingress 或 egress 返回 ErrInvalidDirection，重复标识返回 ErrPolicyExists。
2. 策略至少要有一条与方向匹配的规则，否则返回 ErrInvalidPolicy；规则没有任何对端返回 ErrInvalidRule；端口规则的协议不是 tcp 或 udp、端口小于一或大于六五五三五返回 ErrInvalidPortRule。
3. SetNamespace 遇到空白命名空间名返回 ErrInvalidNamespace，同名工作负载重复返回 ErrDuplicateWorkload；重复声明同一命名空间按整体替换处理。
4. Validate 与 AddPolicy 共用同一套校验，校验失败不得写入策略集合，已有规则保持原样。
5. 选择器至少带一个标签，ResolveSelector 传空选择器返回 ErrInvalidSelector；结果按“命名空间/名称”的形式升序返回。
6. 多条策略的允许规则取并集，任一命中规则放行即通过，不存在拒绝优先，也不存在后声明覆盖先声明。
7. 入向与出向分别裁决，一条策略只作用于它声明的方向，入向放行不代表同一对工作负载的出向放行。
8. 没有任何策略命中时按该方向的默认开关裁决：开启则拒绝，关闭则放行；SetDefaultDeny 只接受 ingress 与 egress，其它值返回 ErrInvalidDirection。
9. 网段规则的排除段优先于允许网段，且排除段必须落在允许网段之内，否则整条声明在 Validate 阶段报错，不得进入策略集合。
10. 命名端口只在目标工作负载声明的端口名上解析，目标缺少该端口名时这条规则视为不匹配，不返回错误，也不影响其它规则。
11. 策略集合变更与流判定并发时，单次判定只读取同一版本的策略视图；快照保留策略、命名空间与默认拒绝开关，恢复后判定结果一致，载荷损坏返回 ErrBadSnapshot；Stats 汇总策略数与工作负载数。

硬性约束：策略增删与判定必须保证单次判定看到一致快照，不能在遍历中途看到半条策略；快照必须原子读取，恢复要么全成要么全不成，重启后默认拒绝开关与命名空间不得丢失；单策略规则数、单规则对端数与命名空间工作负载数都有硬上限，超限返回错误而不是无限追加。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发判定与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
