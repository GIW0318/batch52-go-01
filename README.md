# batch52-go-game-dev-01

模块路径：`gsb/batch52-go-game-dev-01`
包名：`task`
实现文件：`kill_credit_arbiter.go`
测试目录：`tests/`

## 题面


遭遇战结算面板上线后，客服每天都能收到互相矛盾的击杀归属申诉：同一只首领被两个队伍合力打死后，先动手的抗伤位被判定为没有参与，后到的输出队却拿走了全部贡献；同一场战斗连续提交三次结算，参与者收到了三份奖励，运营只能手工追回。跨地图复制体更麻烦：死亡后重新注册，旧结算结果被再次读出，名单与代次对不上。请在模块 `gsb/batch52-go-game-dev-01` 的 `kill_credit_arbiter.go` 中修复 `KillCreditArbiter` 的归属台账，包名 `task`，测试经 `gsb/batch52-go-game-dev-01` 导入。

关键签名：NewKillCreditArbiter(cfg KillConfig) *KillCreditArbiter；RegisterTarget(targetID string, tick int64) error；MarkFirst(targetID, playerID, partyID string, tick int64) error；RecordDamage(ev DamageEvent) error；CreditOf(targetID, playerID string) (CreditEntry, bool)；Generation(targetID string) int；ResolveKill(targetID string, tick int64) (KillCredit, error)；ExpireEncounter(targetID string) bool；ActiveTargets() []string；Snapshot() ([]byte, error)；Restore(data []byte) error。

行为要求：
1. 目标号为空返回 `ErrInvalidTarget`；同一目标在未结算前重复注册返回 `ErrTargetExists`；已结算的目标再次注册视为复活，代次加一，贡献表与标记者清空。
2. 目标登记后 `MarkWindow` 个 tick 内才能打首次标记，超窗返回 `ErrMarkWindowClosed`；只有第一个标记生效，第二个返回 `ErrAlreadyMarked`；玩家号或队伍号为空返回 `ErrInvalidPlayer`。
3. 伤害数量必须为正，否则返回 `ErrInvalidAmount`；目标未登记或已过期返回 `ErrUnknownTarget`；同一玩家的伤害按玩家号累加，队伍号以首次上报为准。
4. 累计伤害低于 `ContributionThreshold` 的玩家不进归属名单，也不计入总伤害；若结算时没有任何玩家达标，返回 `ErrNoCredit` 且目标保持未结算。
5. 结算按伤害从高到低排列成员，伤害相同按玩家号升序；个人占比等于个人伤害除以达标总伤害；`CreditOf` 结算前后均可查询，结算后返回冻结值。
6. 队伍按 `PartyMergeWindow` 合并：以最早一次伤害为窗口起点，窗口内的成员并入同一队伍，超出窗口另起一队；队伍按起点 tick 升序，队内队伍号去重升序，队伍伤害为成员伤害之和。
7. 参与人数超过 `MaxParticipants` 时淘汰伤害最低者，同伤害淘汰玩家号较大者，被淘汰伤害移出贡献表并记入摘要；标记者被淘汰后本人不再出现在名单里，但其队伍其他达标成员仍可凭贡献获得归属。
8. 事件条数超过 `MaxEventsPerTarget` 时淘汰伤害最低参与者的一条最早事件，标记者事件不参与淘汰；可淘汰事件耗尽后，新事件只记溢出计数，不改贡献表。
9. `ResolveKill` 对同一目标只冻结一次，重复调用返回同一份结果、`ResolvedAt` 不变且不报错；未登记目标返回 `ErrUnknownTarget`。
10. 目标结算后再次上报的伤害不改变冻结结果，但这些迟到伤害仍要进入按目标记录的迟到计数与迟到事件数，供事后对账读取。
11. `ExpireEncounter` 只清理未结算目标并返回是否真的删除；已结算目标必须保留以供重复结算；`ActiveTargets` 按目标号升序返回未结算目标。
12. `Snapshot` 与 `Restore` 覆盖目标、代次、标记者、贡献表、被淘汰摘要、迟到计数与冻结结果；恢复按代次合并，同一目标只有代次不低于当前状态的快照才允许覆盖；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前台账。

硬约束：同一目标的伤害累加、淘汰与冻结在同一临界区内完成，多路网络协程并发上报时总伤害必须等于各次上报之和；快照读取期间不得看到半更新的贡献表；参与人数、事件条数与标记窗口都是硬上限，不能靠追加绕过；复活代次必须先落代次再接受新伤害。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
