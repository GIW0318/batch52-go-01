# batch52-go-safety-sys2-05

- 模块路径：`gsb/batch52-go-safety-sys2-05`
- 包名：`task`
- 源文件：`tpm_seal_policy_guard.go`
- 测试目录：`tests/`（`package task`）

## 题面

安全评审复现了一个严重问题：机器从休眠恢复后，同一个密封记录照样能被解封，而寄存器里其实没有任何新的度量；另一组测试发现，连续输错授权超过阈值后系统仍在接受尝试，锁定形同虚设；还有人密封了一批记录却忘记设置有效期，过期后记录被直接清掉，审计时连痕迹都找不到。这三类问题叠在一起，评审直接给了阻断结论，现场已经暂停整批密封记录的签发。请在模块 gsb/batch52-go-safety-sys2-05 的 tpm_seal_policy_guard.go 中修复 TpmSealPolicyGuard。

公开能力：NewTpmSealPolicyGuard(cfg GuardConfig) *TpmSealPolicyGuard；SetNow(now time.Time)；SetPcr(index int, digest string) error；Extend(index int, digest string) error；Policy(p PolicySpec) error；Seal(req SealRequest) (SealRecord, error)；Unseal(recordID string, a Attempt) ([]byte, error)；Lookup(recordID string) (SealRecord, bool)；Failures(recordID string) int；LockState() LockState；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：1) 策略声明的最小授权数非正，或超过允许的授权种类数时返回 ErrInvalidPolicy，重复登记返回 ErrDuplicatePolicy；2) 寄存器索引只接受零到二十三，越界返回 ErrInvalidPcr；3) 密封记录标识重复返回 ErrDuplicateRecord，引用了未登记策略返回 ErrUnknownPolicy；4) 每个用户的密封记录数超过 GuardConfig.MaxRecordsPerUser 时返回 ErrQuotaExceeded，已有记录不得被淘汰；5) 解封时记录里的每个寄存器都必须与当前值逐项相等，任一变化返回 ErrPcrMismatch；6) 策略要求多授权时，缺少任一授权返回 ErrAuthMissing，且已提供的其他授权不得被消耗，补齐后仍可正常解封；7) 策略要求签名时，缺少签名返回 ErrSignatureRequired，签名对不上返回 ErrSignatureMismatch；8) 失败计数按记录与全局两级累计，记录达到 GuardConfig.MaxAttempts 后即使基线正确也返回 ErrRecordLocked，全局达到 GuardConfig.GlobalMaxAttempts 后进入锁定，锁定期间返回 ErrLocked，锁定期满后恢复可用；9) 密封记录与密封时刻的基线绑定，此后任何一次扩展都必须让旧记录不可解封；10) 密封时保存的寄存器映射与请求方传入的映射不得共享底层数组，调用方事后修改不能影响已密封记录；11) 系统从休眠恢复后寄存器值可能未重新度量，此时必须按值未知拒绝解封，不能沿用休眠前缓存的基线；12) 密封记录带过期时间时，过期后应返回明确的过期状态并保留记录供审计，不能静默删除。

硬约束：解封成功时才返回载荷副本，失败路径不得泄漏载荷内容；失败计数与锁定状态必须跨进程重启保留。快照必须保存策略、寄存器基线、密封记录与两级失败计数，Restore 后寄存器取值、Lookup、Failures 与解封判定和快照前一致，负载损坏返回 ErrBadSnapshot。验收：go test ./... 的十五个用例全过，测试文件不得修改、跳过或按固定输入写死；锁定、休眠恢复与过期记录请自行构造场景验证，只做本地实现。

## 运行

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
