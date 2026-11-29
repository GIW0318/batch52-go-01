# batch52-go-game-render2-02

- 模块路径：`gsb/batch52-go-game-render2-02`
- 包名：`task`
- 文件名：`reflection_probe_atlas.go`
- 类型：`ReflectionProbeAtlas`

## 题面

<!-- PROMPT-START -->
竞技场的金属地板在换到室内场景后整块发暗，反射里还能看到上一关的火把，两台机器上地板亮度也不一样。问题集中在模块 gsb/batch52-go-game-render2-02 的 reflection_probe_atlas.go，类型 ReflectionProbeAtlas，需要把探针捕获排期、立方体贴图驻留与盒投影混合补齐。

图集按页管理：一页切成六十四个块，每块三十二像素见方；探针分辨率只允许三十二、六十四、一百二十八、二百五十六四档，分别占一、四、十六、六十四个块；剩余空间不够时先降一档再重试，降到最低档仍放不下才报错。每次捕获调度只交出一个任务，按优先级从高到低、同优先级按请求先后出队；混合取距离最近的至多四个已捕获探针，权重按距离衰减后归一。登记之后要能查到探针的实际驻留分辨率与占用块数，没有提交过立方体贴图的探针不参与混合。

公开接口：NewReflectionProbeAtlas() *ReflectionProbeAtlas、SetPageBudget(pages int) error、SetMaxProbes(n int) error、SetMaxCapturesPerFrame(n int) error、SetBlendRadius(r float64) error、Register(id string, box Box, res int) error、SetBox(id string, box Box) error、RequestCapture(id string, priority int) error、CaptureNext(now time.Time) (CaptureJob, error)、CommitCapture(id string, faces [6]Image) error、BlendAt(pos Vec3) ([]Weight, error)、Invalidate(id string) error、Evict(n int) int、Probe(id string) (Probe, bool)、PageUse() (used, total int)、Snapshot() ([]byte, error)、Restore([]byte) error。

要修的故障：
一、页预算为零或负数也被接受，分配时按无限页处理。
二、探针标识为空、包围盒颠倒、分辨率不在四档之内都能注册成功。
三、标识重复时覆盖旧探针，旧捕获内容串到新包围盒上。
四、探针总数没有上限，注册表无限增长。
五、分配只看单块是否空闲，忽略一个探针要占连续多块。
六、页满时直接报错，没有先降一档分辨率。
七、捕获队列按插入顺序出队，高优先级探针排在后面。
八、同一帧可以同时派出多个捕获任务，采样与上传交错。
九、没有请求记录也能提交立方体贴图，六张贴图缺一张也当成功。
十、混合权重不归一，远探针的权重反而更大。
十一、失效探针仍然参与混合，页块永不回收。
十二、回收顺序与捕获时间无关，先回收最新捕获的探针。

硬约束：探针包围盒被移动后必须重新捕获，旧立方体贴图不能按新盒投影继续使用；同一探针重复请求捕获只保留最早且优先级较高的那次，后到的低优先级请求被吞掉；页块回收有延迟期，新探针可以复用该块，但必须等旧采样帧计数归零。快照要保留驻留表与队列，恢复后分配结果与恢复前一致；页数、探针数、在途捕获数都是硬上限。

验收：go test ./... 的 15 条用例全过，测试不许改、不许跳过、不许按固定输入写死；并发与快照恢复自行验证；只做本地实现。
<!-- PROMPT-END -->

## 运行

```bash
go test ./... -count=1
```
