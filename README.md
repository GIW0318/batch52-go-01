周五傍晚的促销灰度出了岔子：入口层把新版本权重从一成抬到五成后，老用户刷新页面被甩到新版本，购物车会话当场清空；值班回滚到上一个版本，权重是回来了，可一部分用户的粘性会话被一并清掉，另一部分仍停在新版本上，客服同时收到两类投诉。请在模块 `gsb/batch52-go-infra-cloud2-01` 的 `ingress_canary_ledger.go` 中修复类型 `IngressCanaryLedger`，包名 `task`，测试经 `gsb/batch52-go-infra-cloud2-01` 导入。

关键签名：

```go
NewIngressCanaryLedger(cfg Config) *IngressCanaryLedger
SetNow(now int64)
Define(service string, revisions []Revision) error
SetWeight(service, revision string, weight int) error
Route(service, key string) (Revision, error)
Record(service, revision string, outcome Outcome) error
Rollback(service string, to string) error
State(service string) (State, error)
Counts(service, revision string) (OutcomeCounts, error)
Session(service, key string) (StickySession, bool)
ExpireSessions(now int64) int
Remove(service string) error
Services() []string
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 服务名与版本名必须非空，空白服务返回 `ErrInvalidService`、空白版本返回 `ErrInvalidRevision`；版本列表为空返回 `ErrNoRevisions`，同名版本重复返回 `ErrDuplicateRevision`，被拒绝的定义不得留下半个服务。
2. 权重是整数千分比，单版本取值范围 0 到 1000，越界返回 `ErrWeightRange`；同一服务全部版本权重之和超过一千返回 `ErrWeightSum`，拒绝时保留原有台账不动。
3. `SetWeight` 只接受已定义的服务与版本，未知服务返回 `ErrUnknownService`、未知版本返回 `ErrUnknownRevision`，调整后的合计仍受一千约束；`State` 给出的逐版本权重按名称升序稳定输出，并带出权重合计。
4. 路由键为空白返回 `ErrInvalidKey`，长度超过配置上限返回 `ErrKeyTooLong`；首次路由的键要建立粘性会话，过期时刻为当前逻辑时刻加配置的存活期；同一服务同一组权重下，同一个键反复 `Route` 必须得到同一个版本。
5. 新键按一致性哈希落进权重区间，固定的一批键在六百与四百的权重下两个版本都要分到键，且大权重版本分到的键明显更多。
6. `Record` 只接受 `success` 与 `failure`，其他取值返回 `ErrUnknownOutcome`；`Counts` 按服务与版本给出两类计数，未知服务或版本报错。
7. 权重调整只影响新键，已经建立粘性的键在会话过期前继续路由到原版本，不因权重变化被搬走。
8. 某个版本权重归零后不再接收新键，但绑定该版本且尚未过期的在途会话仍要能完成路由，不能直接报错。
9. `Rollback` 在目标版本不存在时返回 `ErrRollbackTarget`；成功回滚要把目标版本权重置为一千、其余版本归零并同步整理粘性表，重复回滚同一目标不再产生变化。
10. 回滚必须是一个原子动作：权重与粘性表要么一起换过去，要么全部保持原样，中途失败不得留下权重已改而粘性表未改的中间态。
11. `ExpireSessions` 删除过期时刻不晚于给定时刻的会话并返回条数，未过期会话不受影响；服务数、单服务版本数、粘性键总数与单键长度都受配置硬顶约束，越限返回 `ErrTooManyServices`、`ErrTooManyRevisions` 等明确错误。
12. `Snapshot` 保存逐版本权重、计数、粘性键与过期时刻；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot`，恢复后按原权重路由同一个键仍得到同一版本。

硬约束：权重调整、路由读取、回滚与计数共用一把读写锁，并发路由不得看到半更新的权重；快照必须原子读取，恢复要么全成要么全不成；粘性键数量与单键长度是硬顶，不能靠无限追加绕过。

验收：在包目录执行 `go test ./...`，现有用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发路由与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-infra-cloud2-01`，包名 `task`，实现文件 `ingress_canary_ledger.go`。
