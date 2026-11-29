# batch52-go-safety-auth2-02 / saml_artifact_vault

模块路径：`gsb/batch52-go-safety-auth2-02`
包名：`task`
实现文件：`saml_artifact_vault.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth2-02` 导入实现）

## 题面

周一上午，某高校统一身份网关被投诉：一名学生在图书馆电脑点开一次应用，浏览器刷新后同一张工件被换出两次，第二个应用也拿到了完整断言；另一名员工在自助门户误按后退，工件早已过期一小时，网关仍把它当成待解析状态反复提示重试。运维还发现，某个签发方批量导入把桶塞满之后新签发全部失败，可桶里躺着一堆过期半个月没清理的条目；另一次负载均衡把消费请求打到旧节点，节点按旧签发方比对，直接把工件判成了别人的。现在把工件的签发、兑换与回收收拢到模块 gsb/batch52-go-safety-auth2-02 的 saml_artifact_vault.go，包名 task，类型 SamlArtifactVault，用例经 gsb/batch52-go-safety-auth2-02 导入。

关键方法签名保持如下：

NewSamlArtifactVault(cfg VaultConfig) *SamlArtifactVault
SetNow(now time.Time)
Issue(issuer, acs, requestID, assertionID, subject string) (Artifact, error)
BindRequest(artifactID, requestID string) error
Resolve(artifactID, issuer, acs string) (Assertion, error)
Peek(artifactID string) (ArtifactState, bool)
Discard(artifactID string) error
Stats(issuer string) (IssuerStats, error)
Reap(now time.Time) (ReapReport, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 签发方空白返回 ErrInvalidIssuer；消费地址不是 https 绝对地址返回 ErrInvalidACS；断言标识或主体空白返回 ErrInvalidAssertion；这些拒绝都不得占用桶容量。
2. 工件标识必须以 SAML2 类型前缀生成，工件类型、签发方、消费地址、请求标识、摘要与到期时间在签发时一并绑定；摘要取断言标识的十六进制摘要，长度三十二字节。
3. 容量按签发方独立计桶，桶内未兑付且未过期的工件数达到上限时返回 ErrIssuerCapacity，不得驱逐任何未过期条目腾位；其它签发方不受影响。
4. 解析前先校验工件类型与归属：非 SAML2 前缀返回 ErrArtifactType，未知工件返回 ErrArtifactUnknown；签发方或消费地址与登记不一致时分别返回 ErrIssuerMismatch 与 ErrACSMismatch，拒绝时不消耗工件，随后用正确参数仍可成功解析。
5. 未绑定请求标识的工件解析时返回 ErrRequestIDRequired；绑定请求标识只允许一次，已有请求标识时返回 ErrRequestAlreadyBound，空白标识返回 ErrRequestIDRequired。
6. 成功解析返回唯一一份断言，含断言标识、主体、摘要与剩余有效期，并把工件转为已兑付；同一工件再次解析返回 ErrArtifactRedeemed，且不得带出任何断言字段。
7. 工件自身有效期届满后解析返回 ErrArtifactExpired；Peek 不消耗工件，只返回待解析、已兑付或已过期三种状态与剩余时间，剩余时间为负时归零。
8. 并发解析同一工件只能有一个成功者，其余全部得到 ErrArtifactRedeemed 且断言字段为空。
9. Reap 清理已过期且未兑付的条目并返回过期数量与剩余条目数，已兑付墓碑不参与过期统计；清理后桶容量应当释放。
10. 快照保留工件表、已兑付墓碑与桶占用，恢复后已兑付工件仍按已兑付处理，未兑付工件仍可解析；载荷损坏返回 ErrBadSnapshot 且不得破坏当前表。
11. 时钟回拨使当前时间早于签发时间时，解析应返回 ErrArtifactNotYetValid 并保留条目，等有效期窗口重新覆盖后再允许解析。
12. 已兑付墓碑只保留摘要，超过保留窗口后同一工件号再次出现必须判为未知，不得按重放处理。

硬性约束：解析与兑付必须在同一临界区完成，并发解析不得让同一工件被兑付两次，落败方不得带出断言；快照必须原子读取，恢复要么全成要么全不成，重启后墓碑与桶占用不得漂移；每签发方桶容量与墓碑保留数量都是硬上限，不能靠驱逐未过期条目或无限保留墓碑绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发兑换与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
