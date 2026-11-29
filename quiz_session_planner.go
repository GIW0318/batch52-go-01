package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrBadConfig         = errors.New("invalid session configuration")
	ErrDuplicateQuestion = errors.New("duplicate question id")
	ErrSessionExists     = errors.New("session already exists")
	ErrUnknownSession    = errors.New("session not found")
	ErrUnknownPlayer     = errors.New("player not registered in session")
	ErrPlayerLimit       = errors.New("session player limit reached")
	ErrQuestionLimit     = errors.New("session question limit reached")
	ErrQuestionNotFound  = errors.New("question not the active question")
	ErrAlreadyAnswered   = errors.New("question already answered")
	ErrPaused            = errors.New("session paused")
	ErrClosed            = errors.New("session closed")
	ErrBadChoice         = errors.New("choice index out of range")
	ErrQuotaExhausted    = errors.New("no question available under quotas")
	ErrAlreadyPaused     = errors.New("session already paused")
	ErrNotPaused         = errors.New("session is not paused")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Config is the immutable session setup supplied to Open.
type Config struct {
	MaxPlayers       int
	MaxQuestions     int
	Quotas           map[string]int
	QuestionDuration int64
	RepeatWindow     int
	StartDifficulty  int
	MinDifficulty    int
	MaxDifficulty    int
	Bank             []Question
}

// Question is one item in the session bank.
type Question struct {
	ID         string
	Category   string
	Difficulty int
	Choices    []string
	Answer     int
	Order      int
}

// Session is the public view of one opened session.
type Session struct {
	ID           string
	MaxPlayers   int
	MaxQuestions int
	Questions    int
	Answers      int
	Paused       bool
	Closed       bool
}

// Verdict is the outcome of one answer submission.
type Verdict struct {
	Correct    bool
	TimedOut   bool
	Score      int
	Difficulty int
}

// Row is one player line in the standings.
type Row struct {
	PlayerID string
	Score    int
	Answered int
	Correct  int
}

// Summary is the final report returned by Close.
type Summary struct {
	SessionID string
	Players   int
	Questions int
	Answers   int
	Correct   int
	Closed    bool
}

// QuizSessionPlanner owns question sequencing and answer accounting.
type QuizSessionPlanner struct {
}

func NewQuizSessionPlanner() *QuizSessionPlanner {
	return &QuizSessionPlanner{}
}

func (q *QuizSessionPlanner) SetClock(now int64) {
}

func (q *QuizSessionPlanner) Open(sessionID string, cfg Config) (Session, error) {
	return Session{}, errNotImplemented
}

func (q *QuizSessionPlanner) Next(sessionID, playerID string) (Question, error) {
	return Question{}, errNotImplemented
}

func (q *QuizSessionPlanner) Answer(sessionID, playerID, questionID string, choice int, at int64) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (q *QuizSessionPlanner) Skip(sessionID, playerID, questionID string) error {
	return errNotImplemented
}

func (q *QuizSessionPlanner) Standings(sessionID string) ([]Row, error) {
	return nil, errNotImplemented
}

func (q *QuizSessionPlanner) Pause(sessionID string) error {
	return errNotImplemented
}

func (q *QuizSessionPlanner) Resume(sessionID string) error {
	return errNotImplemented
}

func (q *QuizSessionPlanner) Close(sessionID string) (Summary, error) {
	return Summary{}, errNotImplemented
}

func (q *QuizSessionPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (q *QuizSessionPlanner) Restore(data []byte) error {
	return errNotImplemented
}
