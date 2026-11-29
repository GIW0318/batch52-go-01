# batch52-go-safety-auth-03 / rich_authorization_ledger

模块路径：`gsb/batch52-go-safety-auth-03`
包名：`task`
实现文件：`rich_authorization_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth-03` 导入实现）

## 题面

结构化授权明细上线两周，安全评审把一个案例摆到了桌面上：客户端把同一类明细在请求里写了两遍，第一遍金额很小、第二遍金额很大，令牌签发下来带了两份额度，下游按第二遍放行，等于自己给自己提了额；另一个案例里，审批页把授予收窄到一半，可下游早在前一小时就消费掉大半额度，系统居然还能继续放行到负余额；还有一批过期很久的授予，查询接口照样列出来，业务侧照着旧授予扣了费。复盘确认，明细的类型白名单、向下收窄与累计消费三道判断分散在不同路径，谁都没有兜住。问题落在模块 gsb/batch52-go-safety-auth-03 的 rich_authorization_ledger.go，包名为 task，类型 RichAuthorizationLedger，测试经 gsb/batch52-go-safety-auth-03 导入。

关键方法签名保持如下：

NewRichAuthorizationLedger(cfg LedgerConfig) *RichAuthorizationLedger
SetNow(now time.Time)
RegisterTemplate(tenant, client string, tmpl []Detail) error
BindSubject(tenant, client, subject string) error
Parse(raw []byte) ([]Detail, error)
Request(tenant, client string, want []Detail) (Grant, error)
Constrain(grantID string, allowed []Detail) (Grant, error)
Consume(grantID string, usage []Detail) (Balance, error)
Revoke(grantID, reason string) error
Inspect(grantID string) (Grant, error)
List(subject string) ([]Grant, error)
Expire(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. RegisterTemplate 校验租户、客户端与模板：空白租户返回 ErrInvalidTenant，空白客户端返回 ErrInvalidClient，空模板、空白类型或负数金额数量返回 ErrInvalidDetail，同一模板内类型重复返回 ErrDuplicateDetailType；校验失败不得覆盖已登记的模板。
2. BindSubject 把客户端与主体绑定，空白租户或客户端按上一类错误返回，空白主体返回 ErrInvalidSubject；没有绑定的客户端申请授予返回 ErrClientNotBound。
3. Parse 只接受结构化的明细数组，坏 JSON、未知字段返回 ErrBadDetailJSON，空数组、空类型或负数返回 ErrInvalidDetail。
4. Request 要求客户端已登记模板，否则返回 ErrTemplateNotFound；明细类型必须整条落在模板内，出现未登记类型时整份拒绝并返回 ErrUnknownDetailType，不得留下授予记录。
5. 金额与数量只能向下收窄：请求值超过模板上限返回 ErrDetailEscalation；授予的签发时间与过期时间要能查到，过期时刻由当前时刻加配置的授予有效期得出。
6. 同类明细在请求里出现两次时按首次声明合并，金额不累加，也不产生两条授予明细。
7. Constrain 只接受请求的子集，出现未获批的类型、更大的金额或模板外的动作都返回 ErrNotSubset，并保持授予原样；收窄成功后授予要标记为已收窄。
8. 授予被收窄后，先前已经消费的额度保留，余额按新的上限重算，且剩余额度不允许为负。
9. Consume 按类型累计，超出上限返回 ErrExceedsGranted 且本次一分不扣；返回的余额按类型升序，逐行给出授予量、已消费与剩余。
10. Revoke 要求非空原因，空白返回 ErrReasonRequired，撤销后任何消费返回 ErrGrantRevoked；过期授予仍可被查询到，但任何消费都返回已失效，不产生新的余额。
11. Expire 清扫已过期的授予并返回条数；List 按签发时间升序列出某个主体的授予；快照要保留模板、绑定、授予与已消费额度，恢复后剩余额度与撤销标记不变，载荷损坏返回 ErrBadSnapshot。

硬性约束：同一授予上的并发消费必须原子结算，累计消费不得超过授予上限，超额的那一次一分不扣；快照必须原子读取，恢复要么全成要么全不成，重启后已消费额度不得回退；授予有效期、模板上限与单主体授予数量都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发消费与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
