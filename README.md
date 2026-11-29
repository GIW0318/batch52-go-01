# batch52-go-data-crawl-01 / session_jar_rotator

模块路径：`gsb/batch52-go-data-crawl-01`
包名：`task`
实现文件：`session_jar_rotator.go`
用例目录：`tests/`

## 题面

周五凌晨采集集群的巡检曲线断崖式下滑：同一批账号在两个站点之间被反复踢出登录，值班同学重启任务后，原本还能复用的会话状态一夜之间全没了；另一个站点只挂了两个罐，整站的租借却一起排队，后面所有任务都在等冷却结束；更麻烦的是走 8080 端口的任务拿到了 443 端口的会话，登录态直接错配。范围锁定在模块 `gsb/batch52-go-data-crawl-01` 的 `session_jar_rotator.go`，包名 `task`，类型 `SessionJarRotator`，测试经 `gsb/batch52-go-data-crawl-01` 导入。

关键方法签名保持如下：

NewSessionJarRotator(cfg RotatorConfig) *SessionJarRotator
SetNow(now time.Time)
Upsert(site string, spec JarSpec) (JarView, error)
Lease(site string, scope Scope) (Lease, error)
Renew(lease Lease) (Lease, error)
Release(lease Lease, ok bool) error
PutKey(lease Lease, key, value string) error
Keys(lease Lease) (map[string]string, error)
Invalidate(site, jarID string) error
Jar(site, jarID string) (JarView, bool)
Stats(site string) (SiteStats, error)
Purge() int
ScopeMatches(jar, want Scope) bool
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 站点标识为空白返回 `ErrSiteRequired`，罐标识为空白返回 `ErrJarRequired`，作用域主机为空白返回 `ErrInvalidScope`，被拒绝的写入不得留下任何罐。
2. 同一站点同一罐标识重复写入按覆盖处理并重置该罐的键、失败计数与租借状态；该罐正在被租借时返回 `ErrJarLeased`。
3. 站点罐数达到上限时必须淘汰最久未使用且空闲、未冷却的罐；没有可淘汰对象返回 `ErrSiteFull`，不得为了腾位改写租借中的罐。
4. 作用域匹配要求主机相同或待请求主机是罐主机的子域，后缀必须落在点号边界上，`badexample.com` 不能匹配 `example.com`；安全标记必须一致；端口不同视为不同作用域，不许互相借用。
5. 租借按上次使用时间升序挑选，时间相同按罐标识升序；已租出、冷却中、已过期或作用域不符的罐都不参与，候选为空返回 `ErrNoJar`。
6. 同一罐同一时刻只能发给一个任务；`Renew` 沿用原令牌并重新计时，令牌对不上返回 `ErrLeaseNotFound`。
7. 释放时报告失败会累加该罐与站点的连续失败数；罐的连续失败达到上限后进入冷却，冷却期内不可租借，冷却结束重新参与轮换；成功释放把两个计数清零。
8. 站点连续失败达到上限进入观察态，此时仍允许租借但只放行一个罐，第二个租借请求返回 `ErrSiteObserved`，观察态由一次成功释放解除。
9. 单罐键值条数达到上限后写入新键要淘汰最久未用的键，覆盖已有键不增加条数；租约已释放时取键返回 `ErrLeaseNotFound`。
10. `Purge` 清理已过期且未被租借的罐并返回条数，正在租借的罐即使过期也不得删除。
11. 租借 TTL 到期而持有者仍在工作时，该罐先标记为不可再借，等持有者释放后再决定是否作废，等待期内的续期请求按过期处理。
12. 快照保存每个罐的作用域、剩余寿命、失败计数、键顺序与租借令牌，恢复后仍能按原令牌续期与释放；载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前台账。

硬性约束：同一站点的写入、淘汰、租借、释放与冷却推进必须在同一临界区完成，并发租借不能把同一个罐发给两个任务；快照必须原子读取，恢复要么全成要么全不成；站点罐数、单罐键数、租借 TTL 与冷却时长都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发租借与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
