# batch52-go-safety-net-05

模块路径：`gsb/batch52-go-safety-net-05`；包名：`task`；核心类型：`RadiusRequestGuard`；实现文件：`radius_request_guard.go`；测试目录：`tests/`。

## 题面

计费系统上周开始对同一批接入请求重复出账：某台 NAS 的用户只登录了一次，账单上却出现两条相同的会话；另一台 NAS 升级固件后，带 Message-Authenticator 的请求全部被判为不可信，不带该属性的请求反而照常放行；代理链路里还出现过请求绕回上一级仍被继续转发，最后停在半路无人应答。问题落在模块 gsb/batch52-go-safety-net-05 的 radius_request_guard.go，包名 task，类型 RadiusRequestGuard，测试经 gsb/batch52-go-safety-net-05 导入。

关键方法签名保持如下：

NewRadiusRequestGuard() *RadiusRequestGuard
SetNow(now time.Time)
RegisterClient(nasID string, secret string, opts ClientOptions) error
Client(nasID string) (ClientOptions, bool)
Verify(req Request) (Decision, error)
Handle(req Request) (Response, error)
Reserve(id string, ttl int64) error
Complete(id string, resp Response) error
LoopState(req Request) (LoopInfo, error)
SetProxyPolicy(policy ProxyPolicy) error 与 ProxyPolicy() ProxyPolicy
Stats(nasID string) (Statistics, error)
Snapshot() ([]byte, error) 与 Restore(data []byte) error

需要修好的行为：

1. RegisterClient 对空白 NAS 标识、空白共享密钥、负数计量单位一律返回 ErrInvalidClient，且不得留下半条登记；同一 NAS 重复登记返回 ErrClientExists；Client 返回登记副本，未知 NAS 返回 false。

2. Verify 遇到未登记 NAS 返回 ErrUnknownClient；源地址空白返回 ErrInvalidRequest。共享密钥按 NAS 隔离，用另一台 NAS 的密钥算出的认证器必须返回 ErrBadAuthenticator。

3. 请求认证器按 Code、Identifier、两字节大端长度、十六字节零认证器、属性序列与共享密钥依次拼接后取 MD5，长度含二十字节头和全部属性；与实际认证器不一致返回 ErrBadAuthenticator，判定前不得写入计数，也不得占用去重表。

4. 登记项要求 Message-Authenticator 时，缺少该属性返回 ErrMissingMessageAuthenticator；属性存在但长度不是十六字节或校验不通过返回 ErrBadMessageAuthenticator；未要求时属性若存在也必须校验。

5. Message-Authenticator 以共享密钥为键做 HMAC-MD5，覆盖 Code、Identifier、长度、请求认证器字段与属性序列，计算前把该属性自身的十六字节值置零，属性顺序与原始字节不得重排。

6. LoopState 按属性顺序取出全部 Proxy-State，返回跳数、上限与状态值副本；没有代理状态时跳数为零，未设置策略时上限为 8。

7. 代理链出现重复 Proxy-State 或跳数超过上限时返回 ErrProxyLoop，不能只按跳数截断后继续放行。

8. Handle 先完成认证与环路判定，通过的请求返回 CodeAccessAccept，回显 Identifier 与源地址，按登记项计量单位累加 ChargedUnits，并计入接受数。

9. 同一 Identifier 与源地址在重传窗口内只处理一次，重复请求返回首次应答，不重新计费；并发到达时先占位者处理，其余等待或取首次应答。

10. Reserve 对空白标识或非正 TTL 返回 ErrInvalidReservation；同一标识在有效期内再次占位返回 ErrDuplicateRequest，到期时刻起可以重新占位。

11. Complete 只能完成已占位且未完成的标识，未知标识或重复完成返回 ErrUnknownRequest；SetProxyPolicy 的 MaxHops 非正返回 ErrInvalidProxyPolicy。

12. 快照要保留 NAS 登记与密钥、占位标识及其原始到期时刻、已完成应答、代理策略与统计；恢复要么全成要么全不成，载荷损坏返回 ErrBadSnapshot，当前台账不得被破坏。恢复后未完成占位按原到期时刻继续生效，已计量单位不得回退。

硬性约束：同一 NAS 与 Identifier 的占位、完成与计数必须在同一临界区完成，并发请求不得让同一标识被处理两次；快照必须原子读取，恢复要么全成要么全不成，重启后未完成占位与已计量单位不得回退；重传窗口、TTL 与代理跳数都是硬上限，超出只能拒绝，不能截断后放行。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发占位与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

在包目录执行：

```
go test ./...
```

需要重复运行时加 `-count=1`：

```
go test ./... -count=1
```

测试位于 `tests/test_radius_request_guard_test.go`，通过 `gsb/batch52-go-safety-net-05` 导入实现包。
