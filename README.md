# batch52-go-safety-auth2-03 / s4u_delegation_ledger

模块路径：`gsb/batch52-go-safety-auth2-03`
包名：`task`
实现文件：`s4u_delegation_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth2-03` 导入实现）

## 题面

周四下午，审计团队在受限委派排查里发现三件事：某服务主体替一位用户向两个目标各申请过一次票据，台账里却出现四条边，重复申请还各自推进了序号；一条已被撤销的委派关系，在撤销请求并发到达时仍然发出了新票据，撤销后五分钟内目标服务又收到两次放行；还有一台中间服务拿到的票据本身不可转发，系统照样批准了下一跳。现在把委派裁决收拢到模块 gsb/batch52-go-safety-auth2-03 的 s4u_delegation_ledger.go，包名 task，类型 S4uDelegationLedger，用例经 gsb/batch52-go-safety-auth2-03 导入。

关键方法签名保持如下：

NewS4uDelegationLedger(cfg LedgerConfig) *S4uDelegationLedger
SetNow(now time.Time)
RegisterService(spn string, spec ServiceSpec) error
SetUserPolicy(user string, policy UserPolicy) error
AcquireSelf(user, serviceSPN string) (Ticket, error)
AcquireProxy(user, serviceSPN, targetSPN string, opts ProxyOptions) (Ticket, error)
Revoke(user, serviceSPN string) int
RevokeService(serviceSPN string) int
Inspect(user string) ([]Delegation, error)
Lookup(user, serviceSPN, targetSPN string) (Delegation, bool)
Stats(serviceSPN string) (ServiceStats, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 服务主体名空白返回 ErrInvalidSPN，目标列表为空返回 ErrNoTargets，最大链路深度小于一返回 ErrInvalidDepth，重复登记同一服务主体返回 ErrServiceExists；未登记的主体申请票据返回 ErrUnknownService，用户空白返回 ErrInvalidUser。
2. AcquireSelf 为用户签发票据，票据带用户、服务主体、可转发标志、深度零与到期时间；同一用户同一服务主体在到期前重复申请复用同一张票据，且不推进委派序号。
3. 用户被标记为不可委派时，AcquireSelf 仍签发票据但可转发标志为假；拿这种票据当中间票据申请下一跳返回 ErrNotForwardable。
4. AcquireProxy 校验目标是否在该服务主体的白名单内，不在则返回 ErrTargetNotAllowed 并计一次失败，不推进序号也不建边。
5. 目标在白名单内时建立一条委派边，边记录用户、服务主体、目标、票据、深度与协议转换标记；同一用户对同一目标只允许一条边，重复申请在到期前复用票据而不是新建。
6. 链路深度按最初发起服务的上限计算，也就是中间票据上记录的服务主体，超过上限返回 ErrChainDepthExceeded，拒绝时不得消耗序号，也不得建边。
7. 中间票据不存在返回 ErrTicketNotFound，已过期返回 ErrTicketExpired；票据属于其他用户时同样按不存在处理。
8. 协议转换必须由服务主体的登记开关放行，未放行时返回 ErrProtocolTransitionDenied；放行时边上的标记必须为真。
9. Revoke 按用户与服务主体撤销并返回撤销条数，同时写入墓碑；撤销后该组合再申请返回 ErrRevoked，重复撤销返回零；Inspect 只列出未撤销且未过期的边，Lookup 对已撤销的边仍返回记录并把撤销标志置真。
10. 并发申请同一用户同一目标只能建出一条边，序号只加一次；快照保留边、墓碑、服务登记与序号，恢复后撤销仍然生效。
11. 用户被标记为敏感账户时，即使服务主体在白名单内，委派也必须拒绝，且这次拒绝不计入该服务主体的失败配额。
12. 目标服务的服务主体名以别名或不同大小写登记两次时，应归一为同一条委派边，不得放行两条。

硬性约束：申请、撤销与建边必须在同一临界区完成，撤销与并发申请不得交错出「撤销后又发新票据」的窗口，同一用户同一目标不得出现两条边；快照必须原子读取，恢复要么全成要么全不成，重启后墓碑、序号与到期时间不得漂移；链路深度、每用户委派边数与每服务目标数都是硬上限，不能靠重复申请或无限建边绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发申请与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
