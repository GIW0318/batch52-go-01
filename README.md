凌晨的节点维护窗口里，运维一次排空三台机器，业务侧同时发起自愿驱逐，两个请求都判断“还够一个余量”，结果同一组副本被同时打掉，接口错误率瞬间翻倍；另一批服务的预算同时配了最小可用数和最大不可用数，控制器悄悄选了更严的那个，维护窗口外照样放行驱逐，排到一个预算不够的 Pod 时整批排空直接卡死。请在模块 `gsb/batch52-go-infra-cloud2-02` 的 `disruption_budget_arbiter.go` 中修复类型 `DisruptionBudgetArbiter`，包名 `task`，测试经 `gsb/batch52-go-infra-cloud2-02` 导入。

关键签名：

```go
NewDisruptionBudgetArbiter() *DisruptionBudgetArbiter
SetBudget(namespace, name string, minAvailable int, maxUnavailable int) error
Register(namespace, name, pod string, ready bool) error
SetNode(namespace, name, pod, node string) error
MarkReady(namespace, name, pod string, ready bool) error
Evict(namespace, name, pod string, at int64) (Decision, error)
Drain(node string, at int64) ([]Decision, error)
Window(namespace, name string, from, to int64) error
ClearWindow(namespace, name string) error
State(namespace, name string) (State, error)
Pods(namespace, name string) ([]Pod, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 命名空间与预算名必须非空，空白分别返回 `ErrNamespaceBlank`、`ErrBudgetNameBlank`；被拒绝的预算不得进入台账。
2. 最小可用数与最大不可用数都不得为负，负数返回 `ErrBudgetInvalid`；两者都不设置返回 `ErrBudgetEmpty`。
3. 最小可用数与最大不可用数只能设置一个，同时给出两个非零值必须返回 `ErrBudgetConflict`，不能私自挑更严格的那个执行。
4. 可用数只按就绪且未被占位的 Pod 计算；驱逐一个就绪 Pod 后可用数不得低于最小可用数，不可用数不得超过最大不可用数，违反时返回 `ErrBudgetBlocked`；允许与拒绝都要在裁决的 `Reason` 里写清，允许时用 `ReasonAllowed`，回填请求时刻，裁决里的可用数按应用本次占位之后计算。
5. 登记 Pod 要求预算已存在、Pod 名非空且不重复，分别返回 `ErrBudgetNotFound`、`ErrPodNameBlank`、`ErrPodExists`；单个预算的 Pod 数受硬顶约束，超出返回 `ErrPodLimit`。
6. `SetNode` 与 `MarkReady` 只作用于已登记的 Pod，未知 Pod 返回 `ErrPodNotFound`，空白节点名返回 `ErrNodeBlank`；`Pods` 按 Pod 名升序返回当前台账。
7. 驱逐请求要先校验预算与 Pod 是否存在，未知预算返回 `ErrBudgetNotFound`、未知 Pod 返回 `ErrPodNotFound`；重复驱逐同一 Pod 不得再次扣减可用余量。
8. 维护窗口要求起点早于终点，倒置或零长度返回 `ErrWindowInvalid`；配置了窗口后，窗口外的驱逐返回 `ErrOutsideWindow` 且不改变任何占位，窗口内正常裁决。
9. 同一预算的并发驱逐必须原子占位，只有一个请求能拿到最后一个可用余量，其余请求按预算不足拒绝，不能出现两个都成功。
10. 节点排空按 Pod 名称稳定排序；预算不足的 Pod 跳过并在裁决里记录原因，其余 Pod 继续驱逐，不能因为一个 Pod 卡住整批。
11. `State` 报告预算配置、总数、就绪数、可用数、占位数与维护窗口区间；未知预算返回 `ErrBudgetNotFound`。
12. `Snapshot` 保存预算、Pod 就绪状态、节点归属、维护窗口与驱逐占位；`Restore` 整份替换且未完成的占位继续有效，载荷损坏返回 `ErrBadSnapshot`。

硬约束：同一预算的裁决与占位共用一把锁，并发驱逐不能双胜；快照必须原子读取，恢复要么全成要么全不成；Pod 数、单 Pod 名称与窗口区间都有明确上限兜底，不能靠无限登记绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发驱逐与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-infra-cloud2-02`，包名 `task`，实现文件 `disruption_budget_arbiter.go`。
