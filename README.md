团队副本的战报页上线后，玩家和团长一起找上门：带猎人的队伍里，宠物打出的伤害没有算进猎人，猎人因此少分装备；治疗职业的护盾吸收被同时算成治疗量和承伤，统计面板上的数字比实际高出三成；一场打了两小时的战斗被分成三个阶段，同一个技能编号在第二阶段重复上报，第三阶段又出现一次，最终伤害被放大了两遍。请在模块 `gsb/batch52-go-game-dev2-03` 的 `combat_metric_aggregator.go` 中修好 `CombatMetricAggregator`，包名 `task`，测试经 `gsb/batch52-go-game-dev2-03` 导入。

关键签名：

```go
NewCombatMetricAggregator(cfg AggregatorConfig) *CombatMetricAggregator
Begin(encounterID string, members []Member) error
Hit(ev HitEvent) error
Heal(ev HealEvent) error
Absorb(ev AbsorbEvent) error
Attribute(petID, ownerID string) error
Segment(name string) (SegmentReport, error)
Total(playerID string) (Metric, error)
Merge(other *CombatMetricAggregator) error
Finish() (Report, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Begin` 要求战斗编号非空、成员表非空且成员编号不重复，成员数不得超过配置上限，分别返回明确的错误；重复开局要整份重置上一场的统计。
2. 伤害按到达顺序累加，有效伤害等于原始伤害减去过量伤害，过量部分只进独立字段；承伤按有效伤害记到目标，不把过量部分算进去。
3. 治疗的有效值等于原始治疗减去过量治疗，过量部分独立累计；目标同时累计收到的有效治疗。
4. 护盾吸收既不计入有效治疗也不计入承伤，只在独立的吸收字段和次数上累计，来源与目标仍要做成员校验。
5. 同一事件号重复投递只计一次，重复调用返回成功但不改动任何计数；事件号必须为正，超过配置的事件条数硬顶返回上限错误，不得静默淘汰已有事件。
6. 召唤物与宠物的输出、治疗和承伤按归属表记到主人；宠物在战斗中易主后，易主前已经产生的数值仍归原主人，不做追溯改写；归属表发生变化只影响之后到达的事件。
7. `Attribute` 要求宠物与主人都已在成员表中、宠物标记为宠物，未归属的宠物事件返回明确错误；归属表可以多次改写。
8. 阶段名在开局时固定为 `opening`，`Segment` 结束当前阶段、把传入名字作为新阶段名，并返回刚结束阶段的报表；重复阶段名、空阶段名与阶段数超限都要报错。
9. 持续伤害的后续跳数即使发生在切段之后，也要归入该效果首次出现的阶段；切段时未闭合的持续伤害不得落到新阶段。
10. `Merge` 要求两边的战斗编号一致，按事件号去重后合并各阶段与玩家总计，重复事件号不得重复计数，合并后继续接收新事件。
11. `Finish` 返回包含全部阶段、玩家总计、宠物归属表与结束标记的报告，结束后再投递事件返回已结束错误。
12. `Snapshot` 覆盖成员、归属表、去重窗口、各阶段报表与当前阶段名；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：同一战斗的事件接收、阶段切换、合并与结束共用同一临界区，同一事件号并发投递只能计一次；快照必须一次性原子读取，恢复要么全成要么全不成；成员数、事件数与阶段数都是硬顶，不能靠追加绕过。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发去重与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-dev2-03`，包名 `task`，源文件 `combat_metric_aggregator.go`，测试位于 `tests/test_combat_metric_aggregator_test.go`。
