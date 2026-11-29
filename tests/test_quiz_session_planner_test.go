package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch52-go-game-other2-05"
)

func question(id, category string, difficulty, order, answer int) impl.Question {
	return impl.Question{
		ID:         id,
		Category:   category,
		Difficulty: difficulty,
		Choices:    []string{"A", "B", "C"},
		Answer:     answer,
		Order:      order,
	}
}

func configFor(bank []impl.Question) impl.Config {
	return impl.Config{
		MaxPlayers:       4,
		MaxQuestions:     len(bank),
		Quotas:           map[string]int{"math": len(bank)},
		QuestionDuration: 1000,
		RepeatWindow:     0,
		StartDifficulty:  3,
		MinDifficulty:    1,
		MaxDifficulty:    5,
		Bank:             bank,
	}
}

func TestOpenValidatesConfigAndRejectsDuplicateSession(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{question("q1", "math", 3, 1, 0)}

	badPlayers := configFor(bank)
	badPlayers.MaxPlayers = 0
	if _, err := p.Open("s0", badPlayers); !errors.Is(err, impl.ErrBadConfig) {
		t.Fatalf("zero player limit error = %v, want ErrBadConfig", err)
	}

	badQuota := configFor(bank)
	badQuota.MaxQuestions = 3
	if _, err := p.Open("s0", badQuota); !errors.Is(err, impl.ErrBadConfig) {
		t.Fatalf("quota sum below question limit error = %v, want ErrBadConfig", err)
	}

	valid := configFor(bank)
	session, err := p.Open("s1", valid)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if session.ID != "s1" || session.Closed || session.Paused {
		t.Fatalf("session = %+v, want fresh open session s1", session)
	}
	if _, err := p.Open("s1", valid); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate Open error = %v, want ErrSessionExists", err)
	}
}

func TestNextRejectsUnknownSession(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	if _, err := p.Next("missing", "p1"); !errors.Is(err, impl.ErrUnknownSession) {
		t.Fatalf("Next on unknown session error = %v, want ErrUnknownSession", err)
	}
}

func TestNextStartsAtConfiguredDifficulty(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q3", "math", 3, 1, 0),
		question("q2", "math", 2, 2, 0),
	}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if got.ID != "q3" || got.Difficulty != 3 {
		t.Fatalf("first question = %+v, want q3 at difficulty 3", got)
	}
}

func TestNextRepeatsActiveQuestionWithoutUsingQuota(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 3, 2, 0),
	}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	first, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("first Next failed: %v", err)
	}
	second, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("second Next failed: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("active question changed from %q to %q", first.ID, second.ID)
	}
	summary, err := p.Close("s1")
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if summary.Questions != 1 {
		t.Fatalf("questions used = %d, want 1", summary.Questions)
	}
}

func TestNextEnforcesCategoryQuota(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	cfg := impl.Config{
		MaxPlayers:       4,
		MaxQuestions:     3,
		Quotas:           map[string]int{"math": 1, "logic": 2},
		QuestionDuration: 1000,
		StartDifficulty:  3,
		MinDifficulty:    1,
		MaxDifficulty:    5,
		Bank: []impl.Question{
			question("q1", "math", 3, 1, 0),
			question("q2", "math", 3, 2, 0),
		},
	}
	if _, err := p.Open("s1", cfg); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 0, 100); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if _, err := p.Next("s1", "p1"); !errors.Is(err, impl.ErrQuotaExhausted) {
		t.Fatalf("Next after math quota error = %v, want ErrQuotaExhausted", err)
	}
}

func TestNextHonorsPlayerRepeatWindow(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 3, 2, 0),
		question("q3", "math", 3, 3, 0),
	}
	cfg := configFor(bank)
	cfg.MaxQuestions = 3
	cfg.Quotas = map[string]int{"math": 3}
	cfg.RepeatWindow = 2
	if _, err := p.Open("s1", cfg); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	var ids []string
	for i := 0; i < 3; i++ {
		got, err := p.Next("s1", "p1")
		if err != nil {
			t.Fatalf("Next %d failed: %v", i+1, err)
		}
		ids = append(ids, got.ID)
		if i < 2 {
			if _, err := p.Answer("s1", "p1", got.ID, 0, 100); err != nil {
				t.Fatalf("Answer %d failed: %v", i+1, err)
			}
		}
	}
	want := []string{"q1", "q2", "q3"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("question order = %v, want %v", ids, want)
	}
}

func TestCorrectAnswerScoresAndRaisesDifficulty(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 4, 2, 0),
	}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	verdict, err := p.Answer("s1", "p1", got.ID, 0, 100)
	if err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if !verdict.Correct || verdict.Score != 30 || verdict.Difficulty != 3 {
		t.Fatalf("verdict = %+v, want correct with score 30 at difficulty 3", verdict)
	}
	next, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next after correct failed: %v", err)
	}
	if next.ID != "q2" || next.Difficulty != 4 {
		t.Fatalf("next question = %+v, want q2 at difficulty 4", next)
	}
}

func TestWrongAnswerLowersDifficulty(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 2, 2, 0),
	}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	verdict, err := p.Answer("s1", "p1", got.ID, 1, 100)
	if err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if verdict.Correct || verdict.Score != 0 {
		t.Fatalf("verdict = %+v, want wrong with zero score", verdict)
	}
	next, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next after wrong failed: %v", err)
	}
	if next.ID != "q2" || next.Difficulty != 2 {
		t.Fatalf("next question = %+v, want q2 at difficulty 2", next)
	}
}

