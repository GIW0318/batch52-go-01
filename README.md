# batch52-go-game-render2-05

- 模块路径：`gsb/batch52-go-game-render2-05`
- 包名：`task`
- 文件名：`foveation_map_planner.go`
- 类型：`FoveationMapPlanner`

## 题面

<!-- PROMPT-START -->
开启注视点渲染后，玩家盯着画面中央时边缘仍然按满速率着色，帧时间没有下降；眼球轻微转动时边缘图块的档位来回跳，画面出现明显的明暗闪动。问题在模块 gsb/batch52-go-game-render2-05 的 foveation_map_planner.go，类型 FoveationMapPlanner，需要把注视点采样、图块分级与回落滞回补齐。

图块按固定边长切分，围绕注视点所在图块形成同心档位，切比雪夫距离每增加一圈降一档，降到最后一档后不再下降；左右眼各自使用自己的注视点。档位提升立即生效，回落要连续两次构表都满足条件才生效，中途条件不成立就清零重来。构建结果里每个图块的档位必须能在解释接口上原样查回。视口与图块边长在每次构表时给定，行列数按向上取整计算，边缘不足一格的区域也当成一个完整图块参与分档。

公开接口：NewFoveationMapPlanner() *FoveationMapPlanner、SetGaze(eye string, uv Vec2, at time.Time) error、SetLevels(levels []Level) error、Build(eye string, viewport Viewport) (Map, error)、Explain(eye string, tile Tile) (Level, error)、SetHysteresis(h float64) error、Freeze(eye string) error、Resume(eye string) error、Budget() Budget、SetTileBudget(n int) error、SetMaxLevels(n int) error、SetGazeTTL(d time.Duration) error、SetNow(now time.Time) error、Snapshot() ([]byte, error)、Restore([]byte) error。

要修的故障：
一、眼别不是左右眼也接受，两只眼共用同一份注视点。
二、注视点坐标超出零到一仍被记录，构表时图块坐标越界。
三、档位表为空时按单档处理，边缘与中心同速率。
四、档位速率不是严格递减也能通过校验，序号不从零开始也接受。
五、没有注视点时返回全零档位表冒充成功。
六、视口边长为零或图块边长为零时除数出错。
七、图块表长度与行列数不符，读取越界。
八、注视点所在图块不是最锐档，中心也被降档。
九、同心档位不随距离递增，边缘反而比中心清晰。
十、档位表规模与图块数没有上限，一次构表就吃满内存。
十一、冻结期间仍然按新注视点重建，画面闪回。
十二、快照恢复后档位表与注视点缺失，重新构表结果与恢复前不一致。

硬约束：注视点落在两个图块交界处时按包含该点的左上图块归属，避免重复计档；档位回落滞回计数在注视点跳档时清零，不从历史累计继续，归一化坐标下的单次移动超过四分之一才算跳档；视野边缘被视口裁掉一半的图块按完整图块计预算，不按裁剪面积折算。构建与解释必须读同一份最近一次构表结果；解释接口遇到越界图块必须报错，不允许返回档位零冒充成功；图块数与档位表规模都是硬上限。

验收：go test ./... 的 15 条用例全过，测试不许改、不许跳过、不许按固定输入写死；冻结与恢复自行验证；只做本地实现。
<!-- PROMPT-END -->

## 运行

```bash
go test ./... -count=1
```
