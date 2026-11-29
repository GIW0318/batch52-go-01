# batch52-go-game-render2-04

- 模块路径：`gsb/batch52-go-game-render2-04`
- 包名：`task`
- 文件名：`barrier_scheduler.go`
- 类型：`BarrierScheduler`

## 题面

<!-- PROMPT-START -->
换到延迟渲染管线后，同一条命令缓冲在两台机器上偶发花屏，抓帧显示颜色附件在通道切换时没有等到上一遍写完；跨队列的深度纹理偶尔整块发黑，队列族释放与获取的顺序也反了。问题在模块 gsb/batch52-go-game-render2-04 的 barrier_scheduler.go，类型 BarrierScheduler，需要把资源屏障推导、队列族转移与别名校验补齐。

调度器先登记本帧资源及其生命周期区间与读状态，各通道通过读、写调用记录自己对资源的使用；构建时按通道顺序推导：写后读插入一次状态转换，连续读不插屏障，写后写状态一致就合并、不一致才转换；通道确实切换队列时先释放再获取，所有权转移必须成对出现。构建结果按通道顺序、资源标识与屏障种类稳定排序，同一帧重复构建逐项一致。

公开接口：NewBarrierScheduler() *BarrierScheduler、Declare(res Resource, usage Usage) error、Read(passID, resID string) error、Write(passID, resID string, usage Usage) error、Build(passes []Pass) ([]Barrier, error)、Alias(a, b string) error、SetQueue(passID, queue string) error、Explain(resID string) ([]Reason, error)、Validate() ([]Issue, error)、Reset() error、SetMaxPasses(n int) error、SetMaxResources(n int) error、SetMaxAliasGroups(n int) error、Snapshot() ([]byte, error)、Restore([]byte) error。

要修的故障：
一、资源标识为空、生命周期首尾颠倒或读状态为空仍被登记。
二、重复登记同一资源时静默覆盖，旧生命周期的别名判定失效。
三、资源数与通道数没有上限，登记表无限增长。
四、读写引用了未声明的资源却照样生成屏障。
五、写后读没有插入状态转换，采样拿到上一帧内容。
六、连续两次读之间插入多余屏障，帧时间翻倍。
七、写后写状态相同也插屏障，屏障数量随通道数线性膨胀。
八、写后写状态不同却不转换，深度附件沿用颜色布局。
九、跨队列只生成获取没有释放，或释放与获取顺序颠倒。
十、通道没列进构建顺序时静默跳过它的使用记录。
十一、别名按半开区间判定，首尾相接的资源被当成可以复用。
十二、构建结果顺序随映射遍历变化，重启后校验和对不上。

硬约束：连续两次读之间即使 usage 标记不同也不插屏障，以首次读的状态为准；别名资源的生命周期按声明区间闭区间判定，首尾相接视为重叠并拒绝；跨队列转移只在通道确实切换队列时生成，同队列内的 usage 变化不生成释放与获取对。构建必须原子，读方看到的是完整的一帧屏障表；快照保留声明表与别名关系，恢复后重新构建与恢复前逐项一致。

验收：go test ./... 的 15 条用例全过，测试不许改、不许跳过、不许按固定输入写死；并发读表与快照恢复自行验证；只做本地实现。
<!-- PROMPT-END -->

## 运行

```bash
go test ./... -count=1
```
