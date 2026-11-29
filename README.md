# batch52-go-sys-virt-02

- 模块路径：`gsb/batch52-go-sys-virt-02`
- 包名：`task`
- 源文件：`mount_propagation_tree.go`

## 题面

容器运行时升级后，挂载传播接连出问题：一处共享挂载发生变化，旁边的副本收到两遍事件；一处从属挂载把自己的卸载事件回传给了上游，主挂载跟着消失；还有一处递归绑定把子树里一个明确设为私有的挂载拉进了对等组，之后它的变更四处扩散。相关实现位于 gsb/batch52-go-sys-virt-02 的 mount_propagation_tree.go，类型为 MountPropagationTree，请保持公开签名不变修正它。

公开接口：NewMountPropagationTree(Config) *MountPropagationTree、Mount(path, source string, flags Flags) error、Unmount(path string, lazy bool) error、SetPropagation(path, mode string) error、Bind(src, dst string, recursive bool) error、Move(src, dst string) error、Peers(path string) ([]string, error)、Propagate(path string) []string、Events(since int64) []Event、MountAt(path string) (Mount, bool)、Stats() Stats、Snapshot() ([]byte, error)、Restore([]byte) error。

必须落到的行为：

1. 根挂载固定为 "/" 且为私有；新挂载点未显式设置前也是私有，路径必须绝对规范，父挂载必须存在，重复路径、越界深度与超过挂载数上限分别报 ErrMountExists、ErrDepthExceeded、ErrMountLimit。
2. SetPropagation 只接受 shared、slave、private 三种模式；非法模式报 ErrBadMode，未知路径报 ErrMountNotFound；每个 shared 挂载各自建立对等组，组号只增不改。
3. 共享挂载的对称与传递关系要成立：组内任一成员的变更要发给组内其他成员，Peers 不含自身并按路径字典序返回，Propagate 同样去重排序，环路里同一路径只能出现一次。
4. 从属挂载只接收上游传播，不向上游回传；对从属挂载调用 Propagate 不得产出上游目标，卸载事件也不能反向改写主挂载。
5. 私有挂载即使与某个共享挂载同源也不参与传播，Peers 为空，只记录自身事件；把共享挂载改回私有必须立即退出原对等组。
6. 非递归 Bind 只在目标位置建立一个副本，源为共享时副本加入同一对等组；递归 Bind 只为子树中可传播的挂载建立对等关系，子树里的私有挂载保持独立，不得被并入组。
7. Bind 的源必须存在且未标不可绑定，目标父级必须存在且目标不存在；不可绑定源、缺失源、已存在目标、缺失父级分别报 ErrNotBindable、ErrMountNotFound、ErrMountExists、ErrNoParent。
8. Unmount 根挂载报 ErrRootProtected，未知路径报 ErrMountNotFound，仍有子挂载且未声明 lazy 时报 ErrMountBusy；lazy 卸载允许带走整棵子树，并把事件标成 unmount-lazy。
9. Move 不得移动根挂载，不得移入自身子树，目标必须不存在且父级存在；移动后整棵子树的路径、对等组成员与事件目标一起改写，不得留下旧路径。
10. 事件从序号一开始单调追加，Events(since) 只返回序号大于 since 的记录；同一路径保留的事件条数超过上限时丢弃最旧的一条，序号不重排。
11. Stats 汇总当前挂载数、对等组数与保留事件数；快照要带挂载树、传播模式、对等组和事件序号，坏负载报 ErrBadSnapshot，恢复失败不得破坏现有树。

硬约束：所有入口要在同一把锁下完成树的读改写，并发 Mount 同一路径只能有一个成功，其余必须看到 ErrMountExists，不能出现半挂载节点；事件追加与序号分配必须原子，扩散目标先算完再投递，不能边遍历边改树；重启恢复只依赖快照，不允许靠重放调用补齐；挂载数、深度和单路径事件条数都是硬顶。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发挂载与快照恢复自行构造场景验证；只做本地实现，不改动其它包。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
