账号改名功能开放首周，客服同时收到三类工单：有玩家把全角带空格的昵称改成半角后又注册了一次，好友列表里出现两个看起来完全一样的名字；有玩家在改名页连续点击两次提交，后台多出一张保留单，另一张卡在待提交状态再也用不了；还有公会管理员把被占用的名字释放后，其他玩家仍然提示已被占用，直到重启服务才恢复。请在模块 `gsb/batch52-go-game-dev2-01` 的 `nickname_claim_registry.go` 中修好 `NicknameClaimRegistry`，包名 `task`，测试经 `gsb/batch52-go-game-dev2-01` 导入。

关键签名：

```go
NewNicknameClaimRegistry(cfg RegistryConfig) *NicknameClaimRegistry
SetNow(now time.Time)
BindRole(accountID, roleID string) error
SetForbidden(words []string) error
SetHomoglyphs(pairs map[string]string) error
Normalize(raw string) (string, error)
Reserve(accountID, raw string, ttl time.Duration) (Ticket, error)
Commit(ticket Ticket) error
Release(ticket Ticket) error
Lookup(raw string) (Claim, bool)
TicketByID(id string) (Ticket, bool)
ClaimRole(accountID, roleID, raw string) (Ticket, error)
Rename(accountID, raw string) (Ticket, error)
RenameRole(accountID, roleID, raw string) (Ticket, error)
Stats(accountID string) (RenameStats, error)
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 归一化先做全角转半角、剔除零宽字符，再按同形字配置表逐字符替换，然后折叠大小写、把连续空白压成一个空格并去掉首尾空白；归一化键是唯一性判定的唯一依据。
2. 归一化结果为空串或只由分隔符组成时返回 `ErrInvalidNickname`，这类请求不得占用保留名额，也不得留下任何票据记录。
3. 账号、角色标识为空分别返回 `ErrInvalidAccount`、`ErrInvalidRole`；保留时长必须为正，否则返回 `ErrInvalidTTL`；命中禁词表返回 `ErrForbiddenNickname`，禁词同样先归一化再比对。
4. 同一归一化键已被他人持有或保留时返回 `ErrNicknameTaken`；同一账号对同一键重复保留返回原票据，不新增记录，也不延长到期时刻。
5. `Commit` 把待提交票据转为已认领，票据不存在、已释放、已过期分别返回 `ErrTicketNotFound`、`ErrTicketReleased`、`ErrTicketExpired`，认领记录的 `Since` 取提交时刻；`TicketByID` 可以按编号回读票据当前状态。
6. 保留到期与提交在同一时刻到达时按提交先于过期处理；`Sweep` 只回收已过期的待提交票据，已提交的键不得被清扫回收。
7. `Release` 只能释放待提交票据，对已提交票据返回 `ErrTicketCommitted`；释放后该键立即可以被其他账号保留并提交。
8. 同一键的并发认领只允许一个调用成功，其余按 `ErrNicknameTaken` 拒绝；并发提交与清扫同时发生时不出现双赢，也不得丢失已提交状态。
9. 改名冷却与总次数上限来自配置，改名成功消耗一次额度并刷新冷却截止时刻；冷却中返回 `ErrRenameCooldown`，额度用尽返回 `ErrRenameQuota`；`Stats` 返回已用次数、剩余次数与冷却截止时刻。
10. 改名冷却按账号累计而不是按角色累计，同账号名下多个角色共用同一份额度，换一个角色发起改名不能重置冷却或返还次数；`BindRole`、`ClaimRole`、`RenameRole` 要求角色先绑定到账号，未绑定返回 `ErrRoleNotFound`。
11. 改名成功后旧昵称立即释放，新昵称进入已认领；新昵称与当前相同返回 `ErrSameNickname`，账号没有已提交认领返回 `ErrNoCurrentClaim`。
12. 快照必须覆盖待提交票据、已提交认领、冷却与到期时刻、禁词表与同形字表；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前可用状态。

硬约束：保留、提交、释放、清扫与改名共用同一临界区，并发认领不得出现两个赢家；票据与已提交认领总数受配置硬顶，不能靠无限追加绕过；快照必须一次性原子读取，恢复要么全成要么全不成；归一化结果必须可重复，同一输入任意次调用得到同一个键。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发认领与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-dev2-01`，包名 `task`，源文件 `nickname_claim_registry.go`，测试位于 `tests/test_nickname_claim_registry_test.go`。
