# batch52-go-safety-auth-02 / slo_participant_ledger

模块路径：`gsb/batch52-go-safety-auth-02`
包名：`task`
实现文件：`slo_participant_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth-02` 导入实现）

## 题面

上周三下午，一家制造业客户点了一次统一登出，结果只退掉了门户，报销审批和工单系统还留着完整会话；运维补点了一次登出，财务同事的审批页面反而报出票据无效，回执里也查不到那次登出到底成功通知了几个应用。另一家客户在登出进行中重新登录，登出任务回头把刚建立的新会话一并清掉，用户被踢了两次。复盘时还发现，登出票据可以被重复兑换，某个应用超时之后整场登出就停在半路，其余应用既没有被通知，也没有留下失败记录。问题落在模块 gsb/batch52-go-safety-auth-02 的 slo_participant_ledger.go，包名为 task，类型 SloParticipantLedger，测试经 gsb/batch52-go-safety-auth-02 导入。

关键方法签名保持如下：

NewSloParticipantLedger(cfg LedgerConfig) *SloParticipantLedger
SetNow(now time.Time)
OpenSession(tenant, subject string, ttl time.Duration) (SessionRef, error)
Join(ref SessionRef, sp, localID string) error
Leave(ref SessionRef, sp, localID string) error
IssueLogout(ref SessionRef, sp string) (LogoutTicket, error)
Redeem(ticket string) (Outcome, error)
Fail(ref SessionRef, sp, reason string) (Receipt, error)
Complete(ref SessionRef) (Report, error)
Participants(ref SessionRef) ([]Participant, error)
Abandon(ref SessionRef, reason string) error
Session(ref SessionRef) (SessionInfo, error)
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 开启会话要校验租户、主体与存活期：空白租户返回 ErrInvalidTenant，空白主体返回 ErrInvalidSubject，非正存活期返回 ErrInvalidTTL；存活期超过配置上限时按上限截断，首次开启的代次为一。
2. Join 只能落在真实存在的会话上，找不到返回 ErrSessionNotFound，应用标识为空白返回 ErrInvalidParticipant；参与者数量有硬上限，超出返回 ErrParticipantLimit，已被接受的参与者不得被挤掉。
3. 参与者离开后不再计入该会话，重复离开或本地会话标识对不上返回 ErrParticipantNotFound。
4. 登出票据绑定会话、应用与代次并带存活期；同一应用重新签发会让上一张票据立即作废，再兑换时返回 ErrTicketRevoked。
5. 票据一次性使用，兑换成功后再次提交返回 ErrTicketConsumed；令牌不存在返回 ErrTicketNotFound，超过存活期返回 ErrTicketExpired。
6. 登出进行中同一应用重新登录时，新会话属于新代次，旧登出票据在兑换时报告代次已过期。
7. 参与者离开后它的票据立即作废，但此前已经兑换成功的回执仍要保留在登出报告里。
8. 同一参与者重复加入时按最后一次本地会话标识覆盖，不产生两条参与者记录。
9. Fail 为某个应用记录失败回执，同一应用重复记录返回 ErrReceiptExists；部分应用失败只落回执，不阻塞其余参与者，也不阻断最终完成。
10. Complete 要求每个参与者都有回执，缺一条返回 ErrLogoutIncomplete；齐全后返回按应用名排序的回执报告，并把会话状态置为已完成。
11. Abandon 关闭会话，原因为空白返回 ErrReasonRequired，关闭后 Join 与 Complete 都返回 ErrSessionClosed。
12. Sweep 清理超过存活期的会话并返回条数；快照要保留会话、参与者、票据与回执，恢复后未兑换的票据仍能正常兑换，载荷损坏返回 ErrBadSnapshot 且不破坏现有台账。

硬性约束：票据兑换必须原子完成，同一张票据并发兑换只能有一个成功，其余一律按已兑换处理；快照必须原子读取，恢复要么全成要么全不成，重启后代次、参与者与回执不得丢失；参与者数量、票据存活期与会话存活期都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发兑换与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
