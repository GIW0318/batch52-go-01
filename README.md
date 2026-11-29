# batch52-go-safety-sys2-03

- 模块路径：`gsb/batch52-go-safety-sys2-03`
- 包名：`task`
- 源文件：`fanotify_verdict_broker.go`
- 测试目录：`tests/`（`package task`）

## 题面

文件服务器升级后，一次临时解压把整机卡死十几秒，审计日志里能看到大量许可事件在同一时刻堆积；另一批事件则一直没有结论，等到操作超时才知道被默认拒绝了。排查发现结论缓存按路径建键，文件改名后旧结论还在命中，两个处理者之间也会互相读到对方的判断结果，重启过的处理者留下的在途事件则永远停在等待状态，调用方的读写请求就这样一直悬着，值班同学只能靠重启整台机器把队列清空。请在模块 gsb/batch52-go-safety-sys2-03 的 fanotify_verdict_broker.go 中修复 FanotifyVerdictBroker。

公开能力：NewFanotifyVerdictBroker(cfg BrokerConfig) *FanotifyVerdictBroker；SetNow(now time.Time)；RegisterHandler(h HandlerSpec) error；Submit(ev Event) (SubmitResult, error)；Pending(eventID string) (PendingEvent, bool)；Verdict(eventID, handlerID, verdict string) error；Expire() int；Result(eventID string) (string, bool)；Cache(key CacheKey, verdict string, ttl time.Duration) error；Lookup(key CacheKey) (string, bool)；InvalidateInode(mount string, inode uint64) int；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：1) 处理者标识重复返回 ErrDuplicateHandler，标识为空、前缀为空或最大并发非正返回 ErrInvalidHandler；2) 事件缺少挂载点、路径、索引节点或操作类型不认识时返回 ErrInvalidEvent；3) 多个处理者前缀都能匹配时按最长前缀派发，路径按目录分段比较，不能把相近前缀误判为同一目录；4) 没有任何处理者匹配的事件立即按默认动作收尾，并在结果里标明已裁决；5) 处理者在途事件达到上限后新事件排队，排队数超过 BrokerConfig.MaxQueuePerHandler 返回 ErrQueueFull，已裁决一件后队列里的事件必须立即补位；6) 每个事件只能有一个结论，重复回填返回 ErrAlreadyResolved，非本处理者回填返回 ErrHandlerMismatch，未知事件返回 ErrEventNotFound；7) 结论只接受 allow、deny、defer，其他取值返回 ErrInvalidVerdict，defer 只允许一次，再 defer 返回 ErrDeferExhausted，顺延长度取 BrokerConfig.DeferExtension；8) Expire 扫描超时事件并按默认动作收尾，重复调用不得二次收尾，超时后再回填同样返回 ErrAlreadyResolved；9) 缓存键包含处理者、挂载点、索引节点与操作类型，处理者之间不得互相命中；10) 缓存有效期超过 BrokerConfig.MaxCacheTTL 或键不合法时返回 ErrInvalidTTL、ErrInvalidCacheKey，过期条目查找必须落空；11) 同一索引节点被改写、改名或删除后，该节点上所有操作类型的缓存必须一次清空；12) 处理者进程重启后，它名下的在途与排队事件必须重新派发或按超时收尾，不能永久停在等待状态。

硬约束：同一索引节点在不同挂载点下不得共用缓存结论，挂载覆盖后旧的判定不能继续命中。Submit 与 Verdict 会被多路协程并发调用，单个事件的状态迁移必须原子，事件号不得重复。Snapshot 保存处理者配额、在途事件和结论缓存，Restore 后 Pending、Result 与 Lookup 的结果与快照前一致，负载损坏返回 ErrBadSnapshot。验收：go test ./... 的十五个用例全过，测试文件不得修改、跳过或按固定输入写死；超时收敛与并发派发请自行构造场景验证，只做本地实现。

## 运行

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
