# batch52-go-game-dev-04

模块路径：`gsb/batch52-go-game-dev-04`
包名：`task`
实现文件：`work_order_escrow.go`
测试目录：`tests/`

## 题面


委托单改版后，材料与佣金对不上账：发布方把材料交出去以后，接单方点了完成却拿不到佣金，发布方的材料反而凭空消失；另一些单据被两人同时锁定，先接单的人做完发现成品被后接单的人领走；超时没人接的单据既不退材料也不退佣金，客服只能手工补偿。请在模块 `gsb/batch52-go-game-dev-04` 的 `work_order_escrow.go` 中修复 `WorkOrderEscrow`，包名 `task`，测试经 `gsb/batch52-go-game-dev-04` 导入。

关键签名：NewWorkOrderEscrow(cfg EscrowConfig) *WorkOrderEscrow；Post(req PostRequest) (WorkOrder, error)；Claim(orderID, crafterID string, at time.Time) (time.Time, error)；Release(orderID, crafterID string) error；Renew(orderID, crafterID string, at time.Time) (time.Time, error)；Complete(orderID, crafterID string, at time.Time) (CompleteResult, error)；Cancel(orderID, posterID string, at time.Time) error；Expire(at time.Time) int；Order(orderID string) (WorkOrder, bool)；ListByCrafter(crafterID string) []string；EscrowOf(posterID, itemID string) int；FeesCollected() int64；PendingPickup(crafterID string) []string；Snapshot() ([]byte, error)；Restore(data []byte) error。

行为要求：
1. `Post` 的单据号为空返回 `ErrInvalidOrder`，发布方为空返回 `ErrInvalidPlayer`，单据号重复返回 `ErrOrderExists`；材料列表为空、条目号为空、需求量小于一或交付量小于需求量都返回 `ErrInvalidMaterials`。
2. 品质只认粗制、精制、大师三档，其他取值返回 `ErrInvalidQuality`；过期时刻必须晚于创建时刻，否则返回 `ErrInvalidExpiry`。
3. 佣金低于最低手续费时不允许发布，返回 `ErrFeeTooLow`；发布时按当时的费率算出并冻结手续费，费率整数除法向下取整，之后费率调整不得改变存量单据的结算金额。
4. 发布时把每条材料的交付量记入托管台账，`EscrowOf` 按发布方与材料号返回剩余托管量；同一发布方同时未完成的单据数超过 `MaxOpenPerPlayer` 返回 `ErrPlayerQuota`。
5. 只有进行中的单据能被接单，重复接单或被他人锁定时返回 `ErrOrderLocked`，已结算或已过期的返回 `ErrStateConflict`；接单成功返回锁到期时刻，等于接单时刻加 `LockTTL`。
6. 接单方同时持有的单据数超过 `MaxHeldPerCrafter` 返回 `ErrCrafterQuota`；换人接单必须先由原持有者释放，释放后回到待接单状态。
7. 续期只允许一次，第二次返回 `ErrRenewLimit`；续期要求调用者是当前持有者、单据仍在锁定有效期内且尚未续过，成功后锁到期时刻改为续期时刻加 `LockTTL`。
8. 只有持有者能在锁到期前完成单据：按材料需求量扣减托管，把交付量减需求量的正数余料作为退回清单交还发布方，余量为零的材料不列出，佣金扣掉冻结的手续费后支付给接单方，手续费计入平台累计。
9. 锁到期后才提交的完成请求必须被拒绝并返回 `ErrLockExpired`；已经产出的成品不能丢失，要转进该接单方的待取回区，单据回到待接单状态。
10. 发布方只能撤销还在待接单状态的单据，撤销时按原路退回全部材料与扣除手续费后的佣金，手续费保留；单据被锁定期间撤销返回 `ErrOrderLocked`，必须等锁释放后才能处理，不得强行回收材料。
11. `Expire` 处理已过期的单据：退回材料、保留手续费并返回处理数量；锁到期但单据本身未过期的，只释放回待接单状态，不计手续费也不退款；已结算单据重复处理返回零。
12. `ListByCrafter` 按单据号升序返回持有列表，`PendingPickup` 按单据号升序返回待取回项；`Snapshot` 与 `Restore` 覆盖单据状态、锁到期时刻、续期标记、托管台账、平台手续费与待取回区，载荷损坏返回 `ErrBadSnapshot` 且不破坏当前台账。

硬约束：状态迁移必须是比较后设置，只有待接单能接单，只有锁定且持有者匹配才能完成，撤销与完成竞争时先到者生效、后到者收到冲突而不是覆盖；同一单据的接单、续期、完成、撤销与过期处理在同一临界区完成；快照读取不得看到半更新的托管台账；持有数与未完成数都是硬上限。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发接单与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
