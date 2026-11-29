# batch52-go-game-av2-01 自适应音乐分层片段排期

模块路径 `gsb/batch52-go-game-av2-01`，包名 `task`，实现文件 `music_segment_sequencer.go`，测试位于 `tests/test_music_segment_sequencer_test.go`。

## 题面

<!-- prompt:start -->
战斗与探索两条音乐上线后，玩家反馈切场景时有明显硬切：探索铺底在战斗鼓点进来的同一帧被掐断，尾音直接消失；有人把战斗强度来回拉了几次，音乐层在小节中间乱跳；连续放两次处决音效之后，主乐句回来的位置比原来早了半拍，越打越乱。问题集中在 gsb/batch52-go-game-av2-01 的 music_segment_sequencer.go，类型 MusicSegmentSequencer，现有实现的编排状态机与边界判断都要按下面的口径重做。

调用方已经固定使用这些入口：NewMusicSegmentSequencer(sampleRate int) *MusicSegmentSequencer、SetBarGrid(g BarGrid) error、LoadTheme(t Theme) error、Play(themeID string, at int64) error、SetIntensity(themeID string, v float64) error、QueueStinger(s Stinger) error、Advance(samples int64) ([]Command, error)、MuteLayer(themeID, layer string, muted bool) error、Status() Status、LayerPhase(themeID, layer string) int64、Snapshot() ([]byte, error) 与 Restore([]byte) error。Advance 返回左闭右开区间 [当前时钟, 当前时钟加 samples) 内按样本位置升序排列的命令，命令要带种类、主题、层、样本位置与增益。

需要落实的行为与边界如下：

1. 小节网格的拍数或每拍样本数非正时返回 ErrInvalidGrid；主题上限四条、单主题层上限四层，超限分别返回 ErrThemeLimit、ErrLayerLimit，不许静默丢弃。
2. 主题标识为空、层名为空或没有层的主题返回 ErrInvalidTheme；标识重复返回 ErrDuplicateTheme。
3. Play 把主题起点对齐到不早于请求位置的下一个小节边界；位置为负或早于当前时钟返回 ErrInvalidPosition；未知主题返回 ErrThemeNotFound。
4. 主题起播时按当前强度点亮门槛不高于强度的层，同一边界先发主题进入，再逐层发层开。
5. 强度只决定目标层集合，实际层起停落在当前时钟之后的下一个小节边界并一次执行完，同一个小节内不再追加层切换。
6. 切主题时旧主题在当前边界先收到淡出命令，经过配置的收尾小节数之后才收到结束命令；新主题在同一界进入，不允许硬切。
7. stinger 队列上限三条；标识为空、长度非正、层不存在分别返回 ErrInvalidStinger、ErrUnknownLayer，队列满返回 ErrStingerQueueFull。
8. stinger 在下一个边界抢占主主题输出，按自身长度结束并发出结束命令，主主题继续推进，不重置小节相位。
9. 静音层在下一个边界发出层停，取消静音发出层开并从当前相位继续；未知层返回 ErrUnknownLayer。
10. 强度在两个档位之间反复抖动时，一个小节只取一次目标层集合，小节内部不再改变目标层。
11. 推进长度必须为正，零或负数返回 ErrInvalidAdvance 且时钟不变；样本只能用整数累计，分多次小步推进与一次推进到同一位置时小节号与小节内位置必须逐样本一致，长时间运行不得漂移。

硬约束：同一实例的 Play、SetIntensity、QueueStinger、MuteLayer 与 Advance 只允许一个写者，命令按样本位置稳定排序；快照要保存时钟、当前主题、各层相位、待执行切换与 stinger 队列，恢复后继续推进产生的命令序列与未中断时完全相同；主题、层与队列容量都是硬上限。

验收口径：go test ./... 的 15 条用例必须全过，测试不得修改、跳过或按固定输入写死；重启恢复与长时间推进自行验证；只做本地实现，不引入第三方库。
<!-- prompt:end -->

## 运行方式

```bash
cd D:/CC-领域专项/工作区/batch52-go/batch52-go-game-av2-01
go test ./...
```
