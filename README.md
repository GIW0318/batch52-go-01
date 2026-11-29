# batch52-go-safety-auth-01 / concurrent_session_arbiter

模块路径：`gsb/batch52-go-safety-auth-01`
包名：`task`
实现文件：`concurrent_session_arbiter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth-01` 导入实现）

## 题面

周一一早，客服台同时收到三类登录投诉：某位用户在自己的第三台设备上登录时，只看到会话数已满，不知道被顶掉的是哪一台；另一家租户的会话总数早就越过合同里的总量，新员工一个都进不来，值班同学在后台也看不出还剩几个名额；还有一次运维给某个租户开了紧急通道，第二天发现那条紧急会话被自动清掉，正在处理事故的工程师被迫重新登录。复盘结论是：会话占位台账没有把每用户上限与租户总量拆成两道闸，驱逐时从不区分普通会话与受保护会话，活动时间还被高频刷新写成大量无意义的记录。问题落在模块 gsb/batch52-go-safety-auth-01 的 concurrent_session_arbiter.go，包名为 task，类型 ConcurrentSessionArbiter，测试经 gsb/batch52-go-safety-auth-01 导入。

关键方法签名保持如下：

NewConcurrentSessionArbiter(cfg ArbiterConfig) *ConcurrentSessionArbiter
SetNow(now time.Time)
Register(subject, tenant string, spec SessionSpec) (Decision, error)
Touch(subject, sessionID string) error
Release(sessionID string) error
SetPolicy(tenant string, p Policy) error
Terminate(subject, sessionID, reason string) error
TerminateAll(subject, reason string) (int, error)
Occupancy(tenant string) (Usage, error)
Candidates(subject string) ([]Session, error)
Session(id string) (Session, bool)
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 主体或租户为空白时登记直接拒绝，分别返回 ErrInvalidSubject 与 ErrInvalidTenant，被拒绝的请求不得占用任何名额。
2. 同一主体在同一租户下达到每用户上限时，只能驱逐该主体名下最久未活动的普通会话，Decision 的 Evicted 字段要写出被逐会话的标识，Reason 记为 evicted_oldest。
3. 受保护会话不参与任何自动驱逐，即使它比同主体的普通会话更久没有活动，最终被逐的也只能是普通会话。
4. 受保护会话把名额占满时，新登记直接失败，不得为了腾位去改写或移除受保护会话。
5. 租户总量是第二道闸：租户内会话数达到总量上限时返回 ErrTenantQuota，不允许靠驱逐其它主体的会话来腾位置。
6. 同一主体、同一租户、同一登记键的重复登记按幂等处理，返回原先的结论与同一个会话标识，且不额外占用名额。
7. Touch 只接受本人的会话，主体不符返回 ErrForeignSubject，会话不存在返回 ErrSessionNotFound；两次活动时间间隔小于合并窗口时不改写活动时间，超过窗口才落一次新值。
8. SetPolicy 校验并切换租户策略，上限小于一或存活期为负返回 ErrInvalidPolicy，租户为空返回 ErrInvalidTenant；策略收紧只对新登记生效，已有会话按登记时的上限继续占用，直到自然释放。
9. TerminateAll 只清该主体名下的会话并返回条数，原因为空白返回 ErrReasonRequired；Release 释放单个会话，对不存在的会话返回 ErrSessionNotFound。
10. Sweep 按空闲存活期清理未被保护的会话并返回条数，受保护会话不参与清理。
11. Candidates 按最近活动时间升序列出该主体的会话，Occupancy 给出总数、受保护数与剩余名额。
12. 快照要保留会话、受保护标记、各租户已下发的策略与剩余名额，恢复后仍按原策略判定名额；载荷损坏返回 ErrBadSnapshot，且不得破坏当前台账。

硬性约束：登记、驱逐与释放必须在同一临界区完成，并发登记不得让租户总量或每用户上限被突破，同一登记键的并发登记只能建出一条会话；快照必须原子读取，恢复要么全成要么全不成，重启后受保护标记与剩余名额不得丢失；每用户上限、租户总量、活动合并窗口、空闲存活期都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发登记与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
