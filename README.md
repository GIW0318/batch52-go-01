# batch52-go-game-av-03

- 模块路径：`gsb/batch52-go-game-av-03`
- 包名：`task`
- 实现文件：`edit_decision_list.go`
- 类型：`EditDecisionList`

## 题面

片子上线后，运营发现第三集开头黑屏半秒，第七集的转场把前后两个镜头各吃掉了十几帧；同一份时间线在剪辑软件里显示九分五十秒，导出却短了六帧，变速镜头的位置还整体前移。定位到 gsb/batch52-go-game-av-03 的 edit_decision_list.go，请修好 EditDecisionList，公开签名保持不变：NewEditDecisionList(EDLConfig) (*EditDecisionList, error)、Append(Clip) error、Insert(int, Clip) error、Remove(int) error、SetTransition(int, Transition) error、Splice(int) error、OutputFrameAt(int) (Placement, bool)、SourceAt(int) (SourceFrame, bool)、AudioFrameAt(int) (int, bool)、Duration() int、Validate() error、Placements() []Placement、ClipCount() int、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 时间线片段数上限必须为正，构造时固定空隙是保留还是收紧；非法配置整份拒绝。
2. 片段编号不能为空或纯空白，源出点必须大于源入点，速率分子与分母都必须为正，非法片段一律拒绝。
3. 片段数达到上限后再追加要报容量错误，时间线保持原状。
4. 变速片段的输出长度按源长度乘分母除以分子后向上取整，末帧取整后的差异要如实反映在片段占位上。
5. 转场附着在后一个片段上，重叠帧只在输出时间线上出现一次，后一片段的起点等于前一片段终点减去重叠帧数，总时长随之缩短。
6. 只允许非负的转场帧数，剪切不允许带帧数；转场不得超过相邻两片段较短者的一半，越界拒绝；第一个片段不接受入向转场。
7. 输出帧查询命中重叠区时归后一个片段所有，落在空隙或时间线之外返回不存在；帧号为负同样不存在。
8. 源帧换算按片段速率取整，输出帧先减去片段起点，再乘分子除以分母，最后加上源入点。
9. 在中间插入片段会重排其后所有片段的位置，索引越界拒绝；插入同样受片段数上限约束。
10. 删除片段时按构造时固定的策略处理：波纹删除把后面的片段整体前移；保留空隙时时间线总长不变，被删区间查询不到片段；Splice 无论策略如何都按波纹删除。
11. 校验按片段顺序返回第一个越界的片段编号与原因，不允许只给通用错误；健康时间线返回空。
12. 转场跨越片段边界时前后两段转场允许重叠，但两段重叠之和不得超过各自片段长度；变速片段的音频与视频入出点各自取整，允许相差一帧；空时间线的时长为零，任意帧查询都返回无片段而不是报错。

硬约束：追加、插入、删除与查询会被导播线程并发调用，布局计算不能读到只改了一半的片段表；片段数上限是硬顶，超限只能拒绝；快照要带片段表、转场与空隙策略，恢复后布局、时长与源帧换算与中断前一致。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发与重启恢复自己构造场景验证；只做本地实现。

## 运行方式

```
cd batch52-go-game-av-03
go test ./...
```

测试位于 `tests/test_edit_decision_list_test.go`，以 `impl "gsb/batch52-go-game-av-03"` 的方式导入本模块。
