# batch52-go-infra-sre2-02 / blast_radius_analyzer

模块路径：`gsb/batch52-go-infra-sre2-02`
包名：`task`
实现文件：`blast_radius_analyzer.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre2-02` 导入实现）

## 题面

大促前的容量评审上，一张图把所有人问住了：核心支付服务只是抖了三十秒，下游却有十一个服务同时报错，可值班同学沿着调用链逐个核对，发现其中三个只是走了一条可降级的老接口；另一个小组按最慢路径做容量预留，算出来的链路在图上根本不存在，因为计算时把反向依赖也算了进去。更麻烦的是，图上有一段历史遗留的环形调用，导出脚本一跑就转不出来，负责冗余评估的同学拿到的清单里，几个单副本服务被当成高可用直接跳过。修复落在模块 gsb/batch52-go-infra-sre2-02 的 blast_radius_analyzer.go，包名为 task，类型为 BlastRadiusAnalyzer，测试经 gsb/batch52-go-infra-sre2-02 导入。

关键方法签名保持如下：

NewBlastRadiusAnalyzer() *BlastRadiusAnalyzer
AddService(s Service) error
AddDependency(d Dependency) error
RemoveDependency(d Dependency) error
Impact(service string, opts Options) (Report, error)
CriticalPath(from, to string) ([]string, error)
Redundancy(service string) (Report, error)
FanIn(service string) ([]Edge, error)
Cycle() ([][]string, error)
SetDepth(n int) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 服务名去掉首尾空白后为空或副本数小于一返回 ErrInvalidService；同名重复注册返回 ErrDuplicateService，被拒的服务不占用额度。
2. 依赖两端必须已注册，否则返回 ErrUnknownService；自依赖返回 ErrSelfDependency；类型只允许 hard 与 soft，关键度取一至十，延迟不得为负，否则返回 ErrInvalidDependency。
3. 同一对服务重复添加依赖按属性更新处理，不新增第二条边，后写的延迟与关键度覆盖先写的。
4. 删除不存在的依赖返回 ErrUnknownDependency，删除成功后该边立即从入边查询与影响面中消失。
5. 影响面沿反向依赖向下游遍历，硬依赖计入硬影响面；软依赖只出现在软影响面，不计入硬影响面与关键路径。
6. 影响面列表按服务名升序，报告里的深度取实际到达的最大跳数，直接依赖算一跳。
7. 关键路径沿依赖方向累计边关键度取最大，权重相同时按服务名字典序裁决，不按插入顺序；路径不重复经过同一服务，无路可走返回 ErrNoPath。
8. 冗余报告覆盖服务本身与其直接硬依赖，单副本、单区域、缺少冗余声明分别记为 single-replica:<名称>、single-zone:<名称>、unknown-redundancy:<名称>，条目按名称升序。
9. 图中存在环时遍历按已访问集合终止，环作为独立风险项报告，不阻塞影响面、关键路径等查询。
10. 遍历深度取值一至上限，超界与非正数返回 ErrInvalidDepth；单次查询可以临时指定更浅的深度。
11. 服务数、边数、遍历深度与报告条目数按包内上限硬顶，超限返回 ErrLimitExceeded，不得静默淘汰已有节点。
12. 快照保存节点、边属性、冗余声明与默认深度，恢复后查询结果与稳定排序保持一致；载荷损坏返回 ErrBadSnapshot 且不破坏现有图。

硬性约束：同一条边只有一个属性版本，重复添加按覆盖而不是追加，删除后不得残留幽灵边；快照恢复后的排序结果必须与恢复前逐项一致，不能依赖遍历顺序；影响面查询在存在环与深链时都要在有限步内收敛。

验收口径：`go test ./...` 的 15 条用例必须全过，不得修改测试、跳过或用固定输入写死；环与深链场景自行验证；只在本地实现，不提交上游。

## 运行方式

```bash
cd batch52-go-infra-sre2-02
go test ./... -count=1
```
