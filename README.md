# batch52-go-safety-sys2-04

- 模块路径：`gsb/batch52-go-safety-sys2-04`
- 包名：`task`
- 源文件：`perf_event_authorizer.go`
- 测试目录：`tests/`（`package task`）

## 题面

计费口径评审时发现，同一个采集租户在一个月里申请了上万次性能计数器，配额检查却一次都没触发；另一次安全评估指出，被拒绝的请求会告诉调用方目标进程到底存不存在。还有运维同学抱怨，某些进程早就退出，计数器一直挂在账上，新申请反而被算成超额，租户被停了好几天。请在模块 gsb/batch52-go-safety-sys2-04 的 perf_event_authorizer.go 中修复 PerfEventAuthorizer。

公开能力：NewPerfEventAuthorizer(cfg AuthorizerConfig) *PerfEventAuthorizer；SetNow(now time.Time)；SetPolicy(p TenantPolicy) error；TrackTarget(t Target) error；Open(req OpenRequest) (int, error)；Close(counterID int) error；Adjust(counterID int, hz int) error；ExitTarget(pid int) int；Sweep() int；NoteLoss(counterID int, lost int) error；Meter(tenant string) (TenantMeter, error)；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：1) 租户策略里事件白名单为空、计数器上限或采样上限非正时返回 ErrInvalidPolicy，同一租户重复设策略返回 ErrDuplicatePolicy，未设策略的租户申请返回 ErrUnknownTenant；2) 请求者不在允许名单内返回 ErrUnauthorizedRequester；3) 事件类型不在白名单内返回 ErrEventDenied，并且拒绝结果不得暴露目标进程是否存在，已登记与未登记的进程号必须返回同一个错误；4) 策略不允许内核态采样时，带内核采样的申请返回 ErrKernelDenied，不得降级为仅用户态继续放行；5) 采样频率超过策略上限返回 ErrSampleHzTooHigh，为负返回 ErrInvalidSampleHz，拒绝后账上不得出现半开计数器；6) 租户在用计数器达到上限后继续申请返回 ErrCounterQuota；7) 同一目标进程可以被多个租户同时观察，但每个租户各自计费，计数器号不得复用；8) Close 归还计数器并结算用量，未知或已关闭的计数器返回 ErrCounterNotFound；9) Adjust 在每计数器上限与租户总采样预算内调整，任一越界分别返回 ErrSampleHzTooHigh 与 ErrSampleBudget，被拒绝的调整不能改变当前频率；10) 目标进程退出后其计数器须在结算窗口内由 Sweep 回收，超过窗口仍未回收的计入泄漏，该租户后续申请一律返回 ErrTenantLeaked；11) 目标进程在执行中切换用户身份时，已经授权的观察可以继续，但新的申请必须按切换后的身份重新判定，不能沿用旧身份下可访问的内存范围；12) 租户被删除后其历史用量要保留到结算周期结束，期间不能把配额转给新租户，新租户不得继承旧租户的计数器额度。

硬约束：Open、Close、Adjust 会被多路协程并发调用，配额判定与计数器分配必须原子，不能出现超卖或重复编号。快照必须覆盖策略、在用计数器、目标表与两级失败信息，Restore 到新实例后在用计数器、当前采样频率与拒绝原因与快照前一致，负载损坏返回 ErrBadSnapshot。验收：go test ./... 的十五个用例全过，测试文件不得修改、跳过或按固定输入写死；身份切换与租户结算请自行构造场景验证，只做本地实现。

## 运行

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
