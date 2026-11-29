# batch52-go-safety-auth2-05 / introspection_cache_guard

模块路径：`gsb/batch52-go-safety-auth2-05`
包名：`task`
实现文件：`introspection_cache_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth2-05` 导入实现）

## 题面

周六凌晨，网关侧出现两类矛盾告警：一批访问令牌在自省服务抖动的那几分钟里被反复回源，回源量涨四十倍，最后自省服务自己被打挂；另一批令牌明明在本地吊销名单里，缓存却还按旧结论放行，直到五分钟有效期结束才失效。运维还发现，某些用户重新签发令牌后摘要没变但受众从门户换成了开放接口，缓存依然命中旧结论；同时负缓存把无效令牌存了一小时，占掉大半条目。现在把自省结论的缓存闸门收拢到模块 gsb/batch52-go-safety-auth2-05 的 introspection_cache_guard.go，包名 task，类型 IntrospectionCacheGuard，用例经 gsb/batch52-go-safety-auth2-05 导入。

关键方法签名保持如下：

NewIntrospectionCacheGuard(cfg GuardConfig) *IntrospectionCacheGuard
SetNow(now time.Time)
SetUpstream(fn func(token, audience string) (Verdict, error))
SetTTL(tokenType string, d time.Duration) error
Introspect(token, audience string) (Verdict, error)
Lookup(token, audience string) (Verdict, bool)
InvalidateByToken(token string) int
BumpEpoch(scope, id string) (uint64, error)
Stats() Stats
Sweep(now time.Time) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 令牌或受众空白时分别返回 ErrInvalidToken 与 ErrInvalidAudience，未配置上游返回 ErrNoUpstream；判定只在通过这三项校验后才允许回源。
2. 首次未命中回源后按令牌摘要与受众归档，返回值带摘要、受众、签发方、客户端、主体、是否有效、到期时间、缓存截止与来源；再次判定直接命中缓存且来源为 cache。
3. 令牌类型按令牌首个点号之前的片段识别；SetTTL 为该类型设置缓存上限，类型空白返回 ErrInvalidTokenType，时长非正返回 ErrInvalidTTL；实际缓存截止取类型上限与令牌自身到期时间中较小者。
4. 无效结论只做短负缓存，缓存截止取负缓存窗口与令牌到期时间中较小者，并计入负缓存占用；负缓存过期后必须重新回源。
5. InvalidateByToken 按令牌摘要立即清掉全部受众的条目并返回条数，未命中返回零；BumpEpoch 按签发方或客户端推进吊销纪元并返回新值，作用域不是签发方或客户端返回 ErrInvalidScope，标识空白同样返回 ErrInvalidScope；旧纪元条目在下次判定时必须回源。
6. 缓存按签发方分片并受总条目上限约束，满时优先淘汰纪元最旧的条目，而不是最新写入的活跃令牌；每次淘汰计入淘汰计数。
7. Stats 输出条目数、负缓存条目数、命中数、未命中数、回源次数、合并等待次数、淘汰数与连续失败数。
8. 同一令牌同一受众的并发未命中只能触发一次回源，其余等待同一结果，合并等待次数单独计数。
9. Sweep 清理已过缓存截止的条目并返回条数，清理后正负缓存占用都归零。
10. 快照保留纪元水位、条目表与负缓存摘要，恢复后旧纪元仍判定为过期、负缓存仍按原截止时间生效；载荷损坏返回 ErrBadSnapshot 且不得破坏当前缓存。
11. 上游连续超时达到阈值后应返回不可判定并停止放大回源，不能把缓存中的有效结论无限续期。
12. 同一用户重新签发后令牌摘要相同但受众变化时，缓存键必须包含受众，不能命中旧结论。

硬性约束：未命中、回源与写缓存必须在同一临界区协调，同一令牌同一受众的并发请求只能有一次回源，后到者不得看到半成品条目；BumpEpoch 与判定必须线性化，推进纪元之后的判定不得复用旧纪元结论；快照必须原子读取，恢复要么全成要么全不成，重启后纪元水位与负缓存截止时间不得漂移；总条目上限与负缓存条目上限都是硬预算，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发回源与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
