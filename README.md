# batch52-go-game-other-05

模块路径：`gsb/batch52-go-game-other-05`
包名：`task`
实现文件：`entitlement_grant_ledger.go`
类型：`EntitlementGrantLedger`

## 题面

跨平台权益合并上线后，玩家买过的皮肤在家庭共享退出后仍然可写，订阅续费又出现几秒钟的权益空窗，客服查平台对账时还发现库里多出一批平台没有的条目。同一个账号在三端登录，皮肤、通行证和家庭共享的到期时间各说各话，客服只能逐条手工核对。请修 gsb/batch52-go-game-other-05 的 entitlement_grant_ledger.go，类型 EntitlementGrantLedger，当前来源合并、撤销、到期与对账都没有生效。

公开入口：NewEntitlementGrantLedger(LedgerConfig) *EntitlementGrantLedger；Grant(GrantInput) error；Revoke(string, string, string) (RevokeResult, error)；Effective(string) []Entitlement；Has(string, string) bool；Sources(string, string) []SourceRef；Expire(time.Time) int；Reconcile(string, []string) (ReconcileReport, error)；Transferable(string, string) (bool, error)；LeaveFamily(string, string, string) error；SourceCount(string) int；Snapshot() ([]byte, error)；Restore([]byte) error；SetNow(time.Time)。SourceCount 返回该账号的来源记录条数，Effective 返回的 Permanent 与 ExpiresAt、Sources 返回的 ReadOnly 与 Active 必须与来源状态一致，Revoke 结果的 Removed 与 StillEffective 要如实填写。

需要落实：1) 账号、权益或来源为空，或订阅期与到期时间矛盾时报 ErrInvalidGrant；未知来源类型报 ErrInvalidSourceKind；2) 单账号来源记录数达到 MaxSourcesPerAccount 后再授予报 ErrSourceLimit；3) 同一来源同一权益重复授予按延长到期处理，不新增记录，新到期早于旧到期时不缩短；同一来源的重复授予不能改变来源总数，也不能把已经到期的记录重新激活；4) 永久权益优先于限时权益，多个限时来源取最晚到期；5) 撤销幂等，同一来源重复撤销返回完全相同的结果且不报错，撤销不存在的来源报 ErrSourceNotFound；6) 撤销一个来源后若还有其它来源，权益仍有效并给出剩余来源的最晚到期，Sources 列表里该来源消失，两个永久来源同时授予时撤销其中一个不改变有效集合；7) 订阅续费发生在旧到期前 24 小时内时，新的保障期从旧到期时刻起算而不是从续费时刻起算，保证不出现空窗；8) 家庭共享来源不可转赠，Transferable 返回 false，普通来源返回 true；9) 成员退出家庭共享后该权益立即失效，已下载内容保留只读标记，Sources 仍能看到该来源但标记为不生效，之后同一来源再次授权也不自动恢复可写；10) 到期清理只移除到期时刻不晚于当前时刻的限时来源，永久来源与未到期来源保留；11) 对账要同时给出库里有但平台没有、平台有但库里没有两类差异，分别填入 MissingOnPlatform 与 MissingInLedger，均按标识字典序；12) 平台侧多出的权益不自动补录，只进入待审列表。

硬约束：Grant、Revoke、Effective、Expire 会被多个渠道回调并发调用，同一账号的来源表与到期索引必须一致；重复授予、重复撤销只能产生一次效果。快照保存来源表与到期索引，恢复后索引要按来源表重建，不能直接复用旧索引。单账号来源记录数是硬上限，超限报错而不是静默淘汰。

验收以 go test ./... 的 15 条用例全过为准；测试不得改动、不得跳过、不得按固定输入写死；到期扫描按当前时刻判断，早于或等于当前时刻的限时来源才算过期；并发授予与恢复后到期扫描请自行验证。只做本地实现。

## 运行方式

在本题包目录下执行：

```bash
go build ./...
go vet ./...
go test ./... -count=1
```

测试文件位于 `tests/test_entitlement_grant_ledger_test.go`，共 15 个用例。

也可以单独运行某个用例：

```bash
go test ./tests -run TestXxx -count=1 -v
```
