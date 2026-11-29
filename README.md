# batch52-go-game-other2-05

## 题面

答题活动结束后客服与运营对账：同一个玩家在重复窗口里又抽到了刚答过的题；一名玩家答错后下一题还是同难度，最低档位答错却直接掉出题库；有人在暂停期间超时被判错，恢复后又重新计时；断线重连的玩家回到第一题，已答记录也退回了。更严重的是两名玩家几乎同时提交同一题，分数被记了两次。请在模块 `gsb/batch52-go-game-other2-05` 的 `quiz_session_planner.go` 中补全 `QuizSessionPlanner`，包名 `task`，测试经 `gsb/batch52-go-game-other2-05` 导入。

关键签名：

```go
NewQuizSessionPlanner() *QuizSessionPlanner
SetClock(now int64)
Open(sessionID string, cfg Config) (Session, error)
Next(sessionID, playerID string) (Question, error)
Answer(sessionID, playerID, questionID string, choice int, at int64) (Verdict, error)
Skip(sessionID, playerID, questionID string) error
Standings(sessionID string) ([]Row, error)
Pause(sessionID string) error
Resume(sessionID string) error
Close(sessionID string) (Summary, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Open` 校验人数上限一至六十四、题量上限一至五百、类别配额一至八项且配额之和不少于题量、答题时长大于零、重复窗口不小于零且不超过题量、起始难度位于最低与最高之间、题库非空且题目编号唯一；不满足返回 `ErrBadConfig`，编号重复返回 `ErrDuplicateQuestion`。
2. 会话编号为空或重复返回 `ErrSessionExists`；对不存在的会话调用返回 `ErrUnknownSession`；已关闭会话返回 `ErrClosed`，暂停中返回 `ErrPaused`。
3. 新玩家首次 `Next` 自动登记，登记人数超过上限返回 `ErrPlayerLimit`；玩家编号为空返回 `ErrUnknownPlayer`；玩家从起始难度开始。
4. 玩家已有未作答的当前题时，`Next` 原样返回该题且不重复占用配额；断线重连从当前题继续，已答记录不得回退。
5. 每个类别按配额抽题，类别配额用尽且没有其他可用题返回 `ErrQuotaExhausted`；会话累计题量达到上限返回 `ErrQuestionLimit`，已答或已跳过的题不得退还配额。
6. 同一玩家最近 N 题不重复，窗口按实际发出的题滚动；重复窗口只约束同一玩家，不同玩家可以拿到同一道题。
7. 答对后下一题难度升一档并封顶最高难度，答错或超时降一档并在最低难度处停住，跳过不改变难度；最低档位再答错不再下降，也不回补已经用掉的配额。
8. 选题先取与当前难度相同的题，没有时取最近的较低难度，再没有时取最近的较高难度；同难度按题序、再按题目编号取最小，不依赖 map 遍历顺序。
9. `Answer` 只接受当前活动题，题号不符返回 `ErrQuestionNotFound`，已答返回 `ErrAlreadyAnswered`；`Skip` 对已答或已跳过的题同样返回 `ErrAlreadyAnswered`；选项越界返回 `ErrBadChoice` 且不消耗机会；服务器时刻超过发题时刻加答题时长即判超时，超时计零分并占用一次机会；`Verdict.Difficulty` 记所答题难度。
10. 答对得分为题目难度乘以十，超时、跳过与答错均为零分；`Standings` 覆盖所有已登记玩家，按得分降序、玩家编号升序排列，并给出已答数与答对数。
11. `Pause` 阻止作答与跳过，重复暂停返回 `ErrAlreadyPaused`；`Resume` 恢复后可以继续作答，未暂停时恢复返回 `ErrNotPaused`；暂停期间到期的作答按暂停时刻判定，恢复后不重新计时。
12. 同一题的并发提交只能有一次有效结果，重复提交保留首次判定并返回已答；`Snapshot` 原子覆盖会话、玩家、配额、活动题、重复窗口、分数、暂停状态与服务器时钟，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot`；`Close` 返回人数、题量、作答与答对汇总并封住会话，之后只能查询。

硬约束：会话人数、题量、类别数与题库规模都有硬上限；发题、作答、暂停与快照共用同一临界区；重启后按快照恢复必须能接着当前题，已发判定不得重放；快照要么全成要么全不成。

验收：在包目录执行 `go test ./...`，全部 15 条用例必须通过；不得改动用例、跳过或按固定题库写死结果；并发作答与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径 `gsb/batch52-go-game-other2-05`，包名 `task`，实现文件 `quiz_session_planner.go`。
