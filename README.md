# batch52-go-infra-cloud-05 / config_revision_roller

模块路径：`gsb/batch52-go-infra-cloud-05`
包名：`task`
实现文件：`config_revision_roller.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-cloud-05` 导入实现）

## 题面

配置平台的自动化这周连着出了三次事故：同一份配置被流水线反复发布，修订号涨了几百条而内容一字未变，按条数保留的窗口被同内容修订冲光，真要回滚时旧版本已经没了；另一个团队回滚之后，头部指针被指回旧号，后续发布与旧号混在一起，消费者按号拉取时拿到乱序内容；还有服务钉扎在某个修订上，重启时发现该修订已被回收，配置拉不下来只能带默认值启动。复盘确认，内容去重、钉扎保护和旧修订回收三件事一直没有统一口径。问题落在模块 gsb/batch52-go-infra-cloud-05 的 config_revision_roller.go，包名为 task，类型 ConfigRevisionRoller，测试经 gsb/batch52-go-infra-cloud-05 导入。

关键方法签名保持如下：

NewConfigRevisionRoller(cfg RollerConfig) *ConfigRevisionRoller
Publish(key string, data []byte) (Revision, error)
Head(key string) (Revision, bool)
Get(key string, rev int) (Revision, error)
Pin(consumer, key string, rev int) error
Unpin(consumer, key string) error
Rollback(key string, rev int) (Revision, error)
Prune(key string, keep int) (int, error)
Consumers(key string) []Pin
Diff(key string, a, b int) ([]Change, error)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. Publish 对空白键返回 ErrInvalidKey，对空载荷返回 ErrEmptyPayload，超过配置的载荷上限返回 ErrPayloadTooLarge；失败的发布不得产生修订。
2. 修订号按配置键单调递增，从一开始，不同键各自编号，互不影响。
3. 内容摘要相同的重复发布不产生新修订，返回已有修订号并保留原发布时间。
4. Head 返回当前最新修订与存在标记；Get 按修订号返回历史修订，修订不存在返回 ErrRevisionNotFound。
5. Pin 对空白消费者返回 ErrInvalidConsumer，修订不存在返回 ErrRevisionNotFound；同一消费者在同一键上重复钉扎按最后一次覆盖，不产生两条钉扎记录。
6. Unpin 移除钉扎，未钉扎时返回 ErrPinNotFound；Consumers 按消费者升序返回该键的全部钉扎。
7. 回滚以旧修订的内容生成一个新修订，修订号继续递增，历史修订号保持单调，不能把头部指回旧号。
8. Prune 只接受正数，非正返回 ErrInvalidKeep；只删除未钉扎且超出保留条数的旧修订，返回实际删除的条数。
9. 被消费者钉扎的修订即使超出保留条数也不参与回收，回收数量按实际删除计；已删除的修订再查询返回 ErrRevisionNotFound。
10. Diff 按行比较两个修订，行号从一开始，只输出新增、删除与修改三类变化，未变化的行不出现；任一修订不存在返回 ErrRevisionNotFound。
11. 发布与钉扎可以并发，读取头部要么看到旧修订要么看到新修订，不出现中间态；快照保留修订序列、内容摘要、发布时间与钉扎关系，恢复后 Head 与 Get 结果一致，载荷损坏返回 ErrBadSnapshot；Stats 汇总键数、修订总数与钉扎数。

硬性约束：发布、去重与修订号分配必须在同一临界区内完成，并发发布同一键不得产生两个相同修订号，也不得在摘要相同的并发发布里建出两条修订；快照必须原子读取，恢复要么全成要么全不成，重启后钉扎关系与修订时间不得丢失；单键修订条数、单键钉扎数与载荷长度都有硬上限，超限返回错误而不是无限追加。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发发布与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
