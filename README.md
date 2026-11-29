跨集群发布那天，主集群把同一份配置推给三个成员，覆盖补丁本来说好只给灰度集群加一个开关，结果同区域另外两个成员也带上了；一个成员自己改了副本数，主集群优先策略直接覆盖，事后审计找不到任何冲突记录；下线旧资源时有个成员网络失联，控制器等不及直接释放了终结器，残留对象在成员侧再也清不掉。请在模块 `gsb/batch52-go-infra-cloud2-05` 的 `federated_propagation_controller.go` 中修复类型 `FederatedPropagationController`，包名 `task`，测试经 `gsb/batch52-go-infra-cloud2-05` 导入。

关键签名：

```go
NewFederatedPropagationController() *FederatedPropagationController
AddCluster(c Cluster) error
SetPlacement(p Placement) error
Propagate(res Resource) ([]Delivery, error)
Override(cluster string, patch Patch) error
Status(res string) ([]ClusterStatus, error)
Retry(cluster, res string) error
Remove(res string) error
Ack(cluster, res string, gen int64) error
SetConflictPolicy(p Policy) error
Drift(cluster, res string, fields map[string]string) error
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 成员集群名必须非空，空白返回 `ErrClusterNameBlank`；重名返回 `ErrClusterExists`；成员数受硬顶约束，超出返回 `ErrClusterLimit`。
2. 放置策略的资源名必须非空且区域列表不得含空白项，分别返回 `ErrPlacementResourceBlank`、`ErrInvalidRegion`；同一资源重复设置策略要整份替换。
3. `Propagate` 要求资源名与类型非空，分别返回 `ErrResourceNameBlank`、`ErrResourceKindBlank`；资源没有放置策略返回 `ErrNoPlacement`，策略选不出任何成员返回 `ErrNoTargets`，目标数超过上限返回 `ErrTooManyTargets`。
4. 目标集合按集群标签、区域与亲和规则共同筛选，三个条件都要满足；返回的投递按集群名升序。
5. 传播代际随资源内容单调递增，内容不变时重复传播保持同一代际，内容变化才加一；投递内容由资源内容合并该集群的覆盖补丁得到；成员回报的代际落后时保留待同步状态。
6. 覆盖补丁只作用于声明它的那个集群，不得扩散到同区域或同标签的其他成员；覆盖要求集群已登记、资源已传播，否则返回 `ErrUnknownCluster`、`ErrUnknownResource`，单次覆盖字段数超出上限返回 `ErrOverrideTooLarge`。
7. 成员对资源的独立修改按冲突策略处理：主集群优先时覆盖成员侧改动但保留冲突记录供审计，不静默丢弃；远端优先时把差异回写主集群；人工裁决时挂起该集群。
8. `Status` 按集群名升序给出版本、代际、已确认代际与阶段，未知资源返回 `ErrUnknownResource`；`Ack` 只接受当前代际，落后返回 `ErrStaleGeneration` 且阶段不变，超前返回 `ErrFutureGeneration`，投递不存在返回 `ErrUnknownDelivery`。
9. `Retry` 只对仍待同步的投递生效，已同步返回 `ErrNotPending`，未知投递返回 `ErrUnknownDelivery`，重试次数超过上限返回 `ErrRetryLimit`。
10. 删除传播按依赖逆序下发，仍有其他资源依赖时返回 `ErrHasDependents`；所有目标成员确认后才释放终结器，失联成员让资源保持终止中而不是强删。
11. 传播与回执按资源粒度串行，同一资源的并发传播与确认不得交错出半个代际；集群数、单资源目标数、覆盖字段数与重试次数都有硬顶。
12. `Snapshot` 保存集群、放置策略、资源内容与每集群代际、未完成删除；`Restore` 整份替换后待确认项继续等待回执，载荷损坏返回 `ErrBadSnapshot`。

硬约束：同一资源上的传播、确认与删除共用一个临界区，代际只增不减；快照必须原子读取，恢复要么全成要么全不成；集群数、目标数与重试次数是硬顶，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发传播与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-infra-cloud2-05`，包名 `task`，实现文件 `federated_propagation_controller.go`。
