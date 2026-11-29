新赛季公会招募开放后，招募频道和客服工单同时炸了：同一个玩家对同一个公会连点五次申请，审批列表里出现五条一模一样的记录，会长根本分不清哪条有效；有公会只剩最后一个名额，两个副会长同时点了通过，结果两个人都进了会，公会人数超上限，系统开始拒绝正常入会；还有玩家被拒之后马上又交了一份申请，冷却提示完全没有生效，而主动撤回申请的人却被锁了整整一天。请在模块 `gsb/batch52-go-game-dev2-04` 的 `guild_application_desk.go` 中修好 `GuildApplicationDesk`，包名 `task`，测试经 `gsb/batch52-go-game-dev2-04` 导入。

关键签名：

```go
NewGuildApplicationDesk(cfg DeskConfig) *GuildApplicationDesk
SetNow(now time.Time)
SetPolicy(guildID string, p Policy) error
Found(guildID, playerID, title string) (Member, error)
Apply(guildID, playerID string, note string) (Ticket, error)
Invite(guildID, playerID, inviterID string, ttl time.Duration) (Token, error)
Accept(ref string) (Member, error)
Decline(ticket string, reason string) error
Withdraw(playerID string) error
Kick(guildID, playerID string) error
SetTitle(guildID, playerID, title string) error
Disband(guildID string) error
Members(guildID string) ([]Member, error)
Expire(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 公会首次登记由策略写入，成员上限必须为正、申请存活期必须为正、冷却不得为负，否则返回 `ErrInvalidPolicy`；公会总数受配置硬顶，超出返回 `ErrGuildLimit`。
2. `Found` 只能给还没有成员的公会登记唯一创始人，重复调用返回 `ErrGuildExists`；创始人直接成为成员并占用一个名额。
3. 申请要求公会已登记、玩家编号非空，未登记返回 `ErrGuildUnknown`；同一玩家对同一公会只能有一份待处理申请，重复提交返回原编号、刷新提交时刻与到期时刻，不新增条目。
4. 被公会拒绝后进入再申请冷却，冷却期内返回 `ErrApplicationCooldown`；玩家主动撤回申请不触发冷却，冷却只由拒绝行为产生。
5. 一个玩家可以同时持有多个不同公会的申请，但总待处理数受配置硬顶，超出返回 `ErrPendingLimit`；达到硬顶时不得挤掉更早的申请。
6. `Invite` 要求邀请人已经是该公会成员，否则返回 `ErrInviterNotMember`；邀请存活期必须为正，公会满员时邀请直接返回 `ErrGuildFull`；同一玩家同一公会的重复邀请返回原令牌并刷新到期时刻。
7. `Accept` 既能接受邀请令牌的编号，也能接受待处理申请的编号；编号不存在分别返回 `ErrTokenNotFound`、`ErrTicketNotFound`，已过期返回 `ErrTokenExpired` 或 `ErrTicketExpired`，已结算返回 `ErrTicketClosed`。
8. 成员达到上限时，邀请与审批都返回 `ErrGuildFull`，且不得挤占已有成员；被拒绝的这一次接受不得消耗令牌。
9. 邀请令牌一次性使用，接受成功后即作废，即使随后该成员被踢出公会也不恢复该令牌；踢人只释放名额，不重建任何令牌。
10. 踢人或职位变更释放名额后，排队的申请可以立即被接受；被接受的申请转为成员并清掉该玩家在此公会的其它待处理申请。
11. 公会解散时，待处理申请与未使用邀请一并失效，不得迁移到同名新建公会；解散后的公会按未登记处理。
12. `Expire` 清理已过期的申请与令牌并返回条数；`Members` 按加入时刻和玩家编号稳定排序；快照覆盖策略、成员、申请、令牌与冷却，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot`。

硬约束：接受、拒绝、撤回、踢人与过期清理共用同一临界区，同一令牌或同一申请并发接受只能放行一个；快照必须一次性原子读取，恢复要么全成要么全不成；成员上限、待处理申请上限与公会数量都是硬顶。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发审批与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-dev2-04`，包名 `task`，源文件 `guild_application_desk.go`，测试位于 `tests/test_guild_application_desk_test.go`。
