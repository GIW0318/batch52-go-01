# batch52-go-sys-virt-01

- 模块路径：`gsb/batch52-go-sys-virt-01`
- 包名：`task`
- 源文件：`cgroup_limit_tree.go`

## 题面

某在线业务把批处理任务按部门切成多层控制组，月末结算时运维发现三类对不上的账：子组明明配了内存上限，汇总页却只显示祖先那一档；一个还挂着子组和任务的组被清理后，组里的任务和当月用量一起消失；把任务从甲组迁到乙组后，甲组用量被抹平，乙组却背上了全部历史。相关实现位于 gsb/batch52-go-sys-virt-01 的 cgroup_limit_tree.go，类型为 CgroupLimitTree，请保持公开签名不变修正它。

公开接口：NewCgroupLimitTree(Config) *CgroupLimitTree、Create(path string, limits Limits) error、Remove(path string) error、SetLimit(path, resource string, value int64) error、Attach(path, task string) error、Detach(task string) error、Effective(path, resource string) (int64, error)、Charge(path, resource string, amount int64) error、Usage(path, resource string) (int64, bool)、Pressure(path string) (Pressure, error)、Stats() Stats、Snapshot() ([]byte, error)、Restore([]byte) error。

必须落到的行为：

1. 根组固定为 "/" 且无上限；创建要求父组已存在，路径必须绝对且规范化，重复路径、含空段或 ".." 的路径、超过深度上限的请求分别报 ErrGroupExists、ErrInvalidPath、ErrDepthExceeded。
2. SetLimit 只接受 cpu、memory、pids 三类资源，值必须大于等于零，零表示清除该层上限；未知资源、负值和未知组分别报 ErrUnknownResource、ErrInvalidLimit、ErrGroupNotFound。
3. Effective 返回从根到目标路径上所有已设置上限的最小值，路径上未设置上限的祖先视为无穷；整条路径都没有上限时返回零。
4. Charge 的金额必须大于零，接受的用量同时记到目标组和它的每一级祖先；被拒绝的计入不得改动任何一层的账目。
5. memory 与 pids 超限时整笔拒绝并报 ErrLimitExceeded；cpu 超限时整笔接受，把该组标成回收压力状态，Pressure 要给出资源名、当前用量与生效上限。
6. Remove 只允许删除没有子组且没有任务的组，根组、仍被占用的组分别报 ErrGroupNotFound、ErrGroupBusy，不做静默级联删除。
7. Attach 把任务挂到指定组，任务在同一组重复挂载报 ErrTaskExists，空白任务名报 ErrInvalidTask；跨组重新挂载只改变归属。
8. Detach 只摘除当前归属，未挂载的任务报 ErrTaskNotFound；任务的迁移不搬运历史用量，旧组保留迁出前的账，新组从迁移时刻重新累计。
9. 单组任务数超过上限报 ErrTaskLimit；每个组的任务集合与用量彼此独立，单个任务在任一时刻只能属于一个组。
10. Stats 汇总组数、当前任务数、累计接受量、被拒绝次数与处于回收压力的组数，计数在快照恢复后保持连续。
11. 快照要包含层级、上限、用量、任务归属与压力状态；恢复失败不得留下半套状态，坏负载报 ErrBadSnapshot。

硬约束：所有入口要在同一把锁下完成读改写，Charge、Attach、Create 并发调用时账目与归属只能出现完整结果；用量是逐级累计的硬账，拒绝路径不能先加后减；重启恢复只依赖快照，不允许靠重放调用补齐；深度与单组任务数是硬顶，超限只能拒绝。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发计入与快照恢复自行构造场景验证；只做本地实现，不改动其它包。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
