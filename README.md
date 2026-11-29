# batch52-go-safety-sys-05

- 模块路径：`gsb/batch52-go-safety-sys-05`
- 包名：`task`
- 源文件：`clipboard_broker.go`

## 题面

远程桌面一上线，客服就把内部工单截图粘到了外部会话，富文本里的隐藏字段也跟着过去了；另一边大图粘贴直接把网关内存打满，锁屏后剪贴板里的密码还能被下一个会话粘出来，运维在审计日志里只看到一条被截断的粘贴记录，完全不知道原内容来自哪个会话。范围在 gsb/batch52-go-safety-sys-05 的 clipboard_broker.go，请修好 ClipboardBroker，签名保持：NewClipboardBroker() *ClipboardBroker、SetNow(time.Time)、RegisterSession(string, string) error、Open(string, Policy) (Channel, error)、Publish(string, Item) (Receipt, error)、Fetch(string, []string) (Item, error)、Subscribe(string, Sink) error、SetPolicy(string, Policy) error、Clear(string, string) error、Close(string) (Stats, error)、ChannelStats(string) (Stats, error)、Usage(string) (Usage, error)、Quarantine(Item, string) error、Quarantined() []Item、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 策略按方向、格式白名单与字节上限分别裁决，方向不合法、白名单为空或上限非正整条策略拒绝，不能退化成宽松默认，方向只接受入会话与出会话两种。
2. 未列入白名单的格式整条拒绝，不降级成纯文本，也不写入任何缓存。
3. 超出字节上限的内容按上限截断并标记不完整，接收方按不完整内容处理。
4. 图片与富文本保留来源标识，抓取时能带回来源，便于追溯，来源标识不能因为截断丢掉。
5. 同一会话只保留最近若干条，超过条目数淘汰最旧并计数，淘汰不能把刚发布的条目一起挤掉，计数值要能对上。
6. 会话切换或锁屏立即清空并作废在途条目，重连后不补发，清空原因要能被审计。
7. 跨租户复制一律拒绝，且不写入任何一方，双方用量都不增加，也不留审计缺口。
8. 每租户的通道数、条目数与字节数有上限，超出拒绝发布，不能先收后清。
9. 订阅在发布后收到同一条内容，接收方报错只计数，不阻塞发布也不回滚已存条目，投递顺序与发布顺序一致，通道内序号从 1 开始严格递增。
10. 关闭通道后发布与抓取都报通道已关闭，租户用量同步减少，重复关闭按已关闭处理。
11. 隔离区记录被拦截内容与原因，同一内容重复隔离报错。
12. 快照保存通道内容、策略、计数与隔离区，恢复后抓取结果与用量一致，通道序号继续递增不能回退。

硬约束：同一通道的并发发布序号必须唯一且递增，不能出现两张同一序号的回执；清空与发布并发时，清空前产生的在途条目只能整条丢弃，不能半条入库；每租户字节配额是硬顶，超限当场拒绝。快照与发布并发时不能拍到半条内容。

验收：go test ./... 15 个用例全过，测试不改、不跳过、不按固定内容写死；并发发布与会话切换自行验证；只做本地实现。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
