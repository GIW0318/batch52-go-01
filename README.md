# batch52-go-game-av2-04 字幕排版换行与安全区

模块路径 `gsb/batch52-go-game-av2-04`，包名 `task`，实现文件 `subtitle_layout_engine.go`，测试位于 `tests/test_subtitle_layout_engine_test.go`。

## 题面

<!-- prompt:start -->
新一季剧集上线后，字幕组连着退回三版：窄屏手机上长句被硬生生切成两行，逗号孤零零挂在下一行开头；中日混排的台词按西文空格断行，数字和单位被拆到两行，读起来像两个人说话；换成手写体字库后，个别生僻字变成方框，整块字幕的行高也跟着跳了一下。运营还发现，把字号调小虽然能塞进安全区，但描边被裁掉一半，底部一行贴着屏幕边缘。落点在 gsb/batch52-go-game-av2-04 的 subtitle_layout_engine.go，类型 SubtitleLayoutEngine，现有排版器的断行、安全区与字体回退都要按下面的口径重做。

调用方固定使用这些入口：NewSubtitleLayoutEngine() *SubtitleLayoutEngine、SetStyle(style Style) error、SetSafeArea(r Rect) error、SetLineLimit(n int) error、SetBreakMode(mode string) error、RegisterFont(f FontSpec) error、Fallback(ch rune) (FontSpec, error)、Measure(text string) (Size, error)、Layout(text string, box Box) (Block, error)、Snapshot() ([]byte, error) 与 Restore([]byte) error。

需要落实的故障与边界：

1. 样式行高非正、描边或阴影为负返回 ErrInvalidStyle，行高与额外边距都有上限，超出同样拒绝。
2. 安全区宽高非正或原点为负返回 ErrInvalidSafeArea；布局框宽高非正返回 ErrInvalidBox。
3. 字体标识为空、步进或行高非正、覆盖区间为空返回 ErrInvalidFont；标识重复返回 ErrFontExists；超过四种返回 ErrFontLimit。
4. 行数上限只接受一到八，越界返回 ErrInvalidLineLimit；断行模式只接受 word、cjk、auto，未知模式返回 ErrInvalidBreakMode。
5. 回退按注册顺序逐级查找，缺字返回替代字体，标识固定为 #replacement；排版里每缺一个字符计数加一，宽度按替代字体的步进计量。
6. 词模式只在空格与允许的连字符位置断开，单个词超过可用宽度时按字符硬切；空格只在同一行内计入宽度，行尾不留空格。
7. 中日韩模式按字断开，逗号、句号、顿号、右括号、右引号这类行首禁则字符不能出现在行首；能推走时把前一个字符一起移到下一行。
8. 行首禁则字符确实无法避免时，允许悬挂到行首之外，但不计入安全区宽度，也不把整行挤出行外。
9. 同时含中日韩与西文的段落按主语言断行，数字与单位视为一个整体，不被拆到两行。
10. 所有行必须落在安全区内，描边与阴影的额外边距要从可用宽度里扣掉，行原点加上边距，块宽高包含上下与左右各一份边距；结果一律用整数像素，同一输入重复排版必须逐字段一致。
11. 超出行数上限时按配置省略末尾而不是缩小字号：最后一行先按省略号宽度回退字符，再加上省略号并置省略标记。
12. 回退字体与原字体度量不同时，整块按回退字体的行高重算，不混用两套度量；快照保留样式、安全区、行数上限、断行模式与字体注册表，恢复后同一输入的排版结果与中断前一致。

硬约束：同一实例的 Layout 与 Measure 只读共享配置，配置变更与快照必须整份原子替换，读方不得看到半更新的字体表；字体、行数与样式边距都是硬上限；快照损坏时返回 ErrBadSnapshot，不得破坏当前可用状态。

验收：go test ./... 的 15 条用例必须全过，不得修改测试、跳过或按固定输入写死；重复排版一致性与重启恢复自行验证；只做本地实现。
<!-- prompt:end -->

## 运行方式

```bash
cd D:/CC-领域专项/工作区/batch52-go/batch52-go-game-av2-04
go test ./...
```
