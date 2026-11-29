季度降本演练时，平台一次性圈出十几台低水位节点准备缩容，规划器把带着本地盘的数据节点也列进候选，迁移时副本重建失败；另一批节点上的排空脚本按期望副本数校验中断预算，把健康副本已经不足的服务继续往下赶，最后整组不可用；更麻烦的是缩容失败后节点第二天仍在候选列表里反复被选中，集群在扩容与缩容之间来回抖。请在模块 `gsb/batch52-go-infra-cloud2-03` 的 `node_consolidation_planner.go` 中修复类型 `NodeConsolidationPlanner`，包名 `task`，测试经 `gsb/batch52-go-infra-cloud2-03` 导入。

关键签名：

```go
NewNodeConsolidationPlanner() *NodeConsolidationPlanner
ObserveNode(n Node) error
ObservePod(p Pod) error
Candidates(at int64) ([]Candidate, error)
Plan(node string, at int64) (Plan, error)
Approve(planID string) error
Drain(planID string) error
Abort(planID string) error
SetPDB(pdb PDB) error
SetCooldown(d time.Duration) error
Explain(node string) (Report, error)
PlanState(planID string) (Plan, error)
Events() []Event
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 节点名必须非空，空白返回 `ErrNodeNameBlank`；任一资源容量为负返回 `ErrCapacityInvalid`；节点总数受硬顶约束，超出返回 `ErrNodeLimit`。
2. 重复观察同一节点要整份替换旧视图，容量、标签与污点都以最后一次观察为准；规划读取的是一致快照，不能读到半个节点的新容量。
3. Pod 的命名空间与名称必须非空，空白返回 `ErrPodIdentityBlank`；Pod 指向未观察的节点返回 `ErrPodNodeUnknown`；Pod 总数受硬顶约束，超出返回 `ErrPodLimit`。
4. 候选节点要求其余节点装得下它的全部可迁移负载：逐项比较资源请求与目标节点剩余容量，任一 Pod 装不下该节点就不进候选。
5. 装箱必须检查节点选择器，Pod 的 `Selector` 只能落到标签全部匹配的节点；没有匹配节点时该节点不进候选。
6. 装箱必须检查污点与容忍，目标节点的 `NoSchedule` 污点要被 Pod 的容忍覆盖，覆盖不了就不进候选。
7. 守护进程集负载随节点存在，不计入装箱也不阻止缩容；空节点没有可迁移负载时直接是候选。
8. 使用本地存储的 Pod 直接阻止所在节点缩容，不尝试迁移、重建或先摘盘再验，节点不得进入候选。
9. `Plan` 只接受已观察且当前可缩容的节点，未知节点返回 `ErrNodeNotFound`、非候选返回 `ErrNotCandidate`；计划初始为待批准，同一节点已有未完成计划时返回 `ErrPlanExists`，单计划步骤数超限返回 `ErrPlanTooLarge`。
10. 计划必须显式 `Approve` 后才能 `Drain`，状态不符返回 `ErrPlanState`；计划步骤与执行都按 Pod 优先级从低到高排列，每一步都用中断预算的当前健康副本核算，健康副本不足时暂停而不是强行驱逐；每执行一步写一条 `Event`，按执行顺序给出计划号、Pod 与步骤序号。
11. `Abort` 可撤销待批准或已批准的计划；执行失败或中止后节点进入冷却期，冷却期内的节点不再出现在候选列表；`SetCooldown` 拒绝负数，`SetPDB` 拒绝空白预算名或负的最小可用数。
12. `Snapshot` 保存候选结论、计划步骤与状态、冷却截止；`Restore` 整份替换后未完成计划仍可批准或中止，载荷损坏返回 `ErrBadSnapshot`；`Explain` 对每个节点给出是否候选、原因与阻塞项。

硬约束：节点与 Pod 视图每次观察整体替换，规划与排空读取一致快照；计划状态迁移只能沿待批准、已批准、完成或中止单向推进，重复调用不得倒退；节点数、Pod 数与单计划步骤数是硬顶；快照要么完整写入要么完全失败。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；视图替换、冷却与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-infra-cloud2-03`，包名 `task`，实现文件 `node_consolidation_planner.go`。
