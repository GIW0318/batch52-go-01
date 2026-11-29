# batch52-go-safety-sys-02

- 模块路径：`gsb/batch52-go-safety-sys-02`
- 包名：`task`
- 源文件：`snapshot_quiesce_planner.go`

## 题面

备份窗口一到，几台文件服务器的快照总有一两台内容对不上，排查发现脚本在冻结还没完成时就去采点了；失败回滚也不彻底，只解冻了列表里的第一个挂载，剩下的挂载到第二天早上还停在冻结状态，业务写入全部超时。落点在 gsb/batch52-go-safety-sys-02 的 snapshot_quiesce_planner.go，请把 SnapshotQuiescePlanner 修好，签名保持：NewSnapshotQuiescePlanner(PlannerConfig) *SnapshotQuiescePlanner、SetNow(time.Time)、Plan([]Target) (Order, error)、Quiesce(Plan) (Progress, error)、Flush(Plan) (Progress, error)、Capture(Plan, string) (Point, error)、Resume(Plan) (Progress, error)、Status(Plan) (State, error)、Abort(Plan, string) (State, error)、Verify(Point) (Report, error)、Recover() (State, error)、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 计划按挂载依赖拓扑排序，父挂载必须排在子挂载之前；重复目标、未知父挂载、依赖成环、目标数超上限都要整份拒绝，不能只跳过有问题的那个。
2. 每个目标有独立超时，冻结耗时超过超时按超时失败处理，不得继续等待下一个目标，也不能把超时当成功。
3. 冻结中途失败时，本轮已经冻结成功的挂载必须按逆序全部解冻回初始状态，状态置为失败，并记录已回退的清单。
4. 原本就处于冻结状态的挂载本轮跳过，解冻时也不得把它解冻，只处理本轮真正冻结成功的对象。
5. 父挂载冻结失败后，子挂载不再尝试，整轮按未开始回退，不能留下半冻结的层级。
6. 刷盘只能在冻结完成后进行，未冻结就刷盘报状态错误；刷盘失败同样要回退本轮冻结。
7. 采集点要求先完成刷盘，点里带标签、目标清单、创建时间与过期时间，标签为空要报错。
8. 解冻严格按冻结的逆序执行，只解冻本轮真正冻结成功的挂载。
9. Resume 只重试失败目标与尚未开始的目标，已成功冻结的不重复冻结，最终回到冻结完成状态。
10. 同一组目标的并发编排只允许一个执行，重复提交返回同一份进度而不是再开一轮。
11. 快照带计划状态、本轮冻结清单、采集点与时钟；恢复后 Recover 把未采集的进行中计划按逆序解冻并置中止，已采集的计划保持完成态。
12. 采集点超过有效期后校验判无效并报过期，报告里给出目标数与问题清单。

硬约束：冻结与解冻都必须可重入，同一计划重复调用不能产生第二份冻结记录；快照与冻结并发时只能看到完整旧状态或完整新状态；并发提交同一组目标不能出现两个执行实例。时限按注入的时钟推进，不依赖真实睡眠。总量与单目标都设硬顶，超限只能报错。

验收：go test ./... 15 个用例全绿，不修改测试、不跳过、不按固定输入写死；并发编排与重启恢复自己验证；只做本地实现。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
