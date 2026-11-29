# batch52-go-sys-virt-05

- 模块路径：`gsb/batch52-go-sys-virt-05`
- 包名：`task`
- 源文件：`process_checkpoint_planner.go`

## 题面

进程检查点功能上线后，迁移恢复接连出事故：目标机上原本在用的端口被新会话直接抢走，原服务当场断开；两个共享同一内存映像的进程恢复后拿到同一个句柄，一方改写把另一方带崩；清理任务把仍被恢复会话引用的镜像删掉，回滚时无镜像可用；还有一次恢复顺序把文件描述符排在挂载之前，进程一启动就报路径不存在。相关实现位于 gsb/batch52-go-sys-virt-05 的 process_checkpoint_planner.go，类型为 ProcessCheckpointPlanner，请保持公开签名不变修正它。

公开接口：NewProcessCheckpointPlanner(Limits) *ProcessCheckpointPlanner、SetLimits(l Limits) error、RegisterProcess(pid string, resources []Resource) error、Capture(pid string, at time.Time) (Image, error)、Resources(imageID string) ([]Resource, error)、Plan(imageID string, target Target) (RestorePlan, error)、Restore(imageID string, target Target) (Session, error)、Verify(imageID string) ([]Issue, error)、Diff(a, b string) ([]Change, error)、Prune(keep int) int、Stats() Stats、Snapshot() ([]byte, error)、LoadSnapshot([]byte) error。快照恢复入口命名为 LoadSnapshot，避免与业务恢复 Restore 重名。

必须落到的行为：

1. RegisterProcess 要求进程号非空、资源编号唯一、类型只能是 namespace、mount、file、socket、map，路径类资源必须有路径，套接字端口在 1 到 65535 之间，所有资源都要有内容摘要；不合格报 ErrBadPID、ErrDuplicateResource 或 ErrBadResource。
2. Capture 只处理已登记的进程，空进程号报 ErrBadPID，未登记报 ErrProcessNotFound；镜像编号按 img-1 递增，记录采集时刻，资源按编号排序后深拷贝，调用方之后修改入参或返回切片都不得影响已存镜像。
3. 采集前要检查依赖闭包：依赖编号不存在报 ErrMissingDependency，自依赖或成环报 ErrDependencyCycle；检查失败不得生成镜像，镜像数不增加。
4. 单镜像资源数超过当前上限报 ErrResourceLimit；SetLimits 拒绝负值并报 ErrBadLimits，调低上限不驱逐已有镜像，只约束后续采集；镜像总数超过上限报 ErrImageLimit。
5. Plan 的恢复顺序是拓扑序：依赖一定排在依赖者之前；同一批就绪资源按 namespace、mount、file、map、socket 的类别次序，再按资源编号升序，重复调用与登记顺序无关。
6. 目标端端口已被占用、路径已被占用或资源标识已存在时，只在计划里记录 Conflict 并把该计划计入冲突计数，不得改动目标端状态；Restore 遇到冲突报 ErrTargetConflict，不允许抢占或覆盖已有对象。
7. 恢复时每个资源各自建立独立句柄：共享同一内容摘要的多个资源只存一份内容，但恢复后各自拥有互不影响的句柄与映射。
8. Restore 成功后返回会话，编号按 sess-1 递增并记录镜像与目标；未知镜像报 ErrImageNotFound，空白目标报 ErrBadTarget，失败不得创建会话或增加恢复计数。
9. Verify 汇总镜像自身问题：空资源清单报 empty-image，悬空依赖报 missing-dependency，依赖环报 dependency-cycle，并带上资源编号与说明。
10. Diff 按资源编号比较两个镜像，给出 added、removed、changed 三类差异并按编号排序；摘要、类别、路径或端口任一变化都算 changed，未知镜像报 ErrImageNotFound。
11. Prune 只删除未钉扎且超出保留数的镜像，被会话引用或已钉扎的镜像不回收，返回实际删除数；keep 为负按零处理。
12. Stats 汇总镜像数、资源份数、冲突计划数、恢复会话数与清理数；快照要带登记清单、镜像、会话计数与统计，坏负载报 ErrBadSnapshot，加载失败不得破坏现有状态。

硬约束：Capture、Restore、Diff 等入口要在同一把锁下读写镜像与会话，并发采集必须发出互不重复的镜像编号，同一镜像的多次恢复要得到不同会话；镜像一经写入不可修改，返回给调用方的资源列表必须是副本；重启恢复只依赖快照，不允许靠重放调用补齐；单镜像资源数与镜像总数都是硬顶。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发采集与快照恢复自行构造场景验证；只做本地实现，不改动其它包。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