func TestTimeoutConsumesAttemptWithoutScore(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 3, 2, 0),
	}
	cfg := configFor(bank)
	cfg.RepeatWindow = 1
	if _, err := p.Open("s1", cfg); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	p.SetClock(0)
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	verdict, err := p.Answer("s1", "p1", got.ID, 0, 1500)
	if err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if !verdict.TimedOut || verdict.Correct || verdict.Score != 0 {
		t.Fatalf("verdict = %+v, want timed out with zero score", verdict)
	}
	next, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next after timeout failed: %v", err)
	}
	if next.ID == got.ID {
		t.Fatalf("timed-out question %q was served again", got.ID)
	}
	rows, err := p.Standings("s1")
	if err != nil {
		t.Fatalf("Standings failed: %v", err)
	}
	if len(rows) != 1 || rows[0].Answered != 1 || rows[0].Score != 0 {
		t.Fatalf("standings = %+v, want one answered row with zero score", rows)
	}
}

func TestAnswerValidatesQuestionAndChoice(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{question("q1", "math", 3, 1, 0)}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if _, err := p.Answer("s1", "p1", "missing", 0, 100); !errors.Is(err, impl.ErrQuestionNotFound) {
		t.Fatalf("unknown question error = %v, want ErrQuestionNotFound", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 99, 100); !errors.Is(err, impl.ErrBadChoice) {
		t.Fatalf("bad choice error = %v, want ErrBadChoice", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 0, 100); err != nil {
		t.Fatalf("valid answer after rejected attempts failed: %v", err)
	}
}

func TestSkipConsumesAttemptWithoutScore(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 3, 2, 0),
	}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if err := p.Skip("s1", "p1", got.ID); err != nil {
		t.Fatalf("Skip failed: %v", err)
	}
	rows, err := p.Standings("s1")
	if err != nil {
		t.Fatalf("Standings failed: %v", err)
	}
	if len(rows) != 1 || rows[0].Answered != 1 || rows[0].Score != 0 {
		t.Fatalf("standings = %+v, want one answered row with zero score", rows)
	}
	next, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next after skip failed: %v", err)
	}
	if next.ID == got.ID {
		t.Fatalf("skipped question %q was served again", got.ID)
	}
	if err := p.Skip("s1", "p1", got.ID); !errors.Is(err, impl.ErrAlreadyAnswered) {
		t.Fatalf("second skip error = %v, want ErrAlreadyAnswered", err)
	}
}

func TestPauseBlocksAnswerAndResumeRestoresPlay(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{question("q1", "math", 3, 1, 0)}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	p.SetClock(0)
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	p.SetClock(100)
	if err := p.Pause("s1"); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 0, 100); !errors.Is(err, impl.ErrPaused) {
		t.Fatalf("answer while paused error = %v, want ErrPaused", err)
	}
	if err := p.Resume("s1"); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 0, 200); err != nil {
		t.Fatalf("answer after resume failed: %v", err)
	}
}

func TestConcurrentAnswersHaveSingleWinner(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{question("q1", "math", 3, 1, 0)}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	already := 0
	other := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Answer("s1", "p1", got.ID, 0, 100)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				winners++
			case errors.Is(err, impl.ErrAlreadyAnswered):
				already++
			default:
				other++
			}
		}()
	}
	wg.Wait()
	if winners != 1 || already != workers-1 || other != 0 {
		t.Fatalf("answers = winners %d already %d other %d, want 1/%d/0", winners, already, other, workers-1)
	}
	rows, err := p.Standings("s1")
	if err != nil {
		t.Fatalf("Standings failed: %v", err)
	}
	if len(rows) != 1 || rows[0].Answered != 1 || rows[0].Score != 30 {
		t.Fatalf("standings = %+v, want one row answered once with score 30", rows)
	}
}

func TestSnapshotRestoreKeepsProgress(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 4, 2, 0),
	}
	cfg := configFor(bank)
	cfg.RepeatWindow = 1
	if _, err := p.Open("s1", cfg); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 0, 100); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	before, err := p.Standings("s1")
	if err != nil {
		t.Fatalf("Standings failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewQuizSessionPlanner()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Standings("s1")
	if err != nil {
		t.Fatalf("restored Standings failed: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("standings before %+v, after %+v", before, after)
	}
	next, err := restored.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next after Restore failed: %v", err)
	}
	if next.ID != "q2" {
		t.Fatalf("next after Restore = %q, want q2", next.ID)
	}
}

func TestCloseReturnsSummaryAndSealsSession(t *testing.T) {
	p := impl.NewQuizSessionPlanner()
	bank := []impl.Question{
		question("q1", "math", 3, 1, 0),
		question("q2", "math", 3, 2, 0),
	}
	if _, err := p.Open("s1", configFor(bank)); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	got, err := p.Next("s1", "p1")
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 0, 100); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	summary, err := p.Close("s1")
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if summary.SessionID != "s1" || summary.Players != 1 || summary.Questions != 1 || summary.Answers != 1 || summary.Correct != 1 || !summary.Closed {
		t.Fatalf("summary = %+v, want one player one correct answer and closed", summary)
	}
	if _, err := p.Next("s1", "p1"); !errors.Is(err, impl.ErrClosed) {
		t.Fatalf("Next after Close error = %v, want ErrClosed", err)
	}
	if _, err := p.Answer("s1", "p1", got.ID, 0, 200); !errors.Is(err, impl.ErrClosed) {
		t.Fatalf("Answer after Close error = %v, want ErrClosed", err)
	}
	if _, err := p.Close("s1"); !errors.Is(err, impl.ErrClosed) {
		t.Fatalf("second Close error = %v, want ErrClosed", err)
	}
}
