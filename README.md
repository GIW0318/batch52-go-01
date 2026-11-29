# batch52-go-safety-sys2-02

- 模块路径：`gsb/batch52-go-safety-sys2-02`
- 包名：`task`
- 源文件：`polkit_action_arbiter.go`
- 测试目录：`tests/`（`package task`）

## 题面

运维交接后发现，同一个管理动作在不同终端上得到三种结果：本地终端直接被拒，远程会话被要求反复认证，还有人凭一次很早以前的认证就拿到了最高权限。策略表里一个动作挂着多条规则，优先级和主体条件互相打架，事后只能看到最终裁决，说不出哪几条规则参与过判断，也分不清是组规则还是主体规则起了作用。审计要求每次敏感操作都能追溯参与判断的每一条规则，这些信息现在都拿不出来。请在模块 gsb/batch52-go-safety-sys2-02 的 polkit_action_arbiter.go 中修复 PolkitActionArbiter。

公开能力：NewPolkitActionArbiter(cfg ArbiterConfig) *PolkitActionArbiter；SetNow(now time.Time)；AddAction(p ActionPolicy) error；AddRule(r Rule) error；Check(s Subject, action string, details map[string]string) (Decision, error)；Explain(s Subject, action string, details map[string]string) ([]Explanation, error)；Issue(s Subject, action string, uses int, ttl time.Duration) (Lease, error)；Consume(leaseID string, s Subject, action string) error；Revoke(subjectID string) int；EndSession(sessionID string) int；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：1) 规则结果只认 allow、deny、auth，其他取值返回 ErrInvalidResult；2) 规则标识重复返回 ErrDuplicateRule，动作标识为空或重复登记分别返回 ErrInvalidPolicy 与 ErrDuplicateAction，未登记动作求值返回 ErrUnknownAction；3) 没有任何规则命中时按拒绝收尾，裁决里的规则标识留空；4) 规则先比优先级，高者胜出，优先级相同时比特异性，指定主体的规则强于组规则，组规则强于泛指规则；5) 同优先级且结果相反的规则同时命中时按拒绝收尾，冲突标记置真，命中清单列出全部参与规则；6) 规则带细节条件时，请求细节必须逐项相等才算命中，缺键或不相等都不算；7) 主体属于某组时对应组规则生效；8) 会话未激活的主体申请租约返回 ErrSessionInactive；9) 租约绑定主体、动作、会话与次数上限，跨主体消费返回 ErrLeaseSubjectMismatch，跨动作消费返回 ErrLeaseActionMismatch；10) 租约过期返回 ErrLeaseExpired，次数用尽返回 ErrLeaseExhausted，撤销后连在途消费都立即返回 ErrLeaseRevoked；11) 动作声明允许多次认证时，同一会话内的第二次敏感操作复用已有租约而不再要求认证，租约必须绑定发出它的那个会话；12) 主体同时属于多个组且组规则互相矛盾时，Explain 必须列出全部冲突来源，而不是只给最终裁决。

硬约束：规则集变更不得影响已经发出的租约，租约继续按发放时的主体、动作与会话消费；撤销与结束会话必须即时生效。租约次数与有效期都有上限，uses 非正或 ttl 超过 ArbiterConfig.MaxLeaseTTL 返回 ErrInvalidLease。Snapshot 保存规则、动作、租约与已消费次数，Restore 后 Check 的裁决与租约剩余次数与快照前一致，负载损坏返回 ErrBadSnapshot。并发消费同一租约只能有一个成功，计数不得重复扣减。验收：go test ./... 的十五个用例全过，测试文件不得修改、跳过或按固定输入写死；并发消费与会话复用请自行构造场景验证，只做本地实现。

## 运行

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
