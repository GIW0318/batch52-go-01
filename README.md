# batch52-go-safety-other-01

支付网关换了令牌化服务之后，客服和清结算两边同时报问题：对账文件里卡号前六位与末四位都能对上，中间却是一串无法与授权流水勾兑的字符，财务没法按发卡行汇总交易；更麻烦的是同一张卡在同一家商户重复下单时，风控看到的令牌每次都不同，被判成多张卡在刷。安全团队复盘认为令牌库没有把可对账和不可反推分开处理，也没有把用途授权和代际轮换管起来。范围是 `gsb/batch52-go-safety-other-01` 的 `pan_token_vault.go`，核心类型 `PanTokenVault`，负责卡号令牌化、按用途解令牌、密钥代际轮换与审计留痕。

公开接口：

```go
NewPanTokenVault(cfg VaultConfig) *PanTokenVault
SetNow(now time.Time)
Tokenize(tenant string, pan string, meta Meta) (Token, error)
Detokenize(tenant, token, purpose string) (Pan, error)
Lookup(tenant, token string) (Meta, error)
Grant(tenant, subject string, purposes []string, ttl time.Duration) (Grant, error)
Revoke(tenant, subject string) error
Rotate(tenant string) (Epoch, error)
Reformat(token string, keep string) (Token, error)
Audit(tenant string) ([]Event, error)
TokenCount(tenant string) int
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error
```

故障与边界：

1. 租户为空返回 `ErrInvalidTenant`；卡号必须是 12 到 19 位纯数字并通过 Luhn 校验，否则返回 `ErrInvalidPAN`；持有者信息为空返回 `ErrInvalidMeta`。
2. 令牌值形如 `ptk:BIN:密文:末四位`，BIN 位数由配置给出，密文段至少 16 个字符，不得包含卡号中段明文，整串也不得包含完整卡号；同一租户内同一卡号重复提交返回同一个令牌，不产生两个令牌，重复提交方拿到的令牌值必须与首次一致；跨租户的同一张卡必须得到不同令牌。
3. 令牌代际从 1 开始，新令牌落在当前代际；`Rotate` 对没有任何记录的租户返回 `ErrUnknownTenant`，成功时 `From` 是旧代、`To` 是新代，单次重写的条数不得超过配置上限；轮换后旧代令牌仍可解出，成功重写后的条目才切到新代，失败的保留旧代等待重试。
4. `Grant` 的租户、主体、用途列表和有效期任一为空或非正返回 `ErrInvalidGrant`；用途去重后按字典序返回，过期时刻等于当前时刻加有效期。
5. 解令牌必须带用途：用途为空返回 `ErrInvalidPurpose`；没有任何有效授权覆盖该用途返回 `ErrPurposeDenied`；授权已过期返回 `ErrPurposeExpired`；主体被撤销后返回 `ErrGrantRevoked`；撤销未知主体返回 `ErrGrantNotFound`，重复撤销视为成功。
6. 同一主体不同用途的授权互不覆盖，解令牌的用途授权过期只拒绝该用途，不影响同一主体其它未过期用途。
7. 解出的 `Pan` 必须带回完整卡号、租户、BIN、末四位，以及形如 BIN 后接等长星号再接末四位的 `Masked` 展示值。
8. 令牌值结构不合法返回 `ErrInvalidToken`，结构合法但本租户没有记录返回 `ErrUnknownToken`；`Lookup` 只返回持有者、标签与创建时刻，不返回卡号。
9. `Reformat` 只接受 `bin`、`last4`、`bin,last4`、`none` 四种保留方式，其它取值返回 `ErrInvalidKeep`，被丢弃的部分不得残留在令牌值里。
10. 每租户令牌数量受硬顶约束，超出返回 `ErrTokenQuota`，不得挤掉已有令牌；`TokenCount` 给出当前数量。
11. `Audit` 按发生顺序返回本租户事件，事件序号从 1 连续递增，拒绝类事件也要留痕并记录被拒的用途；`Sweep` 删除全部用途都已过期的授权并返回条数，重复清理返回 0。
12. `Snapshot` 覆盖令牌、授权、代际与审计，`Restore` 整份替换；载荷损坏返回 `ErrBadSnapshot`，且不得破坏当前可用状态。

硬约束：令牌化、解令牌、授权、轮换与清理共用同一临界区，并发提交同一张卡不得出现两份互不相同的令牌；快照必须原子读取，恢复要么全成要么全不成；令牌数量与单次轮换批次都是硬上限。

验收：在包目录执行 `go test ./...`，现有 15 个用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-safety-other-01`，包名 `task`，测试位于 `tests/test_pan_token_vault_test.go`。
