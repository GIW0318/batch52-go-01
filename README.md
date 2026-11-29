# batch52-go-game-av2-03 三维音源遮挡衰减与射线预算

模块路径 `gsb/batch52-go-game-av2-03`，包名 `task`，实现文件 `spatial_audio_occluder.go`，测试位于 `tests/test_spatial_audio_occluder_test.go`。

## 题面

<!-- prompt:start -->
洞穴关卡上线后，声音团队收到两类反馈：隔着石壁的怪叫声依然贴着耳朵，完全听不出方位；而走到柱子后面时，同一个音源又突然闷到底，像被人捂住了喇叭。性能同学还发现，远处几十个小音源把每帧射线预算吃光，近处脚步的遮挡结果反而整帧不变。最难受的是听者快速转身时，低通截止频率一帧之内从两万赫兹掉到几百赫兹，耳机里出现明显的拉扯声。落点在 gsb/batch52-go-game-av2-03 的 spatial_audio_occluder.go，类型 SpatialAudioOccluder，现有着色遮挡计算与预算分配都要按下面的口径重做。

调用方固定使用这些入口：NewSpatialAudioOccluder() *SpatialAudioOccluder、SetListener(pos Vec3, forward Vec3) error、AddSource(id string, pos Vec3, radius float64) error、MoveSource(id string, pos Vec3) error、SetMaterial(id string, m Material) error、AddOccluder(id string, box Box, materialID string) error、SetRayBudget(n int) error、SetSmoothing(alpha float64) error、Query(sourceID string) (Occlusion, error)、Batch(ids []string) (map[string]Occlusion, error)、Reset() error、Snapshot() ([]byte, error) 与 Restore([]byte) error。

需要落实的故障与边界：

1. 听者朝向为零向量时返回 ErrInvalidListener；合法位置与朝向量都要接受，后续查询以听者到音源的线段为准。
2. 音源标识为空、半径为非正返回 ErrInvalidSource，重复标识返回 ErrSourceExists，超过 32 条返回 ErrSourceLimit。
3. 材质标识为空、衰减不在零到一之间、参考厚度非正返回 ErrInvalidMaterial，超过 8 种返回 ErrMaterialLimit。
4. 遮挡体最小角大于最大角返回 ErrInvalidOccluder，材质不存在返回 ErrUnknownMaterial，标识重复返回 ErrOccluderExists，超过 16 个返回 ErrOccluderLimit。
5. 射线预算只接受 1 到 64，越界返回 ErrInvalidBudget，不允许用零预算关闭遮挡。
6. 一条射线命中一个遮挡体时，衰减按穿过的厚度折算：材质衰减乘厚度再除以参考厚度，结果封顶一；低通截止从两万赫兹按衰减线性压到五百赫兹，音量等于一减衰减。
7. 一条射线命中多个遮挡体时取衰减最强的一层，不做累乘；同一音源被两个等强遮挡体命中时，取登记较早的那个，不加深也不叠加。
8. 每次 Query 或 Batch 记一帧；遮挡结果按固定时间常数平滑，平滑系数只接受大于零且不超过一，第一帧只走一半，不能一帧跳到底；音源移动超过十个世界单位视为瞬移，直接重置平滑，下一帧就取新目标。
9. 每帧按距离与标识给音源分配射线预算，超预算的音源沿用上一帧结果并标记为陈旧；陈旧超过允许帧数后按无遮挡处理，不能一直沿用旧值。
10. 听者落在遮挡体内部时按全遮挡处理，不再向外发射射线，避免在被包裹的格子里算出满音量。
11. 批查询按标识稳定返回，重复标识只算一次，空列表返回 ErrInvalidIDs，包含未知音源返回 ErrUnknownSource。
12. 快照要保留听者、材质、遮挡体、各音源的平滑值与帧号，恢复后继续查询必须与未中断时完全一致；Reset 清空音源、遮挡体与帧号，但保留听者、材质、预算与平滑系数。

硬约束：同一实例的注册、移动、预算调整与查询共用一个写入口，读方不得看到半更新的遮挡表；快照必须整份原子读取，损坏载荷返回 ErrBadSnapshot 且不得破坏当前可用状态；音源、材质、遮挡体与射线预算都是硬上限，预算不足时只能标记陈旧，不能偷偷超发。

验收：go test ./... 的 15 条用例必须全过，不得修改测试、跳过或按固定输入写死；预算耗尽与重启恢复自行验证；只做本地实现。
<!-- prompt:end -->

## 运行方式

```bash
cd D:/CC-领域专项/工作区/batch52-go/batch52-go-game-av2-03
go test ./...
```
