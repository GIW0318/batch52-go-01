上线前的准入链连续两天出事故：边车注入器排在标签补全之前，注入器看到的是空标签，边车被塞进了不该进的命名空间；另一个团队把同一个注解写了两次，后写的把先写的悄悄覆盖，没人知道冲突从哪来；调试时用试运行看效果，试运行却把审计计数抬了上去，重入配额也被吃掉，正式准入反而被判超额。请在模块 `gsb/batch52-go-infra-cloud2-04` 的 `admission_mutation_chain.go` 中修复类型 `AdmissionMutationChain`，包名 `task`，测试经 `gsb/batch52-go-infra-cloud2-04` 导入。

关键签名：

```go
NewAdmissionMutationChain(cfg Config) *AdmissionMutationChain
AddMutator(m Mutator) error
Order(names []string) error
Admit(obj Object, op Op) (Result, error)
DryRun(obj Object, op Op) (Result, error)
Reinvoke(result Result) (Result, error)
Explain(obj Object) ([]Step, error)
SetDefaultNamespace(ns string) error
SetFailurePolicy(p Policy) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `AddMutator` 拒绝空变异器、空白名称与重名，分别返回 `ErrNilMutator`、`ErrMutatorNameBlank`、`ErrMutatorExists`；已登记变异器数量受硬顶约束，超出返回 `ErrMutatorLimit`。
2. `Order` 只接受已登记名称，未知名称返回 `ErrUnknownMutator`；顺序必须不重不漏地覆盖每个变异器，缺项、多项或重复返回 `ErrOrderMismatch`；从未调用 `Order` 时按登记顺序执行。
3. `Admit` 要求对象的类型与名称非空，空白返回 `ErrInvalidObject`；操作只认 `CREATE` 与 `UPDATE`，其他取值返回 `ErrInvalidOp`。
4. 补丁按声明顺序应用，后一个变异器看到前一个的结果；`Result.Applied` 按执行顺序列出实际生效的变异器名，未生效的不得混入。
5. 同一变异器对同一对象重复执行结果必须一致，补丁应用前先做幂等判定，值未变化的补丁不得重复计数或反复写入。
6. 两个变异器写同一字段且值不同时记录冲突来源；严格模式下整次准入拒绝并返回 `ErrFieldConflict`，宽松模式下后写生效但仍保留冲突记录。
7. 后置变异器要求重入时允许有限轮重入，第一轮结束后仍有请求则结果带待重入标记，由调用方用 `Reinvoke` 再推一轮；轮次用尽仍有请求时严格模式整次拒绝、宽松模式接受当前结果，不能无限循环；变异器执行报错时严格模式整次拒绝并返回 `ErrMutatorFailed`，宽松模式跳过该变异器继续后续步骤。
8. `DryRun` 与 `Explain` 只做推演：不写审计计数、不占用重入配额、不改变已登记的变异器与顺序，返回的对象与步骤要和正式准入一致。
9. `Explain` 按执行顺序返回每个变异器的名称、是否生效与实际写入的字段名；对象未带命名空间时准入补上默认命名空间，`SetDefaultNamespace` 拒绝空白、`SetFailurePolicy` 只认严格与宽松两种取值。
10. 对象数、变异器数、单对象补丁字段数与重入轮次都受配置硬顶约束，超出分别返回 `ErrObjectLimit`、`ErrMutatorLimit`、`ErrPatchTooLarge`、`ErrReinvokeExhausted` 等明确错误；`Stats` 分别累计成功准入、拒绝与重入次数。
11. `Snapshot` 保存变异器顺序、默认命名空间与失败策略；`Restore` 整份替换后同一输入必须得到同一结果，载荷损坏或与已登记变异器对不上返回 `ErrBadSnapshot`。

硬约束：同一对象的准入必须串行，不同对象之间可以并行，同一对象不得出现两次并发写入互相覆盖；快照必须原子读取，恢复要么全成要么全不成；审计计数只在正式准入路径累加。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发准入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-infra-cloud2-04`，包名 `task`，实现文件 `admission_mutation_chain.go`。
