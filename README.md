# batch52-go-safety-sys2-01

- 模块路径：`gsb/batch52-go-safety-sys2-01`
- 包名：`task`
- 源文件：`selinux_label_guard.go`
- 测试目录：`tests/`（`package task`）

## 题面

生产集群启用强制访问控制后，静态站点的文件被打上了错误标签，反向代理进程读不到本该可读的目录，审计又报出一批目录完全缺失上下文。现网的重打标脚本只认最后一条匹配规则，同一路径被多条规则命中时结果随装载顺序漂移，批量执行到一半失败还会留下半套标签，谁也说不清哪些文件已经改过，还有几个目录的标签在两次执行之间来回跳变。请在模块 gsb/batch52-go-safety-sys2-01 的 selinux_label_guard.go 中修复 SelinuxLabelGuard，让上下文推导、批量重打标与策略代际更新这三件事重新可控。

公开能力如下：NewSelinuxLabelGuard(opts GuardOptions) *SelinuxLabelGuard；LoadPolicy(rules []PathRule, toggles map[string]bool) (int64, error)；Resolve(path string) (Context, RuleHit, error)；Track(files []FileState) error；Plan() (RelabelPlan, error)；Apply(plan RelabelPlan, l Labeler) (ApplyReport, error)；Relabel(mount string, workers int, l Labeler) (RelabelReport, error)；Stats() GuardStats；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：1) 规则标识重复必须返回 ErrDuplicateRule，并保持上一代策略原样可用；2) 正则写坏必须返回 ErrBadPattern，不允许半装载；3) 每次成功装载策略代际加一，RuleCount 返回当前代规则条数；4) 同一路径命中多条规则时按前缀长度优先，长度相同比优先级，优先级相同则带正则的规则压过纯前缀规则，仍相同按规则标识字典序，同一输入必须永远得到同一结果；5) 相对路径、含上级目录引用或重复分隔符的路径一律返回 ErrInvalidPath；6) 没有规则命中的路径，Resolve 返回的命中标记为假且不报错；7) Plan 把上下文一致的条目记为 unchanged、无规则的记为 no_rule，只把真正需要改动的条目放进待改清单；8) 待改条目超过 GuardOptions.MaxPlanEntries 时返回 ErrPlanTooLarge，不得只执行前面一批；9) Apply 必须全有或全无，中途任一条失败就按逆序把已改条目恢复为原上下文，返回 ErrApplyFailed 且回滚计数准确；10) 计划所属代际已被新策略替换时返回 ErrStalePlan，一条都不许动；11) 同一索引节点被多个路径引用时只重打标一次，其余条目按重复索引节点跳过并单独报告；12) 挂载点带上下文覆盖选项时，该挂载下的条目必须跳过并单独报告，不能把覆盖值改回策略值。

硬约束：Apply 成功后要回写被跟踪条目的上下文，再次 Plan 只剩 unchanged，不允许同一批文件被反复重打标；Relabel 在同一挂载点上并发执行时实际并发度不得超过 workers，workers 小于一或超过 GuardOptions.MaxRelabelWorkers 返回 ErrInvalidWorkers；Snapshot 必须保存策略代际、规则、挂载覆盖和已跟踪条目，Restore 到新实例后 Generation、RuleCount、Resolve 与 Plan 的结果与快照前一致，负载损坏返回 ErrBadSnapshot。验收以 go test ./... 的十五个用例全过为准，测试文件不得修改、跳过或按固定输入写死；并发重打标与快照恢复请自行构造场景验证，只做本地实现。

## 运行

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
