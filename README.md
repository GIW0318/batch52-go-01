# batch52-go-safety-auth2-04 / credential_backup_tracker

模块路径：`gsb/batch52-go-safety-auth2-04`
包名：`task`
实现文件：`credential_backup_tracker.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth2-04` 导入实现）

## 题面

周五上午，财务共享中心反馈两起事故：一位主管换机后在原租户重新登记通行密钥，系统仍按旧记录把它当成单设备凭据，高风险付款直接放行；另一位员工把凭据同步到平板后转账，半小时后关掉同步，后台状态仍停留在可同步，风控评审找不到降级痕迹。运维还发现某用户一次导入把凭据额度占满，之后新设备全部登记失败，已吊销的凭据仍占着名额；另有一台认证器换了型号却沿用旧凭据标识，系统把原备份资格继承下来。现在把备份资格与备份状态的账本收拢到模块 gsb/batch52-go-safety-auth2-04 的 credential_backup_tracker.go，包名 task，类型 CredentialBackupTracker，用例经 gsb/batch52-go-safety-auth2-04 导入。

关键方法签名保持如下：

NewCredentialBackupTracker(cfg TrackerConfig) *CredentialBackupTracker
SetNow(now time.Time)
Enroll(e Enrollment) (Credential, error)
Observe(credentialID string, seq uint64, backupEligible, backupState bool) (Credential, error)
Classify(credentialID string) (Class, error)
Policy(tenant string, p TenantPolicy) error
Allow(tenant, credentialID, operation string) (Decision, error)
Revoke(credentialID string) error
RevokeUser(user string) int
Stats(user string) (UserStats, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 凭据标识、用户、租户或认证器标识空白时分别返回 ErrInvalidCredential、ErrInvalidUser、ErrInvalidTenant、ErrInvalidAuthenticator；同一凭据标识重复登记返回 ErrCredentialExists；备份资格为假却携带可备份状态返回 ErrInvalidTransition。
2. 每个用户的凭据数量受配额约束，超限返回 ErrUserQuota；吊销后的凭据不再占用配额，其它用户不受影响。
3. Classify 给出三档：资格为假一律是单设备档；资格为真且当前已备份是可同步档；资格为真但当前未备份是状态未知档；未知凭据返回 ErrCredentialUnknown，已吊销返回 ErrRevoked。
4. 备份资格一旦登记为不可备份，后续观察携带可备份标志返回 ErrEligibilityImmutable，状态与序号都不得改变；资格为真时备份状态可在已备份与未备份之间双向迁移，每次迁移刷新最近观察时间，资格为假时携带已备份状态返回 ErrInvalidTransition。
5. 观察按序号取最新，重复或倒退的序号返回 ErrStaleObservation，只累加忽略计数，不改变状态、序号与最近观察时间。
6. Allow 先判陈旧：距最近观察超过租户上限时拒绝，理由为 stale，且不区分凭据档位。
7. 单设备档凭据不受同步开关与操作白名单限制，可直接执行高风险操作；状态未知档一律拒绝，理由为 unknown。
8. 可同步档凭据在租户禁止同步时拒绝，理由为 sync_disabled；允许同步但操作不在白名单时拒绝，理由为 operation_denied。
9. Policy 要求操作列表非空、陈旧上限为正，否则返回 ErrInvalidPolicy，租户空白返回 ErrInvalidTenant；跨租户使用凭据返回 ErrTenantMismatch，租户没有配置策略返回 ErrPolicyMissing，操作名空白返回 ErrInvalidOperation；吊销写入墓碑，重复吊销返回 ErrAlreadyRevoked。
10. 并发观察同一凭据必须按序号取最新，最终状态只能来自最大序号；快照保留状态机、最近观察时间与吊销墓碑，恢复后判定不变，载荷损坏返回 ErrBadSnapshot。
11. 凭据在备份状态下完成高风险操作后又回到未备份状态时，必须降级该凭据并要求重新验证，不能沿用旧判定。
12. 认证器更换型号但沿用同一凭据标识时，应视为新凭据并要求重新登记，不得继承原备份资格。

硬性约束：观察、判定与吊销必须在同一临界区完成，并发观察只能让最大序号生效，吊销与判定不得交错出吊销后仍放行的窗口；快照必须原子读取，恢复要么全成要么全不成，重启后状态机、最近观察时间与墓碑不得漂移；每用户凭据配额与陈旧上限都是硬预算，不能靠重复登记或无限延后观察时间绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发观察与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
