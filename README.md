大促直播间的消息延迟从两百毫秒涨到十几秒，运营发现某个卡住的消费者把整条主题拖慢，断线重连后还会重复收到已经确认过的通知；另一些订阅因为过滤条件没命中，序号却像被吞掉一样对不上。请在模块 `gsb/batch52-go-app-server-03` 的 `subscription_fanout_hub.go` 中修复 `SubscriptionFanoutHub`，包名 `task`，测试通过 `gsb/batch52-go-app-server-03` 导入。

关键签名：

```go
NewSubscriptionFanoutHub() *SubscriptionFanoutHub
CreateTopic(name string) error
Subscribe(topic, consumer string, filter Filter) (SubID, error)
Unsubscribe(id string) error
Publish(topic string, ev Event) (int, error)
Poll(id string, max int) ([]Event, error)
Ack(id string, seq int64) error
Resume(id string, from int64) error
BufferStat(id string) BufferStat
SetBuffer(n int) error
SetRetention(n int) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `CreateTopic` 拒绝空白名称并返回 `ErrInvalidTopic`，同一名称重复创建返回 `ErrTopicExists`。
2. `Subscribe` 要求主题已存在、消费者非空白，否则分别返回 `ErrUnknownTopic` 与 `ErrInvalidConsumer`；每个订阅拥有独立标识与独立缓冲。
3. 主题按发布顺序分配单调递增序号，序号从 1 开始且只在主题内递增；过滤器只决定是否投递，未命中过滤器的事件同样占用序号。
4. 每个订阅的缓冲容量由 `SetBuffer` 统一设定；缓冲已满时丢弃该订阅最旧的事件并推进它的游标，被丢弃的那一段不能靠续传找回。
5. `Poll` 按序号顺序取出缓冲内的事件并推进游标，单次最多取请求条数；请求条数非正返回 `ErrInvalidLimit`，未知订阅返回 `ErrUnknownSub`。
6. `Ack` 只推进已消费水位，不删除主题日志，也不影响其他订阅；确认位置小于零或超过当前游标返回 `ErrInvalidAck`，回退确认同样拒绝。
7. `Resume` 从给定序号开始重新投递，允许重放已经轮询过的事件；起点非正或超过主题最新序号返回 `ErrInvalidResume`。
8. 续传起点早于主题保留窗口时，从窗口内最旧事件开始并在缓冲状态里标记截断，不得返回空结果。
9. 主题日志只保留最近若干条，超出保留条数时淘汰最旧事件；被淘汰事件不得再出现在新的续传结果里。
10. `Unsubscribe` 删除订阅后，该标识的轮询与确认都返回 `ErrUnknownSub`，后续发布也不得再向它投递。
11. `SetBuffer` 与 `SetRetention` 拒绝小于 1 的取值，分别返回 `ErrInvalidBuffer` 与 `ErrInvalidRetention`；缓冲与保留条数都是硬上限。
12. `Stats` 汇总主题数、订阅数、发布数、命中投递数与被过滤次数；`Snapshot` 覆盖主题序号、保留日志、订阅过滤条件、缓冲、游标与确认水位，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且保留原状态。

硬约束：发布、轮询、确认、续传与退订共用同一临界区，序号分配与缓冲写入必须原子，任何一次轮询只能看到完整事件；每订阅缓冲与每主题保留条数都是硬顶，不允许无限追加；快照必须一次性读取，恢复要么全成要么全不成；服务重启后凭快照继续按序号投递，已确认水位不得倒退。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；慢消费者背压与重启续传请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-app-server-03`；包名：`task`；实现文件：`subscription_fanout_hub.go`；测试文件：`tests/test_subscription_fanout_hub_test.go`。
